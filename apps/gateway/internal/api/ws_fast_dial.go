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

// An incoming desktop can opt into ICE after its explicit accept. Never
// infer receive support from a User-Agent, profile, or outbound fast dial.
func (s *Server) canTrickleAnswer(c *WSClient, msg WSMessage) bool {
	if c == nil || !c.answerIceV1 || !c.agentOnly || c.agentDeviceOnly || msg.SessionID == "" || msg.Destination != "" || msg.FastDialV1 {
		return false
	}
	s.mu.RLock()
	registered := c.fastDialV1 && c.trunkResolved && c.resolvedTrunkID > 0
	s.mu.RUnlock()
	if !registered {
		return false
	}
	var bundle, trickle bool
	for line := range strings.SplitSeq(msg.SDP, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "a=group:BUNDLE ") {
			bundle = true
		}
		if options, ok := strings.CutPrefix(line, "a=ice-options:"); ok {
			for _, option := range strings.Fields(options) {
				if option == "trickle" {
					trickle = true
				}
			}
		}
	}
	return bundle && trickle
}

// The answer has already been enqueued. Never route late candidates to a
// replacement connection or modify the session's Pion diagnostics handler.
func (s *Server) sendInitialICE(c *WSClient, sess *session.Session, candidates <-chan webrtc.ICECandidateInit) {
	s.sendGatheredICE(c, sess, candidates, nil)
}

func (s *Server) sendGatheredICE(c *WSClient, sess *session.Session, candidates <-chan webrtc.ICECandidateInit, answer *session.AnswerICE) {
	if answer != nil {
		defer sess.EndAnswerICE(answer)
	}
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
			if answer != nil {
				if !sess.CurrentAnswerICE(answer) {
					return
				}
				if answer.InAnswer(candidate) {
					continue
				}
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
