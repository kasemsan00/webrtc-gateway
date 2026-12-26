package session

// BeginRefer tracks a locally requested REFER before NOTIFY can race its
// transaction response. A late transaction error must not undo a newer request.
func (s *Session) BeginRefer(targetID string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.referCompleted || s.TerminalAction != "" {
		return 0
	}
	s.referSequence++
	s.referPending = true
	s.referTarget = targetID
	return s.referSequence
}

func (s *Session) RejectRefer(seq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq == s.referSequence {
		s.referPending = false
		s.referTarget = ""
	}
}

// FinishRefer only consumes the first final sipfrag of a local transfer.
// A 202 response to REFER alone does not detach the queue bridge.
func (s *Session) FinishRefer(success bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.referPending {
		return ""
	}
	s.referPending = false
	target := s.referTarget
	s.referTarget = ""
	if !success {
		return ""
	}
	s.referCompleted = true
	return target
}

func (s *Session) MarkReplacedByRefer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.referCompleted = true
}

func (s *Session) Transferred() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.referCompleted
}
