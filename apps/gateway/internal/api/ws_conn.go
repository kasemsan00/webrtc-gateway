package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"webrtc-sip-gateway/internal/auth"
	"webrtc-sip-gateway/internal/session"
	"webrtc-sip-gateway/internal/telemetry"
)

const (
	// Time allowed to write a message to the peer.
	writeWait = 10 * time.Second

	// Time allowed to read the next pong message from the peer.
	pongWait = 180 * time.Second

	// Send pings to peer with this period. Must be less than pongWait.
	pingPeriod = (pongWait * 9) / 10

	// Maximum message size allowed from peer.
	// Multi-video / dual screen-share SDP offers (3+ video m-lines plus ICE/TURN
	// candidates) routinely exceed 16 KB once JSON-escaped, so allow 256 KB to
	// avoid gorilla/websocket ErrReadLimit disconnects mid-call.
	maxMessageSize = 262144
)

// handleWebSocket handles WebSocket connections
func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	s.handleWebSocketConn(w, r, false, false, false)
}

func (s *Server) handlePublicWebSocket(w http.ResponseWriter, r *http.Request) {
	s.handleWebSocketConn(w, r, true, false, false)
}

func (s *Server) handleAgentWebSocket(w http.ResponseWriter, r *http.Request) {
	s.handleWebSocketConn(w, r, false, true, false)
}

func (s *Server) handleAgentDeviceWebSocket(w http.ResponseWriter, r *http.Request) {
	s.handleWebSocketConn(w, r, false, false, true)
}

func (s *Server) handleWebSocketConn(w http.ResponseWriter, r *http.Request, publicOnly, agentOnly, agentDeviceOnly bool) {
	req := r
	var provisioned *MobileSIPProvisionResult
	var releaseMobileAccount func()
	defer func() {
		if releaseMobileAccount != nil {
			releaseMobileAccount()
		}
	}()
	devicePlatform := ""
	if agentDeviceOnly {
		if !s.config.EnableAgentDeviceWS {
			http.NotFound(w, r)
			return
		}
		platform, ok := normalizeDevicePlatform(r.URL.Query().Get("devicePlatform"))
		if !ok || platform == "" {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		devicePlatform = platform
		rawToken := strings.TrimSpace(r.URL.Query().Get("access_token"))
		if rawToken != "" {
			if s.tokenVerifier == nil {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			realmHint := extractAuthRealmHint(r)
			claims, err := s.tokenVerifier.VerifyToken(r.Context(), rawToken, realmHint)
			if err != nil {
				log.Printf("Agent-device WebSocket auth rejected: hint=%s err=%v", realmHint, err)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			log.Printf("Agent-device WebSocket auth accepted: hint=%s realm=%s sub=%s platform=%s", realmHint, claims.Realm, claims.Subject, platform)
			req = withAuthClaims(r, claims)
		} else {
			log.Printf("Agent-device WebSocket accepted without JWT: remote=%s platform=%s", r.RemoteAddr, platform)
		}
	} else if agentOnly {
		rawToken := strings.TrimSpace(r.URL.Query().Get("access_token"))
		if rawToken != "" {
			if s.tokenVerifier == nil {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			realmHint := extractAuthRealmHint(r)
			claims, err := s.tokenVerifier.VerifyToken(r.Context(), rawToken, realmHint)
			if err != nil {
				log.Printf("Agent WebSocket auth rejected: hint=%s err=%v", realmHint, err)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			log.Printf("Agent WebSocket auth accepted: hint=%s realm=%s sub=%s", realmHint, claims.Realm, claims.Subject)
			req = withAuthClaims(r, claims)
		} else {
			log.Printf("Agent WebSocket connection accepted: remote=%s", r.RemoteAddr)
		}
	} else if s.tokenVerifier != nil && !publicOnly {
		rawToken := strings.TrimSpace(r.URL.Query().Get("access_token"))
		if rawToken == "" {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		realmHint := extractAuthRealmHint(r)
		claims, err := s.tokenVerifier.VerifyToken(r.Context(), rawToken, realmHint)
		if err != nil {
			log.Printf("WebSocket auth rejected: hint=%s err=%v", realmHint, err)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		log.Printf("WebSocket auth accepted: hint=%s realm=%s sub=%s", realmHint, claims.Realm, claims.Subject)
		if s.mobileProvisioner != nil && claims.Realm == auth.TokenRealmUser {
			release, reserved := s.reserveMobileAccount(claims.Subject)
			if !reserved {
				http.Error(w, "Account operation in progress; retry connection", http.StatusConflict)
				return
			}
			releaseMobileAccount = release
			devicePlatform, ok := normalizeDevicePlatform(r.URL.Query().Get("devicePlatform"))
			if !ok || devicePlatform == "" {
				log.Printf("WebSocket mobile SIP provisioning rejected: sub=%s stage=device_platform", claims.Subject)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			startedAt := time.Now()
			result, err := s.mobileProvisioner.ProvisionMobileSIPTrunk(r.Context(), rawToken, claims, devicePlatform)
			if err != nil {
				log.Printf("WebSocket mobile SIP provisioning rejected: sub=%s stage=provision elapsed=%s err=%v", claims.Subject, time.Since(startedAt).Round(10*time.Millisecond), err)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			provisioned = result
			trunkID := int64(0)
			if result != nil {
				trunkID = result.TrunkID
			}
			log.Printf("WebSocket mobile SIP provisioning accepted: sub=%s trunkID=%d elapsed=%s", claims.Subject, trunkID, time.Since(startedAt).Round(10*time.Millisecond))
		}
		req = withAuthClaims(r, claims)
	} else if publicOnly {
		log.Printf("Public WebSocket connection accepted: remote=%s", r.RemoteAddr)
	}

	conn, err := s.upgrader.Upgrade(w, req, nil)
	if err != nil {
		log.Printf("WebSocket upgrade error: %v", err)
		return
	}
	defer conn.Close()

	client := &WSClient{
		clientInfo:      requestClientInfo(r),
		answerIceV1:     agentOnly && r.URL.Query().Get("answerIceV1") == "1",
		legacyNative:    agentOnly && r.UserAgent() == "" && r.Header.Get("Origin") == "",
		conn:            conn,
		clientID:        uuid.NewString(),
		send:            make(chan []byte, 256),
		ownedSessionIDs: make(map[string]struct{}),
		pendingIncoming: make(map[string]struct{}),
		availability:    clientAvailabilityIdle,
		callState:       string(session.StateNew),
		ConnectedAt:     time.Now(),
		publicOnly:      publicOnly,
		agentOnly:       agentOnly,
		agentDeviceOnly: agentDeviceOnly,
		devicePlatform:  devicePlatform,
	}
	if claims, ok := AuthClaimsFromContext(req.Context()); ok {
		client.authClaims = claims
	}
	if provisioned != nil && provisioned.TrunkID > 0 {
		client.trunkResolved = true
		client.resolvedTrunkID = provisioned.TrunkID
		client.mobileTrunkID = provisioned.TrunkID
	}
	s.mu.Lock()
	s.wsConnections[client] = struct{}{}
	s.mu.Unlock()
	if releaseMobileAccount != nil {
		releaseMobileAccount()
		releaseMobileAccount = nil
	}
	s.recordConnection(client, "connected")
	s.notifyWSClientChanged("connected", client)
	_ = telemetry.Log(req.Context(), telemetry.LogEvent{Severity: telemetry.SeverityInfo, Component: "websocket", Name: "websocket.connected", Outcome: "success", Reason: "none"})

	// Start write pump
	go s.wsWritePump(client)
	if provisioned != nil && provisioned.TrunkID > 0 {
		s.sendWSMessage(client, WSMessage{
			Type:          "trunk_resolved",
			TrunkID:       provisioned.TrunkID,
			TrunkPublicID: provisioned.TrunkPublicID,
		})
	}

	conn.SetReadLimit(maxMessageSize)
	conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		s.mu.Lock()
		client.lastPong = time.Now()
		s.mu.Unlock()
		if s.config.DebugWebSocket {
			fmt.Printf("[WebSocket] 🏓 Received native pong from client (sessionID=%s)\n", client.sessionID)
		}
		conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})

	disconnectReason := "peer_closed"
	// Read messages
	for {
		_, message, err := conn.ReadMessage()
		if err != nil {
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				disconnectReason = "connection_lost"
			}
			switch {
			case errors.Is(err, websocket.ErrReadLimit):
				disconnectReason = "read_limit_exceeded"
				log.Printf("WebSocket read limit exceeded (limit=%d bytes, clientID=%s, sessionID=%s): %v",
					maxMessageSize, client.clientID, client.sessionID, err)
			case websocket.IsUnexpectedCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseAbnormalClosure, websocket.CloseNoStatusReceived):
				log.Printf("WebSocket error: %v", err)
			case !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseAbnormalClosure, websocket.CloseNoStatusReceived):
				log.Printf("WebSocket read error (clientID=%s, sessionID=%s): %v", client.clientID, client.sessionID, err)
			}
			break
		}

		s.mu.Lock()
		client.lastMessage = time.Now()
		s.mu.Unlock()
		s.handleWSMessage(client, message)
	}

	// Detach the socket from all live-client indexes before doing SIP cleanup.
	// Cleanup can involve BYE/CANCEL/UNREGISTER network I/O; keeping the client
	// indexed until that work completes lets a closed agent remain an incoming
	// call recipient and can leave trunk refcounts stale after a reconnect.
	s.recordConnection(client, disconnectReason)
	s.detachWSClient(client)

	// Agent presence cleanup may hang up calls and unregister the trunk. The
	// client is already absent from notification maps at this point.
	// Agent-device presence is sticky: hang up owned sessions only.
	if client.agentDeviceOnly {
		s.cleanupAgentDevicePresence(client)
	} else {
		s.cleanupAgentPresence(client)
	}
	s.notifyWSClientChanged("disconnected", client)
	_ = telemetry.Log(context.Background(), telemetry.LogEvent{Severity: telemetry.SeverityInfo, Component: "websocket", Name: "websocket.disconnected", Outcome: "success", Reason: disconnectReason})
}

// detachWSClient removes a connection from all in-memory routing indexes. It
// deliberately does not mutate the client's trunk/session fields; presence
// cleanup owns those transitions and can still use the snapshot safely.
func (s *Server) detachWSClient(client *WSClient) {
	if client == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.parkDesktopLocked(client)
	delete(s.wsConnections, client)
	for sessionID := range client.ownedSessionIDs {
		if s.wsClients[sessionID] == client {
			delete(s.wsClients, sessionID)
		}
	}
	if client.sessionID != "" && s.wsClients[client.sessionID] == client {
		delete(s.wsClients, client.sessionID)
	}
}

// wsWritePump pumps messages from the send channel to the WebSocket connection
// wsWritePump pumps messages from the send channel to the WebSocket connection
func (s *Server) wsWritePump(client *WSClient) {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		client.conn.Close()
	}()

	for {
		select {
		case message, ok := <-client.send:
			client.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				// The hub closed the channel.
				client.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}

			w, err := client.conn.NextWriter(websocket.TextMessage)
			if err != nil {
				return
			}
			w.Write(message)

			if err := w.Close(); err != nil {
				return
			}

			// Send any queued messages as SEPARATE WebSocket frames
			// (Don't concatenate into single frame - causes JSON parse errors)
			n := len(client.send)
			for i := 0; i < n; i++ {
				queuedMsg := <-client.send
				client.conn.SetWriteDeadline(time.Now().Add(writeWait))
				if err := client.conn.WriteMessage(websocket.TextMessage, queuedMsg); err != nil {
					return
				}
			}
		case <-ticker.C:
			client.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if s.config.DebugWebSocket {
				fmt.Printf("[WebSocket] 🏓 Sending native ping to client (sessionID=%s)\n", client.sessionID)
			}
			if err := client.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
