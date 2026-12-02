package api

import (
	"fmt"
	"strings"
	"time"

	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

const (
	streamRoleParticipant        = "participant"
	sfuStreamAddedSourcePrefix   = "sip_sfu_stream_added:"
	sfuStreamWaitTimeout         = 8 * time.Second
	sfuStreamWaitPollInterval    = 25 * time.Millisecond
)

func (s *Server) CanReceiveSFUVideo(sessionID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	client := s.wsClients[sessionID]
	return client != nil && client.multiVideo && client.sfuVideo && !client.publicOnly
}

func (s *Server) NotifySFUParticipantState(sessionID, streamID, label string, active bool, reason string) {
	s.mu.RLock()
	client := s.wsClients[sessionID]
	s.mu.RUnlock()
	optedIn := client != nil && client.multiVideo && client.sfuVideo && !client.publicOnly
	if !optedIn {
		return
	}
	state := active
	s.sendWSMessage(client, WSMessage{
		Type:      "stream_state",
		SessionID: sessionID,
		Role:      streamRoleParticipant,
		StreamID:  streamID,
		Label:     label,
		Direction: "remote",
		Active:    &state,
		Reason:    reason,
	})
}

func (s *Server) NotifySFUParticipantOffered(sessionID, streamID, label string) {
	go s.processSFUParticipantOffered(sessionID, streamID, label)
}

func (s *Server) processSFUParticipantOffered(sessionID, streamID, label string) {
	if s.sessionMgr == nil {
		return
	}
	deadline := time.Now().Add(sfuStreamWaitTimeout)
	for {
		sess, ok := s.sessionMgr.GetSession(sessionID)
		if !ok || sess == nil || sess.GetState() != session.StateActive {
			return
		}
		part := sess.SFUParticipantByStreamID(streamID)
		if part == nil {
			return
		}

		s.mu.RLock()
		client := s.wsClients[sessionID]
		s.mu.RUnlock()
		if client == nil || !client.multiVideo || !client.sfuVideo || client.publicOnly {
			sess.CloseSFUParticipant(part.SlotIndex, "client-missing")
			return
		}

		if sess.HasNegotiatedSFUDownlink(streamID) {
			if err := sess.AttachSFUParticipantDownlinkTrack(streamID); err != nil {
				fmt.Printf("[%s] sfu_stream_added reattach failed streamId=%s: %v\n", sessionID, streamID, err)
				sess.CloseSFUParticipant(part.SlotIndex, "reattach-failed")
				return
			}
			s.NotifySFUParticipantState(sessionID, streamID, label, true, "")
			return
		}

		started, claimed := sess.TryBeginMidCallRenegotiation(session.MidCallRenegotiationRequest{
			Source:    sfuStreamAddedSourcePrefix + streamID,
			Method:    "INVITE",
			StartedAt: time.Now(),
			Timeout:   defaultMidCallRenegotiationTimeout,
		})
		if claimed {
			s.beginSFUStreamAddedRenegotiation(client, sess, part, started)
			return
		}

		if !time.Now().Before(deadline) {
			fmt.Printf("[%s] sfu_stream_added timed out waiting for renegotiation slot streamId=%s\n", sessionID, streamID)
			sess.CloseSFUParticipant(part.SlotIndex, "renegotiation-busy")
			return
		}
		time.Sleep(sfuStreamWaitPollInterval)
	}
}

func (s *Server) beginSFUStreamAddedRenegotiation(
	client *WSClient,
	sess *session.Session,
	part *session.SFUParticipantStream,
	started session.MidCallRenegotiationSnapshot,
) {
	if err := sess.PrepareSFUParticipantDownlinkTrack(part.StreamID); err != nil {
		sess.CompleteMidCallRenegotiation(started.ID, "")
		fmt.Printf("[%s] sfu_stream_added prepare failed streamId=%s: %v\n", sess.ID, part.StreamID, err)
		sess.CloseSFUParticipant(part.SlotIndex, "prepare-failed")
		return
	}
	s.scheduleMidCallRenegotiationTimeout(sess.ID, started.ID, defaultMidCallRenegotiationTimeout)
	s.sendWSMessage(client, WSMessage{
		Type:            "renegotiate",
		SessionID:       sess.ID,
		RenegotiationID: started.ID,
		Reason:          "stream_added",
		Role:            streamRoleParticipant,
		StreamID:        part.StreamID,
		Label:           part.Label,
		MediaDirection:  "recvonly",
		HasVideo:        "true",
		RequiresAnswer:  true,
		Status:          "pending",
	})
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "ws",
		Name:      "ws_sfu_stream_added_renegotiate",
		Data: map[string]interface{}{
			"renegotiationId": started.ID,
			"role":            streamRoleParticipant,
			"streamId":        part.StreamID,
			"label":           part.Label,
		},
	})
}

func (s *Server) handleSFUStreamAddedAnswer(
	client *WSClient,
	sess *session.Session,
	pending session.MidCallRenegotiationSnapshot,
	msg WSMessage,
	status string,
) {
	streamID := strings.TrimPrefix(pending.Source, sfuStreamAddedSourcePrefix)
	part := sess.SFUParticipantByStreamID(streamID)
	label := ""
	slotIndex := -1
	if part != nil {
		label = part.Label
		slotIndex = part.SlotIndex
	}

	result := func(resultStatus, reason, sdp string) {
		s.sendWSMessage(client, WSMessage{
			Type:            "renegotiate_result",
			SessionID:       sess.ID,
			RenegotiationID: pending.ID,
			Status:          resultStatus,
			Reason:          reason,
			SDP:             sdp,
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
		if slotIndex >= 0 {
			sess.CloseSFUParticipant(slotIndex, "client-failed")
		}
		return
	default:
		s.sendWSError(client, sess.ID, "Unsupported renegotiation answer status")
		return
	}

	if strings.TrimSpace(msg.SDP) == "" {
		sess.CompleteMidCallRenegotiation(pending.ID, "")
		result("failed", "sdp_required", "")
		if slotIndex >= 0 {
			sess.CloseSFUParticipant(slotIndex, "missing-sdp")
		}
		return
	}

	answerSDP, err := sess.AnswerClientOfferInPlace(msg.SDP)
	if err == nil {
		err = sess.AttachSFUParticipantDownlinkTrack(streamID)
	}
	sess.CompleteMidCallRenegotiation(pending.ID, answerSDP)
	if err != nil {
		fmt.Printf("[%s] sfu_stream_added renegotiation failed streamId=%s: %v\n", sess.ID, streamID, err)
		result("failed", err.Error(), "")
		if slotIndex >= 0 {
			sess.CloseSFUParticipant(slotIndex, "answer-failed")
		}
		return
	}

	result("ok", "", answerSDP)
	s.NotifySFUParticipantState(sess.ID, streamID, label, true, "")
}
