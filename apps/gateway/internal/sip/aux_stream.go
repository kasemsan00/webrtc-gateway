package sip

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"

	"webrtc-sip-gateway/internal/session"
)

// Mid-call negotiation of a session's auxiliary (screen) video stream with
// the SIP peer. The stream is the second m=video of the dialog. Whether the
// peer supports it is decided per call from its answer: a port, port 0, or a
// refusal of the whole re-INVITE. There is no configuration switch.

// ScreenStreamOutcome is the result of asking the SIP peer to open the
// auxiliary video stream.
type ScreenStreamOutcome struct {
	// Status is "ok", "rejected" (the peer does not take a second video
	// stream) or "failed" (the request could not be completed).
	Status string
	Reason string
}

// AuxVideoStateNotifier is told when the auxiliary video stream of a session
// starts or stops for a reason other than the client's own request.
// direction is "local" (this client's shared screen) or "remote" (peer's screen).
type AuxVideoStateNotifier interface {
	NotifyAuxVideoState(sessionID string, active bool, reason string, direction string)
}

const (
	screenStreamOK       = "ok"
	screenStreamRejected = "rejected"
	screenStreamFailed   = "failed"

	// A refusal depends on the SIP account's endpoint configuration, so it
	// is remembered and later requests on the account are answered without
	// another re-INVITE.
	auxRejectCacheTTL = 10 * time.Minute

	inDialogInviteTimeout = 10 * time.Second
)

// inDialogInviteFunc sends a re-INVITE and returns its final response.
type inDialogInviteFunc func(req *sip.Request) (*sip.Response, error)

// sipStatusError is a final non-2xx response to an in-dialog request.
type sipStatusError struct {
	Code   int
	Reason string
}

func (e *sipStatusError) Error() string {
	return fmt.Sprintf("SIP %d %s", e.Code, e.Reason)
}

// auxRejectCache remembers SIP accounts whose peer refused a second video
// stream.
type auxRejectCache struct {
	mu      sync.Mutex
	entries map[string]time.Time
}

func (c *auxRejectCache) remember(key string, now time.Time) {
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]time.Time)
	}
	for k, until := range c.entries {
		if !now.Before(until) {
			delete(c.entries, k)
		}
	}
	c.entries[key] = now.Add(auxRejectCacheTTL)
}

func (c *auxRejectCache) rejected(key string, now time.Time) bool {
	if key == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.entries[key]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(c.entries, key)
		return false
	}
	return true
}

// auxRejectKey identifies the SIP account and remote peer a session is talking
// to so rejecting a non-multiVideo peer does not block screen sharing on later
// calls to other peers over the same trunk/account. Sessions without an account
// context are not cached.
func auxRejectKey(sess *session.Session) string {
	_, accountKey, trunkID, domain, username, _, _ := sess.GetSIPAuthContext()
	var scope string
	switch {
	case trunkID > 0:
		scope = "trunk:" + strconv.FormatInt(trunkID, 10)
	case accountKey != "":
		scope = "account:" + accountKey
	case username != "" && domain != "":
		scope = "user:" + username + "@" + domain
	default:
		return ""
	}
	direction, from, to, _ := sess.GetCallInfo()
	if peer := normalizeAuxRejectPeer(direction, from, to); peer != "" {
		return scope + "|peer:" + peer
	}
	return scope
}

func normalizeAuxRejectPeer(direction, from, to string) string {
	raw := to
	if strings.EqualFold(strings.TrimSpace(direction), "inbound") {
		raw = from
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if start := strings.IndexByte(s, '<'); start >= 0 {
		if end := strings.IndexByte(s[start+1:], '>'); end >= 0 {
			s = s[start+1 : start+1+end]
		}
	}
	s = strings.TrimSpace(s)
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "sips:"):
		s = s[5:]
	case strings.HasPrefix(lower, "sip:"):
		s = s[4:]
	}
	if semi := strings.IndexByte(s, ';'); semi >= 0 {
		s = s[:semi]
	}
	if q := strings.IndexByte(s, '?'); q >= 0 {
		s = s[:q]
	}
	s = strings.TrimSpace(s)
	// Strip trailing :port from host portion while preserving user@host.
	if at := strings.LastIndexByte(s, '@'); at >= 0 {
		host := s[at+1:]
		if colon := strings.LastIndexByte(host, ':'); colon >= 0 && !strings.Contains(host, "]") {
			host = host[:colon]
		}
		s = s[:at+1] + host
	} else if colon := strings.LastIndexByte(s, ':'); colon >= 0 && !strings.Contains(s, "]") {
		s = s[:colon]
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// auxRejectIsCacheable reports whether a final response refuses the offered
// media, as opposed to a transient or dialog-level failure.
func auxRejectIsCacheable(code int) bool {
	switch code {
	case 415, 488, 501, 603, 606:
		return true
	}
	return false
}

// midCallOffer is a gateway-originated in-dialog SDP offer and the m-line
// layout it uses.
type midCallOffer struct {
	body           []byte
	layout         []session.SIPMediaSlot
	auxIndex       int // position of the auxiliary m-line, -1 when the offer has none
	sfuScreenIndex int // position of the dedicated SFU screen-share uplink m-line, -1 when none
}

// buildMidCallOffer builds the SDP for a gateway-originated re-INVITE: the
// primary audio and video with the hold direction, the auxiliary video
// section when that stream is open, and port 0 at every position the dialog
// carries but the gateway does not use.
func (s *Server) buildMidCallOffer(sess *session.Session, held bool) (midCallOffer, error) {
	status := sess.GetMediaEndpointStatus()
	if status.AudioRTPPort <= 0 {
		return midCallOffer{}, fmt.Errorf("audio RTP endpoint is not ready")
	}

	body := s.createSDPOffer(status.AudioRTPPort, sess)
	if negotiated, ok := sess.GetSIPNegotiatedMedia(); ok {
		body = []byte(constrainSDPToNegotiatedDialog(string(body), status.AudioRTPPort, negotiated))
	}
	direction := "sendrecv"
	if held {
		direction = "inactive"
	}
	body = []byte(strings.ReplaceAll(string(body), "a=sendrecv", "a="+direction))

	offer := midCallOffer{layout: sess.SIPMediaLayout(), auxIndex: -1, sfuScreenIndex: -1}
	var auxSection []string
	if aux := sess.AuxVideo(); aux != nil {
		parts := splitGatewaySDP(body)
		rtpPort, rtcpPort := aux.Ports()
		auxDirection := aux.SIPDirection()
		if held {
			auxDirection = "inactive"
		}
		auxSection = buildAuxSDPSectionWithContent(parts.video, rtpPort, rtcpPort, auxDirection, !aux.IsPrimaryVideo())
		if auxSection == nil {
			return midCallOffer{}, errAuxNeedsPrimaryVideo
		}
		if len(offer.layout) == 0 {
			offer.layout = plainSIPMediaLayout(parts)
		}
		offer.layout, offer.auxIndex = ensureAuxSlot(offer.layout, declinedSDPMediaLine(auxSection[0]))
	}

	// Keep m-lines the peer offered earlier and the gateway refused: an offer
	// must not have fewer m-lines than the dialog's previous SDP.
	var extraSections map[int][]string
	if sfuParts := sess.ListSFUParticipants(); len(sfuParts) > 0 {
		parts := splitGatewaySDP(body)
		dir := "recvonly"
		if held {
			dir = "inactive"
		}
		extraSections = make(map[int][]string, len(sfuParts))
		for _, part := range sfuParts {
			if part == nil || part.Aux == nil || part.SlotIndex < 0 || part.SlotIndex >= len(offer.layout) {
				continue
			}
			rtpPort, rtcpPort := part.Aux.Ports()
			if sec := buildAuxSDPSectionWithContent(parts.video, rtpPort, rtcpPort, dir, false); sec != nil {
				extraSections[part.SlotIndex] = sec
			}
		}
	}
	if sfuScreen := sess.SFUScreenUplink(); sfuScreen != nil {
		parts := splitGatewaySDP(body)
		rtpPort, rtcpPort := sfuScreen.Ports()
		screenDir := sfuScreen.SIPDirection()
		if held {
			screenDir = "inactive"
		}
		screenSec := buildAuxSDPSectionWithContent(parts.video, rtpPort, rtcpPort, screenDir, true)
		if screenSec == nil {
			return midCallOffer{}, errAuxNeedsPrimaryVideo
		}
		if len(offer.layout) == 0 {
			offer.layout = plainSIPMediaLayout(parts)
		}
		screenSlot := sess.SFUScreenSlotIndex()
		if screenSlot < 0 || screenSlot >= len(offer.layout) || sess.SFUParticipant(screenSlot) != nil || extraSections[screenSlot] != nil {
			// Never scavenge a declined slot that may have belonged to an earlier
			// Asterisk ConfBridge SFU downlink; append a fresh m=video slot instead.
			offer.layout = append(append([]session.SIPMediaSlot(nil), offer.layout...),
				session.SIPMediaSlot{Kind: session.SIPMediaSlotDeclined, DeclinedLine: declinedSDPMediaLine(screenSec[0])})
			screenSlot = len(offer.layout) - 1
		}
		if extraSections == nil {
			extraSections = make(map[int][]string, 1)
		}
		extraSections[screenSlot] = screenSec
		offer.sfuScreenIndex = screenSlot
	}
	offer.body = renderSDPOfferForLayoutWithExtra(body, offer.layout, auxSection, extraSections)
	return offer, nil
}

var errAuxNeedsPrimaryVideo = errors.New("auxiliary video needs a primary video m-line")

// createInDialogInvite builds a re-INVITE carrying an SDP offer on the
// session's dialog.
func (s *Server) createInDialogInvite(sess *session.Session, body []byte) (*sip.Request, error) {
	req, err := s.createBYERequest(sess)
	if err != nil {
		return nil, err
	}
	req.Method = sip.INVITE
	// createBYERequest currently adds CSeq as a generic header. req.CSeq()
	// lazily parses that value into a detached typed header, so mutating the
	// returned pointer changes the transaction key but not the serialized wire
	// header. Replace the stored header to keep sipgo transaction matching and
	// the actual SIP request on the same INVITE method/CSeq.
	req.ReplaceHeader(&sip.CSeqHeader{
		SeqNo:      uint32(sess.NextSIPCSeq()),
		MethodName: sip.INVITE,
	})
	req.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	req.AppendHeader(sip.NewHeader("Allow", sipAllowHeaderValue()))
	req.SetBody(body)
	return req, nil
}

// sendInDialogInvite sends a re-INVITE and returns its final response. A 2xx
// is acknowledged here.
func (s *Server) sendInDialogInvite(req *sip.Request) (*sip.Response, error) {
	if s.inDialogInvite != nil {
		return s.inDialogInvite(req)
	}
	if s.sipClient == nil {
		return nil, fmt.Errorf("SIP client not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), inDialogInviteTimeout)
	defer cancel()
	tx, err := s.sipClient.TransactionRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("send in-dialog INVITE: %w", err)
	}
	defer tx.Terminate()

	for {
		select {
		case res := <-tx.Responses():
			if res == nil || res.StatusCode < 200 {
				continue
			}
			if res.StatusCode < 300 {
				s.sendAckForInvite(req, res)
			}
			return res, nil
		case <-tx.Done():
			return nil, fmt.Errorf("in-dialog INVITE transaction ended without final response")
		case <-ctx.Done():
			return nil, fmt.Errorf("in-dialog INVITE timed out: %w", ctx.Err())
		}
	}
}

// reinviteGlareBackoff is the wait before retrying a re-INVITE that met 491
// (RFC 3261 section 14.1): 2.1 to 4 seconds for the owner of the Call-ID, up
// to 2 seconds otherwise.
func (s *Server) reinviteGlareBackoff(sess *session.Session) time.Duration {
	if s.glareBackoff != nil {
		return s.glareBackoff(sess)
	}
	if direction, _, _, _ := sess.GetCallInfo(); direction == "outbound" {
		return 2100*time.Millisecond + time.Duration(rand.Int63n(int64(1900*time.Millisecond)))
	}
	return time.Duration(rand.Int63n(int64(2 * time.Second)))
}

// sendMidCallOffer sends an SDP offer in a re-INVITE and returns the 2xx
// response. A 401/407 challenge is answered once using the session's Digest
// credentials, and a 491 glare is retried once after the glare back-off. Any
// other final non-2xx response is returned as a *sipStatusError.
func (s *Server) sendMidCallOffer(sess *session.Session, body []byte) (*sip.Response, error) {
	_, res, err := s.sendMidCallOfferWithBuilder(sess, func() (midCallOffer, error) {
		return midCallOffer{body: body, auxIndex: -1}, nil
	})
	return res, err
}

// sendMidCallOfferWithBuilder builds and sends a mid-call re-INVITE, rebuilding
// the offer on a 491 glare retry so state changes that happened during glare
// backoff (such as an inbound peer screen share opening downlink) are reflected.
func (s *Server) sendMidCallOfferWithBuilder(sess *session.Session, build func() (midCallOffer, error)) (midCallOffer, *sip.Response, error) {
	for attempt := 0; ; attempt++ {
		offer, err := build()
		if err != nil {
			return midCallOffer{}, nil, err
		}
		req, err := s.createInDialogInvite(sess, offer.body)
		if err != nil {
			return midCallOffer{}, nil, fmt.Errorf("build in-dialog INVITE: %w", err)
		}
		res, err := s.sendInDialogInvite(req)
		if err != nil {
			return midCallOffer{}, nil, err
		}
		if res.StatusCode == 401 || res.StatusCode == 407 {
			authReq, authErr := s.authorizeInDialogInvite(sess, req, res)
			if authErr != nil {
				fmt.Printf("[%s] sip_reinvite auth (%d) skipped: %v\n", sess.ID, res.StatusCode, authErr)
				return midCallOffer{}, nil, &sipStatusError{Code: res.StatusCode, Reason: res.Reason}
			}
			res, err = s.sendInDialogInvite(authReq)
			if err != nil {
				return midCallOffer{}, nil, err
			}
		}
		if res.StatusCode == 491 && attempt == 0 {
			wait := s.reinviteGlareBackoff(sess)
			fmt.Printf("[%s] sip_reinvite glare (491), retrying in %s\n", sess.ID, wait)
			time.Sleep(wait)
			continue
		}
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return midCallOffer{}, nil, &sipStatusError{Code: res.StatusCode, Reason: res.Reason}
		}
		return offer, res, nil
	}
}

// OpenScreenStream asks the SIP peer to open the session's auxiliary video
// stream as a send-only second m=video, or upgrades an existing recvonly
// stream to sendrecv when the far end is already sharing so both parties can
// share simultaneously. On "ok" the stream forwards the client's auxiliary
// track once attached. On any other status any newly opened stream is closed
// (or an existing receiving stream is restored to recvonly) and the call's
// audio, primary video, and any peer screen share remain untouched.
func (s *Server) OpenScreenStream(sess *session.Session) ScreenStreamOutcome {
	if sess == nil || sess.GetState() != session.StateActive || !sess.HasDialogState() {
		return ScreenStreamOutcome{Status: screenStreamFailed, Reason: "not_active"}
	}
	if sess.IsHeld() {
		return ScreenStreamOutcome{Status: screenStreamFailed, Reason: "held"}
	}
	if sfuScreen := sess.SFUScreenUplink(); sfuScreen != nil && sfuScreen.RemoteRTPAddr() != nil {
		return ScreenStreamOutcome{Status: screenStreamOK}
	}
	if aux := sess.AuxVideo(); aux != nil && aux.HasUplink() && aux.RemoteRTPAddr() != nil {
		return ScreenStreamOutcome{Status: screenStreamOK}
	}
	if sess.IsSFUMode() || (sess.AuxVideo() != nil && sess.AuxVideo().IsPrimaryVideo()) {
		return s.openSFUScreenStream(sess)
	}
	accountKey := auxRejectKey(sess)
	if s.auxRejects.rejected(accountKey, time.Now()) {
		fmt.Printf("[%s] aux_stream_add skipped reason=cached_rejection account=%s\n", sess.ID, accountKey)
		return ScreenStreamOutcome{Status: screenStreamRejected, Reason: "not_supported"}
	}

	previousLayout := sess.SIPMediaLayout()
	aux := sess.AuxVideo()
	upgradedFromDownlink := false
	if aux == nil {
		opened, err := s.openAuxVideoForSession(sess)
		if err != nil {
			fmt.Printf("[%s] aux_stream_add failed reason=no_rtp_ports: %v\n", sess.ID, err)
			return ScreenStreamOutcome{Status: screenStreamFailed, Reason: "no_rtp_ports"}
		}
		aux = opened
		aux.SetSIPDirection("sendonly")
	} else if aux.HasDownlink() {
		upgradedFromDownlink = true
		aux.PrepareUplinkStart()
		aux.SetSIPDirection("sendrecv")
	} else {
		aux.SetSIPDirection("sendonly")
	}

	abort := func(outcome ScreenStreamOutcome, layout []session.SIPMediaSlot, cache bool) ScreenStreamOutcome {
		if upgradedFromDownlink {
			aux.StopUplink()
		} else {
			sess.CloseAuxVideo("add-" + outcome.Reason)
			sess.SetSIPMediaLayout(layout)
		}
		if cache {
			s.auxRejects.remember(accountKey, time.Now())
		}
		fmt.Printf("[%s] aux_stream_add %s reason=%s cached=%v dual=%v\n", sess.ID, outcome.Status, outcome.Reason, cache, upgradedFromDownlink)
		s.logAuxStreamEvent(sess, "sip_aux_stream_add_"+outcome.Status, map[string]interface{}{"reason": outcome.Reason, "cached": cache})
		return outcome
	}

	errGlareNotActive := errors.New("session not active after glare backoff")
	errGlareHeld := errors.New("session held after glare backoff")
	attempt := 0
	offer, res, err := s.sendMidCallOfferWithBuilder(sess, func() (midCallOffer, error) {
		if attempt > 0 {
			if sess.GetState() != session.StateActive || !sess.HasDialogState() {
				return midCallOffer{}, errGlareNotActive
			}
			if sess.IsHeld() {
				return midCallOffer{}, errGlareHeld
			}
			// While we waited out a 491 glare backoff, an inbound re-INVITE from
			// the far end may have opened a receiving screen stream on aux (or
			// closed it). Refresh aux state so the retry cleanly upgrades to
			// sendrecv (dual share) instead of sending a stale sendonly offer.
			current := sess.AuxVideo()
			if current == nil {
				opened, openErr := s.openAuxVideoForSession(sess)
				if openErr != nil {
					return midCallOffer{}, openErr
				}
				aux = opened
				upgradedFromDownlink = false
				aux.SetSIPDirection("sendonly")
			} else {
				aux = current
				if aux.HasDownlink() {
					upgradedFromDownlink = true
					aux.PrepareUplinkStart()
					aux.SetSIPDirection("sendrecv")
				} else {
					upgradedFromDownlink = false
					aux.SetSIPDirection("sendonly")
				}
			}
		}
		attempt++
		return s.buildMidCallOffer(sess, false)
	})
	if err != nil {
		if errors.Is(err, errAuxNeedsPrimaryVideo) {
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "video_call_required"}, previousLayout, false)
		}
		if errors.Is(err, errGlareNotActive) {
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "not_active"}, previousLayout, false)
		}
		if errors.Is(err, errGlareHeld) {
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "held"}, previousLayout, false)
		}
		var statusErr *sipStatusError
		if !errors.As(err, &statusErr) {
			fmt.Printf("[%s] aux_stream_add re-INVITE error: %v\n", sess.ID, err)
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "sip_error"}, previousLayout, false)
		}
		if statusErr.Code == 491 {
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "busy"}, previousLayout, false)
		}
		if statusErr.Code == 401 || statusErr.Code == 407 {
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "sip_error"}, previousLayout, false)
		}
		// A failed re-INVITE leaves the dialog's SDP as it was.
		return abort(ScreenStreamOutcome{Status: screenStreamRejected, Reason: "not_supported"},
			previousLayout, auxRejectIsCacheable(statusErr.Code))
	}

	sections := describeSDPMediaSections(res.Body())
	if offer.auxIndex < 0 || offer.auxIndex >= len(sections) {
		// The answer does not mirror the offer's m-lines. Nothing in it can
		// be attributed to the auxiliary stream.
		return abort(ScreenStreamOutcome{Status: screenStreamRejected, Reason: "not_supported"}, previousLayout, true)
	}
	answer := sections[offer.auxIndex]
	if answer.kind != "video" || answer.port <= 0 {
		// Refused in place. The m-line is now part of the dialog and stays
		// in later SDP with port 0.
		return abort(ScreenStreamOutcome{Status: screenStreamRejected, Reason: "not_supported"}, offer.layout, !upgradedFromDownlink)
	}
	if upgradedFromDownlink && (answer.direction == "sendonly" || answer.direction == "inactive") {
		// The peer kept its own screen flowing toward us (sendonly) but refused
		// to receive our simultaneous screen stream.
		return abort(ScreenStreamOutcome{Status: screenStreamRejected, Reason: "not_supported"}, previousLayout, false)
	}

	s.applyAuxRemoteDescription(sess, aux, answer)
	sess.SetSIPMediaLayout(offer.layout)
	s.updateAsteriskEndpointsFromMidCallOffer(res.Body(), sess)
	fmt.Printf("[%s] aux_stream_add ok direction=%s remote=%s pt=%d pmode=%d rtcp_mux=%v\n",
		sess.ID, aux.SIPDirection(), aux.RemoteRTPAddr(), answer.h264PT, answer.packetizationMode, answer.rtcpMux)
	s.logAuxStreamEvent(sess, "sip_aux_stream_add_ok", map[string]interface{}{"remote": aux.RemoteRTPAddr().String(), "direction": aux.SIPDirection()})
	// The SIP peer accepted on this leg only. The far end still has to
	// confirm that it shows the stream (aux_stream_peer.go).
	s.armScreenStreamConfirmation(sess, aux)
	return ScreenStreamOutcome{Status: screenStreamOK}
}

func (s *Server) openSFUScreenStream(sess *session.Session) ScreenStreamOutcome {
	previousLayout := sess.SIPMediaLayout()
	sfuScreen, err := s.openSFUScreenUplinkForSession(sess)
	if err != nil {
		fmt.Printf("[%s] sfu_screen_add failed reason=no_rtp_ports: %v\n", sess.ID, err)
		return ScreenStreamOutcome{Status: screenStreamFailed, Reason: "no_rtp_ports"}
	}
	sfuScreen.SetSIPDirection("sendonly")

	abort := func(outcome ScreenStreamOutcome, layout []session.SIPMediaSlot) ScreenStreamOutcome {
		sess.CloseSFUScreenUplink("add-" + outcome.Reason)
		sess.SetSIPMediaLayout(layout)
		fmt.Printf("[%s] sfu_screen_add %s reason=%s\n", sess.ID, outcome.Status, outcome.Reason)
		s.logAuxStreamEvent(sess, "sip_sfu_screen_add_"+outcome.Status, map[string]interface{}{"reason": outcome.Reason})
		return outcome
	}

	errGlareNotActive := errors.New("session not active after glare backoff")
	errGlareHeld := errors.New("session held after glare backoff")
	attempt := 0
	offer, res, err := s.sendMidCallOfferWithBuilder(sess, func() (midCallOffer, error) {
		if attempt > 0 {
			if sess.GetState() != session.StateActive || !sess.HasDialogState() {
				return midCallOffer{}, errGlareNotActive
			}
			if sess.IsHeld() {
				return midCallOffer{}, errGlareHeld
			}
			current := sess.SFUScreenUplink()
			if current == nil {
				opened, openErr := s.openSFUScreenUplinkForSession(sess)
				if openErr != nil {
					return midCallOffer{}, openErr
				}
				sfuScreen = opened
			} else {
				sfuScreen = current
			}
			sfuScreen.SetSIPDirection("sendonly")
		}
		attempt++
		return s.buildMidCallOffer(sess, false)
	})
	if err != nil {
		if errors.Is(err, errAuxNeedsPrimaryVideo) {
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "video_call_required"}, previousLayout)
		}
		if errors.Is(err, errGlareNotActive) {
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "not_active"}, previousLayout)
		}
		if errors.Is(err, errGlareHeld) {
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "held"}, previousLayout)
		}
		var statusErr *sipStatusError
		if !errors.As(err, &statusErr) {
			fmt.Printf("[%s] sfu_screen_add re-INVITE error: %v\n", sess.ID, err)
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "sip_error"}, previousLayout)
		}
		if statusErr.Code == 491 {
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "busy"}, previousLayout)
		}
		if statusErr.Code == 401 || statusErr.Code == 407 {
			return abort(ScreenStreamOutcome{Status: screenStreamFailed, Reason: "sip_error"}, previousLayout)
		}
		return abort(ScreenStreamOutcome{Status: screenStreamRejected, Reason: "not_supported"}, previousLayout)
	}

	sections := describeSDPMediaSections(res.Body())
	if offer.sfuScreenIndex < 0 || offer.sfuScreenIndex >= len(sections) {
		return abort(ScreenStreamOutcome{Status: screenStreamRejected, Reason: "not_supported"}, previousLayout)
	}
	answer := sections[offer.sfuScreenIndex]
	if answer.kind != "video" || answer.port <= 0 || answer.direction == "sendonly" || answer.direction == "inactive" {
		sess.SetSFUScreenSlotIndex(offer.sfuScreenIndex)
		return abort(ScreenStreamOutcome{Status: screenStreamRejected, Reason: "not_supported"}, offer.layout)
	}

	s.applyAuxRemoteDescription(sess, sfuScreen, answer)
	sess.SetSFUScreenSlotIndex(offer.sfuScreenIndex)
	sess.SetSIPMediaLayout(offer.layout)
	s.updateAsteriskEndpointsFromMidCallOffer(res.Body(), sess)
	sfuScreen.MarkPeerConfirmed()
	sfuScreen.ReplayCachedIDR("sfu-ready")
	sfuScreen.RequestKeyframeFromBrowserForced("sfu-ready")
	s.scheduleAuxKeyframeFollowup(sess, sfuScreen)
	fmt.Printf("[%s] sfu_screen_add ok slot=%d remote=%s pt=%d pmode=%d rtcp_mux=%v\n",
		sess.ID, offer.sfuScreenIndex, sfuScreen.RemoteRTPAddr(), answer.h264PT, answer.packetizationMode, answer.rtcpMux)
	s.logAuxStreamEvent(sess, "sip_sfu_screen_add_ok", map[string]interface{}{"slot": offer.sfuScreenIndex, "remote": sfuScreen.RemoteRTPAddr().String()})
	return ScreenStreamOutcome{Status: screenStreamOK}
}

// CloseScreenStream closes the session's local auxiliary uplink and tells the
// SIP peer with a re-INVITE: if the far end is still sharing toward us
// ("sendrecv"), the m-line is downgraded to "recvonly" so the peer's screen
// keeps flowing; otherwise the stream is closed and its m-line is set to
// port 0. It reports whether a local uplink was open.
func (s *Server) CloseScreenStream(sess *session.Session, reason string) bool {
	if sess == nil {
		return false
	}
	if sess.CloseSFUScreenUplink(reason) {
		s.pauseSiblingSFUScreenStreams(sess, "peer_closed")
		if sess.GetState() != session.StateActive || !sess.HasDialogState() {
			return true
		}
		offer, err := s.buildMidCallOffer(sess, sess.IsHeld())
		if err != nil {
			fmt.Printf("[%s] sfu_screen_remove offer error: %v\n", sess.ID, err)
			return true
		}
		if _, err := s.sendMidCallOffer(sess, offer.body); err != nil {
			fmt.Printf("[%s] sfu_screen_remove re-INVITE error: %v\n", sess.ID, err)
		}
		return true
	}
	aux := sess.AuxVideo()
	if aux == nil || !aux.HasUplink() {
		return false
	}
	if aux.HasDownlink() {
		aux.StopUplink()
		fmt.Printf("[%s] aux_video_uplink_stopped reason=%s remaining=recvonly\n", sess.ID, reason)
	} else if !sess.CloseAuxVideo(reason) {
		return false
	}
	if sess.GetState() != session.StateActive || !sess.HasDialogState() {
		return true
	}
	offer, err := s.buildMidCallOffer(sess, sess.IsHeld())
	if err != nil {
		fmt.Printf("[%s] aux_stream_remove offer error: %v\n", sess.ID, err)
		return true
	}
	if _, err := s.sendMidCallOffer(sess, offer.body); err != nil {
		// The peer still lists the m-line as open but receives nothing on
		// it. The next mid-call offer from either side updates it.
		fmt.Printf("[%s] aux_stream_remove re-INVITE error: %v\n", sess.ID, err)
	}
	return true
}

// applyAuxRemoteDescription points the auxiliary stream at the peer's
// m-section: address, RTCP handling, payload type and packetization mode.
func (s *Server) applyAuxRemoteDescription(sess *session.Session, aux *session.AuxVideo, desc sdpMediaDescription) {
	ip := net.ParseIP(strings.TrimSpace(desc.ip))
	if ip == nil || ip.IsUnspecified() {
		// No usable address on the m-line: the stream goes to the same host
		// as the call's audio.
		if _, audio, _ := sess.GetAudioRTPInfo(); audio != nil {
			ip = audio.IP
		}
	}
	if ip == nil {
		return
	}
	aux.SetSIPFormat(desc.h264PT, desc.packetizationMode)
	var rtcpAddr *net.UDPAddr
	if !desc.rtcpMux && desc.rtcpPort > 0 {
		rtcpAddr = &net.UDPAddr{IP: ip, Port: desc.rtcpPort}
	}
	aux.SetRemoteEndpoints(&net.UDPAddr{IP: ip, Port: desc.port}, rtcpAddr, desc.rtcpMux)
}

// answerSDPForInboundOffer lays the gateway's answer out on the m-lines of an
// offer from the peer and records that layout. It also decides what the
// offer's second m=video means for the auxiliary stream:
//
//   - a stream is open and the offer still carries the m-line: it is answered
//     with the stream's own section and the stream follows the peer's address
//   - a stream is open and the offer closes or drops the m-line: the stream ends
//   - no stream is open, the offer opens the m-line, allowOpen is set and the
//     session's client can show a second video: a receiving stream is opened
//   - otherwise the m-line is refused with port 0
//
// opened reports the third case. The caller starts the client renegotiation
// after its SIP answer went out.
// isSFUPrimaryVideoOffer reports whether an inbound second m=video offer
// represents an Asterisk ConfBridge SFU downlink for the remote participant's
// main camera rather than a screen share.
func (s *Server) isSFUPrimaryVideoOffer(sess *session.Session, desc sdpMediaDescription) bool {
	if sess == nil || desc.kind != "video" || desc.port <= 0 || desc.h264PT == 0 {
		return false
	}
	if desc.direction != "sendonly" {
		return false
	}
	if strings.EqualFold(desc.content, "slides") {
		return false
	}
	if peer := s.bridgedGatewayPeer(sess); peer != nil {
		if peerAux := peer.AuxVideo(); peerAux != nil && peerAux.HasUplink() {
			return false
		}
	}
	return sess.LastSIPVideoRTPAt().IsZero()
}

type sfuOfferedStream struct {
	streamID string
	label    string
}

func (s *Server) answerSDPForInboundOffer(sess *session.Session, base, offer []byte, allowOpen bool) (answer []byte, opened bool) {
	answer, opened, _ = s.answerSDPForInboundOfferDetailed(sess, base, offer, allowOpen)
	return answer, opened
}

func (s *Server) answerSDPForInboundOfferDetailed(sess *session.Session, base, offer []byte, allowOpen bool) (answer []byte, opened bool, sfuOffered []sfuOfferedStream) {
	layout := sipMediaLayoutFromOffer(offer)
	var auxSection []string
	var sections []sdpMediaDescription

	index := auxSlotIndex(layout)
	var desc sdpMediaDescription
	offered := false
	if index >= 0 {
		sections = describeSDPMediaSections(offer)
		if index < len(sections) {
			desc = sections[index]
			offered = desc.kind == "video" && desc.port > 0
		}
	}

	aux := sess.AuxVideo()
	switch {
	case aux != nil && offered:
		if aux.IsPrimaryVideo() {
			answerDir := "recvonly"
			closeAll := false
			switch desc.direction {
			case "inactive":
				answerDir = "inactive"
				aux.SetRemoteHeld(true)
				sess.ResetRemoteVideoReady()
				s.notifyRemoteMediaStopped(sess, "video")
			case "recvonly":
				closeAll = true
			}
			if !closeAll {
				rtpPort, rtcpPort := aux.Ports()
				if auxSection = buildAuxSDPAnswerSectionWithContent(desc, rtpPort, rtcpPort, answerDir, false); auxSection != nil {
					s.applyAuxRemoteDescription(sess, aux, desc)
					if desc.direction != "inactive" && aux.ClearRemoteHeld() && aux.HasDownlink() {
						aux.RequestKeyframeFromSIP("sip-remote-unhold")
					}
				}
			}
			if auxSection == nil {
				sess.CloseAuxVideo("peer-closed")
				sess.ResetRemoteVideoReady()
				s.notifyRemoteMediaStopped(sess, "video")
				fmt.Printf("[%s] sfu_primary_video closed by peer offer\n", sess.ID)
			}
			break
		}
		currentDir := aux.SIPDirection()
		answerDir := currentDir
		closeAll := false

		switch desc.direction {
		case "inactive":
			answerDir = "inactive"
			aux.SetRemoteHeld(true)
		case "recvonly":
			switch currentDir {
			case "sendrecv":
				// Peer stopped sending its screen while continuing to receive ours.
				aux.StopDownlink()
				answerDir = "sendonly"
				fmt.Printf("[%s] aux_stream remote downlink closed by peer offer (keeping local uplink)\n", sess.ID)
				s.logAuxStreamEvent(sess, "sip_aux_stream_closed", map[string]interface{}{"reason": "peer_closed", "direction": "remote"})
				s.notifyAuxVideoState(sess.ID, false, "peer_closed", "remote")
			case "recvonly":
				// Peer stopped sending and we are not sending either.
				closeAll = true
			}
		case "sendonly":
			switch currentDir {
			case "sendrecv":
				// Peer stopped receiving our screen while still sending its own.
				aux.StopUplink()
				answerDir = "recvonly"
				fmt.Printf("[%s] aux_stream local uplink closed by peer offer (keeping remote downlink)\n", sess.ID)
				s.logAuxStreamEvent(sess, "sip_aux_stream_closed", map[string]interface{}{"reason": "peer_closed", "direction": "local"})
				s.notifyAuxVideoState(sess.ID, false, "peer_closed", "local")
			case "sendonly":
				// Simultaneous-start glare: our outbound sendonly offer has not
				// been answered yet (RemoteRTPAddr == nil) and the peer's
				// sendonly offer won the race. Yield to receive the peer's screen
				// now; our glaring retry will upgrade to sendrecv cleanly.
				if aux.RemoteRTPAddr() == nil {
					wanted := allowOpen && desc.h264PT != 0 && s.canReceiveAuxVideo(sess)
					if wanted {
						aux.SetSIPDirection("recvonly")
						aux.SetKeyframeRelay(func() { s.relayAuxKeyframeToBridgedPeer(sess) })
						answerDir = "recvonly"
						opened = true
						fmt.Printf("[%s] aux_stream yielded to inbound peer share during glare\n", sess.ID)
						s.logAuxStreamEvent(sess, "sip_aux_stream_receive_opened", map[string]interface{}{"glareYield": true})
					} else {
						answerDir = "inactive"
						if allowOpen {
							s.logAuxStreamEvent(sess, "sip_aux_stream_receive_refused", map[string]interface{}{"glareYield": true})
							go s.ReportScreenStreamToPeer(sess, false)
						}
					}
				}
			}
		case "sendrecv", "":
			if currentDir == "sendonly" {
				// Peer started sharing its own screen while we are already sharing ours.
				wanted := allowOpen && desc.h264PT != 0 && s.canReceiveAuxVideo(sess)
				if wanted {
					aux.SetSIPDirection("sendrecv")
					aux.SetKeyframeRelay(func() { s.relayAuxKeyframeToBridgedPeer(sess) })
					answerDir = "sendrecv"
					opened = true
					fmt.Printf("[%s] aux_stream upgraded to sendrecv (simultaneous peer screen share)\n", sess.ID)
					s.logAuxStreamEvent(sess, "sip_aux_stream_receive_opened", map[string]interface{}{"dual": true})
				} else if allowOpen {
					s.logAuxStreamEvent(sess, "sip_aux_stream_receive_refused", map[string]interface{}{"dual": true})
					go s.ReportScreenStreamToPeer(sess, false)
				}
			}
		}

		if !closeAll {
			rtpPort, rtcpPort := aux.Ports()
			if auxSection = buildAuxSDPAnswerSection(desc, rtpPort, rtcpPort, answerDir); auxSection != nil {
				s.applyAuxRemoteDescription(sess, aux, desc)
				if desc.direction != "inactive" && aux.ClearRemoteHeld() {
					if aux.HasUplink() {
						aux.RequestKeyframeFromBrowser("sip-remote-unhold")
					}
					if aux.HasDownlink() {
						aux.RequestKeyframeFromSIP("sip-remote-unhold")
					}
				}
			} else if opened {
				aux.StopDownlink()
				opened = false
			}
		}
		if auxSection == nil {
			hadUplink := aux.HasUplink()
			hadDownlink := aux.HasDownlink()
			sess.CloseAuxVideo("peer-closed")
			fmt.Printf("[%s] aux_stream closed by peer offer\n", sess.ID)
			s.logAuxStreamEvent(sess, "sip_aux_stream_closed", map[string]interface{}{"reason": "peer_closed"})
			if hadUplink {
				s.notifyAuxVideoState(sess.ID, false, "peer_closed", "local")
			}
			if hadDownlink {
				s.notifyAuxVideoState(sess.ID, false, "peer_closed", "remote")
			}
		}
	case aux != nil:
		if aux.IsPrimaryVideo() {
			sess.CloseAuxVideo("peer-closed")
			sess.ResetRemoteVideoReady()
			s.notifyRemoteMediaStopped(sess, "video")
			fmt.Printf("[%s] sfu_primary_video closed by peer offer\n", sess.ID)
			break
		}
		hadUplink := aux.HasUplink()
		hadDownlink := aux.HasDownlink()
		sess.CloseAuxVideo("peer-closed")
		fmt.Printf("[%s] aux_stream closed by peer offer\n", sess.ID)
		s.logAuxStreamEvent(sess, "sip_aux_stream_closed", map[string]interface{}{"reason": "peer_closed"})
		if hadUplink {
			s.notifyAuxVideoState(sess.ID, false, "peer_closed", "local")
		}
		if hadDownlink {
			s.notifyAuxVideoState(sess.ID, false, "peer_closed", "remote")
		}
	case offered:
		if allowOpen && s.isSFUPrimaryVideoOffer(sess, desc) {
			if received, err := s.openAuxVideoForSession(sess); err != nil {
				fmt.Printf("[%s] sfu_primary_video receive refused: %v\n", sess.ID, err)
			} else {
				sess.SetSFUMode(true)
				sess.ResetRemoteVideoReady()
				received.SetSIPDirection("recvonly")
				sess.AttachPrimaryVideoAuxDownlinkWithReady(received, func() {
					s.notifyRemoteMediaReady(sess, "video")
				})
				rtpPort, rtcpPort := received.Ports()
				auxSection = buildAuxSDPAnswerSectionWithContent(desc, rtpPort, rtcpPort, "recvonly", false)
				s.applyAuxRemoteDescription(sess, received, desc)
				received.RequestKeyframeFromSIP("sfu-primary-open")
				// Keep opened=false: RTP goes directly to the primary VideoTrack,
				// so no auxiliary WebRTC renegotiation or @screen:ready is needed.
				fmt.Printf("[%s] sfu_primary_video receive opened rtp_port=%d remote=%s pt=%d\n",
					sess.ID, rtpPort, received.RemoteRTPAddr(), desc.h264PT)
			}
			break
		}
		// The far end offers its screen. A stream it marks recvonly or
		// inactive carries nothing toward this session.
		wanted := allowOpen && desc.h264PT != 0 && desc.direction != "recvonly" && desc.direction != "inactive"
		if wanted && s.canReceiveAuxVideo(sess) {
			if received, err := s.openAuxVideoForSession(sess); err != nil {
				fmt.Printf("[%s] aux_stream receive refused: %v\n", sess.ID, err)
			} else {
				received.SetSIPDirection("recvonly")
				received.SetKeyframeRelay(func() { s.relayAuxKeyframeToBridgedPeer(sess) })
				rtpPort, rtcpPort := received.Ports()
				auxSection = buildAuxSDPAnswerSection(desc, rtpPort, rtcpPort, "recvonly")
				s.applyAuxRemoteDescription(sess, received, desc)
				opened = true
				fmt.Printf("[%s] aux_stream receive opened rtp_port=%d remote=%s pt=%d\n",
					sess.ID, rtpPort, received.RemoteRTPAddr(), desc.h264PT)
				s.logAuxStreamEvent(sess, "sip_aux_stream_receive_opened", nil)
			}
		}
		if !opened && allowOpen {
			// Tell the sharing leg now instead of letting it wait.
			s.logAuxStreamEvent(sess, "sip_aux_stream_receive_refused", nil)
			go s.ReportScreenStreamToPeer(sess, false)
		}
	}

	var extraSections map[int][]string
	seenSlots := make(map[int]bool)
	sfuScreenSlot := sess.SFUScreenSlotIndex()
	sfuScreen := sess.SFUScreenUplink()
	if index >= 0 {
		for i := index + 1; i < len(sections); i++ {
			descI := sections[i]
			if descI.kind != "video" {
				continue
			}
			seenSlots[i] = true
			offeredI := descI.port > 0 && descI.h264PT != 0
			if sfuScreen != nil && sfuScreenSlot >= 0 && i == sfuScreenSlot {
				if offeredI {
					if descI.direction == "sendonly" {
						sess.CloseSFUScreenUplink("peer-closed")
						s.pauseSiblingSFUScreenStreams(sess, "peer_closed")
						s.notifyAuxVideoState(sess.ID, false, "peer_closed", "local")
					} else {
						answerDir := "sendonly"
						if descI.direction == "inactive" || sess.IsHeld() {
							answerDir = "inactive"
							sfuScreen.SetRemoteHeld(true)
						}
						rtpPort, rtcpPort := sfuScreen.Ports()
						if sec := buildAuxSDPAnswerSectionWithContent(descI, rtpPort, rtcpPort, answerDir, true); sec != nil {
							if extraSections == nil {
								extraSections = make(map[int][]string)
							}
							extraSections[i] = sec
							s.applyAuxRemoteDescription(sess, sfuScreen, descI)
							if answerDir != "inactive" && sfuScreen.ClearRemoteHeld() {
								sfuScreen.RequestKeyframeFromBrowser("sip-remote-unhold")
							}
						} else {
							sess.CloseSFUScreenUplink("peer-closed")
							s.pauseSiblingSFUScreenStreams(sess, "peer_closed")
							s.notifyAuxVideoState(sess.ID, false, "peer_closed", "local")
						}
					}
				} else {
					sess.CloseSFUScreenUplink("peer-closed")
					s.pauseSiblingSFUScreenStreams(sess, "peer_closed")
					s.notifyAuxVideoState(sess.ID, false, "peer_closed", "local")
				}
				continue
			}
			if sfuScreen == nil && sfuScreenSlot >= 0 && i == sfuScreenSlot && offeredI && descI.direction == "sendonly" {
				sess.SetSFUScreenSlotIndex(-1)
				sfuScreenSlot = -1
			}
			existing := sess.SFUParticipant(i)
			switch {
			case existing != nil && offeredI:
				if sess.IsSFUParticipantHidden(i) {
					_, _, _ = sess.CloseSFUParticipant(i, "stale-screen-closed")
					continue
				}
				if descI.direction == "recvonly" {
					sid, lbl, closed := sess.CloseSFUParticipant(i, "peer-closed")
					if closed {
						s.notifySFUParticipantState(sess, sid, lbl, false, "peer_closed")
					}
					continue
				}
				answerDir := "recvonly"
				if descI.direction == "inactive" {
					answerDir = "inactive"
					existing.Aux.SetRemoteHeld(true)
				}
				rtpPort, rtcpPort := existing.Aux.Ports()
				if sec := buildAuxSDPAnswerSectionWithContent(descI, rtpPort, rtcpPort, answerDir, false); sec != nil {
					if extraSections == nil {
						extraSections = make(map[int][]string)
					}
					extraSections[i] = sec
					s.applyAuxRemoteDescription(sess, existing.Aux, descI)
					if descI.direction != "inactive" && existing.Aux.ClearRemoteHeld() {
						existing.Aux.RequestKeyframeFromSIP("sip-remote-unhold")
					}
				} else {
					sid, lbl, closed := sess.CloseSFUParticipant(i, "peer-closed")
					if closed {
						s.notifySFUParticipantState(sess, sid, lbl, false, "peer_closed")
					}
				}
			case existing != nil:
				sid, lbl, closed := sess.CloseSFUParticipant(i, "peer-closed")
				if closed {
					s.notifySFUParticipantState(sess, sid, lbl, false, "peer_closed")
				}
			case offeredI && allowOpen && (sess.IsSFUMode() || (aux != nil && aux.HasUplink() && !aux.HasDownlink())) &&
				s.canReceiveSFUVideo(sess) && descI.direction == "sendonly":
				sess.SetSFUMode(true)
				sharerID, sharerLabel, matchedScreen := s.matchActiveSFUScreenSharer(sess, descI.label)
				isSlides := strings.EqualFold(descI.content, "slides")
				var streamID, label string
				if matchedScreen || isSlides {
					streamID = fmt.Sprintf("sfu-screen-%d", i)
					label = strings.TrimSpace(sharerLabel)
					if label == "" {
						label = descI.label
					}
				} else {
					streamID = fmt.Sprintf("sfu-%d", i)
					label = descI.label
					if label == "" {
						label = fmt.Sprintf("Participant %d", i-index+1)
					}
				}
				part, err := s.openSFUParticipantForSession(sess, i, streamID, label)
				if err != nil {
					fmt.Printf("[%s] sfu_participant slot=%d open failed: %v\n", sess.ID, i, err)
					continue
				}
				if sharerID != "" {
					sess.SetSFUParticipantSharer(i, sharerID)
					targetSharerID := sharerID
					part.Aux.SetKeyframeRelay(func() { s.relaySFUScreenKeyframeToSharer(targetSharerID) })
				}
				rtpPort, rtcpPort := part.Aux.Ports()
				if sec := buildAuxSDPAnswerSectionWithContent(descI, rtpPort, rtcpPort, "recvonly", false); sec != nil {
					if extraSections == nil {
						extraSections = make(map[int][]string)
					}
					extraSections[i] = sec
					s.applyAuxRemoteDescription(sess, part.Aux, descI)
					sfuOffered = append(sfuOffered, sfuOfferedStream{streamID: streamID, label: label})
				} else {
					sess.CloseSFUParticipant(i, "unsupported-codec")
				}
			}
		}
	}
	for _, part := range sess.ListSFUParticipants() {
		if part != nil && !seenSlots[part.SlotIndex] {
			sid, lbl, closed := sess.CloseSFUParticipant(part.SlotIndex, "peer-closed")
			if closed {
				s.notifySFUParticipantState(sess, sid, lbl, false, "peer_closed")
			}
		}
	}

	sess.SetSIPMediaLayout(layout)
	return renderSDPAnswerForLayoutWithExtra(base, layout, auxSection, extraSections), opened, sfuOffered
}

func (s *Server) notifyAuxVideoState(sessionID string, active bool, reason, direction string) {
	if notifier, ok := s.midCallNotifier.(AuxVideoStateNotifier); ok {
		notifier.NotifyAuxVideoState(sessionID, active, reason, direction)
	}
}

func sfuConferenceRoomKey(sess *session.Session) string {
	if sess == nil {
		return ""
	}
	dir, from, to, _ := sess.GetCallInfo()
	target := to
	if strings.EqualFold(strings.TrimSpace(dir), "inbound") {
		target = from
	}
	user := strings.ToLower(strings.TrimSpace(extractUsernameFromURI(target)))
	if user == "" {
		return ""
	}
	raw := strings.TrimSpace(target)
	if lt := strings.IndexByte(raw, '<'); lt >= 0 {
		raw = raw[lt+1:]
	}
	if gt := strings.IndexByte(raw, '>'); gt >= 0 {
		raw = raw[:gt]
	}
	if semi := strings.IndexByte(raw, ';'); semi >= 0 {
		raw = raw[:semi]
	}
	host := ""
	if at := strings.IndexByte(raw, '@'); at >= 0 {
		host = strings.TrimSpace(raw[at+1:])
		if colon := strings.LastIndexByte(host, ':'); colon >= 0 && !strings.Contains(host, "]") {
			host = host[:colon]
		}
		host = strings.ToLower(strings.TrimSpace(host))
	}
	if host == "" {
		return user
	}
	return user + "@" + host
}

const sfuScreenCorrelateWindow = 10 * time.Second

func (s *Server) matchActiveSFUScreenSharer(sess *session.Session, label string) (sharerSessionID, sharerLabel string, matched bool) {
	if s == nil || s.sessionMgr == nil || sess == nil {
		return "", "", false
	}
	room := sfuConferenceRoomKey(sess)
	if room == "" {
		return "", "", false
	}
	now := time.Now()
	var bestRecent *session.Session
	var bestRecentOpenedAt time.Time
	var bestLate *session.Session
	var bestLateOpenedAt time.Time
	otherRoomSessions := 0
	candidates := 0
	var named *session.Session
	namedCount := 0
	for _, other := range s.sessionMgr.ListSessions() {
		if other == nil || other.ID == sess.ID || other.GetState() != session.StateActive {
			continue
		}
		if sfuConferenceRoomKey(other) != room {
			continue
		}
		otherRoomSessions++
		if other.SFUScreenUplink() == nil {
			continue
		}
		if sess.HasSFUScreenFromSharer(other.ID) {
			continue
		}
		candidates++
		_, from, _, _ := other.GetCallInfo()
		if label != "" && label == extractUsernameFromURI(from) {
			named = other
			namedCount++
		}
		openedAt := other.SFUScreenOpenedAt()
		if !openedAt.IsZero() && now.Sub(openedAt) <= sfuScreenCorrelateWindow {
			if bestRecent == nil || openedAt.After(bestRecentOpenedAt) {
				bestRecent = other
				bestRecentOpenedAt = openedAt
			}
		} else {
			if bestLate == nil || (!openedAt.IsZero() && (bestLateOpenedAt.IsZero() || openedAt.Before(bestLateOpenedAt))) {
				bestLate = other
				bestLateOpenedAt = openedAt
			}
		}
	}
	best := bestRecent
	if best == nil && bestLate != nil {
		// Late joiner / rejoiner fallback: once every other participant's camera in the
		// room is already accounted for (primary SFU video + visible sfu-* camera slots),
		// any additional sendonly video m-line belongs to an active screen sharer even if
		// they started sharing longer than sfuScreenCorrelateWindow ago.
		accountedCameras := 0
		if aux := sess.AuxVideo(); aux != nil && aux.IsPrimaryVideo() {
			accountedCameras++
		}
		for _, part := range sess.ListSFUParticipants() {
			if part != nil && !part.Hidden && !strings.HasPrefix(part.StreamID, "sfu-screen-") {
				accountedCameras++
			}
		}
		if accountedCameras >= otherRoomSessions {
			best = bestLate
		}
	}
	if best == nil {
		return "", "", false
	}
	if candidates > 1 {
		if namedCount != 1 {
			return "", "", true
		}
		best = named
	}
	_, from, _, _ := best.GetCallInfo()
	return best.ID, extractUsernameFromURI(from), true
}

func (s *Server) pauseSiblingSFUScreenStreams(sharer *session.Session, reason string) {
	if s == nil || s.sessionMgr == nil || sharer == nil {
		return
	}
	room := sfuConferenceRoomKey(sharer)
	if room == "" {
		return
	}
	for _, other := range s.sessionMgr.ListSessions() {
		if other == nil || other.ID == sharer.ID || other.GetState() != session.StateActive {
			continue
		}
		if sfuConferenceRoomKey(other) != room {
			continue
		}
		if streamID, label, _, paused := other.PauseSFUScreenFromSharer(sharer.ID); paused {
			fmt.Printf("[%s] sfu_screen_sibling_paused sharer=%s streamId=%s reason=%s\n", other.ID, sharer.ID, streamID, reason)
			s.notifySFUParticipantState(other, streamID, label, false, reason)
		}
	}
}

func (s *Server) relaySFUScreenKeyframeToSharer(sharerSessionID string) {
	if s == nil || s.sessionMgr == nil || sharerSessionID == "" {
		return
	}
	var sharer *session.Session
	for _, candidate := range s.sessionMgr.ListSessions() {
		if candidate != nil && candidate.ID == sharerSessionID {
			sharer = candidate
			break
		}
	}
	if sharer == nil || sharer.GetState() != session.StateActive {
		return
	}
	sfuScreen := sharer.SFUScreenUplink()
	if sfuScreen == nil {
		return
	}
	sfuScreen.ReplayCachedIDR("sfu-peer-request")
	// Viewer-side RequestKeyframeFromSIP already rate-limits per viewer once
	// RTP is flowing; force on the sharer uplink so a recent uplink-track-routed
	// or sfu-ready PLI (<1s ago) cannot stall initial decode on viewer attach/reuse.
	sfuScreen.RequestKeyframeFromBrowserForced("sfu-peer-request")
}
