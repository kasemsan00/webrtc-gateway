package api

import (
	"net/http"

	"github.com/gorilla/mux"

	"webrtc-sip-gateway/internal/session"
)

// SessionDiagnosticsResponse extends the session-level real-time telemetry with
// active screen-share and translator summary fields for the Trunks live view.
type SessionDiagnosticsResponse struct {
	session.LiveDiagnosticsSnapshot
	ScreenShareActive    bool   `json:"screenShareActive,omitempty"`
	ScreenShareDirection string `json:"screenShareDirection,omitempty"`
	ScreenShareConfirmed bool   `json:"screenShareConfirmed,omitempty"`
	TranslatorEnabled    bool   `json:"translatorEnabled,omitempty"`
	TranslatorSrcLang    string `json:"translatorSrcLang,omitempty"`
	TranslatorTgtLang    string `json:"translatorTgtLang,omitempty"`
}

// handleGetSessionDiagnostics returns an on-demand real-time diagnostics
// snapshot for an active session (media counters, SPS dimensions, RTCP loss &
// jitter, WebRTC ICE/candidate route, and SIP ports).
func (s *Server) handleGetSessionDiagnostics(w http.ResponseWriter, r *http.Request) {
	sessionID := mux.Vars(r)["sessionId"]
	if sessionID == "" {
		s.respondError(w, http.StatusBadRequest, "Session ID is required")
		return
	}
	if s.sessionMgr == nil {
		s.respondError(w, http.StatusServiceUnavailable, "Session manager not available")
		return
	}
	sess, ok := s.sessionMgr.GetSession(sessionID)
	if !ok {
		s.respondError(w, http.StatusNotFound, "Session not found")
		return
	}

	diag := sess.LiveDiagnostics()
	snap := sess.Snapshot()
	screenActive, screenDir, screenConfirmed := sessionScreenShareSummary(sess)

	w.Header().Set("Cache-Control", "no-store")
	s.respondJSON(w, http.StatusOK, SessionDiagnosticsResponse{
		LiveDiagnosticsSnapshot: diag,
		ScreenShareActive:       screenActive,
		ScreenShareDirection:    screenDir,
		ScreenShareConfirmed:    screenConfirmed,
		TranslatorEnabled:       snap.TranslatorEnabled,
		TranslatorSrcLang:       snap.TranslatorSrcLang,
		TranslatorTgtLang:       snap.TranslatorTgtLang,
	})
}
