package session

import "time"

// A browser may send its first SPS/PPS and IDR just before the SIP answer.
// Keep the first packet in the reader's buffer while the existing bounded
// WebRTC receive queue collects the following slices. Never wait for audio,
// later packets, or an established call. The normal media and IDR gates still
// decide whether each packet can be forwarded.
func (s *Session) waitForFirstVideoDestination(limit time.Duration) {
	s.mu.Lock()
	if s.Direction != "outbound" || s.State != StateConnecting && s.State != StateRinging || !s.mediaForwardReady || s.AsteriskVideoAddr != nil || s.VideoSSRC != 0 || s.ctx == nil || s.firstVideoDest != nil {
		s.mu.Unlock()
		return
	}
	ready := make(chan struct{})
	s.firstVideoDest = ready
	ctx := s.ctx
	s.mu.Unlock()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-ready:
	case <-ctx.Done():
	case <-timer.C:
	}
	s.mu.Lock()
	if s.firstVideoDest == ready {
		s.firstVideoDest = nil
	}
	s.mu.Unlock()
}

// Called under s.mu when SDP or symmetric RTP supplies a destination,
// or the previous media generation is reset.
func (s *Session) wakeFirstVideoLocked() {
	if s.firstVideoDest != nil {
		close(s.firstVideoDest)
		s.firstVideoDest = nil
	}
}
