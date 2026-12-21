package sip

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

const (
	switchFeedbackBurstCount    = 2
	switchFeedbackBurstInterval = 250 * time.Millisecond
	sipMessageKeyframeAttempts  = 3
	sipMessageKeyframeInterval  = 400 * time.Millisecond
)

// setupHandlers configures SIP request handlers
func (s *Server) setupHandlers() {
	// Handle INVITE requests (incoming calls)
	s.sipServer.OnInvite(func(req *sip.Request, tx sip.ServerTransaction) {
		s.handleINVITE(req, tx)
	})

	// Handle BYE requests (call termination)
	s.sipServer.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		callID := ""
		if h := req.CallID(); h != nil {
			callID = h.Value()
		}
		log.Printf("[SIP-BYE] OnBye triggered: callID=%s source=%s destination=%s recipient=%s", callID, req.Source(), req.Destination(), req.Recipient.String())
		s.handleBYE(req, tx)
	})

	// Handle CANCEL requests (caller hangs up before call is answered)
	s.sipServer.OnCancel(func(req *sip.Request, tx sip.ServerTransaction) {
		callID := ""
		if h := req.CallID(); h != nil {
			callID = h.Value()
		}
		log.Printf("[SIP-CANCEL] OnCancel triggered: callID=%s source=%s destination=%s recipient=%s", callID, req.Source(), req.Destination(), req.Recipient.String())
		s.handleCANCEL(req, tx)
	})

	// Handle ACK requests
	s.sipServer.OnAck(func(req *sip.Request, tx sip.ServerTransaction) {
		s.handleACK(req, tx)
	})

	// Handle OPTIONS requests (keep-alive / availability check)
	s.sipServer.OnOptions(func(req *sip.Request, tx sip.ServerTransaction) {
		s.handleOPTIONS(req, tx)
	})

	// Handle MESSAGE requests (instant messaging)
	s.sipServer.OnMessage(func(req *sip.Request, tx sip.ServerTransaction) {
		s.handleMESSAGE(req, tx)
	})

	// Handle INFO (picture_fast_update, DTMF). sipgo otherwise logs
	// "SIP request handler not found" and never answers the dialog.
	s.sipServer.OnInfo(func(req *sip.Request, tx sip.ServerTransaction) {
		s.handleINFO(req, tx)
	})

	// Handle UPDATE requests (mid-dialog session refresh / SDP update)
	s.sipServer.OnUpdate(func(req *sip.Request, tx sip.ServerTransaction) {
		s.handleUPDATE(req, tx)
	})

	s.sipServer.OnNotify(func(req *sip.Request, tx sip.ServerTransaction) {
		s.handleNOTIFY(req, tx)
	})

	s.sipServer.OnRefer(func(req *sip.Request, tx sip.ServerTransaction) {
		s.handleREFER(req, tx)
	})

	s.sipServer.OnPrack(func(req *sip.Request, tx sip.ServerTransaction) {
		s.handlePRACK(req, tx)
	})
}

// handleINVITE handles incoming INVITE requests
func (s *Server) handleINVITE(req *sip.Request, tx sip.ServerTransaction) {
	ctx := context.Background()
	// Log incoming INVITE for debugging
	sourceIP := req.Source()
	activeDomain := s.getActiveDomain()
	fmt.Printf("\n📞 [DEBUG] Received INVITE from: %s (activeDomain: %s)\n", sourceIP, activeDomain)

	// Extract Call-ID and caller info
	var callIDValue string
	if callID := req.CallID(); callID != nil {
		callIDValue = callID.Value()
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: "",
		Category:  "sip",
		Name:      "sip_invite_received",
		SIPMethod: string(req.Method),
		SIPCallID: callIDValue,
		Data:      map[string]interface{}{"source": sourceIP},
	})

	if s.logFullSIP {
		s.storePayloadAsync(ctx, &logstore.PayloadRecord{
			SessionID:   "",
			Timestamp:   time.Now(),
			Kind:        "sip_message",
			ContentType: "application/sip",
			BodyText:    req.String(),
		})
	}

	fromURI := ""
	if fromHeader := req.From(); fromHeader != nil {
		fromURI = fromHeader.Address.String()
	}

	toURI := ""
	if toHeader := req.To(); toHeader != nil {
		toURI = toHeader.Address.String()
	}

	fmt.Printf("\n=== Inbound INVITE: bodyBytes=%d ===\n", len(req.Body()))

	// Debug: Print all headers to see if Record-Route is present
	if s.config.DebugSIPInvite {
		fmt.Printf("\n--- All INVITE Headers ---\n")
		fmt.Printf("%s\n", req.String())
		fmt.Printf("-------------------------\n\n")
	}

	// NEW: Check if this incoming call is for a trunk we own
	var isTrunkCall bool
	var trunkOwned bool
	var matchedTrunk *Trunk
	if s.trunkManager != nil {
		match := s.trunkManager.MatchTrunkFromInviteDetailed(req)
		if match.Trunk != nil {
			isTrunkCall = true
			trunkOwned = match.Owned
			matchedTrunk = match.Trunk
			fmt.Printf("📞 INVITE matched trunk ID %d (name: %s, owned: %v, rule=%s, sipUser=%q, localRURI=%v, localTo=%v, origins=%v, candidates=%v, ownedCandidates=%v, eligible=%v, evidence=%q, reason=%s)\n",
				match.Trunk.ID, match.Trunk.Name, match.Owned, match.Rule, match.SIPUser, match.LocalRequestURI, match.LocalToURI, match.Origins, match.CandidateIDs, match.OwnedCandidates, match.EligibleIDs, match.RegistrarEvidence, match.Reason)
			s.logEvent(&logstore.Event{
				Timestamp: time.Now(),
				SessionID: "",
				Category:  "sip",
				Name:      "sip_invite_trunk_match_selected",
				SIPCallID: callIDValue,
				Data: map[string]interface{}{
					"trunkId":            match.Trunk.ID,
					"trunkName":          match.Trunk.Name,
					"matchRule":          match.Rule,
					"sipUser":            match.SIPUser,
					"candidates":         match.CandidateIDs,
					"ownedCandidates":    match.OwnedCandidates,
					"eligibleCandidates": match.EligibleIDs,
					"localRequestURI":    match.LocalRequestURI,
					"localToURI":         match.LocalToURI,
					"origins":            match.Origins,
					"registrarEvidence":  match.RegistrarEvidence,
					"matchReason":        match.Reason,
				},
			})

			if !match.Owned {
				// Trunk exists but not owned by this instance - reject with 404
				fmt.Printf("❌ Trunk not owned by this instance - rejecting INVITE\n")
				res := sip.NewResponseFromRequest(req, 404, "Not Found", nil)
				tx.Respond(res)
				s.logEvent(&logstore.Event{
					Timestamp:     time.Now(),
					SessionID:     "",
					Category:      "sip",
					Name:          "sip_invite_rejected_trunk_not_owned",
					SIPStatusCode: 404,
					SIPCallID:     callIDValue,
					Data: map[string]interface{}{
						"trunkId":            match.Trunk.ID,
						"trunkName":          match.Trunk.Name,
						"matchRule":          match.Rule,
						"sipUser":            match.SIPUser,
						"candidates":         match.CandidateIDs,
						"ownedCandidates":    match.OwnedCandidates,
						"eligibleCandidates": match.EligibleIDs,
						"localRequestURI":    match.LocalRequestURI,
						"localToURI":         match.LocalToURI,
						"origins":            match.Origins,
						"registrarEvidence":  match.RegistrarEvidence,
						"matchReason":        match.Reason,
					},
				})
				return
			}
		} else if match.Ambiguous {
			fmt.Printf("❌ Ambiguous trunk match for INVITE - rejecting (rule=%s sipUser=%q candidates=%v ownedCandidates=%v eligible=%v origins=%v reason=%s)\n",
				match.Rule, match.SIPUser, match.CandidateIDs, match.OwnedCandidates, match.EligibleIDs, match.Origins, match.Reason)
			res := sip.NewResponseFromRequest(req, 503, "Service Unavailable", nil)
			tx.Respond(res)
			s.logEvent(&logstore.Event{
				Timestamp:     time.Now(),
				SessionID:     "",
				Category:      "sip",
				Name:          "sip_invite_rejected_ambiguous_trunk_match",
				SIPStatusCode: 503,
				SIPCallID:     callIDValue,
				Data: map[string]interface{}{
					"matchRule":          match.Rule,
					"sipUser":            match.SIPUser,
					"candidates":         match.CandidateIDs,
					"ownedCandidates":    match.OwnedCandidates,
					"eligibleCandidates": match.EligibleIDs,
					"localRequestURI":    match.LocalRequestURI,
					"localToURI":         match.LocalToURI,
					"origins":            match.Origins,
					"matchReason":        match.Reason,
				},
			})
			return
		} else {
			// No trunk match - this is a SIP public incoming call attempt
			isTrunkCall = false
			fmt.Printf("⚠️ INVITE does not match any trunk - rejecting (rule=%s, sipUser=%q, ownedCandidates=%v, eligible=%v, origins=%v, reason=%s, SIP public incoming not allowed)\n",
				match.Rule, match.SIPUser, match.OwnedCandidates, match.EligibleIDs, match.Origins, match.Reason)
			res := sip.NewResponseFromRequest(req, 403, "Forbidden", nil)
			tx.Respond(res)
			s.logEvent(&logstore.Event{
				Timestamp:     time.Now(),
				SessionID:     "",
				Category:      "sip",
				Name:          "sip_invite_rejected_no_trunk",
				SIPStatusCode: 403,
				SIPCallID:     callIDValue,
				Data: map[string]interface{}{
					"matchRule":          match.Rule,
					"sipUser":            match.SIPUser,
					"ownedCandidates":    match.OwnedCandidates,
					"eligibleCandidates": match.EligibleIDs,
					"localRequestURI":    match.LocalRequestURI,
					"localToURI":         match.LocalToURI,
					"origins":            match.Origins,
					"matchReason":        match.Reason,
				},
			})
			return
		}
	}

	// Try to find existing session by Call-ID (for re-INVITEs or retransmissions)
	var sess *session.Session
	if s.sessionMgr != nil && callIDValue != "" {
		if existingSess, ok := s.sessionMgr.GetSessionBySIPCallID(callIDValue); ok {
			sess = existingSess
			fmt.Printf("📞 Found existing session: %s (re-INVITE/retransmission)\n", sess.ID)

			s.logEvent(&logstore.Event{
				Timestamp: time.Now(),
				SessionID: sess.ID,
				Category:  "sip",
				Name:      "sip_reinvite_received",
				SIPMethod: string(req.Method),
				SIPCallID: callIDValue,
			})

			state := sess.GetState()
			// If session is still in "incoming" state, resend 180 Ringing
			if state == session.StateIncoming {
				// CRITICAL: Update the transaction - old one may have timed out
				sess.UpdateIncomingInviteTransaction(tx, req, req.Body())
				s.registerIncomingCancelHandler(sess, tx)
				if sess.GetSIPAdvertiseIP() == "" {
					sess.SetSIPAdvertiseIP(s.advertiseIPForPeer(req.Source()))
				}
				fmt.Printf("📞 Resending 180 Ringing for session %s\n", sess.ID)
				ringingRes := sip.NewResponseFromRequest(req, 180, "Ringing", nil)
				ringingRes.AppendHeader(&sip.ContactHeader{
					Address: sip.Uri{Host: s.advertiseIPForSession(sess), Port: s.sipPort},
				})
				tx.Respond(ringingRes)
				// Stay in the handler so sipgo does not TerminateGracefully the
				// INVITE transaction before CANCEL/accept/reject.
				s.waitForIncomingInviteTransaction(sess, tx)
				return
			}
			s.respondExistingDialogReINVITE(req, tx, sess, state, callIDValue)
			return // Don't create new session
		}
	}

	if isInDialogRequest(req) {
		res := sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil)
		_ = tx.Respond(res)
		s.logEvent(&logstore.Event{
			Timestamp:     time.Now(),
			SessionID:     "",
			Category:      "sip",
			Name:          "sip_midcall_unknown_dialog",
			SIPMethod:     string(req.Method),
			SIPStatusCode: 481,
			SIPCallID:     callIDValue,
		})
		return
	}

	// NEW: For trunk calls, only proceed if it's a trunk we own
	if isTrunkCall && trunkOwned {
		fmt.Printf("📞 Processing trunk incoming call\n")
	} else if !isTrunkCall {
		// Only reached without a trunk manager (no database): every other
		// non-trunk INVITE was answered above. Answer this one too, or the
		// caller's INVITE transaction just times out.
		fmt.Printf("❌ Incoming call rejected: trunk manager unavailable\n")
		_ = tx.Respond(sip.NewResponseFromRequest(req, 503, "Service Unavailable", nil))
		s.logEvent(&logstore.Event{
			Timestamp:     time.Now(),
			SessionID:     "",
			Category:      "sip",
			Name:          "sip_invite_rejected_no_trunk_manager",
			SIPStatusCode: 503,
			SIPCallID:     callIDValue,
		})
		return
	}

	// NEW: For new incoming calls, create a session and notify browser
	if s.sessionCreator != nil && s.incomingNotifier != nil {
		fmt.Printf("📞 New incoming call - creating session and notifying browser\n")

		// Send 100 Trying
		tryingRes := sip.NewResponseFromRequest(req, 100, "Trying", nil)
		tx.Respond(tryingRes)

		// Create a new lazy session for this incoming call (PeerConnection is
		// allocated on demand when a client actually sends a WebRTC offer).
		var (
			newSess *session.Session
			err     error
		)
		if lazyCreator, ok := s.sessionCreator.(interface {
			CreateIncomingSession(turnConfig config.TURNConfig) (*session.Session, error)
		}); ok {
			newSess, err = lazyCreator.CreateIncomingSession(s.turnConfig)
		} else {
			newSess, err = s.sessionCreator.CreateSessionForIncoming(s.turnConfig)
		}
		if err != nil {
			fmt.Printf("❌ Error creating session for incoming call: %v\n", err)
			res := sip.NewResponseFromRequest(req, 500, "Internal Server Error", nil)
			tx.Respond(res)
			return
		}
		sess = newSess

		// Store incoming call info in session
		sess.SetCallInfo("inbound", fromURI, toURI, callIDValue)
		if matchedTrunk != nil {
			sess.SetSIPAuthContext(
				"trunk",
				"",
				matchedTrunk.ID,
				matchedTrunk.Domain,
				matchedTrunk.Username,
				matchedTrunk.Password,
				matchedTrunk.Port,
			)
		}
		sess.UpdateState(session.StateIncoming)
		s.logEvent(&logstore.Event{
			Timestamp: time.Now(),
			SessionID: sess.ID,
			Category:  "sip",
			Name:      "sip_incoming_session_created",
			SIPCallID: callIDValue,
			State:     string(session.StateIncoming),
			Data:      map[string]interface{}{"from": fromURI, "to": toURI},
		})
		s.logSessionSnapshot(ctx, sess, "")

		// Store SIP transaction, request, and INVITE body for later response
		sess.SetIncomingInvite(tx, req, req.Body(), fromURI, toURI)
		sess.SetSIPAdvertiseIP(s.advertiseIPForPeer(req.Source()))
		sess.SetSIPOfferedVideoCodecs(parseSIPVideoCodecNames(req.Body()))
		sess.SetSIPVideoPacketizationMode(sipVideoPacketizationMode(req.Body()))
		if len(req.Body()) > 0 {
			seedSIPVideoSPSPPSFromSDP(req.Body(), sess, "sip-invite")
		}
		s.registerIncomingCancelHandler(sess, tx)

		// Let the API admission layer decide whether to fan out, push, or
		// immediately reject with 486/480 before we emit 180 Ringing.
		incomingTrunkID := int64(0)
		if matchedTrunk != nil {
			incomingTrunkID = matchedTrunk.ID
		}
		// The WebSocket `from` field is a routing identity, not a presentation
		// label. Passing only the SIP display name (for example "Android
		// Reviewer") prevents browser clients from recovering the caller number
		// needed for incoming-detail lookup and SIP MESSAGE routing.
		s.incomingNotifier.NotifyIncomingCall(sess.ID, fromURI, toURI, incomingTrunkID)
		fmt.Printf("📲 Notified browser about incoming call from: %s\n", fromURI)

		if sess.GetState() != session.StateIncoming {
			fmt.Printf("📲 Incoming admission ended session %s before ringing\n", sess.ID)
			return
		}

		// Send 180 Ringing only after admission accepts the call for ringing.
		ringingRes := sip.NewResponseFromRequest(req, 180, "Ringing", nil)
		ringingRes.AppendHeader(&sip.ContactHeader{
			Address: sip.Uri{Host: s.advertiseIPForSession(sess), Port: s.sipPort},
		})
		tx.Respond(ringingRes)
		fmt.Printf("✅ Sent 100 Trying + 180 Ringing for session %s\n", sess.ID)
		s.logEvent(&logstore.Event{
			Timestamp:     time.Now(),
			SessionID:     sess.ID,
			Category:      "sip",
			Name:          "sip_ringing_sent",
			SIPStatusCode: 180,
			SIPCallID:     callIDValue,
		})

		// sipgo calls TerminateGracefully() when this handler returns. On TCP
		// that immediately deletes the INVITE server transaction, so a later
		// CANCEL cannot match and the agent never receives WS `cancel`.
		s.waitForIncomingInviteTransaction(sess, tx)
		return
	}

	// If no session creator or notifier configured, reject the call
	// (sess is guaranteed to be nil here since we didn't create one)
	fmt.Printf("❌ Cannot handle incoming call - no session creator/notifier configured\n")
	res := sip.NewResponseFromRequest(req, 503, "Service Unavailable", nil)
	tx.Respond(res)
	s.logEvent(&logstore.Event{
		Timestamp:     time.Now(),
		SessionID:     "",
		Category:      "sip",
		Name:          "sip_invite_rejected_no_handler",
		SIPStatusCode: 503,
		SIPCallID:     callIDValue,
	})
}

func isInDialogRequest(req *sip.Request) bool {
	if req == nil {
		return false
	}
	fromHasTag := false
	toHasTag := false
	if h := req.From(); h != nil {
		fromHasTag = strings.Contains(strings.ToLower(h.Value()), "tag=")
	}
	if h := req.To(); h != nil {
		toHasTag = strings.Contains(strings.ToLower(h.Value()), "tag=")
	}
	return fromHasTag && toHasTag
}

func (s *Server) notifyRemoteHoldChange(sess *session.Session, offer []byte) {
	held := session.IsRemoteHoldOffer(string(offer))
	if !sess.SetRemoteHeld(held) {
		return
	}
	if notifier, ok := s.midCallNotifier.(RemoteHoldNotifier); ok {
		notifier.NotifyRemoteHold(sess.ID, held)
	}
}

// respondExistingDialogReINVITE answers an INVITE for a session that is past
// the incoming stage. Every such INVITE gets a final response: a re-INVITE
// left unanswered makes Asterisk time out with 408 and tear the call down.
//   - active or reconnecting (client network drop): handle as mid-call
//     re-INVITE (hold/resume, media change)
//   - ended: 481, the dialog is gone
//   - outbound connecting/ringing (no dialog yet): 491 so the peer retries
func (s *Server) respondExistingDialogReINVITE(req *sip.Request, tx sip.ServerTransaction, sess *session.Session, state session.SessionState, callIDValue string) {
	switch state {
	case session.StateActive, session.StateReconnecting:
		s.handleActiveReINVITE(req, tx, sess, callIDValue)
		return
	case session.StateEnded:
		_ = tx.Respond(sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil))
	default:
		_ = tx.Respond(sip.NewResponseFromRequest(req, 491, "Request Pending", nil))
	}
	fmt.Printf("[%s] sip_reinvite rejected state=%s\n", sess.ID, state)
}

func (s *Server) handleActiveReINVITE(req *sip.Request, tx sip.ServerTransaction, sess *session.Session, callIDValue string) {
	tryingRes := sip.NewResponseFromRequest(req, 100, "Trying", nil)
	_ = tx.Respond(tryingRes)

	started, ok := sess.TryBeginMidCallRenegotiation(session.MidCallRenegotiationRequest{
		Source:    "sip_reinvite",
		Method:    string(sip.INVITE),
		OfferSDP:  string(req.Body()),
		StartedAt: time.Now(),
	})
	if !ok {
		res := sip.NewResponseFromRequest(req, 491, "Request Pending", nil)
		_ = tx.Respond(res)
		return
	}
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "sip_midcall_renegotiation_started",
		SIPMethod: string(req.Method),
		SIPCallID: callIDValue,
		Data: map[string]interface{}{
			"renegotiationId": started.ID,
			"source":          started.Source,
		},
	})

	validation := session.ValidateMidCallSDP(string(req.Body()))
	if !validation.Accept {
		_ = sess.FailMidCallRenegotiation(started.ID, validation.StatusCode, validation.Reason)
		res := sip.NewResponseFromRequest(req, validation.StatusCode, sipReasonForStatus(validation.StatusCode), nil)
		_ = tx.Respond(res)
		s.logEvent(&logstore.Event{
			Timestamp:     time.Now(),
			SessionID:     sess.ID,
			Category:      "sip",
			Name:          "sip_midcall_renegotiation_failed",
			SIPMethod:     string(req.Method),
			SIPStatusCode: validation.StatusCode,
			SIPCallID:     callIDValue,
			Data: map[string]interface{}{
				"renegotiationId": started.ID,
				"reason":          validation.Reason,
				"latencyMs":       time.Since(started.StartedAt).Milliseconds(),
			},
		})
		return
	}

	previousMediaState := sess.GetMidCallMediaState()
	requiresClientRenegotiation := validation.RequiresClientRenegotiation || (!previousMediaState.HasActiveVideo && validation.HasActiveVideo)

	sess.ApplyMidCallSDPValidation(validation)
	s.updateAsteriskEndpointsFromMidCallOffer(req.Body(), sess)
	s.notifyRemoteHoldChange(sess, req.Body())
	// Only an active call is re-announced as active. While the client is
	// reconnecting this would flip the SDK from RECONNECTING to IN_CALL with
	// media still down.
	if s.stateNotifier != nil && sess.GetState() == session.StateActive {
		s.stateNotifier.NotifySessionState(sess.ID, session.StateActive)
	}
	if requiresClientRenegotiation && s.midCallNotifier != nil {
		s.midCallNotifier.NotifyMidCallRenegotiation(sess.ID, started, validation)
	}
	rtpPort := sess.RTPPort
	if rtpPort <= 0 {
		rtpPort = 4000
	}
	if sess.GetSIPAdvertiseIP() == "" {
		sess.SetSIPAdvertiseIP(s.advertiseIPForPeer(req.Source()))
	}
	answerSDP := sess.SIPAnswerSDP()
	if len(answerSDP) == 0 {
		answerSDP = s.createSDPAnswerForInvite(rtpPort, sess, req.Body())
		sess.RememberSIPAnswer(answerSDP)
	}
	// Mirror the re-INVITE's m-lines: same count and order, port 0 for the
	// ones the gateway does not use (a second m=video, unknown media).
	// A second m=video from the far end (its shared screen) is accepted only
	// when this offer needs no other client renegotiation.
	answerSDP, auxOpened, sfuOffered := s.answerSDPForInboundOfferDetailed(sess, answerSDP, req.Body(), !requiresClientRenegotiation)
	answerSDP, sdpChanged := finalizeInboundAnswerSDP(sess, answerSDP)
	sdpStatus := "unchanged"
	if sdpChanged {
		sdpStatus = "updated"
	}
	fmt.Printf("[%s] sip_reinvite answered sdp=%s bytes=%d mlines=%d\n", sess.ID, sdpStatus, len(answerSDP), len(sess.SIPMediaLayout()))
	res := sip.NewResponseFromRequest(req, 200, "OK", answerSDP)
	res.AppendHeader(&sip.ContactHeader{
		Address: s.sessionContactURI(sess, req),
	})
	res.AppendHeader(&contentTypeHeaderSDPCall)
	if err := tx.Respond(res); err != nil {
		fmt.Printf("[%s] sip_reinvite 200 OK respond error: %v\n", sess.ID, err)
		_ = sess.FailMidCallRenegotiation(started.ID, 500, err.Error())
		return
	}
	sess.HandleSIPReinviteKeyframe(time.Now())
	if !requiresClientRenegotiation {
		_ = sess.CompleteMidCallRenegotiation(started.ID, string(answerSDP))
	}
	if auxOpened {
		s.startAuxVideoClientRenegotiation(sess)
	}
	for _, item := range sfuOffered {
		s.notifySFUParticipantOffered(sess, item.streamID, item.label)
	}
	s.logEvent(&logstore.Event{
		Timestamp:     time.Now(),
		SessionID:     sess.ID,
		Category:      "sip",
		Name:          "sip_midcall_renegotiation_completed",
		SIPMethod:     string(req.Method),
		SIPStatusCode: 200,
		SIPCallID:     callIDValue,
		Data: map[string]interface{}{
			"renegotiationId": started.ID,
			"audioDirection":  validation.Audio.Direction,
			"videoDirection":  validation.Video.Direction,
			"hasActiveVideo":  validation.HasActiveVideo,
			"latencyMs":       time.Since(started.StartedAt).Milliseconds(),
		},
	})
}

func (s *Server) sessionContactURI(sess *session.Session, req *sip.Request) sip.Uri {
	uri := sip.Uri{
		Host: s.advertiseIPForSession(sess),
		Port: s.sipPort,
	}
	if sess != nil {
		_, _, _, _, sipUsername, _, _ := sess.GetSIPAuthContext()
		dir, from, to, _ := sess.GetCallInfo()
		user := strings.TrimSpace(sipUsername)
		if user == "" {
			if strings.EqualFold(strings.TrimSpace(dir), "inbound") {
				user = extractUsernameFromURI(to)
			} else {
				user = extractUsernameFromURI(from)
			}
		}
		if user != "" {
			uri.User = user
		}
	}
	transportLower := ""
	if req != nil {
		if t := strings.ToLower(strings.TrimSpace(req.Transport())); t == "tcp" || t == "tls" {
			transportLower = t
		}
	}
	if transportLower == "" && sess != nil {
		if _, lower := s.dialogTransport(sess); lower == "tcp" || lower == "tls" {
			// Only infer TCP/TLS from dialogTransport when req wasn't explicitly UDP, or for outbound calls where a proxy may have converted hop transport without ;transport=tcp on the 200 Contact.
			dir, _, _, _ := sess.GetCallInfo()
			if req == nil || strings.EqualFold(strings.TrimSpace(dir), "outbound") || strings.TrimSpace(req.Transport()) == "" {
				transportLower = lower
			}
		}
	}
	if transportLower == "tcp" || transportLower == "tls" {
		params := sip.NewParams()
		params.Add("transport", transportLower)
		uri.UriParams = params
	}
	return uri
}

func (s *Server) handleUPDATE(req *sip.Request, tx sip.ServerTransaction) {
	if requestHeaderContains(req, "Require", "100rel") {
		res := sip.NewResponseFromRequest(req, 420, "Bad Extension", nil)
		res.AppendHeader(sip.NewHeader("Unsupported", "100rel"))
		_ = tx.Respond(res)
		return
	}
	if len(req.GetHeaders("Session-Expires")) > 0 {
		res := sip.NewResponseFromRequest(req, 501, "Session Timer Not Implemented", nil)
		_ = tx.Respond(res)
		return
	}

	callIDValue := ""
	if callID := req.CallID(); callID != nil {
		callIDValue = callID.Value()
	}
	if s.sessionMgr == nil || callIDValue == "" {
		res := sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil)
		_ = tx.Respond(res)
		return
	}
	sess, ok := s.sessionMgr.GetSessionBySIPCallID(callIDValue)
	if !ok || sess == nil {
		res := sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil)
		_ = tx.Respond(res)
		return
	}
	if len(req.Body()) == 0 {
		res := sip.NewResponseFromRequest(req, 200, "OK", nil)
		_ = tx.Respond(res)
		return
	}

	started, ok := sess.TryBeginMidCallRenegotiation(session.MidCallRenegotiationRequest{
		Source:    "sip_update",
		Method:    string(sip.UPDATE),
		OfferSDP:  string(req.Body()),
		StartedAt: time.Now(),
	})
	if !ok {
		res := sip.NewResponseFromRequest(req, 491, "Request Pending", nil)
		_ = tx.Respond(res)
		return
	}
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "sip_midcall_renegotiation_started",
		SIPMethod: string(req.Method),
		SIPCallID: callIDValue,
		Data: map[string]interface{}{
			"renegotiationId": started.ID,
			"source":          started.Source,
		},
	})

	validation := session.ValidateMidCallSDP(string(req.Body()))
	if !validation.Accept {
		_ = sess.FailMidCallRenegotiation(started.ID, validation.StatusCode, validation.Reason)
		res := sip.NewResponseFromRequest(req, validation.StatusCode, sipReasonForStatus(validation.StatusCode), nil)
		_ = tx.Respond(res)
		s.logEvent(&logstore.Event{
			Timestamp:     time.Now(),
			SessionID:     sess.ID,
			Category:      "sip",
			Name:          "sip_midcall_renegotiation_failed",
			SIPMethod:     string(req.Method),
			SIPStatusCode: validation.StatusCode,
			SIPCallID:     callIDValue,
			Data: map[string]interface{}{
				"renegotiationId": started.ID,
				"reason":          validation.Reason,
				"latencyMs":       time.Since(started.StartedAt).Milliseconds(),
			},
		})
		return
	}

	previousMediaState := sess.GetMidCallMediaState()
	requiresClientRenegotiation := validation.RequiresClientRenegotiation || (!previousMediaState.HasActiveVideo && validation.HasActiveVideo)
	sess.ApplyMidCallSDPValidation(validation)
	s.updateAsteriskEndpointsFromMidCallOffer(req.Body(), sess)
	s.notifyRemoteHoldChange(sess, req.Body())
	// Only an active call is re-announced as active. While the client is
	// reconnecting this would flip the SDK from RECONNECTING to IN_CALL with
	// media still down.
	if s.stateNotifier != nil && sess.GetState() == session.StateActive {
		s.stateNotifier.NotifySessionState(sess.ID, session.StateActive)
	}
	if requiresClientRenegotiation && s.midCallNotifier != nil {
		s.midCallNotifier.NotifyMidCallRenegotiation(sess.ID, started, validation)
	}

	rtpPort := sess.RTPPort
	if rtpPort <= 0 {
		rtpPort = 4000
	}
	if sess.GetSIPAdvertiseIP() == "" {
		sess.SetSIPAdvertiseIP(s.advertiseIPForPeer(req.Source()))
	}
	answerSDP := s.createSDPAnswerForInvite(rtpPort, sess, req.Body())
	answerSDP, auxOpened, sfuOffered := s.answerSDPForInboundOfferDetailed(sess, answerSDP, req.Body(), !requiresClientRenegotiation)
	answerSDP, _ = finalizeInboundAnswerSDP(sess, answerSDP)
	res := sip.NewResponseFromRequest(req, 200, "OK", answerSDP)
	res.AppendHeader(&contentTypeHeaderSDPCall)
	if err := tx.Respond(res); err != nil {
		_ = sess.FailMidCallRenegotiation(started.ID, 500, err.Error())
		return
	}
	if !requiresClientRenegotiation {
		_ = sess.CompleteMidCallRenegotiation(started.ID, string(answerSDP))
	}
	if auxOpened {
		s.startAuxVideoClientRenegotiation(sess)
	}
	for _, item := range sfuOffered {
		s.notifySFUParticipantOffered(sess, item.streamID, item.label)
	}
	s.logEvent(&logstore.Event{
		Timestamp:     time.Now(),
		SessionID:     sess.ID,
		Category:      "sip",
		Name:          "sip_midcall_renegotiation_completed",
		SIPMethod:     string(req.Method),
		SIPStatusCode: 200,
		SIPCallID:     callIDValue,
		Data: map[string]interface{}{
			"renegotiationId":             started.ID,
			"audioDirection":              validation.Audio.Direction,
			"videoDirection":              validation.Video.Direction,
			"hasActiveVideo":              validation.HasActiveVideo,
			"requiresClientRenegotiation": requiresClientRenegotiation,
			"latencyMs":                   time.Since(started.StartedAt).Milliseconds(),
		},
	})
}

func (s *Server) handleREFER(req *sip.Request, tx sip.ServerTransaction) {
	res := sip.NewResponseFromRequest(req, 501, "Not Implemented", nil)
	_ = tx.Respond(res)
}

func (s *Server) handlePRACK(req *sip.Request, tx sip.ServerTransaction) {
	res := sip.NewResponseFromRequest(req, 420, "Bad Extension", nil)
	res.AppendHeader(sip.NewHeader("Unsupported", "100rel"))
	_ = tx.Respond(res)
}

func requestHeaderContains(req *sip.Request, name, token string) bool {
	token = strings.ToLower(strings.TrimSpace(token))
	for _, h := range req.GetHeaders(name) {
		for _, part := range strings.Split(h.Value(), ",") {
			if strings.ToLower(strings.TrimSpace(part)) == token {
				return true
			}
		}
	}
	return false
}

func sipReasonForStatus(statusCode int) string {
	switch statusCode {
	case 415:
		return "Unsupported Media Type"
	case 481:
		return "Call/Transaction Does Not Exist"
	case 488:
		return "Not Acceptable Here"
	case 491:
		return "Request Pending"
	case 501:
		return "Not Implemented"
	default:
		return "Error"
	}
}

// handleBYE handles BYE requests (call termination)
func (s *Server) handleBYE(req *sip.Request, tx sip.ServerTransaction) {
	ctx := context.Background()
	log.Printf("[SIP-BYE] handleBYE start: method=%s", req.Method)
	fmt.Printf("\n=== Received BYE Request ===\n")
	if s.config.DebugSIPInvite {
		fmt.Printf("From: %s\n", req.From().Value())
		fmt.Printf("To: %s\n", req.To().Value())
	}

	var callIDValue string
	if callID := req.CallID(); callID != nil {
		callIDValue = callID.Value()
		if s.config.DebugSIPInvite {
			fmt.Printf("Call-ID: %s\n", callIDValue)
		}
	}

	if cseq := req.CSeq(); cseq != nil {
		fmt.Printf("CSeq: %s\n", cseq.Value())
	}
	fmt.Printf("Method: %s\n", req.Method)
	if s.config.DebugSIPInvite {
		fmt.Printf("Request-URI: %s\n", req.Recipient.String())
	}

	// Log Via headers (critical for response routing)
	if s.config.DebugSIPInvite {
		fmt.Printf("\nVia Headers:\n")
		for i, via := range req.GetHeaders("Via") {
			fmt.Printf("  Via[%d]: %s\n", i, via.Value())
		}
		if req.Source() != "" {
			fmt.Printf("Request Source: %s\n", req.Source())
		}
		if req.Destination() != "" {
			fmt.Printf("Request Destination: %s\n", req.Destination())
		}
	}

	// Find session by Call-ID
	var sess *session.Session
	if s.sessionMgr != nil && callIDValue != "" {
		if foundSess, ok := s.sessionMgr.GetSessionBySIPCallID(callIDValue); ok {
			sess = foundSess
			fmt.Printf("✅ Found session: %s\n", sess.ID)
		} else {
			fmt.Printf("⚠️  Session not found for supplied Call-ID\n")
		}
	}

	byeSessionID := ""
	if sess != nil {
		byeSessionID = sess.ID
	}

	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	fmt.Printf("\n=== Sending BYE Response ===\n")
	fmt.Printf("Status: 200 OK\n")
	if err := tx.Respond(res); err != nil {
		fmt.Printf("❌ ERROR responding to BYE: %v\n", err)
	} else {
		fmt.Printf("✅ BYE 200 OK sent via ServerTransaction\n")
	}

	if sess != nil {
		sess.UpdateState(session.StateEnded)
		s.notifySessionStateChange(sess, session.StateEnded)
		fmt.Printf("✅ State change notification sent to client\n")
	}

	byeEvent := &logstore.Event{
		Timestamp:     time.Now(),
		SessionID:     byeSessionID,
		Category:      "sip",
		Name:          "sip_bye_received",
		SIPMethod:     string(req.Method),
		SIPCallID:     callIDValue,
		SIPStatusCode: 200,
	}
	if s.logFullSIP {
		s.storePayloadAndLogEvent(ctx, &logstore.PayloadRecord{
			SessionID:   byeSessionID,
			Timestamp:   time.Now(),
			Kind:        "sip_message",
			ContentType: "application/sip",
			BodyText:    req.String(),
		}, byeEvent)
	} else {
		s.logEvent(byeEvent)
	}

	if sess != nil {
		fmt.Printf("🔔 Cleaning up session %s after remote BYE\n", sess.ID)
		if s.publicRegistry != nil {
			if accountKey := sess.TakePublicAccountKeyForRelease(); accountKey != "" {
				s.publicRegistry.DecrementRefCount(accountKey)
			}
		}
		sess.CloseMediaTransports()
		session.ClosePeerConnectionAsync(sess.DetachPeerConnection(), sess.ID)
		if s.sessionMgr != nil {
			s.sessionMgr.DeleteSession(sess.ID)
			fmt.Printf("✅ Session cleaned up\n")
		}
		s.logSessionSnapshot(ctx, sess, "sip_bye_received")
	}

	fmt.Printf("============================\n\n")
}

// handleCANCEL handles CANCEL requests (caller terminated before answer)
func (s *Server) handleCANCEL(req *sip.Request, tx sip.ServerTransaction) {
	log.Printf("[SIP-CANCEL] handleCANCEL start: method=%s source=%s destination=%s recipient=%s", req.Method, req.Source(), req.Destination(), req.Recipient.String())

	callIDValue := ""
	if callID := req.CallID(); callID != nil {
		callIDValue = callID.Value()
	}

	var sess *session.Session
	if s.sessionMgr != nil && callIDValue != "" {
		if found, ok := s.sessionMgr.GetSessionBySIPCallID(callIDValue); ok {
			sess = found
		}
	}

	if sess == nil {
		// sipgo only delivers CANCEL here when it could not match an INVITE
		// server transaction (TCP TerminateGracefully, Via-branch mismatch).
		res := sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil)
		if err := tx.Respond(res); err != nil {
			log.Printf("[SIP-CANCEL] respond error: callID=%s err=%v", callIDValue, err)
		} else {
			log.Printf("[SIP-CANCEL] 481 sent for unmatched CANCEL: callID=%s", callIDValue)
		}
		return
	}

	// RFC 3261 9.2: a matching pending/established request exists → 200 to CANCEL.
	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	if err := tx.Respond(res); err != nil {
		log.Printf("[SIP-CANCEL] 200 respond error: session=%s callID=%s err=%v", sess.ID, callIDValue, err)
	} else {
		log.Printf("[SIP-CANCEL] 200 sent for Call-ID matched CANCEL: session=%s callID=%s state=%s", sess.ID, callIDValue, sess.GetState())
	}

	s.applyIncomingCallerCancel(sess, req, "callid-fallback", true)
}

func (s *Server) registerIncomingCancelHandler(sess *session.Session, tx sip.ServerTransaction) {
	if sess == nil || tx == nil {
		return
	}
	tx.OnCancel(func(cancelReq *sip.Request) {
		callIDValue := ""
		if callID := cancelReq.CallID(); callID != nil {
			callIDValue = callID.Value()
		}
		log.Printf("[SIP-CANCEL] matched INVITE transaction canceled: session=%s callID=%s", sess.ID, callIDValue)
		// sipgo already sent 200 to CANCEL and 487 to INVITE on this path.
		s.applyIncomingCallerCancel(sess, cancelReq, "invite-tx", false)
	})
}

func (s *Server) applyIncomingCallerCancel(sess *session.Session, cancelReq *sip.Request, source string, terminateInvite bool) {
	if sess == nil {
		return
	}

	callIDValue := ""
	if cancelReq != nil {
		if callID := cancelReq.CallID(); callID != nil {
			callIDValue = callID.Value()
		}
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "sip",
		Name:      "sip_cancel_received",
		SIPMethod: string(sip.CANCEL),
		SIPCallID: callIDValue,
		Data:      map[string]interface{}{"source": source},
	})

	if sess.GetState() != session.StateIncoming {
		log.Printf("[SIP-CANCEL] cancel ignored for non-incoming session=%s state=%s source=%s", sess.ID, sess.GetState(), source)
		return
	}
	if !sess.TryBeginIncomingTerminalAction("caller_cancel") {
		log.Printf("[SIP-CANCEL] cancel ignored; terminal action already claimed: session=%s winner=%s source=%s", sess.ID, sess.GetTerminalAction(), source)
		return
	}

	if terminateInvite {
		s.tryRespondInviteTerminated(sess)
	}

	if s.publicRegistry != nil {
		if accountKey := sess.TakePublicAccountKeyForRelease(); accountKey != "" {
			s.publicRegistry.DecrementRefCount(accountKey)
		}
	}
	authMode, _, trunkID, _, _, _, _ := sess.GetSIPAuthContext()
	if authMode == "trunk" && trunkID > 0 && s.incomingNotifier != nil {
		s.incomingNotifier.NotifyIncomingCancel(sess.ID, trunkID, "caller_cancelled")
	}
	sess.UpdateState(session.StateEnded)
	s.notifySessionStateChange(sess, session.StateEnded)
	s.logSessionSnapshot(context.Background(), sess, "sip_cancel_received")
	if s.sessionMgr != nil {
		s.sessionMgr.DeleteSession(sess.ID)
	}
	log.Printf("[SIP-CANCEL] session ended and cleaned up: session=%s source=%s", sess.ID, source)
}

func (s *Server) tryRespondInviteTerminated(sess *session.Session) {
	if sess == nil {
		return
	}
	storedTx, storedReq, _, _, _ := sess.GetIncomingInvite()
	req, _ := storedReq.(*sip.Request)
	if req == nil {
		return
	}
	res := sip.NewResponseFromRequest(req, 487, "Request Terminated", nil)
	if tx, ok := storedTx.(sip.ServerTransaction); ok && tx != nil {
		if err := tx.Respond(res); err == nil {
			log.Printf("[SIP-CANCEL] 487 sent on stored INVITE tx: session=%s", sess.ID)
			return
		} else {
			log.Printf("[SIP-CANCEL] 487 via stored INVITE tx failed: session=%s err=%v", sess.ID, err)
		}
	}
	if s.sipServer != nil {
		if err := s.sipServer.WriteResponse(res); err != nil {
			log.Printf("[SIP-CANCEL] 487 stateless write failed: session=%s err=%v", sess.ID, err)
		} else {
			log.Printf("[SIP-CANCEL] 487 sent stateless for canceled INVITE: session=%s", sess.ID)
		}
	}
}

func (s *Server) waitForIncomingInviteTransaction(sess *session.Session, tx sip.ServerTransaction) {
	if tx == nil {
		return
	}
	sessionID := ""
	var sessionDone <-chan struct{}
	if sess != nil {
		sessionID = sess.ID
		sessionDone = sess.Done()
	}
	log.Printf("[SIP-INVITE] waiting for INVITE transaction to complete: session=%s", sessionID)
	if sessionDone == nil {
		<-tx.Done()
		log.Printf("[SIP-INVITE] INVITE transaction done: session=%s", sessionID)
		return
	}
	select {
	case <-tx.Done():
		log.Printf("[SIP-INVITE] INVITE transaction done: session=%s", sessionID)
	case <-sessionDone:
		log.Printf("[SIP-INVITE] incoming session ended while INVITE still pending: session=%s", sessionID)
	}
}

// handleACK handles ACK requests
func (s *Server) handleACK(req *sip.Request, _ sip.ServerTransaction) {
	ctx := context.Background()
	// ACK confirms the INVITE transaction is complete
	fmt.Printf("Received ACK from: %s\n", req.From().Value())

	// Extract Call-ID to find the session
	var callIDValue string
	if callID := req.CallID(); callID != nil {
		callIDValue = callID.Value()
	}

	// Find session by Call-ID and set dialog state if not already set
	if s.sessionMgr != nil && callIDValue != "" {
		if sess, ok := s.sessionMgr.GetSessionBySIPCallID(callIDValue); ok {
			s.logEvent(&logstore.Event{
				Timestamp: time.Now(),
				SessionID: sess.ID,
				Category:  "sip",
				Name:      "sip_ack_received",
				SIPMethod: string(req.Method),
				SIPCallID: callIDValue,
			})
			// Only set if dialog state is empty (wasn't set by AcceptCall due to transaction error)
			if !sess.HasDialogState() {
				fmt.Printf("📞 [%s] Setting dialog state from ACK (fallback)\n", sess.ID)

				// Extract tags AND URIs from ACK
				fromTag := ""
				remotePartyURI := ""
				if fromHeader := req.From(); fromHeader != nil {
					if fromHeader.Params != nil {
						if tag, ok := fromHeader.Params.Get("tag"); ok {
							fromTag = tag
						}
					}
					remotePartyURI = fromHeader.Address.String()
					fmt.Printf("📞 [%s] ACK From (remote party): %s\n", sess.ID, remotePartyURI)
				}

				toTag := ""
				localPartyURI := ""
				if toHeader := req.To(); toHeader != nil {
					if toHeader.Params != nil {
						if tag, ok := toHeader.Params.Get("tag"); ok {
							toTag = tag
						}
					}
					localPartyURI = toHeader.Address.String()
					fmt.Printf("📞 [%s] ACK To (local party): %s\n", sess.ID, localPartyURI)
				}

				remoteContact := ""
				if contactHeaders := req.GetHeaders("Contact"); len(contactHeaders) > 0 {
					remoteContact = contactHeaders[0].Value()
				}

				// Extract Record-Route from original INVITE and convert to Route set
				routeSet := make([]string, 0)

				// Get original INVITE request from session
				if inviteReq, ok := sess.GetIncomingInviteRequest().(*sip.Request); ok && inviteReq != nil {
					recordRoutes := inviteReq.GetHeaders("Record-Route")
					fmt.Printf("📞 [%s] Original INVITE Record-Route headers: %d found\n", sess.ID, len(recordRoutes))

					// Reverse Record-Route to create Route set (UAS perspective)
					for i := len(recordRoutes) - 1; i >= 0; i-- {
						routeSet = append(routeSet, recordRoutes[i].Value())
						fmt.Printf("📞 [%s] RouteSet[%d]: %s\n", sess.ID, len(routeSet)-1, recordRoutes[i].Value())
					}
				} else {
					fmt.Printf("📞 [%s] ⚠️ No stored INVITE request to extract Record-Route\n", sess.ID)
				}

				// For incoming calls: we are callee, so swap tags
				dialogDomain, dialogPort := s.resolveDialogDomainPort(sess)
				sess.SetSIPDialogState(toTag, fromTag, remoteContact, dialogDomain, dialogPort, 1, routeSet)
				sess.UpdateState(session.StateActive)
				s.notifySessionStateChange(sess, session.StateActive)
				s.logDialogSnapshot(ctx, sess)
				s.logSessionSnapshot(ctx, sess, "")

				// CRITICAL: Update From/To with actual URIs from ACK
				sess.UpdateFromTo(remotePartyURI, localPartyURI)

				if s.config.DebugSIPInvite {
					fmt.Printf("✅ [%s] Dialog state set from ACK (debug) - FromTag: %s, ToTag: %s, Contact: %s\n", sess.ID, toTag, fromTag, remoteContact)
				} else {
					fmt.Printf("✅ [%s] Dialog state set from ACK\n", sess.ID)
				}
			}
		}
	}
}

// handleOPTIONS handles OPTIONS requests (keep-alive / availability check)
func (s *Server) handleOPTIONS(req *sip.Request, tx sip.ServerTransaction) {
	ctx := context.Background()
	// Respond with 200 OK for OPTIONS (availability check)
	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	res.AppendHeader(sip.NewHeader("Allow", sipAllowHeaderValue()))
	res.AppendHeader(sip.NewHeader("Supported", sipSupportedHeaderValue()))
	res.AppendHeader(sip.NewHeader("Accept", "application/sdp, text/plain"))

	if err := tx.Respond(res); err != nil {
		fmt.Printf("ERROR responding to OPTIONS: %v\n", err)
	}

	var callIDValue string
	if callID := req.CallID(); callID != nil {
		callIDValue = callID.Value()
	}
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: "",
		Category:  "sip",
		Name:      "sip_options_received",
		SIPMethod: string(req.Method),
		SIPCallID: callIDValue,
	})

	if s.logFullSIP {
		s.storePayloadAsync(ctx, &logstore.PayloadRecord{
			SessionID:   "",
			Timestamp:   time.Now(),
			Kind:        "sip_message",
			ContentType: "application/sip",
			BodyText:    req.String(),
		})
	}
}

// handleMESSAGE handles SIP MESSAGE requests (instant messaging)
func (s *Server) handleMESSAGE(req *sip.Request, tx sip.ServerTransaction) {
	ctx := context.Background()
	// Extract From
	fromURI := ""
	fromDisplayName := ""
	if fromHeader := req.From(); fromHeader != nil {
		fromURI = fromHeader.Address.String()
		fromDisplayName = fromHeader.DisplayName
	}

	// Extract To
	toURI := ""
	if toHeader := req.To(); toHeader != nil {
		toURI = toHeader.Address.String()
	}

	// Extract Content-Type
	contentType := "text/plain"
	if ctHeaders := req.GetHeaders("Content-Type"); len(ctHeaders) > 0 {
		contentType = ctHeaders[0].Value()
	}

	// Extract message body
	body := string(req.Body())

	var callIDValue string
	if callID := req.CallID(); callID != nil {
		callIDValue = callID.Value()
	}

	s.storePayloadAndLogEvent(ctx, &logstore.PayloadRecord{
		SessionID:   "",
		Timestamp:   time.Now(),
		Kind:        "sip_message",
		ContentType: contentType,
		BodyText:    body,
	}, &logstore.Event{
		Timestamp: time.Now(),
		SessionID: "",
		Category:  "sip",
		Name:      "sip_message_received",
		SIPMethod: string(req.Method),
		SIPCallID: callIDValue,
		Data:      map[string]interface{}{"from": fromURI, "to": toURI},
	})

	if s.logFullSIP {
		s.storePayloadAsync(ctx, &logstore.PayloadRecord{
			SessionID:   "",
			Timestamp:   time.Now(),
			Kind:        "sip_message_full",
			ContentType: "application/sip",
			BodyText:    req.String(),
		})
	}

	// Handle @switch: message - trigger PLI after delay
	if strings.HasPrefix(body, "@switch") {
		fmt.Printf("🔀 Found @switch: message: %s, handling PLI Keyframe...\n", body)
		go s.handleSwitchMessage(body, toURI)
	}

	// Handle @fir or @pli message - trigger keyframe request
	if strings.HasPrefix(body, "@fir") || strings.HasPrefix(body, "@pli") {
		fmt.Printf("🔀 Found keyframe message: %s, handling keyframe request...\n", body)
		go s.handleKeyframeMessage(body, toURI)
	}

	// A far-end report about a shared screen is gateway control, not chat.
	if strings.HasPrefix(body, screenStreamMessagePrefix) {
		if err := tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil)); err != nil {
			fmt.Printf("ERROR responding to MESSAGE: %v\n", err)
		}
		go s.handleScreenStreamMessage(body, callIDValue, toURI)
		return
	}

	// Determine caller display name
	caller := fromDisplayName
	if caller == "" {
		caller = fromURI
	}

	// Debug logging (controlled by DEBUG_SIP_MESSAGE env)
	if s.config.DebugSIPMessage {
		fmt.Printf("\n=== 💬 Received SIP MESSAGE ===\n")
		fmt.Printf("From: %s (%s)\n", fromURI, fromDisplayName)
		fmt.Printf("To: %s\n", toURI)
		fmt.Printf("Content-Type: %s\n", contentType)
		fmt.Printf("Content-Length: %d\n", len(body))
		fmt.Printf("Body: %s\n", body)
		fmt.Printf("--- Full Request ---\n")
		fmt.Printf("%s\n", req.String())
		fmt.Printf("================================\n\n")
	} else {
		// Minimal log when debug is off
		fmt.Printf("💬 MESSAGE received (%d bytes)\n", len(body))
	}

	// Send 200 OK response
	okRes := sip.NewResponseFromRequest(req, 200, "OK", nil)
	if err := tx.Respond(okRes); err != nil {
		fmt.Printf("ERROR responding to MESSAGE: %v\n", err)
	}

	// Notify WebSocket clients. Prefer the dialog Call-ID so in-dialog
	// MESSAGE from Linphone/Asterisk lands on the public VRI session.
	if s.messageNotifier != nil {
		s.messageNotifier.NotifySIPMessageOnDialog(callIDValue, toURI, caller, body, contentType)
	}
}

// parseSwitchMessage parses @switch:queueNumber|agentUsername format
// Returns queueNumber and agentUsername
func parseSwitchMessage(body string) (queueNumber string, agentUsername string, ok bool) {
	// Expected format: @switch:14131|00025
	if !strings.HasPrefix(body, "@switch:") {
		return "", "", false
	}

	// Remove prefix
	data := strings.TrimPrefix(body, "@switch:")

	// Split by |
	parts := strings.SplitN(data, "|", 2)
	if len(parts) != 2 {
		return "", "", false
	}

	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), true
}

// extractUsernameFromURI extracts the username from a SIP URI
// e.g., "sip:0900200002@domain.com" -> "0900200002"
// e.g., "<sip:0900200002@domain.com>" -> "0900200002"
// e.g., "0900200002" -> "0900200002"
func extractUsernameFromURI(uri string) string {
	// Remove angle brackets if present
	uri = strings.TrimPrefix(uri, "<")
	uri = strings.TrimSuffix(uri, ">")

	// Remove sip: or sips: prefix
	uri = strings.TrimPrefix(uri, "sip:")
	uri = strings.TrimPrefix(uri, "sips:")

	// Extract username (part before @)
	if atIdx := strings.Index(uri, "@"); atIdx != -1 {
		return uri[:atIdx]
	}

	return uri
}

func (s *Server) handleKeyframeMessage(body string, callerURI string) {
	// Determine if this is FIR or PLI request
	isFIR := strings.HasPrefix(body, "@fir")

	keyframeType := "PLI"
	if isFIR {
		keyframeType = "FIR"
	}

	fmt.Printf("📸 Handling %s keyframe request from message: %s\n", keyframeType, body)

	// Extract username from SIP URI (e.g., "sip:0900200002@domain" -> "0900200002")
	callerUsername := extractUsernameFromURI(callerURI)
	fmt.Printf("📸 %s request for caller: %s (username: %s)\n", keyframeType, callerURI, callerUsername)

	// Find session by caller username
	if s.sessionMgr == nil {
		fmt.Printf("⚠️ Session manager not available for %s handling\n", keyframeType)
		return
	}

	sess, found := s.sessionMgr.GetSessionByFromUsername(callerUsername)
	if !found {
		fmt.Printf("⚠️ No active session found for caller: %s\n", callerUsername)
		return
	}

	fmt.Printf("📍 Found session %s for caller %s, sending %s requests...\n", sess.ID, callerUsername, keyframeType)

	for i := 0; i < sipMessageKeyframeAttempts; i++ {
		kind := "pli"
		if isFIR {
			kind = "fir"
		}
		if allow, reason := sess.AllowSIPOriginatedBrowserKeyframe(kind); !allow {
			fmt.Printf("[%s] sip_keyframe_request_suppressed kind=%s reason=%s source=sip-message\n", sess.ID, kind, reason)
		} else if isFIR {
			sess.SendFIRToWebRTC()
		} else {
			sess.SendPLItoWebRTC()
		}
		if isFIR {
			sess.SendFIRToAsterisk()
		} else {
			sess.SendPLIToAsteriskForced("sip-message")
		}

		time.Sleep(sipMessageKeyframeInterval)
		if sess.GetState() == session.StateEnded {
			return
		}
	}

	fmt.Printf("✅ Sent %s (Browser + Asterisk) for session: %s\n", keyframeType, sess.ID)
}

// handleSwitchMessage handles @switch:xxxxx messages by sending PLI after delay
// callerURI is the To header from the SIP MESSAGE, which identifies the caller's session
func (s *Server) handleSwitchMessage(body string, callerURI string) {
	// 1. Parse @switch message
	queueNumber, agentUsername, ok := parseSwitchMessage(body)
	if !ok {
		fmt.Printf("⚠️ Invalid @switch message format: %s\n", body)
		// return
		queueNumber = "force send PLI"
		agentUsername = "force send PLI"
	}

	// Extract username from SIP URI (e.g., "sip:0900200002@domain" -> "0900200002")
	callerUsername := extractUsernameFromURI(callerURI)
	fmt.Printf("🔀 @switch message: queue=%s, agent=%s, caller=%s (username: %s)\n", queueNumber, agentUsername, callerURI, callerUsername)

	// 2. Find session by caller username (from SIP MESSAGE To header)
	if s.sessionMgr == nil {
		fmt.Printf("⚠️ Session manager not available for @switch handling\n")
		return
	}

	sess, found := s.sessionMgr.GetSessionByFromUsername(callerUsername)
	if !found {
		fmt.Printf("⚠️ No active session found for caller: %s\n", callerUsername)
		return
	}

	fmt.Printf("📍 Found session %s for caller %s (queue: %s, agent: %s)\n", sess.ID, callerUsername, queueNumber, agentUsername)

	var switchDecision session.SwitchTargetDecision
	var gateActivation session.SwitchVideoGateActivation
	genuineSwitch := queueNumber != "force send PLI"
	if queueNumber != "force send PLI" {
		debounce := time.Duration(s.config.SwitchDuplicateDebounceMS) * time.Millisecond
		switchDecision, gateActivation = sess.PrepareAndActivateSwitchVideoTarget(queueNumber, agentUsername, time.Now(), debounce, s.config.SwitchDuplicateDebounceEnabled)
		if switchDecision.Ignore {
			fmt.Printf("[%s] switch_duplicate_ignored %s\n", sess.ID, switchDecision.LogFields())
			return
		}
		if switchDecision.Reason == "media-generation-changed" {
			fmt.Printf("[%s] switch_duplicate_honored %s mediaGeneration=%s\n", sess.ID, switchDecision.LogFields(), switchDecision.MediaGeneration)
		} else {
			fmt.Printf("[%s] switch_target_honored %s mediaGeneration=%s\n", sess.ID, switchDecision.LogFields(), switchDecision.MediaGeneration)
		}
		fmt.Printf("[%s] switch_video_gate_activation generation=%d mediaEpoch=%d outcome=%s active=%v feedbackBaseline=%d rejectReason=%s\n",
			sess.ID, switchDecision.Generation, switchDecision.MediaEpoch, gateActivation.Outcome,
			gateActivation.Active, gateActivation.FeedbackBaseline, gateActivation.RejectReason)
		if gateActivation.Outcome == session.SwitchVideoGateActivationRejected {
			return
		}
		if gateActivation.Outcome == session.SwitchVideoGateActivationSameStream {
			s.relayBridgedKeyframe(sess, "switch")
			s.maybeSendSwitchVideoInfoFIR(sess, "switch")
			return
		}
		s.runSwitchHandlerTestHook("accepted", switchDecision)
		if !sess.IsSwitchVideoAuthority(switchDecision.Generation, switchDecision.MediaEpoch) {
			fmt.Printf("[%s] switch_workflow_stale generation=%d mediaEpoch=%d stage=before-recovery\n",
				sess.ID, switchDecision.Generation, switchDecision.MediaEpoch)
			return
		}
		if !sess.ArmSwitchSPSPPSInjectIfAuthoritative(switchDecision.Generation, switchDecision.MediaEpoch, 3) {
			return
		}
		// The far end changes to another agent, who has not agreed to receive
		// a shared screen. Its re-INVITE must not delay the switch recovery.
		go s.closeAuxVideoForSwitch(sess)
	}

	recoveryWindow := time.Duration(s.config.SwitchVideoRecoveryWindowMS) * time.Millisecond
	stableWindow := time.Duration(s.config.SwitchVideoRecoveryStableMS) * time.Millisecond
	if genuineSwitch {
		s.runSwitchHandlerTestHook("recovery", switchDecision)
		if !sess.StartSwitchVideoRecoveryIfAuthoritative(switchDecision.Generation, switchDecision.MediaEpoch, recoveryWindow, stableWindow) {
			return
		}
		s.runSwitchHandlerTestHook("renegotiate", switchDecision)
		s.startSwitchVideoRenegotiationAsync(sess.ID, switchDecision.Generation)
	} else {
		sess.StartSwitchVideoRecovery(recoveryWindow, stableWindow)
	}

	// 3. Immediate fast-start kick before any optional delay.
	// Send FIR + PLI once to both endpoints to reduce first-keyframe latency.
	if genuineSwitch {
		if !sess.IsSwitchVideoAuthority(switchDecision.Generation, switchDecision.MediaEpoch) {
			return
		}
		s.runSwitchHandlerTestHook("feedback", switchDecision)
		if !sess.SendSwitchFIRToWebRTC(switchDecision.Generation, switchDecision.MediaEpoch) ||
			!sess.SendSwitchFIRToAsterisk(switchDecision.Generation, switchDecision.MediaEpoch) ||
			!sess.SendSwitchPLIToWebRTC(switchDecision.Generation, switchDecision.MediaEpoch) ||
			!sess.SendSwitchPLIToAsteriskForced(switchDecision.Generation, switchDecision.MediaEpoch, "switch") {
			return
		}
	} else {
		sess.SendFIRToWebRTC()
		sess.SendFIRToAsterisk()
		sess.SendPLItoWebRTC()
		sess.SendPLIToAsteriskForced("switch")
	}
	fmt.Printf("[%s] 🔀 Sent @switch: immediate FIR + PLI kick to both endpoints\n", sess.ID)
	// SIP dest/SSRC often stay the same across queue→agent, so Linphone
	// joins mid-GOP. Keep requesting a browser IDR until one is forwarded
	// after this switch — independent of SIP→WebRTC gate recovery.
	sess.TryKickUplinkKeyframeForSwitch("switch", time.Now())
	s.relayBridgedKeyframe(sess, "switch")
	s.maybeSendSwitchVideoInfoFIR(sess, "switch")

	// 3.1 Enable temporary @switch transition hold on SIP->WebRTC video path (if enabled).
	// Preserve mode avoids forcing a black screen by gating only unsafe packets
	// until the target keyframe arrives; blackout mode keeps legacy rollback behavior.
	// Skip the 300ms blackout when switch renegotiation is active: the replacement
	// decoder is the visual fix, and holding the old path only adds switch latency.
	skipBlackoutForRenegotiate := genuineSwitch && s.config.SwitchVideoRenegotiateEnable
	if skipBlackoutForRenegotiate {
		fmt.Printf("[%s] switch_transition_hold_skipped reason=renegotiate\n", sess.ID)
	}
	if s.config.SwitchVideoBlackoutEnabled && !skipBlackoutForRenegotiate {
		blackout := time.Duration(s.config.SwitchVideoBlackoutMS) * time.Millisecond
		if blackout <= 0 {
			blackout = 300 * time.Millisecond
		}
		maxWait := time.Duration(s.config.SwitchVideoBlackoutMaxWaitMS) * time.Millisecond
		if maxWait < blackout {
			maxWait = blackout
		}
		if genuineSwitch {
			if !sess.IsSwitchVideoAuthority(switchDecision.Generation, switchDecision.MediaEpoch) {
				return
			}
			s.runSwitchHandlerTestHook("hold", switchDecision)
			if !sess.StartSwitchVideoTransitionHoldIfAuthoritative(switchDecision.Generation, switchDecision.MediaEpoch, s.config.SwitchVideoTransitionMode, blackout, maxWait, "switch") {
				return
			}
		} else {
			sess.StartSwitchVideoTransitionHold(s.config.SwitchVideoTransitionMode, blackout, maxWait, "switch")
		}
	}

	if queueNumber != "force send PLI" {
		// 3.2 Optional delay (configurable via SWITCH_PLI_DELAY_MS)
		// Applied after immediate kick so first keyframe request is never delayed.
		// Poll so a recovered gate/IDR can cancel the delayed burst (production
		// uses 2000ms and was still firing after a 67ms IDR).
		delayMs := s.config.SwitchPLIDelayMS
		if delayMs > 0 {
			if !s.waitForSwitchFeedbackBurst(sess, genuineSwitch, switchDecision, time.Duration(delayMs)*time.Millisecond) {
				return
			}
		}
	}

	// 4. Bounded FIR retries only while the new generation still needs a keyframe.
	if genuineSwitch {
		if !sess.IsSwitchVideoAuthority(switchDecision.Generation, switchDecision.MediaEpoch) {
			return
		}
		s.runSwitchHandlerTestHook("fir-burst", switchDecision)
		if !sess.IsSwitchVideoAuthority(switchDecision.Generation, switchDecision.MediaEpoch) {
			return
		}
	}
	if !s.switchFeedbackBurstNeeded(sess, genuineSwitch, switchDecision) {
		fmt.Printf("[%s] switch_feedback_burst_skipped reason=already-recovered\n", sess.ID)
		return
	}
	fmt.Printf("[%s] 🔀 Sending @switch: FIR burst (%dx @ %s)\n", sess.ID, switchFeedbackBurstCount, switchFeedbackBurstInterval)
	for i := 0; i < switchFeedbackBurstCount; i++ {
		if !s.switchFeedbackBurstNeeded(sess, genuineSwitch, switchDecision) {
			fmt.Printf("[%s] switch_feedback_burst_stopped reason=recovered stage=fir i=%d\n", sess.ID, i)
			return
		}
		if genuineSwitch {
			s.runSwitchHandlerTestHook("fir-send", switchDecision)
			if !sess.SendSwitchFIRToWebRTC(switchDecision.Generation, switchDecision.MediaEpoch) ||
				!sess.SendSwitchFIRToAsterisk(switchDecision.Generation, switchDecision.MediaEpoch) {
				return
			}
		} else {
			sess.SendFIRToWebRTC()
			sess.SendFIRToAsterisk()
		}
		time.Sleep(switchFeedbackBurstInterval)
	}

	// 5. Matching PLI retries for redundancy, still aborting once recovered.
	if genuineSwitch {
		if !sess.IsSwitchVideoAuthority(switchDecision.Generation, switchDecision.MediaEpoch) {
			return
		}
		s.runSwitchHandlerTestHook("pli-burst", switchDecision)
		if !sess.IsSwitchVideoAuthority(switchDecision.Generation, switchDecision.MediaEpoch) {
			return
		}
	}
	if !s.switchFeedbackBurstNeeded(sess, genuineSwitch, switchDecision) {
		fmt.Printf("[%s] switch_feedback_burst_skipped reason=already-recovered stage=pli\n", sess.ID)
		return
	}
	fmt.Printf("[%s] 🔀 Sending @switch: PLI burst (%dx @ %s)\n", sess.ID, switchFeedbackBurstCount, switchFeedbackBurstInterval)
	for i := 0; i < switchFeedbackBurstCount; i++ {
		if !s.switchFeedbackBurstNeeded(sess, genuineSwitch, switchDecision) {
			fmt.Printf("[%s] switch_feedback_burst_stopped reason=recovered stage=pli i=%d\n", sess.ID, i)
			return
		}
		if genuineSwitch {
			s.runSwitchHandlerTestHook("pli-send", switchDecision)
			if !sess.SendSwitchPLIToWebRTC(switchDecision.Generation, switchDecision.MediaEpoch) ||
				!sess.SendSwitchPLIToAsteriskForced(switchDecision.Generation, switchDecision.MediaEpoch, "switch") {
				return
			}
		} else {
			sess.SendPLItoWebRTC()
			sess.SendPLIToAsteriskForced("switch")
		}
		time.Sleep(switchFeedbackBurstInterval)
	}

	fmt.Printf("✅ Sent @switch immediate kick + FIR/PLI bursts (Browser + Asterisk) for session: %s\n", sess.ID)
}

func (s *Server) startSwitchVideoRenegotiationAsync(sessionID string, generation int) {
	if s.switchRenegotiationStarter == nil || sessionID == "" || generation <= 0 {
		return
	}
	go s.switchRenegotiationStarter.StartSwitchVideoRenegotiation(sessionID, generation)
}

func (s *Server) switchFeedbackBurstNeeded(sess *session.Session, genuine bool, decision session.SwitchTargetDecision) bool {
	return sess.ShouldContinueSwitchFeedbackBurst(decision.Generation, decision.MediaEpoch, genuine)
}

func (s *Server) waitForSwitchFeedbackBurst(sess *session.Session, genuine bool, decision session.SwitchTargetDecision, delay time.Duration) bool {
	deadline := time.Now().Add(delay)
	for {
		if !s.switchFeedbackBurstNeeded(sess, genuine, decision) {
			fmt.Printf("[%s] switch_feedback_burst_skipped reason=recovered-during-delay\n", sess.ID)
			return false
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return s.switchFeedbackBurstNeeded(sess, genuine, decision)
		}
		sleep := 50 * time.Millisecond
		if remaining < sleep {
			sleep = remaining
		}
		time.Sleep(sleep)
	}
}

func (s *Server) runSwitchHandlerTestHook(stage string, decision session.SwitchTargetDecision) {
	if s.switchHandlerTestHook != nil {
		s.switchHandlerTestHook(stage, decision)
	}
}

// TriggerSwitchMessage triggers @switch handling from external callers (e.g. REST API).
// This method validates input, then runs the heavy switch workflow asynchronously.
func (s *Server) TriggerSwitchMessage(body string, callerURI string) error {
	body = strings.TrimSpace(body)
	callerURI = strings.TrimSpace(callerURI)

	if body == "" {
		return fmt.Errorf("switch message body is required")
	}
	if callerURI == "" {
		return fmt.Errorf("caller URI is required")
	}

	go s.handleSwitchMessage(body, callerURI)
	return nil
}
