package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"time"
	"webrtc-sip-gateway/internal/session"
)

// Bind the opaque token to the authenticated identity when one is present.
// Tokenless SIP registration remains supported without a separate login.
func desktopDigest(c *WSClient, token string) [32]byte {
	if claims := c.authClaims; claims != nil {
		return sha256.Sum256([]byte(token + "\x00" + claims.Issuer + "\x00" + claims.Subject))
	}
	return sha256.Sum256([]byte(token))
}

type desktopCapabilities struct {
	Resume bool `json:"resume"`
}
type desktopLease struct {
	trunk int64
	key   [32]byte
	until time.Time
}

func (s *Server) issueDesktopKey(c *WSClient, opt bool) (string, *desktopCapabilities) {
	var key [32]byte
	var token string
	var caps *desktopCapabilities
	if opt {
		var raw [32]byte
		rand.Read(raw[:])
		token = hex.EncodeToString(raw[:])
		key = desktopDigest(c, token)
		caps = &desktopCapabilities{true}
	}
	s.mu.Lock()
	c.desktopKey = key
	s.mu.Unlock()
	return token, caps
}

// Caller holds s.mu. Publish the lease before removing the socket from routing.
func (s *Server) parkDesktopLocked(c *WSClient) {
	if !c.agentOnly || !c.trunkResolved || c.desktopKey == [32]byte{} || len(c.ownedSessionIDs) != 1 || s.sessionMgr == nil {
		return
	}
	id := c.sessionID
	if s.wsClients[id] != c {
		return
	}
	sess, ok := s.sessionMgr.GetSession(id)
	if !ok || sess == nil {
		return
	}
	state := sess.GetState()
	if state != session.StateActive && state != session.StateReconnecting {
		return
	}
	_, _, trunk, _, _, _, _ := sess.GetSIPAuthContext()
	if trunk <= 0 || trunk != c.resolvedTrunkID {
		return
	}
	if s.desktopLeases == nil {
		s.desktopLeases = make(map[string]*desktopLease)
	}
	lease := &desktopLease{trunk, c.desktopKey, time.Now().Add(30 * time.Second)}
	s.desktopLeases[id] = lease
	time.AfterFunc(time.Until(lease.until), func() { s.expireDesktop(id, lease) })
}

func (s *Server) expireDesktop(id string, lease *desktopLease) {
	s.mu.Lock()
	if s.desktopLeases[id] != lease {
		s.mu.Unlock()
		return
	}
	delete(s.desktopLeases, id)
	owned := s.wsClients[id] != nil
	s.mu.Unlock()
	if !owned {
		if sess, ok := s.sessionMgr.GetSession(id); ok {
			s.forceEndSession(sess, "desktop_resume_timeout")
		}
	}
	s.cleanupUnusedAgentTrunk(lease.trunk, "desktop_resume_timeout")
}

func (s *Server) desktopProtected(id string, c *WSClient) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.desktopLeases[id] != nil || (s.wsClients[id] != nil && s.wsClients[id] != c)
}

func (s *Server) desktopWaiting(trunk int64) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, l := range s.desktopLeases {
		if l.trunk == trunk {
			return true
		}
	}
	return false
}

func (s *Server) desktopCanResume(c *WSClient, m WSMessage) (bool, string) {
	if len(m.ResumeToken) != 64 || m.SDP == "" || m.SessionID == "" {
		return false, "Resume unavailable"
	}
	digest := desktopDigest(c, m.ResumeToken)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !c.agentOnly || !c.trunkResolved || c.desktopKey == [32]byte{} || len(c.ownedSessionIDs) > 0 {
		return false, "Resume unavailable"
	}
	if lease := s.desktopLeases[m.SessionID]; lease != nil && lease.trunk == c.resolvedTrunkID && time.Now().Before(lease.until) && subtle.ConstantTimeCompare(lease.key[:], digest[:]) == 1 {
		return true, ""
	}
	// A route switch can leave the previous TCP connection half-open.
	if old := s.wsClients[m.SessionID]; old != nil && old != c && old.agentOnly && old.resolvedTrunkID == c.resolvedTrunkID && len(old.ownedSessionIDs) == 1 && subtle.ConstantTimeCompare(old.desktopKey[:], digest[:]) == 1 {
		return true, ""
	}
	return false, "Resume unavailable"
}

func (s *Server) claimDesktop(c *WSClient, m WSMessage) bool {
	if ok, _ := s.desktopCanResume(c, m); !ok {
		return false
	}
	digest := desktopDigest(c, m.ResumeToken)
	s.mu.RLock()
	old := s.wsClients[m.SessionID]
	var closeOld bool
	if old != nil && old != c && old.conn != nil && old.agentOnly && old.resolvedTrunkID == c.resolvedTrunkID && subtle.ConstantTimeCompare(old.desktopKey[:], digest[:]) == 1 {
		closeOld = true
	}
	s.mu.RUnlock()
	if closeOld {
		_ = old.conn.Close()
		for i := 0; i < 100; i++ {
			s.mu.RLock()
			gone := s.wsClients[m.SessionID] != old
			s.mu.RUnlock()
			if gone {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.desktopLeases[m.SessionID]
	if l == nil || !time.Now().Before(l.until) || l.trunk != c.resolvedTrunkID || !c.trunkResolved || s.wsClients[m.SessionID] != nil || len(c.ownedSessionIDs) > 0 || subtle.ConstantTimeCompare(l.key[:], digest[:]) != 1 {
		return false
	}
	if _, ok := s.wsConnections[c]; !ok {
		return false
	}
	delete(s.desktopLeases, m.SessionID)
	if c.ownedSessionIDs == nil {
		c.ownedSessionIDs = make(map[string]struct{})
	}
	c.ownedSessionIDs[m.SessionID] = struct{}{}
	c.sessionID = m.SessionID
	delete(c.pendingIncoming, m.SessionID)
	s.wsClients[m.SessionID] = c
	return true
}
