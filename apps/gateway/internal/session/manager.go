package session

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"webrtc-sip-gateway/internal/config"
)

// SIPKeyframeINFOSender sends in-dialog SIP INFO picture_fast_update for a session.
type SIPKeyframeINFOSender func(sess *Session, reason string)

// Manager manages multiple concurrent sessions
type Manager struct {
	flows           flowWindow
	bandwidth       bandwidthStore
	sessions        map[string]*Session
	config          *config.Config
	sipKeyframeINFO SIPKeyframeINFOSender
	iceEnded        ICEEndedHandler
	dtlsCerts       *dtlsCertCache
	iceMux          *iceMuxSet
	mu              sync.RWMutex
}

// SetICEEndedHandler is called from main once the API can end calls toward
// SIP. New sessions inherit it.
func (m *Manager) SetICEEndedHandler(fn ICEEndedHandler) {
	m.mu.Lock()
	m.iceEnded = fn
	m.mu.Unlock()
}

// NewManager creates a new session manager
func NewManager(cfg *config.Config) *Manager {
	var iceCfg config.WebRTCICEConfig
	if cfg != nil {
		iceCfg = cfg.SIP.WebRTCICE
	}
	return &Manager{
		sessions:  make(map[string]*Session),
		config:    cfg,
		dtlsCerts: newDTLSCertCache(),
		iceMux:    initManagerICEMuxes(iceCfg),
	}
}

// Close releases Manager-owned shared resources such as optional ICE UDP/TCP
// multiplexers. Safe to call multiple times.
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.flows.close()
	m.mu.Lock()
	mux := m.iceMux
	m.iceMux = nil
	m.mu.Unlock()
	if mux != nil {
		return mux.Close()
	}
	return nil
}

// CreateSession creates a new session with a WebRTC peer connection.
// NewSession (Pion API + DTLS cert + tracks) runs outside m.mu.Lock so
// concurrent call setups do not serialize on the manager mutex.
func (m *Manager) CreateSession(turnConfig config.TURNConfig) (*Session, error) {
	return m.createAndRegisterSession(turnConfig, false)
}

// CreateIncomingSession creates a lazy session for an incoming SIP call without
// allocating a Pion PeerConnection, DTLS certificate, ICE agent, or media tracks.
// Call sess.EnsurePeerConnection() when a WebSocket/REST offer actually arrives.
func (m *Manager) CreateIncomingSession(turnConfig config.TURNConfig) (*Session, error) {
	return m.createAndRegisterSession(turnConfig, true)
}

func (m *Manager) createAndRegisterSession(turnConfig config.TURNConfig, lazyPC bool) (*Session, error) {
	m.mu.RLock()
	cfg := m.config
	info := m.sipKeyframeINFO
	iceEnded := m.iceEnded
	dtlsCerts := m.dtlsCerts
	iceMux := m.iceMux
	m.mu.RUnlock()

	// Generate session ID (12 characters, base62)
	id := generateShortID()

	session := newBaseSession(id, cfg, turnConfig)
	session.bandwidth = &m.bandwidth
	session.path.disabled = cfg == nil || !cfg.DB.Enable
	if cfg != nil && cfg.SIP.BridgedABREnabled {
		session.listBridgeSessions = m.ListSessions
	}
	session.dtlsCerts = dtlsCerts
	session.iceMux = iceMux
	if !lazyPC {
		if err := session.EnsurePeerConnection(); err != nil {
			session.Close()
			return nil, err
		}
	}
	if info != nil {
		session.SetSIPKeyframeINFOSender(func(reason string) {
			info(session, reason)
		})
	}
	if iceEnded != nil {
		session.SetICEEndedHandler(iceEnded)
	}

	m.mu.Lock()
	if _, exists := m.sessions[id]; exists {
		m.mu.Unlock()
		session.Close()
		return nil, fmt.Errorf("session ID collision: %s", id)
	}
	if info == nil && m.sipKeyframeINFO != nil {
		latestInfo := m.sipKeyframeINFO
		session.SetSIPKeyframeINFOSender(func(reason string) {
			latestInfo(session, reason)
		})
	}
	if iceEnded == nil && m.iceEnded != nil {
		session.SetICEEndedHandler(m.iceEnded)
	}
	m.sessions[id] = session
	m.mu.Unlock()

	if lazyPC {
		fmt.Printf("[%s] Created new incoming session (lazy PeerConnection)\n", id)
	} else {
		fmt.Printf("[%s] Created new session\n", id)
	}
	return session, nil
}

// SetSIPKeyframeINFOSender is called from main once the SIP server can send
// in-dialog INFO. New sessions inherit the hook.
func (m *Manager) SetSIPKeyframeINFOSender(fn SIPKeyframeINFOSender) {
	m.mu.Lock()
	m.sipKeyframeINFO = fn
	m.mu.Unlock()
}

// CreateSessionForIncoming creates a new session for incoming SIP calls.
// Delegates to CreateIncomingSession so incoming INVITEs defer PeerConnection
// allocation until a client actually sends a WebRTC offer.
func (m *Manager) CreateSessionForIncoming(turnConfig config.TURNConfig) (*Session, error) {
	return m.CreateIncomingSession(turnConfig)
}

// GetSession retrieves a session by ID
func (m *Manager) GetSession(id string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	session, ok := m.sessions[id]
	return session, ok
}

// GetSessionBySIPCallID retrieves a session by SIP Call-ID
func (m *Manager) GetSessionBySIPCallID(callID string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, session := range m.sessions {
		_, _, _, sipCallID := session.GetCallInfo()

		if sipCallID == callID {
			return session, true
		}
	}
	return nil, false
}

// GetSessionByFromUsername retrieves active sessions by From username (agent SIP username)
// Used for @switch message handling to find the correct session
func (m *Manager) GetSessionByFromUsername(username string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, session := range m.sessions {
		_, fromField, _, _ := session.GetCallInfo()
		state := session.GetState()

		// Skip ended sessions
		if state == StateEnded {
			continue
		}

		// Check if username matches (exact match or contained in From field)
		// From field may be full SIP URI like "sip:00025@domain" or just "00025"
		if fromField == username || strings.Contains(fromField, username+"@") || strings.HasSuffix(fromField, ":"+username) {
			return session, true
		}
	}
	return nil, false
}

// DeleteSession removes a session and cleans up resources.
// The map lock is released before closing heavy resources (PeerConnection, sockets)
// to avoid blocking other session operations.
func (m *Manager) DeleteSession(id string) {
	m.mu.Lock()
	session, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	delete(m.sessions, id)
	m.mu.Unlock()

	// Removal under m.mu makes this the sole rollup, even for concurrent BYEs.
	m.flows.finish(session, time.Now())

	// Signal all session goroutines to stop (calls cancel() internally)
	session.SetState(StateEnded)

	session.CloseMediaTransports()
	ClosePeerConnectionAsync(session.DetachPeerConnection(), session.ID)

	fmt.Printf("[%s] Deleted session\n", id)
}

// ListSessions returns all active sessions
func (m *Manager) ListSessions() []*Session {
	m.mu.RLock()
	defer m.mu.RUnlock()

	sessions := make([]*Session, 0, len(m.sessions))
	for _, session := range m.sessions {
		sessions = append(sessions, session)
	}
	return sessions
}

const staleSessionThreshold = 60 * time.Second

// StartCleanup starts a background goroutine that periodically removes
// sessions stuck in StateEnded from the session map (prevents memory leak).
func (m *Manager) StartCleanup(ctx context.Context, interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				m.cleanupEndedSessions()
			case <-ctx.Done():
				return
			}
		}
	}()
}

func (m *Manager) cleanupEndedSessions() {
	now := time.Now()

	m.mu.Lock()
	var toCleanup []*Session
	var toDeleteIDs []string
	for id, sess := range m.sessions {
		if sess.GetState() == StateEnded {
			sess.mu.RLock()
			updatedAt := sess.UpdatedAt
			sess.mu.RUnlock()
			if now.Sub(updatedAt) > staleSessionThreshold {
				toDeleteIDs = append(toDeleteIDs, id)
				toCleanup = append(toCleanup, sess)
			}
		}
	}
	for _, id := range toDeleteIDs {
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	// Safety net: ensure resources are released outside lock
	for _, sess := range toCleanup {
		sess.CloseMediaTransports()
		ClosePeerConnectionAsync(sess.DetachPeerConnection(), sess.ID)
	}

	if len(toDeleteIDs) > 0 {
		fmt.Printf("[SessionManager] Cleaned up %d stale ended sessions\n", len(toDeleteIDs))
	}
}
