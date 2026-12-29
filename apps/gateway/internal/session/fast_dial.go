package session

import "github.com/pion/webrtc/v4"

// PrepareFastDial stages an intent only. No INVITE is authorized by an offer.
func (s *Session) PrepareFastDial(destination string) <-chan webrtc.ICECandidateInit {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fastDialDestination = destination
	s.initialTrickle = make(chan webrtc.ICECandidateInit, maxPendingRemoteICE)
	return s.initialTrickle
}

// ConfirmDial keeps legacy sessions unchanged. Only the first matching
// confirmation can reach the regular trunk validation and SIP call path.
func (s *Session) ConfirmDial(destination string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fastDialDestination == "" {
		return true
	}
	if s.fastDialCommitted || destination != s.fastDialDestination {
		return false
	}
	s.fastDialCommitted = true
	return true
}

func (s *Session) forwardInitialICE(pc *webrtc.PeerConnection, c *webrtc.ICECandidate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.answerICE; a != nil && pc == s.PeerConnection && pc == a.peer {
		a.observe(c)
	}
	if s.initialTrickle == nil || s.PeerConnection != pc {
		return
	}
	if c == nil {
		close(s.initialTrickle)
		s.initialTrickle = nil
		return
	}
	select {
	case s.initialTrickle <- c.ToJSON():
	default: // Bound the queue even if a client stops reading.
	}
}
