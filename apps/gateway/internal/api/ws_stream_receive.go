package api

import (
	"fmt"
	"strings"
	"time"

	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

// Receiving side of the auxiliary (screen) video stream: the far end shares
// its screen, the SIP side of this session has accepted the second m=video,
// and the client now has to add a receive-only video section.

// CanReceiveAuxVideo reports whether the session's client opted in to a
// second video stream. The SIP side asks before accepting the peer's offer.
func (s *Server) CanReceiveAuxVideo(sessionID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	client := s.wsClients[sessionID]
	return client != nil && client.multiVideo && !client.publicOnly
}

var (
	// How long NotifyAuxVideoOffered waits for an in-flight client screen
	// stream_update (e.g. simultaneous-start SIP glare) before giving up.
	streamAddedClientWaitTimeout  = 5 * time.Second
	streamAddedClientWaitInterval = 20 * time.Millisecond
)

func isClientScreenRenegotiationSource(source string) bool {
	return source == "client_stream_"+streamActionAdd || source == "client_stream_"+streamActionRemove
}

// NotifyAuxVideoOffered runs once the SIP side of a received screen stream is
// open. On the first share of a call the client is asked to renegotiate: it
// adds a receive-only video section and offers, as in agent_switch, but the
// offer is applied on the live PeerConnection. A later share reuses that
// section, so the stream is attached at once and the client is only told.
func (s *Server) NotifyAuxVideoOffered(sessionID string) {
	if s.sessionMgr == nil {
		return
	}
	sess, ok := s.sessionMgr.GetSession(sessionID)
	if !ok || sess == nil {
		return
	}
	s.mu.RLock()
	client := s.wsClients[sessionID]
	s.mu.RUnlock()
	if client == nil {
		s.abortReceivedAuxStream(sess, "client-missing")
		return
	}

	if sess.HasNegotiatedAuxDownlink() {
		if err := sess.AttachAuxDownlinkTrack(); err != nil {
			fmt.Printf("[%s] stream_added reattach failed: %v\n", sessionID, err)
			s.abortReceivedAuxStream(sess, "reattach-failed")
			return
		}
		s.NotifyAuxVideoState(sessionID, true, "", "remote")
		s.reportScreenStream(sess, true)
		return
	}

	started, ok := sess.TryBeginMidCallRenegotiation(session.MidCallRenegotiationRequest{
		Source:    session.MidCallRenegotiationSourceStreamAdded,
		Method:    "INVITE",
		StartedAt: time.Now(),
		Timeout:   defaultMidCallRenegotiationTimeout,
	})
	if !ok {
		if pending, hasPending := sess.GetPendingMidCallRenegotiation(); hasPending && isClientScreenRenegotiationSource(pending.Source) {
			fmt.Printf("[%s] stream_added waiting for in-flight %s renegotiation\n", sessionID, pending.Source)
			go s.waitAndNotifyAuxVideoOffered(sessionID)
			return
		}
		fmt.Printf("[%s] stream_added skipped: another renegotiation is pending\n", sessionID)
		s.abortReceivedAuxStream(sess, "renegotiation-busy")
		return
	}
	s.beginStreamAddedRenegotiation(client, sess, started)
}

func (s *Server) waitAndNotifyAuxVideoOffered(sessionID string) {
	deadline := time.Now().Add(streamAddedClientWaitTimeout)
	for {
		if s.sessionMgr == nil {
			return
		}
		sess, ok := s.sessionMgr.GetSession(sessionID)
		if !ok || sess == nil || sess.GetState() != session.StateActive {
			return
		}
		if aux := sess.AuxVideo(); aux != nil && !aux.HasDownlink() {
			return
		}
		s.mu.RLock()
		client := s.wsClients[sessionID]
		s.mu.RUnlock()
		if client == nil {
			s.abortReceivedAuxStream(sess, "client-missing")
			return
		}
		if sess.HasNegotiatedAuxDownlink() {
			if err := sess.AttachAuxDownlinkTrack(); err != nil {
				fmt.Printf("[%s] stream_added reattach failed: %v\n", sessionID, err)
				s.abortReceivedAuxStream(sess, "reattach-failed")
				return
			}
			s.NotifyAuxVideoState(sessionID, true, "", "remote")
			s.reportScreenStream(sess, true)
			return
		}
		started, claimed := sess.TryBeginMidCallRenegotiation(session.MidCallRenegotiationRequest{
			Source:    session.MidCallRenegotiationSourceStreamAdded,
			Method:    "INVITE",
			StartedAt: time.Now(),
			Timeout:   defaultMidCallRenegotiationTimeout,
		})
		if claimed {
			s.beginStreamAddedRenegotiation(client, sess, started)
			return
		}
		if pending, hasPending := sess.GetPendingMidCallRenegotiation(); hasPending && !isClientScreenRenegotiationSource(pending.Source) {
			fmt.Printf("[%s] stream_added aborted: non-screen renegotiation %s pending\n", sessionID, pending.Source)
			s.abortReceivedAuxStream(sess, "renegotiation-busy")
			return
		}
		if !time.Now().Before(deadline) {
			fmt.Printf("[%s] stream_added timed out waiting for client screen renegotiation\n", sessionID)
			s.abortReceivedAuxStream(sess, "renegotiation-busy")
			return
		}
		time.Sleep(streamAddedClientWaitInterval)
	}
}

func (s *Server) beginStreamAddedRenegotiation(client *WSClient, sess *session.Session, started session.MidCallRenegotiationSnapshot) {
	// The send-only transceiver must exist before the client's offer is
	// applied, so the new section pairs with it.
	if err := sess.PrepareAuxDownlinkTrack(); err != nil {
		sess.CompleteMidCallRenegotiation(started.ID, "")
		fmt.Printf("[%s] stream_added prepare failed: %v\n", sess.ID, err)
		s.abortReceivedAuxStream(sess, "prepare-failed")
		return
	}
	s.scheduleMidCallRenegotiationTimeout(sess.ID, started.ID, defaultMidCallRenegotiationTimeout)
	s.sendWSMessage(client, WSMessage{
		Type:            "renegotiate",
		SessionID:       sess.ID,
		RenegotiationID: started.ID,
		Reason:          "stream_added",
		Role:            streamRoleScreen,
		MediaDirection:  "recvonly",
		HasVideo:        "true",
		RequiresAnswer:  true,
		Status:          "pending",
	})
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "ws",
		Name:      "ws_stream_added_renegotiate",
		Data:      map[string]interface{}{"renegotiationId": started.ID, "role": streamRoleScreen},
	})
}

// handleStreamAddedAnswer completes the client side of a received screen
// stream: the client's offer is applied in place and the stream is attached
// to the track that offer paired with.
func (s *Server) handleStreamAddedAnswer(client *WSClient, sess *session.Session, pending session.MidCallRenegotiationSnapshot, msg WSMessage, status string) {
	result := func(resultStatus, reason, sdp string) {
		s.sendWSMessage(client, WSMessage{
			Type:            "renegotiate_result",
			SessionID:       sess.ID,
			RenegotiationID: pending.ID,
			Status:          resultStatus,
			Reason:          reason,
			SDP:             sdp,
		})
		s.logEvent(&logstore.Event{
			Timestamp: time.Now(),
			SessionID: sess.ID,
			Category:  "ws",
			Name:      "ws_midcall_renegotiation_answer",
			Data: map[string]interface{}{
				"renegotiationId": pending.ID,
				"status":          resultStatus,
				"reason":          reason,
				"source":          pending.Source,
			},
		})
	}

	switch status {
	case "ok":
	case "failed":
		if !sess.CompleteMidCallRenegotiation(pending.ID, "") {
			s.sendWSError(client, sess.ID, "Renegotiation not pending or mismatched")
			return
		}
		result("failed", msg.Reason, "")
		s.abortReceivedAuxStream(sess, "client-failed")
		return
	default:
		s.sendWSError(client, sess.ID, "Unsupported renegotiation answer status")
		return
	}

	if strings.TrimSpace(msg.SDP) == "" {
		// The contract for stream_added is a client offer.
		sess.CompleteMidCallRenegotiation(pending.ID, "")
		result("failed", "sdp_required", "")
		s.abortReceivedAuxStream(sess, "missing-sdp")
		return
	}
	answerSDP, err := sess.AnswerClientOfferInPlace(msg.SDP)
	if err == nil {
		err = sess.AttachAuxDownlinkTrack()
	}
	// The claim is released with Complete in every case: Fail would also
	// abort a make-before-break switch, which this renegotiation is not.
	sess.CompleteMidCallRenegotiation(pending.ID, answerSDP)
	if err != nil {
		fmt.Printf("[%s] stream_added renegotiation failed: %v\n", sess.ID, err)
		result("failed", err.Error(), "")
		s.abortReceivedAuxStream(sess, "answer-failed")
		return
	}
	result("ok", "", answerSDP)
	sid := sess.ID
	s.notifySessionListChanged("updated", &sid)
	s.reportScreenStream(sess, true)
}

func (s *Server) abortReceivedAuxStream(sess *session.Session, reason string) {
	if sess != nil {
		if aux := sess.AuxVideo(); aux != nil && aux.HasUplink() && aux.HasDownlink() {
			// Keep an active local share alive; only drop the failed remote downlink.
			aux.StopDownlink()
		} else {
			sess.CloseAuxVideo(reason)
		}
		sid := sess.ID
		s.notifySessionListChanged("updated", &sid)
	}
	s.reportScreenStream(sess, false)
}

// reportScreenStream tells the sharing leg whether this session shows its
// screen. It runs off the caller's goroutine: the report can involve SIP I/O.
func (s *Server) reportScreenStream(sess *session.Session, ready bool) {
	controller, ok := s.sipMaker.(sipScreenStreamController)
	if !ok || controller == nil || sess == nil {
		return
	}
	go controller.ReportScreenStreamToPeer(sess, ready)
}

// handleAuxAfterResume acts on an auxiliary stream that could not move to the
// PeerConnection built for a resume, because the client's offer omitted the
// corresponding screen section. A lost local share closes its SIP uplink; a
// lost remote share tells the sharing leg so it can close its uplink.
func (s *Server) handleAuxAfterResume(sess *session.Session) {
	outcome := sess.TakeAuxResumeOutcome()
	lostUplink := outcome.LostUplink || (outcome.Lost && outcome.Sending)
	lostDownlink := outcome.LostDownlink || (outcome.Lost && !outcome.Sending)
	if !lostUplink && !lostDownlink {
		return
	}
	controller, ok := s.sipMaker.(sipScreenStreamController)
	if !ok || controller == nil {
		return
	}
	fmt.Printf("[%s] aux_stream lost on resume lostUplink=%v lostDownlink=%v\n", sess.ID, lostUplink, lostDownlink)
	go func() {
		if lostUplink {
			controller.CloseScreenStream(sess, "resume")
			s.NotifyAuxVideoState(sess.ID, false, "resume", "local")
		}
		if lostDownlink {
			if aux := sess.AuxVideo(); aux != nil && aux.HasUplink() {
				aux.StopDownlink()
			}
			controller.ReportScreenStreamToPeer(sess, false)
			s.NotifyAuxVideoState(sess.ID, false, "resume", "remote")
		}
	}()
}
