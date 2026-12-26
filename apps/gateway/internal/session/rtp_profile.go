package session

// PinRTP snapshots the SIP offer profile for the lifetime of a dialog.
func (s *Session) PinRTP(profile string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pinnedRTP == "" {
		s.pinnedRTP = profile
	}
	return s.pinnedRTP
}
