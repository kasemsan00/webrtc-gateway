package api

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
	"webrtc-sip-gateway/internal/session"
)

func (s *Server) fastOffer(c *WSClient, msg WSMessage) bool {
	if c == nil || !msg.FastDialV1 || msg.SessionID != "" || strings.TrimSpace(msg.Destination) == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return (c.agentOnly || c.agentDeviceOnly) && c.trunkResolved && c.resolvedTrunkID > 0 && c.fastDialV1
}

// The answer has already been enqueued. Never route late candidates to a
// replacement connection or modify the session's Pion diagnostics handler.
func (s *Server) sendInitialICE(c *WSClient, sess *session.Session, candidates <-chan webrtc.ICECandidateInit) {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	done := sess.Done()
	for {
		select {
		case <-deadline.C:
			return
		case <-done:
			return
		case candidate, ok := <-candidates:
			if !ok || !s.clientOwnsSession(c, sess.ID) {
				return
			}
			payload, err := json.Marshal(candidate)
			if err != nil {
				continue
			}
			raw, err := json.Marshal(WSMessage{Type: "ice", SessionID: sess.ID, Candidate: payload})
			if err != nil {
				continue
			}
			select {
			case c.send <- raw:
			case <-done:
				return
			case <-deadline.C:
				return
			}
		}
	}
}
