package api

import "net/http"

// Same admin boundary as session history. No database round trips and
// no sampling changes when an administrator opens a session.
func (s *Server) handleFlowSummary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.respondJSON(w, http.StatusOK, s.sessionMgr.FlowSummary())
}
