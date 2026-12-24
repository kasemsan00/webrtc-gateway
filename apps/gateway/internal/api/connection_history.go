package api

import (
	"net/http"
	"time"
	"webrtc-sip-gateway/internal/session"
)

// Keep only operational identifiers, never credentials, raw disconnect text or payloads.
type connectionRecord struct {
	session.ClientInfo
	ID       string    `json:"clientId"`
	At       time.Time `json:"at"`
	Event    string    `json:"event"`
	Trunk    int64     `json:"trunkId,omitempty"`
	Sessions []string  `json:"sessionIds,omitempty"`
}

func (s *Server) recordConnection(c *WSClient, event string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := connectionRecord{ClientInfo: c.connectionInfo(), ID: c.clientID, At: time.Now().UTC(), Event: event, Trunk: c.resolvedTrunkID}
	for id := range c.ownedSessionIDs {
		item.Sessions = append(item.Sessions, id)
	}
	if len(s.wsHistory) >= 300 {
		s.wsHistory = s.wsHistory[1:]
	}
	s.wsHistory = append(s.wsHistory, item)
}
func (s *Server) listConnectionHistory(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	items := append([]connectionRecord{}, s.wsHistory...)
	s.mu.RUnlock()
	w.Header().Set("Cache-Control", "no-store")
	s.respondJSON(w, 200, items)
}
