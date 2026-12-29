package sip

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
	"webrtc-sip-gateway/internal/telemetry"
)

var (
	contentTypeHeaderSDPCall = sip.ContentTypeHeader("application/sdp")
)

func (s *Server) enableInboundGainIfConfigured(sess *session.Session) {
	if !s.config.AudioInboundGainEnable {
		return
	}
	gain := s.config.AudioInboundGain
	if gain <= 0 {
		gain = 1.0
	}
	sess.EnableInboundGain(gain, 24000)
}

type sipAuthParams struct {
	Domain    string
	Port      int
	Username  string
	Password  string
	Transport string
}

func (s *Server) resolveSessionSIPParams(sess *session.Session) (sipAuthParams, error) {
	mode, _, trunkID, domain, username, password, port := sess.GetSIPAuthContext()
	params := sipAuthParams{}

	switch mode {
	case "public":
		params.Domain = domain
		params.Port = port
		params.Username = username
		params.Password = password
		params.Transport = "tcp"

	case "trunk":
		if s.trunkManager == nil {
			return params, fmt.Errorf("trunk manager not available")
		}
		trunkIface, found := s.trunkManager.GetTrunkByID(trunkID)
		if !found {
			return params, fmt.Errorf("trunk %d not found", trunkID)
		}
		trunk, ok := trunkIface.(*Trunk)
		if !ok || trunk == nil {
			return params, fmt.Errorf("invalid trunk type for %d", trunkID)
		}
		params.Domain = trunk.Domain
		params.Port = trunk.Port
		params.Username = trunk.Username
		params.Password = trunk.Password
		params.Transport = trunk.Transport

	default:
		params.Domain = s.getActiveDomain()
		params.Port = s.getActivePort()
		params.Username = s.getActiveUsername()
		params.Password = s.getActivePassword()
		params.Transport = "tcp"
	}

	if params.Domain == "" {
		params.Domain = s.getActiveDomain()
	}
	if params.Port == 0 {
		params.Port = s.getActivePort()
	}
	if params.Username == "" {
		params.Username = s.getActiveUsername()
	}
	if params.Transport == "" {
		params.Transport = "tcp"
	}

	return params, nil
}

// MakeCall initiates an outbound SIP INVITE
func (s *Server) MakeCall(destination, from string, sess *session.Session) error {
	started := time.Now()
	err := s.makeCall(destination, from, sess)
	telemetry.LogSIPTransaction(context.Background(), started, 0, err)
	return err
}

func (s *Server) makeCall(destination, from string, sess *session.Session) error {
	if s.sipClient == nil {
		return fmt.Errorf("SIP client not initialized")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	go func() {
		select {
		case <-sess.Done():
			cancel()
		case <-ctx.Done():
		}
	}()

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "sip_invite_build",
	})

	// Resolve SIP auth params for this session
	params, err := s.resolveSessionSIPParams(sess)
	if err != nil {
		return fmt.Errorf("failed to resolve SIP auth params: %w", err)
	}

	// Use configured username if from is empty
	if from == "" {
		from = params.Username
	}

	// Ensure no stale transports from a previous call remain bound to this session.
	sess.CloseMediaTransports()

	// Reset media state for new call (ensures fresh SSRC, SPS/PPS cache)
	sess.ResetMediaState()
	sess.StartVideoRTCPFallbackWindow(4*time.Second, "call-start")

	// For outbound calls: default Opus PT to 111 (will be updated from 200 OK answer if different)
	sess.SetSIPOpusPT(111)

	remoteSDP := webrtcRemoteSDP(sess)
	includeVideo := session.ShouldPrimeVideoForSIPOffer(remoteSDP)
	// Snapshot policy once. Automatic detection is independent of the dial string.
	handoff := s.queueHandoffFor(destination)
	if includeVideo && (handoff.automatic || handoff.continuous || handoff.stretchVideo) {
		sess.WatchCallFlow(handoff.automatic, !handoff.noMonitor, !handoff.noKeyframe)
		sess.SetQueueAudioPacing(handoff.automatic && handoff.paceAudio)
	} else if handoff.automatic {
		handoff = queueHandoffOptions{}
	}
	rtpPort, err := s.startRTPListenerForSession(sess, handoff)
	if err != nil {
		return fmt.Errorf("failed to start RTP listener: %w", err)
	}
	s.enableInboundGainIfConfigured(sess)
	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			sess.CloseMediaTransports()
		}
	}()

	sess.SetSIPOfferIncludeVideo(includeVideo)
	if includeVideo {
		primeTimeout := s.OfferVideoPrimeTimeout()
		if primeTimeout > 0 {
			// Actively prime the WebRTC encoder before SIP INVITE so the outbound SDP
			// can include H.264 sprop-parameter-sets on cold first calls.
			sess.PrimeWebRTCVideoForSIPOffer(ctx, primeTimeout)
		} else {
			fmt.Printf("[%s] 📈 video_prime_skip reason=timeout-disabled\n", sess.ID)
		}
	} else {
		fmt.Printf("[%s] 📈 video_prime_skip reason=no-video-uplink\n", sess.ID)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	// Pin local/public advertise IP for this dialog before building SDP and INVITE.
	sess.SetSIPAdvertiseIP(s.advertiseIPForPeer(params.Domain))

	// Create SDP offer for the outbound call (with ICE-lite)
	// If SPS/PPS are available, they will be included in sprop-parameter-sets
	sdpOffer := s.createSDPOffer(rtpPort, sess)

	s.storePayloadAndLogEvent(ctx, &logstore.PayloadRecord{
		SessionID:    sess.ID,
		Timestamp:    time.Now(),
		Kind:         "sip_sdp_offer",
		ContentType:  "application/sdp",
		BodyBytesB64: "",
		BodyText:     string(sdpOffer),
	}, &logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "sip_sdp_offer_created",
	})

	// Create INVITE request
	inviteReq, err := s.createInviteRequestWithParams(destination, from, sdpOffer, params)
	if err == nil {
		addRouting(inviteReq, s.trunkRule(sess), s.dialogProfile(sess))
	}
	if err != nil {
		return fmt.Errorf("failed to create INVITE request: %w", err)
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "sip_invite_sent",
		SIPMethod: string(inviteReq.Method),
		SIPCallID: inviteReq.CallID().Value(),
	})

	// Update session state
	sess.UpdateState(session.StateConnecting)
	s.notifySessionStateChange(sess, session.StateConnecting)
	sess.SetCallInfo("outbound", from, destination, inviteReq.CallID().Value())

	sess.VideoStage("invite")
	fmt.Printf("[%s] Making outbound call to %s\n", sess.ID, destination)

	// Send INVITE using TransactionRequest for proper response handling
	sess.MarkOutboundInviteStarted()
	tx, err := s.sipClient.TransactionRequest(ctx, inviteReq)
	if err != nil {
		sess.UpdateState(session.StateEnded)
		s.notifySessionStateChange(sess, session.StateEnded)
		return fmt.Errorf("failed to send INVITE: %w", err)
	}
	sess.SetOutboundInvite(tx, inviteReq)
	answered := false
	defer func() {
		if answered {
			// Keep the answered INVITE (without its finished transaction) so a
			// retransmitted 200 can still be ACKed by handleUnhandledSIPResponse.
			_, req := sess.GetOutboundInvite()
			sess.SetOutboundInvite(nil, req)
			return
		}
		sess.ClearOutboundInvite()
	}()
	defer tx.Terminate()

	answered, err = s.awaitOutboundInvite(ctx, tx, inviteReq, sess, params, false)
	if answered {
		cleanupOnError = false
	}
	return err
}

// An authenticated INVITE can still fail during media negotiation.
func inviteFailureEvent(status int) string {
	switch status {
	case 401, 407:
		return "sip_invite_auth_rejected"
	case 488, 606:
		return "sip_sdp_negotiation_failed"
	default:
		return "sip_invite_failed"
	}
}

// awaitOutboundInvite reads the responses of an outbound INVITE client
// transaction until a final response, the transaction ends, or ctx is done.
// Every 1xx is provisional; 180/183 move the session to ringing. On the first
// INVITE a 401/407 hands over to handleInviteAuth; on the authenticated INVITE
// it means the credentials were rejected. answered is true once the call is
// established (or the transaction ended without error), so the caller keeps
// media transports open.
func (s *Server) awaitOutboundInvite(
	ctx context.Context,
	tx sip.ClientTransaction,
	inviteReq *sip.Request,
	sess *session.Session,
	params sipAuthParams,
	authenticated bool,
) (answered bool, err error) {
	callID := ""
	if h := inviteReq.CallID(); h != nil {
		callID = h.Value()
	}
	dialogCSeq := 1
	if cseq := inviteReq.CSeq(); cseq != nil {
		dialogCSeq = int(cseq.SeqNo)
	}
	for {
		select {
		case res := <-tx.Responses():
			if res == nil {
				continue
			}
			if res.StatusCode >= 200 && (authenticated || (res.StatusCode != 401 && res.StatusCode != 407)) {
				sess.SetInviteResult(res.StatusCode)
			}

			s.logEvent(&logstore.Event{
				Timestamp:     time.Now(),
				SessionID:     sess.ID,
				Category:      "sip",
				Name:          "sip_response_received",
				SIPMethod:     string(inviteReq.Method),
				SIPStatusCode: res.StatusCode,
				SIPCallID:     callID,
			})

			fmt.Printf("[%s] Received SIP response: %d %s (authenticated=%v)\n", sess.ID, res.StatusCode, res.Reason, authenticated)

			switch {
			case res.StatusCode == 180 || res.StatusCode == 183:
				sess.UpdateState(session.StateRinging)
				s.notifySessionStateChange(sess, session.StateRinging)
				if res.StatusCode == 183 && len(res.Body()) > 0 {
					s.applyEarlyMediaSDP(res.Body(), sess)
				}
				s.logEvent(&logstore.Event{
					Timestamp:     time.Now(),
					SessionID:     sess.ID,
					Category:      "sip",
					Name:          "sip_ringing",
					SIPStatusCode: res.StatusCode,
					State:         string(session.StateRinging),
				})
				fmt.Printf("[%s] Call ringing...\n", sess.ID)
				continue

			case res.IsProvisional():
				if res.StatusCode == 182 {
					sess.NoteSIPQueued()
				}
				// 100 Trying, 181 forwarded, 182 queued, 199 early dialog
				// terminated: keep waiting for the final response.
				continue

			case res.IsSuccess():
				sess.VideoStage("ok")
				if err := s.completeOutboundInvite200(ctx, inviteReq, res, sess, params, dialogCSeq, authenticated); err != nil {
					return false, err
				}
				return true, nil

			case (res.StatusCode == 401 || res.StatusCode == 407) && !authenticated:
				fmt.Printf("[%s] Authentication required for INVITE\n", sess.ID)
				s.logEvent(&logstore.Event{
					Timestamp:     time.Now(),
					SessionID:     sess.ID,
					Category:      "sip",
					Name:          "sip_invite_auth_challenge",
					SIPStatusCode: res.StatusCode,
					SIPCallID:     callID,
				})
				tx.Terminate() // Terminate current transaction before auth
				return s.handleInviteAuth(ctx, inviteReq, res, sess)

			case res.StatusCode == 401 || res.StatusCode == 407:
				// Still unauthorized - credentials might be wrong
				sess.SetEndReason(endReasonAuthFailed)
				sess.UpdateState(session.StateEnded)
				s.notifySessionStateChange(sess, session.StateEnded)
				s.logEvent(&logstore.Event{
					Timestamp:     time.Now(),
					SessionID:     sess.ID,
					Category:      "sip",
					Name:          inviteFailureEvent(res.StatusCode),
					SIPStatusCode: res.StatusCode,
					Data:          map[string]interface{}{"reason": res.Reason},
				})
				s.logSessionSnapshot(ctx, sess, inviteFailureEvent(res.StatusCode))
				return false, fmt.Errorf("authentication failed - check username/password: %d %s", res.StatusCode, res.Reason)

			default:
				failedEvent := inviteFailureEvent(res.StatusCode)
				// Other final responses (3xx, 4xx, 5xx, 6xx). A 487 that
				// answers our own CANCEL is the caller hanging up, not a
				// failure, so it carries no end reason.
				if res.StatusCode != 487 || !sess.IsPendingCancelRequested() {
					sess.SetEndReason(endReasonForSIPStatus(res.StatusCode))
				}
				sess.UpdateState(session.StateEnded)
				s.notifySessionStateChange(sess, session.StateEnded)
				s.logEvent(&logstore.Event{
					Timestamp:     time.Now(),
					SessionID:     sess.ID,
					Category:      "sip",
					Name:          failedEvent,
					SIPStatusCode: res.StatusCode,
					SIPCallID:     callID,
					Data:          inviteFailureData(res.StatusCode, res.Reason, inviteReq),
				})
				s.logSessionSnapshot(ctx, sess, failedEvent)
				return false, fmt.Errorf("call failed with status: %d %s", res.StatusCode, res.Reason)
			}

		case <-tx.Done():
			// Transaction completed without final response
			if err := tx.Err(); err != nil {
				sess.UpdateState(session.StateEnded)
				s.notifySessionStateChange(sess, session.StateEnded)
				s.logEvent(&logstore.Event{
					Timestamp: time.Now(),
					SessionID: sess.ID,
					Category:  "sip",
					Name:      "sip_invite_transaction_error",
					Data:      map[string]interface{}{"error": err.Error(), "authenticated": authenticated},
				})
				snapCtx, snapCancel := detachedSnapshotContext(ctx)
				s.logSessionSnapshot(snapCtx, sess, "sip_invite_transaction_error")
				snapCancel()
				return false, fmt.Errorf("transaction error: %w", err)
			}
			return true, nil

		case <-ctx.Done():
			// Best-effort CANCEL to terminate the pending INVITE on the SIP peer.
			// If a user-initiated cancel already cleared the metadata, skip a duplicate.
			if _, req := sess.GetOutboundInvite(); req != nil {
				s.trySendCancel(inviteReq, sess)
			}

			sess.SetEndReason(endReasonNoAnswer)
			sess.UpdateState(session.StateEnded)
			s.notifySessionStateChange(sess, session.StateEnded)
			s.logEvent(&logstore.Event{
				Timestamp: time.Now(),
				SessionID: sess.ID,
				Category:  "sip",
				Name:      "sip_invite_timeout",
			})
			snapCtx, snapCancel := detachedSnapshotContext(ctx)
			s.logSessionSnapshot(snapCtx, sess, "sip_invite_timeout")
			snapCancel()
			return false, fmt.Errorf("call timed out")
		}
	}
}

const detachedSnapshotTimeout = 3 * time.Second

func detachedSnapshotContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), detachedSnapshotTimeout)
	}
	return context.WithTimeout(context.WithoutCancel(ctx), detachedSnapshotTimeout)
}

// applyEarlyMediaSDP configures outbound RTP endpoints, payload types, and
// SIP-side SPS/PPS from a 183 Session Progress SDP body so media warms up
// during early media instead of waiting for 200 OK.
func (s *Server) applyEarlyMediaSDP(sdpBody []byte, sess *session.Session) {
	if sess == nil || len(sdpBody) == 0 {
		return
	}
	if opusPT := parseOpusPayloadType(sdpBody); opusPT > 0 && opusPT != sess.GetSIPOpusPT() {
		fmt.Printf("[%s] 🎵 Updated Opus PT from 183 early media: %d → %d\n", sess.ID, sess.GetSIPOpusPT(), opusPT)
		sess.SetSIPOpusPT(opusPT)
	}
	preferredVideoCodec := ""
	if sess.HasExplicitSIPVideoCodec() {
		preferredVideoCodec = sess.GetSIPVideoCodec()
	}
	if codec, videoPT, ok := parseSIPVideoCodecAndPT(sdpBody, preferredVideoCodec); ok {
		previousVideoPT := sess.GetSIPVideoPayloadType()
		sess.SetSIPVideoCodec(codec)
		sess.SetSIPVideoPayloadType(videoPT)
		if previousVideoPT != videoPT {
			fmt.Printf("[%s] 🎬 Updated %s PT from 183 early media: %d → %d\n", sess.ID, codec, previousVideoPT, videoPT)
		}
	}
	seedSIPVideoSPSPPSFromSDP(sdpBody, sess, "sip-183")
	asteriskIP, audioPort, _, _ := parseSDPMediaEndpoints(strings.Split(string(sdpBody), "\n"))
	ip := net.ParseIP(strings.TrimSpace(asteriskIP))
	if ip == nil || ip.IsUnspecified() || audioPort <= 0 {
		return
	}
	s.parseAsteriskSDPAndSetEndpoints(sdpBody, sess)
	sess.SeedInitialSIPMediaState(string(sdpBody))
}

// handleInviteAuth re-sends the INVITE with digest credentials and waits for
// its final response. answered reports an established call.
func (s *Server) handleInviteAuth(ctx context.Context, originalReq *sip.Request, challenge *sip.Response, sess *session.Session) (answered bool, err error) {
	params, err := s.resolveSessionSIPParams(sess)
	if err != nil {
		return false, fmt.Errorf("failed to resolve SIP auth params: %w", err)
	}
	password := params.Password
	if password == "" {
		return false, fmt.Errorf("authentication required but no password configured")
	}

	fmt.Printf("[%s] Creating authenticated INVITE request\n", sess.ID)

	// Clone the original request
	authReq := originalReq.Clone()

	// Remove old Via header and add new one with fresh branch
	authReq.RemoveHeader("Via")
	transportUpper := strings.ToUpper(params.Transport)
	advertiseIP := s.advertiseIPForSession(sess)
	if advertiseIP == "" {
		advertiseIP = s.advertiseIPForPeer(originalReq.Destination())
	}
	viaHop := &sip.ViaHeader{
		ProtocolName:    "SIP",
		ProtocolVersion: "2.0",
		Transport:       transportUpper,
		Host:            advertiseIP,
		Port:            s.sipPort,
	}
	viaParams := sip.NewParams()
	viaParams.Add("branch", sip.GenerateBranch())
	viaHop.Params = viaParams
	authReq.PrependHeader(viaHop)

	// CSeq: sipgo's digest transaction increments the typed CSeq header
	// (1 -> 2). Keeping it typed keeps the wire value, CANCEL and ACK in step.
	setRequestCSeq(authReq, 1, sip.INVITE)

	// Ensure compatibility headers are present
	if len(authReq.GetHeaders("User-Agent")) == 0 {
		authReq.AppendHeader(sip.NewHeader("User-Agent", "LinphoneAndroid/4.6.0 (WebRTC-SIP-Gateway)"))
	}
	if len(authReq.GetHeaders("Allow")) == 0 {
		authReq.AppendHeader(sip.NewHeader("Allow", sipAllowHeaderValue()))
	}
	if len(authReq.GetHeaders("Supported")) == 0 {
		authReq.AppendHeader(sip.NewHeader("Supported", sipSupportedHeaderValue()))
	}

	// Remove all Content-Type headers and add new one
	for len(authReq.GetHeaders("Content-Type")) > 0 {
		authReq.RemoveHeader("Content-Type")
	}
	authReq.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))

	// Create digest credentials
	digest := sipgo.DigestAuth{
		Username: params.Username,
		Password: password,
	}

	// Debug: Check if SDP body is present
	fmt.Printf("[%s] Auth request body length: %d\n", sess.ID, len(authReq.Body()))
	if len(authReq.Body()) == 0 {
		fmt.Printf("[%s] WARNING: Auth request has no body!\n", sess.ID)
	}

	// Check Content-Type header
	contentTypeHeaders := authReq.GetHeaders("Content-Type")
	fmt.Printf("[%s] Content-Type headers count: %d\n", sess.ID, len(contentTypeHeaders))

	fmt.Printf("[%s] Sending authenticated INVITE with new Via/CSeq\n", sess.ID)

	// TransactionDigestAuth (not DoDigestAuth) so 180/183 still reach the
	// client and a timeout can CANCEL this exact INVITE.
	authTx, err := s.sipClient.TransactionDigestAuth(ctx, authReq, challenge, digest)
	if err != nil {
		sess.UpdateState(session.StateEnded)
		s.notifySessionStateChange(sess, session.StateEnded)
		s.logEvent(&logstore.Event{
			Timestamp: time.Now(),
			SessionID: sess.ID,
			Category:  "sip",
			Name:      "sip_invite_transport_failed",
			Data:      map[string]interface{}{"error": err.Error()},
		})
		s.logSessionSnapshot(ctx, sess, "sip_invite_transport_failed")
		return false, fmt.Errorf("authenticated INVITE failed: %w", err)
	}
	defer authTx.Terminate()

	// CANCEL and the 200 retransmit ACK must use the authenticated INVITE.
	sess.SetOutboundInvite(authTx, authReq)

	return s.awaitOutboundInvite(ctx, authTx, authReq, sess, params, true)
}

// setRequestCSeq replaces the CSeq header with a typed one. sipgo parses a
// generic CSeq header lazily into a separate copy, so incrementing that copy
// (as its digest auth does) would not change what goes on the wire.
func setRequestCSeq(req *sip.Request, seq uint32, method sip.RequestMethod) {
	for req.RemoveHeader("CSeq") {
	}
	req.AppendHeader(&sip.CSeqHeader{SeqNo: seq, MethodName: method})
}

// Hangup terminates a SIP call by sending BYE to Asterisk
func (s *Server) Hangup(sess *session.Session) error {
	started := time.Now()
	err := s.hangup(sess)
	telemetry.LogSIPTransaction(context.Background(), started, 0, err)
	return err
}

func (s *Server) hangup(sess *session.Session) error {
	fmt.Printf("\n=== [%s] Hangup Request ===\n", sess.ID)
	direction, from, to, sipCallID := sess.GetCallInfo()
	fromTag, toTag, remoteContact, _, cseq, _, _ := sess.GetSIPDialogState()
	fmt.Printf("[%s] Direction: '%s'\n", sess.ID, direction)
	fmt.Printf("[%s] SIPCSeq: %d\n", sess.ID, cseq)
	fmt.Printf("[%s] Dialog metadata present: callID=%v fromTag=%v toTag=%v contact=%v from=%v to=%v\n", sess.ID, sipCallID != "", fromTag != "", toTag != "", remoteContact != "", from != "", to != "")
	fmt.Printf("[%s] sipClient is nil: %v\n", sess.ID, s.sipClient == nil)

	if s.sipClient == nil {
		fmt.Printf("[%s] ❌ Cannot send BYE: sipClient is nil\n", sess.ID)
		sess.UpdateState(session.StateEnded)
		s.notifySessionStateChange(sess, session.StateEnded)
		sess.CloseMediaTransports()
		session.ClosePeerConnectionAsync(sess.DetachPeerConnection(), sess.ID)
		s.logSessionSnapshot(context.Background(), sess, "sip_hangup")
		return nil
	}

	if sipCallID == "" {
		fmt.Printf("[%s] ❌ Cannot send BYE: SIPCallID is empty\n", sess.ID)
		sess.UpdateState(session.StateEnded)
		s.notifySessionStateChange(sess, session.StateEnded)
		sess.CloseMediaTransports()
		session.ClosePeerConnectionAsync(sess.DetachPeerConnection(), sess.ID)
		s.logSessionSnapshot(context.Background(), sess, "sip_hangup")
		return nil
	}

	fmt.Printf("[%s] ✅ Proceeding to send SIP BYE to Asterisk\n", sess.ID)

	// Send BYE request to Asterisk
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Create BYE request
	byeReq, err := s.createBYERequest(sess)
	if err != nil {
		fmt.Printf("[%s] Error creating BYE request: %v\n", sess.ID, err)
	} else {
		if cseq := byeReq.CSeq(); cseq != nil {
			fmt.Printf("[%s] Created BYE request - CSeq: %d\n", sess.ID, cseq.SeqNo)
		}
		s.logEvent(&logstore.Event{
			Timestamp: time.Now(),
			SessionID: sess.ID,
			Category:  "sip",
			Name:      "sip_bye_build",
			SIPCallID: sipCallID,
		})
		// Send BYE using TransactionRequest
		tx, err := s.sipClient.TransactionRequest(ctx, byeReq)
		if err != nil {
			fmt.Printf("[%s] Error sending BYE: %v\n", sess.ID, err)
		} else {
			s.logEvent(&logstore.Event{
				Timestamp: time.Now(),
				SessionID: sess.ID,
				Category:  "sip",
				Name:      "sip_bye_sent",
				SIPCallID: sipCallID,
			})
			// Wait for response
			select {
			case res := <-tx.Responses():
				if res != nil {
					fmt.Printf("[%s] BYE response: %d %s\n", sess.ID, res.StatusCode, res.Reason)
					s.logEvent(&logstore.Event{
						Timestamp:     time.Now(),
						SessionID:     sess.ID,
						Category:      "sip",
						Name:          "sip_bye_response",
						SIPStatusCode: res.StatusCode,
						SIPCallID:     sipCallID,
					})
				}
			case <-tx.Done():
				// Transaction completed
				fmt.Printf("[%s] BYE transaction completed\n", sess.ID)
			case <-ctx.Done():
				fmt.Printf("[%s] BYE timed out\n", sess.ID)
			}
			tx.Terminate()
		}
	}

	preCleanupState := sess.GetState()
	fmt.Printf("[%s] 📈 hangup_cleanup_start preState=%s\n", sess.ID, preCleanupState)

	// Mark ended before closing transports/PeerConnection. PeerConnection.Close()
	// synchronously emits ICE closed callbacks; the callbacks must see terminal
	// state so they do not enter reconnect recovery during a local hangup.
	sess.UpdateState(session.StateEnded)
	s.notifySessionStateChange(sess, session.StateEnded)

	sess.CloseMediaTransports()
	session.ClosePeerConnectionAsync(sess.DetachPeerConnection(), sess.ID)

	fmt.Printf("[%s] 📈 hangup_cleanup_end postState=%s\n", sess.ID, sess.GetState())

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "session_ended",
	})
	snapCtx, snapCancel := detachedSnapshotContext(ctx)
	s.logSessionSnapshot(snapCtx, sess, "sip_hangup")
	snapCancel()
	fmt.Printf("[%s] Call terminated\n", sess.ID)

	return nil
}

// CancelPendingCall cancels an outbound INVITE before a SIP dialog is established.
func (s *Server) CancelPendingCall(sess *session.Session) error {
	fmt.Printf("\n=== [%s] Cancel Pending Outbound Call ===\n", sess.ID)
	sess.MarkPendingCancelRequested()

	storedTx, storedReq := sess.GetOutboundInvite()
	tx, _ := storedTx.(sip.ClientTransaction)
	inviteReq, ok := storedReq.(*sip.Request)
	if !ok || inviteReq == nil {
		fmt.Printf("[%s] No pending outbound INVITE to CANCEL\n", sess.ID)
		sess.ClearOutboundInvite()
		sess.UpdateState(session.StateEnded)
		s.notifySessionStateChange(sess, session.StateEnded)
		sess.CloseMediaTransports()
		s.logSessionSnapshot(context.Background(), sess, "sip_cancel_pre_invite")
		return nil
	}
	if s.sipClient == nil {
		return fmt.Errorf("SIP client not initialized")
	}

	cancelReq, err := createCancelRequestFromInvite(inviteReq)
	if err != nil {
		return err
	}

	cancelCtx, cancelFn := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelFn()

	cancelTx, err := s.sipClient.TransactionRequest(cancelCtx, cancelReq, func(_ *sipgo.Client, _ *sip.Request) error {
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to send CANCEL: %w", err)
	}
	defer cancelTx.Terminate()

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "sip_cancel_sent",
		SIPMethod: string(sip.CANCEL),
		SIPCallID: inviteReq.CallID().Value(),
	})

	select {
	case res := <-cancelTx.Responses():
		if res != nil {
			fmt.Printf("[%s] CANCEL response: %d %s\n", sess.ID, res.StatusCode, res.Reason)
			s.logEvent(&logstore.Event{
				Timestamp:     time.Now(),
				SessionID:     sess.ID,
				Category:      "sip",
				Name:          "sip_cancel_response",
				SIPMethod:     string(sip.CANCEL),
				SIPStatusCode: res.StatusCode,
				SIPCallID:     inviteReq.CallID().Value(),
			})
		}
	case <-cancelTx.Done():
	case <-cancelCtx.Done():
		fmt.Printf("[%s] CANCEL timed out\n", sess.ID)
	}

	if tx != nil {
		select {
		case res := <-tx.Responses():
			if res != nil && !res.IsProvisional() {
				fmt.Printf("[%s] Original INVITE final response after CANCEL: %d %s\n", sess.ID, res.StatusCode, res.Reason)
				s.logEvent(&logstore.Event{
					Timestamp:     time.Now(),
					SessionID:     sess.ID,
					Category:      "sip",
					Name:          "sip_invite_cancel_final_response",
					SIPMethod:     string(sip.INVITE),
					SIPStatusCode: res.StatusCode,
					SIPCallID:     inviteReq.CallID().Value(),
				})
			}
		case <-tx.Done():
		case <-time.After(2 * time.Second):
		}
	}

	sess.ClearOutboundInvite()
	sess.UpdateState(session.StateEnded)
	s.notifySessionStateChange(sess, session.StateEnded)
	sess.CloseMediaTransports()
	s.logSessionSnapshot(context.Background(), sess, "sip_cancel_sent")
	return nil
}

// AcceptCall accepts an incoming SIP call by sending 200 OK
func (s *Server) AcceptCall(sess *session.Session) error {
	started := time.Now()
	err := s.acceptCall(sess)
	telemetry.LogSIPTransaction(context.Background(), started, 200, err)
	return err
}

func (s *Server) acceptCall(sess *session.Session) error {
	fmt.Printf("\n=== [%s] Accept Incoming Call ===\n", sess.ID)

	// Ensure no stale transports from a previous call remain bound to this session.
	sess.CloseMediaTransports()

	// Reset media state for new call (ensures fresh SSRC, SPS/PPS cache)
	sess.ResetMediaState()
	sess.StartVideoRTCPFallbackWindow(4*time.Second, "call-start")

	// Get stored SIP transaction
	storedTx, storedReq, inviteBody, _, _ := sess.GetIncomingInvite()
	tx, ok := storedTx.(sip.ServerTransaction)
	if !ok || tx == nil {
		return fmt.Errorf("no stored SIP transaction for incoming call")
	}

	// Get stored original INVITE request
	req, ok := storedReq.(*sip.Request)
	if !ok || req == nil {
		return fmt.Errorf("no stored SIP request for incoming call")
	}

	ctx := context.Background()
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "sip_inbound_accept_start",
		SIPCallID: req.CallID().Value(),
	})

	// Start RTP listeners for this session
	rtpPort, err := s.startRTPListenerForSession(sess, queueHandoffOptions{})
	if err != nil {
		// Send 500 error
		errRes := sip.NewResponseFromRequest(req, 500, "Internal Server Error", nil)
		tx.Respond(errRes)
		return fmt.Errorf("failed to start RTP listener: %w", err)
	}
	s.enableInboundGainIfConfigured(sess)
	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			sess.CloseMediaTransports()
		}
	}()

	// CRITICAL: Parse incoming INVITE SDP to get Asterisk's RTP endpoints AND Opus PT
	if len(inviteBody) > 0 {
		fmt.Printf("[%s] 📡 Parsing INVITE SDP to get Asterisk endpoints + Opus PT...\n", sess.ID)

		s.storePayloadAndLogEvent(ctx, &logstore.PayloadRecord{
			SessionID:   sess.ID,
			Timestamp:   time.Now(),
			Kind:        "sip_sdp_offer",
			ContentType: "application/sdp",
			BodyText:    string(inviteBody),
		}, &logstore.Event{
			Timestamp: time.Now(),
			SessionID: sess.ID,
			Category:  "sip",
			Name:      "sip_inbound_invite_sdp_received",
			SIPCallID: req.CallID().Value(),
		})

		// Parse Opus payload type from INVITE SDP
		opusPT := parseOpusPayloadType(inviteBody)
		if opusPT > 0 {
			sess.SetSIPOpusPT(opusPT)
			fmt.Printf("[%s] 🎵 Negotiated Opus payload type: %d (from INVITE SDP)\n", sess.ID, opusPT)
			s.logEvent(&logstore.Event{
				Timestamp: time.Now(),
				SessionID: sess.ID,
				Category:  "sip",
				Name:      "sip_opus_pt_negotiated_from_invite",
				Data:      map[string]interface{}{"opus_pt": opusPT},
			})
		} else {
			// Fallback to default if not found in INVITE
			sess.SetSIPOpusPT(111)
			fmt.Printf("[%s] ⚠️ No Opus in INVITE SDP, defaulting to PT=111\n", sess.ID)
		}

		s.parseAsteriskSDPAndSetEndpoints(inviteBody, sess)
	} else {
		fmt.Printf("[%s] ⚠️ No INVITE SDP to parse - WebRTC→Asterisk may not work\n", sess.ID)
		sess.SetSIPOpusPT(111) // Default
	}

	if sess.GetSIPAdvertiseIP() == "" {
		sess.SetSIPAdvertiseIP(s.advertiseIPForPeer(req.Source()))
	}

	// Create SDP answer using negotiated Opus PT and constraints from INVITE offer.
	sdpOffer := s.createSDPAnswerForInvite(rtpPort, sess, inviteBody)
	if len(inviteBody) > 0 {
		sess.SeedInitialSIPMediaState(string(inviteBody))
	}
	sess.RememberSIPAnswer(sdpOffer)
	// The remembered answer stays in the gateway's own audio[+video] form.
	// What goes on the wire mirrors the INVITE's m-lines, so an m-line the
	// gateway does not use is refused in place instead of being left out.
	// A second m=video on the initial INVITE is refused: a screen share
	// starts after the call is answered.
	sdpOffer, _ = s.answerSDPForInboundOffer(sess, sdpOffer, inviteBody, false)
	s.recordProfile(sess, string(sdpOffer), nil, req)
	sess.RememberLastWireSIPAnswer(sdpOffer)

	// Create 200 OK response using original request
	okRes := sip.NewResponseFromRequest(req, 200, "OK", sdpOffer)
	okRes.AppendHeader(&sip.ContactHeader{
		Address: s.sessionContactURI(sess, req),
	})
	okRes.AppendHeader(&contentTypeHeaderSDPCall)

	// Send 200 OK
	if err := tx.Respond(okRes); err != nil {
		// Proxy/retransmission timing can report "transaction terminated"
		// after a response. Preserve the original INVITE and response tags.
		if isBenignIncomingRespondError(err) {
			fmt.Printf("⚠️ [%s] Non-fatal 200 OK response warning: %v\n", sess.ID, err)
			s.logEvent(&logstore.Event{
				Timestamp: time.Now(),
				SessionID: sess.ID,
				Category:  "sip",
				Name:      "sip_200_ok_send_warning",
				SIPCallID: req.CallID().Value(),
				Data:      map[string]interface{}{"warning": err.Error()},
			})
		} else {
			return fmt.Errorf("failed to send 200 OK: %w", err)
		}
	} else {
		sess.VideoStage("ok")
	}

	s.storePayloadAndLogEvent(ctx, &logstore.PayloadRecord{
		SessionID:   sess.ID,
		Timestamp:   time.Now(),
		Kind:        "sip_sdp_answer",
		ContentType: "application/sdp",
		BodyText:    string(sdpOffer),
	}, &logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "sip_200_ok_sent",
		SIPCallID: req.CallID().Value(),
	})

	// Extract dialog state from INVITE request
	dialogState, _ := ExtractDialogStateFromINVITE(req)

	// Extract fromTag from INVITE (caller's tag)
	fromTag := dialogState.FromTag

	// Extract toTag from 200 OK response (our tag)
	toTag := ""
	if toHeader := okRes.To(); toHeader != nil && toHeader.Params != nil {
		if tag, ok := toHeader.Params.Get("tag"); ok {
			toTag = tag
		}
	}

	remoteContact := dialogState.RemoteContact
	routeSet := dialogState.RouteSet

	fmt.Printf("📞 [%s] INVITE Record-Route headers: %d found\n", sess.ID, len(routeSet))
	for i, r := range routeSet {
		fmt.Printf("📞 [%s] RouteSet[%d]: %s\n", sess.ID, i, r)
	}

	// For incoming calls: swap fromTag/toTag because we are the callee
	dialogDomain, dialogPort := s.resolveDialogDomainPort(sess)
	sess.SetSIPDialogState(toTag, fromTag, remoteContact, dialogDomain, dialogPort, 1, routeSet)
	fmt.Printf("✅ [%s] Dialog state stored - FromTag: %s, ToTag: %s, Contact: %s\n",
		sess.ID, toTag, fromTag, remoteContact)
	s.logDialogSnapshot(ctx, sess)

	// Update session state
	sess.UpdateState(session.StateActive)
	s.flushVideoInfo(sess)
	s.notifySessionStateChange(sess, session.StateActive)
	sess.StartVideoRecoveryBurst("sip-accept-ok")
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "session_state_changed",
		State:     string(session.StateActive),
	})
	s.logSessionSnapshot(ctx, sess, "")
	// Clear stored transaction and request
	sess.ClearIncomingInvite()

	cleanupOnError = false
	fmt.Printf("✅ [%s] Incoming call accepted - 200 OK sent\n", sess.ID)
	return nil
}

// IsTransactionCanceled identifies an INVITE canceled by the peer, including
// errors wrapped while writing the final response.
func IsTransactionCanceled(err error) bool {
	return errors.Is(err, sip.ErrTransactionCanceled)
}

// isBenignIncomingRespondError reports a respond error caused by the INVITE
// server transaction already being gone. A canceled INVITE is only safe
// when rejecting a call, never when accepting it.
func isBenignIncomingRespondError(err error) bool {
	if err == nil || IsTransactionCanceled(err) {
		return false
	}
	errMsg := strings.ToLower(err.Error())
	return strings.Contains(errMsg, "transaction terminated")
}

// RejectCall rejects an incoming SIP call by sending 486 Busy Here
func (s *Server) RejectCall(sess *session.Session, reason string) error {
	started := time.Now()
	err := s.rejectCall(sess, reason)
	status := 486
	if reason == "no_answer" || reason == "unavailable" || reason == "offline" {
		status = 480
	}
	telemetry.LogSIPTransaction(context.Background(), started, status, err)
	return err
}

func (s *Server) rejectCall(sess *session.Session, reason string) error {
	fmt.Printf("\n=== [%s] Reject Incoming Call ===\n", sess.ID)

	// Get stored SIP transaction
	storedTx, storedReq, _, _, _ := sess.GetIncomingInvite()
	tx, ok := storedTx.(sip.ServerTransaction)
	if !ok || tx == nil {
		return fmt.Errorf("no stored SIP transaction for incoming call")
	}

	// Send 486 for user-declined/busy incoming calls, and 480 for no-answer
	// or unavailable/offline admission outcomes.
	code := 486
	reasonPhrase := "Busy Here"
	if reason == "" {
		reason = "busy"
	}
	switch reason {
	case "no_answer", "unavailable", "offline":
		code = 480
		reasonPhrase = "Temporarily Unavailable"
	}
	fmt.Printf("📴 [%s] Sending SIP reject to caller (reason=%s status=%d %s)\n", sess.ID, reason, code, reasonPhrase)

	ctx := context.Background()
	var rejectRes *sip.Response
	if req, ok := storedReq.(*sip.Request); ok && req != nil {
		rejectRes = sip.NewResponseFromRequest(req, code, reasonPhrase, nil)
	} else {
		rejectRes = sip.NewResponse(code, reasonPhrase)
	}
	if err := tx.Respond(rejectRes); err != nil {
		// The PBX may CANCEL at exactly the ring deadline. sipgo has
		// already handled that CANCEL and the INVITE's 487. The terminal
		// action owner must still persist its decision before deletion.
		if !IsTransactionCanceled(err) && !isBenignIncomingRespondError(err) {
			return fmt.Errorf("failed to send reject response: %w", err)
		}
		fmt.Printf("⚠️ [%s] Reject response warning: %v\n", sess.ID, err)
		s.logEvent(&logstore.Event{
			Timestamp: time.Now(),
			SessionID: sess.ID,
			Category:  "sip",
			Name:      "sip_reject_send_warning",
			Data: map[string]interface{}{
				"reason": reason,
				"status": code,
				"error":  err.Error(),
			},
		})
	} else {
		s.logEvent(&logstore.Event{
			Timestamp: time.Now(),
			SessionID: sess.ID,
			Category:  "sip",
			Name:      "sip_inbound_rejected",
			Data:      map[string]interface{}{"reason": reason, "status": code},
		})
		fmt.Printf("✅ [%s] Incoming call rejected (%d %s)\n", sess.ID, code, reasonPhrase)
	}

	// Update session state
	sess.UpdateState(session.StateEnded)
	s.notifySessionStateChange(sess, session.StateEnded)
	s.logSessionSnapshot(ctx, sess, "sip_rejected")

	// Clear stored transaction
	sess.ClearIncomingInvite()

	return nil
}

// SendDTMF sends DTMF tones via RFC 2833 RTP events
func (s *Server) SendDTMF(sess *session.Session, digits string) error {
	_, _, _, sipCallID := sess.GetCallInfo()
	if s.sipClient == nil || sipCallID == "" {
		return fmt.Errorf("no active call")
	}

	fmt.Printf("📞 [%s] SendDTMF: Sending digits '%s' via RFC 2833\n", sess.ID, digits)

	// Send each digit as an RFC 2833 RTP event
	for _, digit := range digits {
		if err := SendDTMFTone(sess, digit); err != nil {
			return fmt.Errorf("failed to send DTMF digit '%c': %w", digit, err)
		}

		// Inter-digit delay (100ms between tones)
		time.Sleep(DTMFInterDigitDelay)
	}

	fmt.Printf("📞 [%s] SendDTMF: All digits sent successfully\n", sess.ID)
	return nil
}

// createInviteRequestWithParams creates a SIP INVITE request with explicit SIP params
func (s *Server) createInviteRequestWithParams(destination, from string, sdpBody []byte, params sipAuthParams) (*sip.Request, error) {
	domain := params.Domain
	port := params.Port
	transportUpper := strings.ToUpper(params.Transport)
	transportLower := strings.ToLower(params.Transport)
	fromUser := normalizeSIPUser(from)

	// Resolve destination domain (30s TTL cache)
	ips, err := cachedLookupIP(domain)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve SIP domain %s: %w", domain, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no IP addresses found for domain %s", domain)
	}
	resolvedIP := ips[0].String()

	// Extract username from destination (could be username, username@host, or full SIP URI)
	username := destination
	// Try to parse as SIP URI to extract username
	uriStr := destination
	if !strings.HasPrefix(uriStr, "sip:") && !strings.HasPrefix(uriStr, "sips:") {
		uriStr = "sip:" + uriStr
	}

	var parsedURI sip.Uri
	if err := sip.ParseUri(uriStr, &parsedURI); err == nil && parsedURI.User != "" {
		// Successfully parsed as URI with username
		username = parsedURI.User
	}
	// destination and from come from WebSocket clients (including the
	// unauthenticated /ws-public). sipgo writes the user part verbatim, so a
	// CR/LF here would inject SIP headers.
	if err := validateSIPUserPart(username); err != nil {
		return nil, fmt.Errorf("invalid destination: %w", err)
	}
	if fromUser != "" {
		if err := validateSIPUserPart(fromUser); err != nil {
			return nil, fmt.Errorf("invalid from: %w", err)
		}
	}

	// For INVITE, always use domain as host (not the host from destination)
	// NO PORT in Request-URI (like Linphone)
	recipient := sip.Uri{
		User: username,
		Host: domain,
		Port: 0,
	}

	advertiseIP := s.advertiseIPForPeer(resolvedIP)

	// Create INVITE request
	req := sip.NewRequest(sip.INVITE, recipient)
	req.SetBody(sdpBody)

	// Add Via header with TCP transport
	viaHop := &sip.ViaHeader{
		ProtocolName:    "SIP",
		ProtocolVersion: "2.0",
		Transport:       transportUpper,
		Host:            advertiseIP,
		Port:            s.sipPort,
	}
	viaParams := sip.NewParams()
	viaParams.Add("branch", sip.GenerateBranch())
	viaParams.Add("rport", "")
	viaHop.Params = viaParams
	req.AppendHeader(viaHop)

	// Add From header
	fromUri := sip.Uri{
		User: fromUser,
		Host: domain,
	}
	fromParams := sip.NewParams()
	fromParams.Add("tag", sip.GenerateTagN(16))
	req.AppendHeader(&sip.FromHeader{
		Address: fromUri,
		Params:  fromParams,
	})

	// Add To header
	req.AppendHeader(&sip.ToHeader{
		Address: recipient,
	})

	// Add Call-ID
	callID := fmt.Sprintf("%s@%s", sip.GenerateTagN(16), advertiseIP)
	req.AppendHeader(sip.NewHeader("Call-ID", callID))

	// Add CSeq
	req.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.INVITE})

	// Add Max-Forwards
	req.AppendHeader(sip.NewHeader("Max-Forwards", "70"))

	// Add Supported header
	req.AppendHeader(sip.NewHeader("Supported", sipSupportedHeaderValue()))

	// Add Allow header
	req.AppendHeader(sip.NewHeader("Allow", sipAllowHeaderValue()))

	// Add Content-Type
	req.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))

	// Add Contact header
	contactUri := sip.Uri{
		User: fromUser,
		Host: advertiseIP,
		Port: s.sipPort,
	}
	contactUriParams := sip.NewParams()
	contactUriParams.Add("transport", transportLower)
	contactUri.UriParams = contactUriParams
	req.AppendHeader(&sip.ContactHeader{
		Address: contactUri,
	})

	// Add User-Agent
	req.AppendHeader(sip.NewHeader("User-Agent", "WebRTC-SIP-Gateway/1.0 (belle-sip/1.4.2)"))

	// Set destination
	destinationAddr := fmt.Sprintf("%s:%d", resolvedIP, port)
	req.SetDestination(destinationAddr)

	// CRITICAL: Force transport to prevent sipgo DoDigestAuth from switching transports
	// DoDigestAuth removes Via header and re-adds it, which can cause transport to switch
	// to default (UDP) if not explicitly set, leading to "context deadline exceeded" errors
	req.SetTransport(transportUpper)

	return req, nil
}

// validateSIPUserPart rejects a SIP URI user part that would break the
// request it is written into: empty, over 128 bytes, control characters or
// whitespace (header injection), or URI/header delimiters. Dial-string
// characters such as * # + are allowed.
func validateSIPUserPart(user string) error {
	if user == "" {
		return fmt.Errorf("empty SIP user")
	}
	if len(user) > 128 {
		return fmt.Errorf("SIP user longer than 128 bytes")
	}
	for i := 0; i < len(user); i++ {
		c := user[i]
		if c <= 0x20 || c == 0x7f || strings.IndexByte(`<>"@:\`, c) >= 0 {
			return fmt.Errorf("SIP user contains invalid character %q", c)
		}
	}
	return nil
}

func normalizeSIPUser(user string) string {
	u := strings.TrimSpace(user)
	if u == "" {
		return ""
	}
	// Allow passing full SIP URIs (sip:user@host)
	uriStr := u
	if strings.HasPrefix(uriStr, "sip:") || strings.HasPrefix(uriStr, "sips:") {
		var parsed sip.Uri
		if err := sip.ParseUri(uriStr, &parsed); err == nil && parsed.User != "" {
			u = parsed.User
		}
	}
	// If passed as user@domain, keep only user
	if at := strings.IndexByte(u, '@'); at > 0 {
		u = u[:at]
	}
	// Strip auto- prefix if any
	u = strings.TrimPrefix(u, "auto-")
	return u
}

// resolveDialogDomainPort determines the best SIP domain/port source for dialog requests.
// Priority: dialog state -> session auth context -> active static config.
func (s *Server) resolveDialogDomainPort(sess *session.Session) (string, int) {
	_, _, _, _, _, dialogDomain, dialogPort := sess.GetSIPDialogState()
	if dialogDomain != "" {
		if dialogPort == 0 {
			dialogPort = s.getActivePort()
		}
		if dialogPort == 0 {
			dialogPort = 5060
		}
		return dialogDomain, dialogPort
	}

	_, _, _, authDomain, _, _, authPort := sess.GetSIPAuthContext()
	if authDomain != "" {
		if authPort == 0 {
			authPort = s.getActivePort()
		}
		if authPort == 0 {
			authPort = 5060
		}
		return authDomain, authPort
	}

	fallbackDomain := s.getActiveDomain()
	fallbackPort := s.getActivePort()
	if fallbackPort == 0 {
		fallbackPort = 5060
	}
	return fallbackDomain, fallbackPort
}

// dialogTransport is the transport in-dialog requests use: the trunk's (or
// the account's) configured transport, defaulting to TCP.
func (s *Server) dialogTransport(sess *session.Session) (upper, lower string) {
	lower = "tcp"
	if params, err := s.resolveSessionSIPParams(sess); err == nil {
		if t := strings.ToLower(strings.TrimSpace(params.Transport)); t != "" {
			lower = t
		}
	}
	return strings.ToUpper(lower), lower
}

// createBYERequest creates a SIP BYE request for terminating a call
func (s *Server) createBYERequest(sess *session.Session) (*sip.Request, error) {
	// Get dialog state (contact, route set, tags)
	direction, from, to, sipCallID := sess.GetCallInfo()
	fromTag, toTag, remoteContact, routeSet, dialogCSeq, dialogDomain, dialogPort := sess.GetSIPDialogState()
	_, _, _, authDomain, _, _, authPort := sess.GetSIPAuthContext()

	domain := ""
	port := 0
	source := ""
	if dialogDomain != "" {
		domain = dialogDomain
		port = dialogPort
		source = "dialog"
	} else if authDomain != "" {
		domain = authDomain
		port = authPort
		source = "auth"
	}

	var recipient sip.Uri
	if remoteContact != "" {
		// Parse Contact header for Request-URI
		contactStr := remoteContact
		// Remove angle brackets if present
		contactStr = strings.TrimPrefix(contactStr, "<")
		contactStr = strings.TrimSuffix(contactStr, ">")
		var parsedURI sip.Uri
		if err := sip.ParseUri(contactStr, &parsedURI); err != nil {
			fmt.Printf("[%s] ⚠️  Failed to parse remote contact '%s': %v\n", sess.ID, remoteContact, err)
			recipient = sip.Uri{
				User: to,
				Host: domain,
			}
		} else {
			recipient = parsedURI
			if domain == "" && parsedURI.Host != "" {
				domain = parsedURI.Host
				port = parsedURI.Port
				source = "contact"
			}
		}
	} else {
		recipient = sip.Uri{
			User: to,
			Host: domain,
		}
	}

	if domain == "" {
		domain = s.getActiveDomain()
		source = "fallback"
	}
	if domain == "" {
		return nil, fmt.Errorf("no SIP domain available for BYE request")
	}
	if port == 0 {
		port = s.getActivePort()
	}
	if port == 0 {
		port = 5060
	}

	if recipient.Host == "" {
		recipient.Host = domain
	}

	transportUpper, transportLower := s.dialogTransport(sess)
	fmt.Printf("[%s] BYE target source=%s domain=%s port=%d transport=%s\n", sess.ID, source, domain, port, transportLower)

	// Resolve destination domain (30s TTL cache)
	ips, err := cachedLookupIP(domain)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve SIP domain %s: %w", domain, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no IP addresses found for domain %s", domain)
	}
	resolvedIP := ips[0].String()

	if s.config.DebugSIPInvite {
		fmt.Printf("[%s] BYE Request-URI (debug): %s\n", sess.ID, recipient.String())
	}

	advertiseIP := sess.GetSIPAdvertiseIP()
	if advertiseIP == "" {
		advertiseIP = s.advertiseIPForPeer(resolvedIP)
	}

	// Create BYE request
	req := sip.NewRequest(sip.BYE, recipient)

	// Add Via header
	viaHop := &sip.ViaHeader{
		ProtocolName:    "SIP",
		ProtocolVersion: "2.0",
		Transport:       transportUpper,
		Host:            advertiseIP,
		Port:            s.sipPort,
	}
	viaParams := sip.NewParams()
	viaParams.Add("branch", sip.GenerateBranch())
	viaHop.Params = viaParams
	req.AppendHeader(viaHop)

	// Add Route headers from Record-Route (if any)
	if len(routeSet) > 0 {
		fmt.Printf("[%s] Adding %d Route headers to BYE\n", sess.ID, len(routeSet))
		for _, route := range routeSet {
			req.AppendHeader(sip.NewHeader("Route", route))
		}
	}

	// Determine local/remote URIs and tags based on call direction
	var localURI, remoteURI string
	var localTag, remoteTag string

	if direction == "inbound" {
		localURI = to
		remoteURI = from
		localTag = fromTag
		remoteTag = toTag
		fmt.Printf("[%s] Inbound call - swapping From/To for BYE (localTag=%s, remoteTag=%s)\n", sess.ID, localTag, remoteTag)
	} else {
		localURI = from
		remoteURI = to
		localTag = fromTag
		remoteTag = toTag
	}

	// Add From header (our local identity)
	var fromUri sip.Uri
	if strings.HasPrefix(localURI, "sip:") {
		if err := sip.ParseUri(localURI, &fromUri); err != nil {
			fmt.Printf("[%s] Failed to parse From URI '%s': %v\n", sess.ID, localURI, err)
			fromUri = sip.Uri{User: localURI, Host: domain}
		}
	} else {
		fromUri = sip.Uri{User: localURI, Host: domain}
	}
	fromParams := sip.NewParams()
	if localTag != "" {
		fromParams.Add("tag", localTag)
	}
	req.AppendHeader(&sip.FromHeader{
		Address: fromUri,
		Params:  fromParams,
	})

	// Add To header (remote party)
	var toUri sip.Uri
	if strings.HasPrefix(remoteURI, "sip:") {
		if err := sip.ParseUri(remoteURI, &toUri); err != nil {
			fmt.Printf("[%s] Failed to parse To URI '%s': %v\n", sess.ID, remoteURI, err)
			toUri = sip.Uri{User: remoteURI, Host: domain}
		}
	} else {
		toUri = sip.Uri{User: remoteURI, Host: domain}
	}
	toParams := sip.NewParams()
	if remoteTag != "" {
		toParams.Add("tag", remoteTag)
	}
	req.AppendHeader(&sip.ToHeader{
		Address: toUri,
		Params:  toParams,
	})

	// Add Call-ID
	req.AppendHeader(sip.NewHeader("Call-ID", sipCallID))

	// Add CSeq. Each side of the dialog has its own sequence, and every new
	// request in that direction must be strictly higher than the last one
	// (RFC 3261 §12.2.2). Inbound calls seed SIPCSeq at 1, then in-dialog
	// MESSAGE/re-INVITE advance it. A BYE that reuses CSeq 1 is older than
	// those requests, and chan_sip answers "500 Server error" without hanging up.
	cseq := dialogCSeq + 1
	if cseq < 1 {
		cseq = 1
	}
	req.AppendHeader(sip.NewHeader("CSeq", fmt.Sprintf("%d BYE", cseq)))

	// Add Max-Forwards
	req.AppendHeader(sip.NewHeader("Max-Forwards", "70"))

	// Add Contact header
	var contactUser string
	if strings.HasPrefix(localURI, "sip:") {
		var parsedLocalUri sip.Uri
		if err := sip.ParseUri(localURI, &parsedLocalUri); err == nil {
			contactUser = parsedLocalUri.User
		} else {
			contactUser = localURI
		}
	} else {
		contactUser = localURI
	}
	contactUri := sip.Uri{
		User: contactUser,
		Host: advertiseIP,
		Port: s.sipPort,
	}
	byeContactParams := sip.NewParams()
	byeContactParams.Add("transport", transportLower)
	contactUri.UriParams = byeContactParams
	req.AppendHeader(&sip.ContactHeader{
		Address: contactUri,
	})

	// Add User-Agent
	req.AppendHeader(sip.NewHeader("User-Agent", "WebRTC-SIP-Gateway/1.0"))

	// Set destination
	destinationAddr := fmt.Sprintf("%s:%d", resolvedIP, port)
	req.SetDestination(destinationAddr)

	// Pin the dialog's transport so sipgo does not fall back to its default
	// (UDP). Hold re-INVITE, MESSAGE and INFO reuse this builder.
	req.SetTransport(transportUpper)

	// Do not log "Created BYE" here. MESSAGE, INFO, and hold re-INVITE reuse
	// this builder as a dialog template and rewrite the method afterwards.
	if s.config.DebugSIPInvite {
		fmt.Printf("\n=== BYE Request (debug; Session %s) ===\n", sess.ID)
		fmt.Printf("%s\n", req.String())
		fmt.Printf("================================\n\n")
	}

	return req, nil
}

// sendAckForInvite creates and sends an ACK request for a 200 OK response to INVITE
func (s *Server) sendAckForInvite(inviteReq *sip.Request, res *sip.Response) bool {
	ackReq := s.buildAckForInvite(inviteReq, res)
	return s.sendBuiltAck(ackReq, ackReq.Recipient)
}

// buildAckForInvite builds the ACK for a 2xx to inviteReq. It travels along the
// dialog's route set: a dialog-creating 200 carries it as Record-Route, but the
// 200 to an in-dialog re-INVITE usually does not, so that ACK reuses the
// re-INVITE's own Route headers. Without them the proxy drops the ACK, Asterisk
// keeps retransmitting its 200 and hangs up the call after about 6 seconds.
func (s *Server) buildAckForInvite(inviteReq *sip.Request, res *sip.Response) *sip.Request {
	// Use Contact header from response as Request-URI if available
	recipient := inviteReq.Recipient
	if contact := res.Contact(); contact != nil {
		recipient = contact.Address
	}

	// Create ACK request
	ackReq := sip.NewRequest(sip.ACK, recipient)

	if inDialogRequest(inviteReq) {
		for _, route := range inviteReq.GetHeaders("Route") {
			ackReq.AppendHeader(sip.NewHeader("Route", route.Value()))
		}
	} else {
		recordRoutes := res.GetHeaders("Record-Route")
		for i := len(recordRoutes) - 1; i >= 0; i-- {
			ackReq.AppendHeader(sip.NewHeader("Route", recordRoutes[i].Value()))
		}
	}

	// Copy Via header from INVITE (with new branch)
	inviteVia := inviteReq.Via()
	transport := "TCP"
	advertiseIP := s.advertiseIPForPeer(inviteReq.Destination())
	if inviteVia != nil {
		transport = inviteVia.Transport
		if inviteVia.Host != "" {
			advertiseIP = inviteVia.Host
		}
	}

	viaHop := &sip.ViaHeader{
		ProtocolName:    "SIP",
		ProtocolVersion: "2.0",
		Transport:       transport,
		Host:            advertiseIP,
		Port:            s.sipPort,
	}
	ackViaParams := sip.NewParams()
	ackViaParams.Add("branch", sip.GenerateBranch())
	ackViaParams.Add("rport", "")
	viaHop.Params = ackViaParams
	ackReq.AppendHeader(viaHop)

	// Copy From header from INVITE
	if fromHeader := inviteReq.From(); fromHeader != nil {
		ackReq.AppendHeader(fromHeader)
	}

	// Copy To header from response (includes tag)
	if toHeader := res.To(); toHeader != nil {
		ackReq.AppendHeader(toHeader)
	}

	// Copy Call-ID from INVITE
	if callID := inviteReq.CallID(); callID != nil {
		ackReq.AppendHeader(callID)
	}

	// Set CSeq
	if cseq := res.CSeq(); cseq != nil {
		ackReq.AppendHeader(sip.NewHeader("CSeq", fmt.Sprintf("%d ACK", cseq.SeqNo)))
	} else {
		ackReq.AppendHeader(sip.NewHeader("CSeq", "1 ACK"))
	}

	// Add Max-Forwards
	ackReq.AppendHeader(sip.NewHeader("Max-Forwards", "70"))

	// Set destination same as INVITE
	if dest := inviteReq.Destination(); dest != "" {
		ackReq.SetDestination(dest)
	}

	ackReq.SetTransport(transport)
	return ackReq
}

// inDialogRequest reports whether req was sent inside an established dialog
// (its To carries the remote tag), such as a hold or media re-INVITE.
func inDialogRequest(req *sip.Request) bool {
	to := req.To()
	if to == nil || to.Params == nil {
		return false
	}
	tag, ok := to.Params.Get("tag")
	return ok && tag != ""
}

func (s *Server) sendBuiltAck(ackReq *sip.Request, recipient sip.Uri) bool {
	if s.sipClient == nil {
		fmt.Printf("ACK not sent: sipClient is nil (Request-URI: %s)\n", recipient.String())
		return false
	}
	if err := s.sipClient.WriteRequest(ackReq); err != nil {
		fmt.Printf("Error sending ACK: %v\n", err)
		return false
	} else {
		fmt.Printf("ACK sent successfully (Request-URI: %s)\n", recipient.String())
		return true
	}
}

// completeOutboundInvite200 ACKs the 200 immediately, then finishes dialog/media
// setup. ACK must not wait on DB snapshots or SDP parsing — a delayed ACK makes
// Asterisk retransmit 200s and BYE the call.
func (s *Server) completeOutboundInvite200(
	ctx context.Context,
	inviteReq *sip.Request,
	res *sip.Response,
	sess *session.Session,
	params sipAuthParams,
	dialogCSeq int,
	authenticated bool,
) error {
	acked := s.sendAckForInvite(inviteReq, res)
	callIDValue := ""
	if callID := inviteReq.CallID(); callID != nil {
		callIDValue = callID.Value()
	}

	dialogState, err := ExtractDialogStateFromResponse(res)
	if err != nil {
		return fmt.Errorf("failed to extract dialog state: %w", err)
	}

	fromTag := ""
	if fromHeader := inviteReq.From(); fromHeader != nil && fromHeader.Params != nil {
		if tag, ok := fromHeader.Params.Get("tag"); ok {
			fromTag = tag
		}
	}

	sess.SetSIPDialogState(fromTag, dialogState.ToTag, dialogState.RemoteContact, params.Domain, params.Port, dialogCSeq, dialogState.RouteSet)
	if s.config.DebugSIPInvite {
		fmt.Printf("[%s] Dialog state captured (debug) - FromTag: %s, ToTag: %s, Contact: %s, RouteSet: %v\n",
			sess.ID, fromTag, dialogState.ToTag, dialogState.RemoteContact, dialogState.RouteSet)
	} else {
		fmt.Printf("[%s] Dialog state captured: routeCount=%d contactPresent=%v\n", sess.ID, len(dialogState.RouteSet), dialogState.RemoteContact != "")
	}

	opusUpdated := false
	var opusPT uint8
	if len(res.Body()) > 0 {
		if s.config.DebugSIPInvite {
			fmt.Printf("=== SDP Answer from Asterisk (debug) ===\n%s\n================================\n", string(res.Body()))
		} else {
			fmt.Printf("SDP answer received: bytes=%d\n", len(res.Body()))
		}
		opusPT = parseOpusPayloadType(res.Body())
		if previousOpusPT := sess.GetSIPOpusPT(); opusPT > 0 && opusPT != previousOpusPT {
			fmt.Printf("[%s] 🎵 Updated Opus PT from answer: %d → %d\n", sess.ID, previousOpusPT, opusPT)
			sess.SetSIPOpusPT(opusPT)
			opusUpdated = true
		}
		preferredVideoCodec := ""
		if sess.HasExplicitSIPVideoCodec() {
			preferredVideoCodec = sess.GetSIPVideoCodec()
		}
		if codec, videoPT, ok := parseSIPVideoCodecAndPT(res.Body(), preferredVideoCodec); ok {
			previousVideoPT := sess.GetSIPVideoPayloadType()
			sess.SetSIPVideoCodec(codec)
			sess.SetSIPVideoPayloadType(videoPT)
			if previousVideoPT != videoPT {
				fmt.Printf("[%s] 🎬 Updated %s PT from answer: %d → %d\n", sess.ID, codec, previousVideoPT, videoPT)
			}
		}
		s.parseAsteriskSDPAndSetEndpoints(res.Body(), sess)
		s.recordProfile(sess, string(res.Body()), inviteReq, res)
		sess.SeedInitialSIPMediaState(string(res.Body()))
	}

	sess.UpdateState(session.StateActive)
	if acked {
		sess.MarkVideoACK(callIDValue, "", "")
	}
	s.flushVideoInfo(sess)
	s.notifySessionStateChange(sess, session.StateActive)
	sess.StartVideoRecoveryBurst("sip-200-ok")
	if authenticated {
		fmt.Printf("[%s] Call answered (authenticated)!\n", sess.ID)
	} else {
		fmt.Printf("[%s] Call answered!\n", sess.ID)
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "sip_ack_sent",
		SIPCallID: callIDValue,
	})
	if !authenticated {
		s.logEvent(&logstore.Event{
			Timestamp:     time.Now(),
			SessionID:     sess.ID,
			Category:      "sip",
			Name:          "sip_200_ok",
			SIPStatusCode: res.StatusCode,
			State:         string(session.StateActive),
			SIPCallID:     callIDValue,
		})
	}
	if len(res.Body()) > 0 {
		s.storePayloadAndLogEvent(ctx, &logstore.PayloadRecord{
			SessionID:   sess.ID,
			Timestamp:   time.Now(),
			Kind:        "sip_sdp_answer",
			ContentType: "application/sdp",
			BodyText:    string(res.Body()),
		}, &logstore.Event{
			Timestamp:     time.Now(),
			SessionID:     sess.ID,
			Category:      "sip",
			Name:          "sip_sdp_answer_received",
			SIPStatusCode: res.StatusCode,
			SIPCallID:     callIDValue,
		})
		if opusUpdated {
			s.logEvent(&logstore.Event{
				Timestamp: time.Now(),
				SessionID: sess.ID,
				Category:  "sip",
				Name:      "sip_opus_pt_updated",
				Data:      map[string]interface{}{"opus_pt": opusPT},
			})
		}
	}

	s.logDialogSnapshot(ctx, sess)
	s.logSessionSnapshot(ctx, sess, "")
	return nil
}

// handleUnhandledSIPResponse ACKs INVITE 200 retransmits after sipgo has already
// consumed the client transaction (typical after DoDigestAuth).
func (s *Server) handleUnhandledSIPResponse(res *sip.Response) {
	if res == nil || res.StatusCode != 200 {
		return
	}
	cseq := res.CSeq()
	if cseq == nil || cseq.MethodName != sip.INVITE {
		return
	}
	callIDValue := ""
	if callID := res.CallID(); callID != nil {
		callIDValue = callID.Value()
	}
	if callIDValue == "" || s.sessionMgr == nil {
		return
	}
	sess, ok := s.sessionMgr.GetSessionBySIPCallID(callIDValue)
	if !ok || sess == nil {
		return
	}
	_, storedReq := sess.GetOutboundInvite()
	inviteReq, _ := storedReq.(*sip.Request)
	if inviteReq == nil {
		return
	}
	if stored := inviteReq.CSeq(); stored == nil || stored.SeqNo != cseq.SeqNo {
		// A 200 to a later in-dialog re-INVITE (hold, media change): ACK it along
		// the dialog, not with the first INVITE's headers.
		dialogReq, err := s.createBYERequest(sess)
		if err != nil {
			return
		}
		inviteReq = dialogReq
	}
	fmt.Printf("[%s] ACK retransmit for unhandled INVITE 200\n", sess.ID)
	if s.sendAckForInvite(inviteReq, res) {
		sess.MarkVideoACK(callIDValue, "", "")
		s.flushVideoInfo(sess)
	}
}

// trySendCancel sends a best-effort SIP CANCEL for an in-progress INVITE.
// Used when the INVITE context times out to free resources on the SIP peer.
func (s *Server) trySendCancel(inviteReq *sip.Request, sess *session.Session) {
	if s.sipClient == nil {
		return
	}

	cancelReq, err := createCancelRequestFromInvite(inviteReq)
	if err != nil {
		fmt.Printf("[%s] Failed to build CANCEL: %v\n", sess.ID, err)
		return
	}

	cancelCtx, cancelFn := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelFn()

	tx, err := s.sipClient.TransactionRequest(cancelCtx, cancelReq, func(_ *sipgo.Client, _ *sip.Request) error {
		return nil
	})
	if err != nil {
		fmt.Printf("[%s] Failed to send CANCEL: %v\n", sess.ID, err)
		return
	}
	defer tx.Terminate()

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "sip_cancel_sent",
		SIPCallID: inviteReq.CallID().Value(),
	})

	select {
	case res := <-tx.Responses():
		if res != nil {
			fmt.Printf("[%s] CANCEL response: %d %s\n", sess.ID, res.StatusCode, res.Reason)
		}
	case <-tx.Done():
	case <-cancelCtx.Done():
		fmt.Printf("[%s] CANCEL timed out\n", sess.ID)
	}
}

func createCancelRequestFromInvite(inviteReq *sip.Request) (*sip.Request, error) {
	if inviteReq == nil {
		return nil, fmt.Errorf("missing INVITE request")
	}
	via := inviteReq.Via()
	if via == nil {
		return nil, fmt.Errorf("missing INVITE Via header")
	}
	if inviteReq.CSeq() == nil {
		return nil, fmt.Errorf("missing INVITE CSeq header")
	}

	cancelReq := sip.NewRequest(sip.CANCEL, inviteReq.Recipient)
	cancelReq.SipVersion = inviteReq.SipVersion
	cancelReq.AppendHeader(via.Clone())
	sip.CopyHeaders("Route", inviteReq, cancelReq)
	maxForwardsHeader := sip.MaxForwardsHeader(70)
	cancelReq.AppendHeader(&maxForwardsHeader)

	if h := inviteReq.From(); h != nil {
		cancelReq.AppendHeader(sip.HeaderClone(h))
	}
	if h := inviteReq.To(); h != nil {
		cancelReq.AppendHeader(sip.HeaderClone(h))
	}
	if h := inviteReq.CallID(); h != nil {
		cancelReq.AppendHeader(sip.HeaderClone(h))
	}
	if h := inviteReq.CSeq(); h != nil {
		cancelReq.AppendHeader(sip.HeaderClone(h))
	}
	cancelReq.CSeq().MethodName = sip.CANCEL
	cancelReq.SetTransport(inviteReq.Transport())
	cancelReq.SetSource(inviteReq.Source())
	cancelReq.SetDestination(inviteReq.Destination())
	cancelReq.Laddr = inviteReq.Laddr
	return cancelReq, nil
}

func webrtcRemoteSDP(sess *session.Session) string {
	if sess == nil || sess.PeerConnection == nil {
		return ""
	}
	desc := sess.PeerConnection.RemoteDescription()
	if desc == nil {
		return ""
	}
	return desc.SDP
}
