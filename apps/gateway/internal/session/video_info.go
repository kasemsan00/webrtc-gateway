package session

import (
	"strings"
	"time"
)

// Early browser feedback often races INVITE. Keep at most one request
// for this call and never construct an INFO before the matching ACK.
type videoInfoState struct {
	callID, local, remote, pending string
	sent                           time.Time
}

// ACK may arrive between Respond(200) and SetSIPDialogState. Keep the
// observed tags and match them again when the dialog becomes active.
func (s *Session) MarkVideoACK(callID, local, remote string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.State == StateEnded || callID == "" || s.SIPCallID != callID {
		return
	}
	if s.Direction == "inbound" && (local == "" || remote == "" || s.SIPFromTag != "" && local != s.SIPFromTag || s.SIPToTag != "" && remote != s.SIPToTag) {
		return
	}
	s.videoInfo.callID, s.videoInfo.local, s.videoInfo.remote = callID, local, remote
}

// Pass an empty reason to flush after ACK or activation. The ready check,
// coalescing and reservation are atomic with respect to concurrent feedback.
func (s *Session) TakeReadyVideoINFO(reason string, now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := &s.videoInfo
	if s.State == StateEnded {
		f.pending = ""
		return ""
	}
	if reason != "" {
		f.pending = reason
	}
	if f.pending == "" || s.State != StateActive || s.SIPCallID == "" || f.callID != s.SIPCallID ||
		s.SIPFromTag == "" || s.SIPToTag == "" || strings.TrimSpace(s.SIPRemoteContact) == "" ||
		(s.Direction == "inbound" && (f.local != s.SIPFromTag || f.remote != s.SIPToTag)) {
		return ""
	}
	next := f.pending
	f.pending = ""
	if !f.sent.IsZero() && now.Sub(f.sent) < 150*time.Millisecond {
		return ""
	}
	f.sent = now
	return next
}
