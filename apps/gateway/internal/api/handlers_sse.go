package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"webrtc-sip-gateway/internal/sip"
)

type TrunkStreamEvent struct {
	Type    string `json:"type"`
	TrunkID *int64 `json:"trunkId,omitempty"`
	At      string `json:"at"`
}

type SessionStreamEvent struct {
	Type      string  `json:"type"`
	SessionID *string `json:"sessionId,omitempty"`
	At        string  `json:"at"`
}

type WSClientStreamEvent struct {
	Type     string            `json:"type"`
	ClientID string            `json:"clientId"`
	At       string            `json:"at"`
	Client   *WSClientResponse `json:"client,omitempty"`
}

func (s *Server) notifyTrunkListChanged(eventType string, trunkID *int64) {
	payload, err := json.Marshal(TrunkStreamEvent{
		Type:    eventType,
		TrunkID: trunkID,
		At:      time.Now().Format(time.RFC3339Nano),
	})
	if err != nil {
		return
	}
	s.broadcastTrunkStream(payload)
}

// AttachTrunkListChangeCallback wires TrunkManager state changes to the trunk SSE stream.
func (s *Server) AttachTrunkListChangeCallback(tm *sip.TrunkManager) {
	if tm == nil {
		return
	}
	tm.SetTrunkListChangeCallback(func(eventType string, trunkIDs []int64) {
		for _, id := range trunkIDs {
			tid := id
			s.notifyTrunkListChanged(eventType, &tid)
		}
	})
}

func (s *Server) notifySessionListChanged(eventType string, sessionID *string) {
	payload, err := json.Marshal(SessionStreamEvent{
		Type:      eventType,
		SessionID: sessionID,
		At:        time.Now().Format(time.RFC3339Nano),
	})
	if err != nil {
		return
	}
	s.broadcastSessionStream(payload)
}

func (s *Server) notifyWSClientChanged(eventType string, client *WSClient) {
	if client == nil {
		return
	}
	s.mu.RLock()
	resp := s.buildWSClientResponse(client)
	s.mu.RUnlock()
	s.populateClientCalls(&resp)
	payload, err := json.Marshal(WSClientStreamEvent{
		Type:     eventType,
		ClientID: client.clientID,
		At:       time.Now().Format(time.RFC3339Nano),
		Client:   &resp,
	})
	if err != nil {
		return
	}
	s.broadcastWSClientStream(payload)
}

func (s *Server) buildWSClientResponse(client *WSClient) WSClientResponse {
	resp := WSClientResponse{
		ClientInfo:      client.connectionInfo(),
		ClientID:        client.clientID,
		ConnectedAt:     client.ConnectedAt.Format(time.RFC3339),
		TrunkResolved:   client.trunkResolved,
		ResolvedTrunkID: client.resolvedTrunkID,
		Availability:    client.availability,
		CallState:       client.callState,
		PublicOnly:      client.publicOnly,
		AgentOnly:       client.agentOnly,
		AgentDeviceOnly: client.agentDeviceOnly,
		MultiCall:       client.multiCall,
		MultiVideo:      client.multiVideo,
		ActiveCalls:     client.activeCalls,
		DevicePlatform:  client.devicePlatform,
	}
	if client.agentOnly {
		resp.PresenceMode = "ephemeral"
		if client.resolvedTrunkID > 0 {
			resp.AgentTrunkRefCount = s.agentTrunkRefCountLocked(client.resolvedTrunkID)
		}
	} else if client.agentDeviceOnly {
		resp.PresenceMode = "sticky"
	} else if client.publicOnly {
		resp.PresenceMode = "public"
	} else {
		resp.PresenceMode = "sticky"
	}
	if !client.lastMessage.IsZero() {
		resp.LastMessage = client.lastMessage.UTC().Format(time.RFC3339)
	}
	if !client.lastPong.IsZero() {
		resp.LastPong = client.lastPong.UTC().Format(time.RFC3339)
	}
	for id := range client.ownedSessionIDs {
		if s.wsClients[id] == client {
			resp.SessionIDs = append(resp.SessionIDs, id)
		}
	}
	if client.sessionID != "" {
		resp.SessionID = client.sessionID
	}
	if client.authClaims != nil {
		resp.AuthSubject = client.authClaims.Subject
	}
	if s.trunkManager != nil && client.resolvedTrunkID > 0 {
		if trunkRaw, ok := s.trunkManager.GetTrunkByID(client.resolvedTrunkID); ok {
			if trunk, ok := trunkRaw.(*sip.Trunk); ok && trunk != nil {
				// Account identity fields are immutable on cached trunks; refreshes
				// replace the cache entry. Avoid reading mutable registration state.
				resp.ResolvedTrunkPublicID = trunk.PublicID
				resp.SIPUsername = trunk.Username
				resp.SIPDomain = trunk.Domain
				resp.SIPPort = trunk.Port
			}
		}
	}
	if resp.SIPUsername == "" && s.sessionMgr != nil && client.sessionID != "" {
		if sess, ok := s.sessionMgr.GetSession(client.sessionID); ok {
			_, _, _, domain, username, _, port := sess.GetSIPAuthContext()
			resp.SIPUsername = username
			resp.SIPDomain = domain
			resp.SIPPort = port
		}
	}
	return resp
}

// agentTrunkRefCountLocked returns refcount; caller must hold s.mu (RLock or Lock)
// when used from buildWSClientResponse which already holds RLock via notify path.
// For notifyWSClientChanged it RLocks then calls build — so we need a version that
// does not take the lock again. Use unlocked helper when lock already held.
func (s *Server) agentTrunkRefCountLocked(trunkID int64) int {
	if s.agentTrunkBindings == nil {
		return 0
	}
	return len(s.agentTrunkBindings[trunkID])
}

func (s *Server) writeSSE(w http.ResponseWriter, eventName string, payload []byte) error {
	if _, err := fmt.Fprintf(w, "event: %s\n", eventName); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
		return err
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}

func (s *Server) handleTrunkStream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		s.respondError(w, http.StatusInternalServerError, "Streaming unsupported")
		return
	}

	id, ch := s.subscribeTrunkStream()
	defer s.unsubscribeTrunkStream(id)

	connectedPayload, _ := json.Marshal(TrunkStreamEvent{
		Type: "connected",
		At:   time.Now().Format(time.RFC3339Nano),
	})
	if err := s.writeSSE(w, "connected", connectedPayload); err != nil {
		return
	}

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case payload := <-ch:
			if err := s.writeSSE(w, "trunk", payload); err != nil {
				return
			}
		case <-heartbeat.C:
			heartbeatPayload, _ := json.Marshal(TrunkStreamEvent{
				Type: "heartbeat",
				At:   time.Now().Format(time.RFC3339Nano),
			})
			if err := s.writeSSE(w, "heartbeat", heartbeatPayload); err != nil {
				return
			}
		}
	}
}

func (s *Server) handleSessionStream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		s.respondError(w, http.StatusInternalServerError, "Streaming unsupported")
		return
	}

	id, ch := s.subscribeSessionStream()
	defer s.unsubscribeSessionStream(id)

	connectedPayload, _ := json.Marshal(SessionStreamEvent{
		Type: "connected",
		At:   time.Now().Format(time.RFC3339Nano),
	})
	if err := s.writeSSE(w, "connected", connectedPayload); err != nil {
		return
	}

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case payload := <-ch:
			if err := s.writeSSE(w, "session", payload); err != nil {
				return
			}
		case <-heartbeat.C:
			heartbeatPayload, _ := json.Marshal(SessionStreamEvent{
				Type: "heartbeat",
				At:   time.Now().Format(time.RFC3339Nano),
			})
			if err := s.writeSSE(w, "heartbeat", heartbeatPayload); err != nil {
				return
			}
		}
	}
}

func (s *Server) handleWSClientsStream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		s.respondError(w, http.StatusInternalServerError, "Streaming unsupported")
		return
	}

	id, ch := s.subscribeWSClientStream()
	defer s.unsubscribeWSClientStream(id)

	connectedPayload, _ := json.Marshal(WSClientStreamEvent{
		Type: "connected",
		At:   time.Now().Format(time.RFC3339Nano),
	})
	if err := s.writeSSE(w, "connected", connectedPayload); err != nil {
		return
	}

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case payload := <-ch:
			if err := s.writeSSE(w, "ws-client", payload); err != nil {
				return
			}
		case <-heartbeat.C:
			heartbeatPayload, _ := json.Marshal(WSClientStreamEvent{
				Type: "heartbeat",
				At:   time.Now().Format(time.RFC3339Nano),
			})
			if err := s.writeSSE(w, "heartbeat", heartbeatPayload); err != nil {
				return
			}
		}
	}
}

func (s *Server) populateClientCalls(resp *WSClientResponse) {
	if s.sessionMgr == nil {
		return
	}
	for _, id := range resp.SessionIDs {
		if call, ok := s.sessionMgr.GetSession(id); ok {
			if resp.CallStates == nil {
				resp.CallStates = make(map[string]string)
			}
			resp.CallStates[id] = call.OperatorState()
		}
	}
}
