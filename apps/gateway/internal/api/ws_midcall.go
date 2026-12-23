package api

import (
	"fmt"
	"log"
	"strings"
	"time"

	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

const (
	defaultMidCallRenegotiationTimeout = 10 * time.Second
)

func (s *Server) handleWSRenegotiateAnswer(client *WSClient, msg WSMessage) {
	sessionID := msg.SessionID
	if sessionID == "" {
		sessionID = client.sessionID
	}
	if sessionID == "" {
		s.sendWSError(client, "", "Session ID required for renegotiation answer")
		return
	}
	if msg.RenegotiationID == "" {
		s.sendWSError(client, sessionID, "Renegotiation ID required")
		return
	}
	if s.sessionMgr == nil {
		s.sendWSError(client, sessionID, "Session manager not available")
		return
	}

	sess, ok := s.sessionMgr.GetSession(sessionID)
	if !ok || sess == nil {
		s.sendWSError(client, sessionID, "Session not found")
		return
	}

	status := strings.ToLower(strings.TrimSpace(msg.Status))
	if status == "" {
		status = "ok"
	}
	fmt.Printf("[%s] switch_renegotiate_answer received status=%s renegotiationId=%s sdpBytes=%d reason=%s\n",
		sessionID, status, msg.RenegotiationID, len(msg.SDP), msg.Reason)

	pending, hasPending := sess.GetPendingMidCallRenegotiation()
	if !hasPending || pending.ID != msg.RenegotiationID {
		s.sendWSError(client, sessionID, "Renegotiation not pending or mismatched")
		return
	}

	if pending.Source == session.MidCallRenegotiationSourceStreamAdded {
		s.handleStreamAddedAnswer(client, sess, pending, msg, status)
		return
	}
	if strings.HasPrefix(pending.Source, sfuStreamAddedSourcePrefix) {
		s.handleSFUStreamAddedAnswer(client, sess, pending, msg, status)
		return
	}

	resultSDP := ""
	var completed bool
	switch status {
	case "ok":
		if session.IsSwitchVideoRenegotiationSource(pending.Source) {
			answerSDP, err := sess.AnswerClientOffer(msg.SDP)
			if err != nil {
				fmt.Printf("[%s] switch_renegotiate_answer failed: %v\n", sessionID, err)
				_ = sess.FailMidCallRenegotiation(msg.RenegotiationID, 488, err.Error())
				s.sendWSMessage(client, WSMessage{
					Type:            "renegotiate_result",
					SessionID:       sessionID,
					RenegotiationID: msg.RenegotiationID,
					Status:          "failed",
					Reason:          err.Error(),
				})
				s.logEvent(&logstore.Event{
					Timestamp: time.Now(),
					SessionID: sessionID,
					Category:  "ws",
					Name:      "ws_midcall_renegotiation_answer",
					Data: map[string]interface{}{
						"renegotiationId": msg.RenegotiationID,
						"status":          "failed",
						"reason":          err.Error(),
						"source":          pending.Source,
					},
				})
				return
			}
			resultSDP = answerSDP
		}
		completed = sess.CompleteMidCallRenegotiation(msg.RenegotiationID, msg.SDP)
	case "failed":
		completed = sess.FailMidCallRenegotiation(msg.RenegotiationID, 488, msg.Reason)
	default:
		s.sendWSError(client, sessionID, "Unsupported renegotiation answer status")
		return
	}
	if !completed {
		s.sendWSError(client, sessionID, "Renegotiation not pending or mismatched")
		return
	}

	resultStatus := "ok"
	if status == "failed" {
		resultStatus = "failed"
	}
	s.sendWSMessage(client, WSMessage{
		Type:            "renegotiate_result",
		SessionID:       sessionID,
		RenegotiationID: msg.RenegotiationID,
		Status:          resultStatus,
		Reason:          msg.Reason,
		SDP:             resultSDP,
	})
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sessionID,
		Category:  "ws",
		Name:      "ws_midcall_renegotiation_answer",
		Data: map[string]interface{}{
			"renegotiationId": msg.RenegotiationID,
			"status":          resultStatus,
			"reason":          msg.Reason,
		},
	})
}

func (s *Server) scheduleMidCallRenegotiationTimeout(sessionID, renegotiationID string, timeout time.Duration) {
	if timeout <= 0 {
		return
	}

	time.AfterFunc(timeout, func() {
		if s.sessionMgr == nil {
			return
		}
		sess, ok := s.sessionMgr.GetSession(sessionID)
		if !ok || sess == nil {
			return
		}
		pending, _ := sess.GetPendingMidCallRenegotiation()
		if !sess.FailMidCallRenegotiation(renegotiationID, 408, "client_timeout") {
			return
		}
		if pending.ID == renegotiationID && pending.Source == session.MidCallRenegotiationSourceStreamAdded {
			// The client never added the screen. Close the SIP stream and let the sharing leg know.
			s.abortReceivedAuxStream(sess, "client-timeout")
		} else if pending.ID == renegotiationID && strings.HasPrefix(pending.Source, sfuStreamAddedSourcePrefix) {
			streamID := strings.TrimPrefix(pending.Source, sfuStreamAddedSourcePrefix)
			if part := sess.SFUParticipantByStreamID(streamID); part != nil {
				sess.CloseSFUParticipant(part.SlotIndex, "client-timeout")
			}
		}

		s.mu.RLock()
		client := s.wsClients[sessionID]
		s.mu.RUnlock()
		if client == nil {
			return
		}
		s.sendWSMessage(client, WSMessage{
			Type:            "renegotiate_result",
			SessionID:       sessionID,
			RenegotiationID: renegotiationID,
			Status:          "timeout",
			Reason:          "client_timeout",
		})
		s.logEvent(&logstore.Event{
			Timestamp: time.Now(),
			SessionID: sessionID,
			Category:  "ws",
			Name:      "ws_midcall_renegotiation_timeout",
			Data: map[string]interface{}{
				"renegotiationId": renegotiationID,
				"status":          "timeout",
				"reason":          "client_timeout",
			},
		})
	})
}

func (s *Server) handleWSClientState(client *WSClient, msg WSMessage) {
	availability := normalizeClientAvailability(msg.Availability)
	callState := normalizeClientCallState(msg.CallState)

	s.mu.Lock()
	client.availability = availability
	client.callState = callState
	// Any authenticated socket may opt into multi-call (call waiting): the
	// agent sockets and the mobile /ws. The unauthenticated /ws-public stays
	// single-call.
	if !client.publicOnly && msg.MultiCall {
		client.multiCall = true
	}
	if client.multiCall {
		client.activeCalls = max(msg.ActiveCalls, 0)
	}
	// Same opt-in rule for a second (screen) video stream and SFU participants.
	if !client.publicOnly && msg.MultiVideo {
		client.multiVideo = true
	}
	if !client.publicOnly && msg.SFUVideo && client.multiVideo {
		client.sfuVideo = true
	}
	s.mu.Unlock()
	s.notifyWSClientChanged("updated", client)

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: msg.SessionID,
		Category:  "ws",
		Name:      "ws_client_state",
		Data: map[string]interface{}{
			"availability": availability,
			"callState":    callState,
			"sessionId":    msg.SessionID,
			"multiCall":    msg.MultiCall,
			"activeCalls":  msg.ActiveCalls,
		},
	})
}

// handleWSPing handles WebSocket ping messages
func (s *Server) handleWSPing(client *WSClient, _ WSMessage) {
	if s.config.DebugWebSocket {
		fmt.Printf("[WebSocket] 💓 Received ping from client (sessionID=%s)\n", client.sessionID)
	}
	response := WSMessage{
		Type: "pong",
	}
	s.sendWSMessage(client, response)
	if s.config.DebugWebSocket {
		fmt.Printf("[WebSocket] 💚 Sent pong to client (sessionID=%s)\n", client.sessionID)
	}
}

// handleWSRequestKeyframe handles WS request_keyframe (underscore) from clients.
// Used by resume/video-recovery flows to recover the SIP-to-browser picture:
// a cached SIP IDR replay or a SIP-leg FIR/PLI (shaped by
// SIP_KEYFRAME_REQUEST_MODE), deferred until the SIP video SSRC is known.
func (s *Server) handleWSRequestKeyframe(client *WSClient, msg WSMessage) {
	sessionID := msg.SessionID
	if sessionID == "" {
		sessionID = client.sessionID
	}
	if sessionID == "" {
		s.sendWSError(client, "", "Session ID required for keyframe request")
		return
	}

	sess, ok := s.sessionMgr.GetSession(sessionID)
	if !ok {
		s.sendWSError(client, sessionID, "Session not found")
		return
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "ws",
		Name:      "ws_request_keyframe",
	})

	if s.config.DebugWebSocket {
		log.Printf("📸 Keyframe request received: session=%s", sessionID)
	}

	if msg.Role == "screen" && client != nil {
		s.mu.RLock()
		enabled := client.screenRecoveryLocked()
		s.mu.RUnlock()
		// The dispatcher's session ownership check also applies to this request.
		if enabled {
			if aux := sess.AuxVideo(); aux != nil && aux.HasDownlink() {
				sent := aux.RequestKeyframeFromSIP("client-screen-stall")
				log.Printf("screen_recovery session=%s sent=%v", sessionID, sent)
			}
			return
		}
	}
	action := sess.SendBrowserRecoveryToAsterisk("ws-request_keyframe")
	log.Printf("📈 request_keyframe_handled session=%s action=%s", sessionID, action)
}

// handleWSSwitchKeyframeRequest asks the browser encoder for an IDR after the
// agent replaces its outbound picture. This is the opposite direction from
// request_keyframe, which recovers the SIP-to-browser leg.
func (s *Server) handleWSSwitchKeyframeRequest(client *WSClient, msg WSMessage) {
	sessionID := msg.SessionID
	if sessionID == "" {
		sessionID = client.sessionID
	}
	if sessionID == "" {
		s.sendWSError(client, "", "Session ID required for keyframe request")
		return
	}
	sess, ok := s.sessionMgr.GetSession(sessionID)
	if !ok {
		s.sendWSError(client, sessionID, "Session not found")
		return
	}
	sess.HandleSwitchKeyframeRequest(time.Now())
}

// Caller holds Server.mu. A capability on a previous registration is not sufficient.
func (c *WSClient) screenRecoveryLocked() bool {
	return c != nil && (c.agentOnly || c.agentDeviceOnly) && !c.publicOnly &&
		c.trunkResolved && c.resolvedTrunkID > 0 && c.multiVideo && c.screenRecoveryV1
}
