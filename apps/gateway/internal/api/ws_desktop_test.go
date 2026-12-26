package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"webrtc-sip-gateway/internal/auth"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

func desktopFixture(t *testing.T) (*Server, *WSClient, WSMessage) {
	t.Helper()
	s := newAgentTestServer(t, &agentTrunkManagerStub{})
	old := newAgentWSClient()
	s.wsConnections[old] = struct{}{}
	s.handleWSAgentRegister(old, WSMessage{Type: "agent_register", SIPDomain: "sip.example.com", SIPUsername: "1001", SIPPassword: "fixture", DesktopResume: true})
	reg := readAgentWSMessages(t, old)[0]
	if reg.Capabilities == nil || !reg.Capabilities.Resume || len(reg.ResumeToken) != 64 {
		t.Fatal("missing negotiated key")
	}
	sess, err := s.sessionMgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	sess.UpdateState(session.StateActive)
	sess.SetSIPAuthContext("trunk", "", 99, "", "", "", 0)
	s.bindClientSession(old, sess.ID)
	s.detachWSClient(old)
	s.cleanupAgentPresence(old)
	if !s.desktopWaiting(99) || sess.GetState() == session.StateEnded {
		t.Fatal("premature teardown")
	}
	c := newAgentWSClient()
	s.wsConnections[c] = struct{}{}
	s.bindAgentClient(c, 99)
	s.issueDesktopKey(c, true)
	return s, c, WSMessage{Type: "resume", SessionID: sess.ID, SDP: "fixture", ResumeToken: reg.ResumeToken}
}
func TestDesktopLease(t *testing.T) {
	s, c, m := desktopFixture(t)
	l := s.desktopLeases[m.SessionID]
	c.authClaims = &auth.VerifiedClaims{Issuer: "fixture", Subject: "different"}
	if s.claimDesktop(c, m) {
		t.Fatal("different identity accepted")
	}
	c.authClaims = nil
	wrong := m
	wrong.ResumeToken = strings.Repeat("0", 64)
	if s.claimDesktop(c, wrong) {
		t.Fatal("invalid token accepted")
	}
	stranger := newAgentWSClient()
	s.wsConnections[stranger] = struct{}{}
	s.bindAgentClient(stranger, 100)
	s.issueDesktopKey(stranger, true)
	if s.claimDesktop(stranger, m) {
		t.Fatal("different trunk accepted")
	}
	if ok, _ := s.allowAgentWSMessage(c, m); !ok || !s.claimDesktop(c, m) {
		t.Fatal("resume rejected")
	}
	s.expireDesktop(m.SessionID, l)
	if !s.clientOwnsSession(c, m.SessionID) || s.claimDesktop(c, m) {
		t.Fatal("ownership or replay")
	}
	sess, ok := s.sessionMgr.GetSession(m.SessionID)
	if !ok {
		t.Fatal("old timeout ended session")
	}
	s.forceEndSession(sess, "test")
}
func TestDesktopExpiry(t *testing.T) {
	s, c, m := desktopFixture(t)
	l := s.desktopLeases[m.SessionID]
	s.mu.Lock()
	l.until = time.Now().Add(-time.Second)
	s.mu.Unlock()
	if s.claimDesktop(c, m) {
		t.Fatal("expired token")
	}
	s.expireDesktop(m.SessionID, l)
	if _, ok := s.sessionMgr.GetSession(m.SessionID); ok {
		t.Fatal("call survived expiration")
	}
}

func TestDesktopDispatchResumeWithSDP(t *testing.T) {
	s, c, m := desktopFixture(t)
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeAudio, webrtc.RTPCodecTypeVideo} {
		if _, err = pc.AddTransceiverFromKind(kind); err != nil {
			t.Fatal(err)
		}
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	m.SDP = offer.SDP
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	s.handleWSMessage(c, data)
	for _, msg := range readAgentWSMessages(t, c) {
		if msg.Type == "resumed" && msg.SessionID == m.SessionID && msg.SDP != "" {
			if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: msg.SDP}); err != nil {
				t.Fatal(err)
			}
			s.sessionMgr.DeleteSession(m.SessionID)
			return
		}
	}
	t.Fatal("no usable SDP answer")
}

func TestDesktopInvalidSDPClearsLease(t *testing.T) {
	s, c, m := desktopFixture(t)
	s.handleWSResume(c, m)
	if s.clientOwnsSession(c, m.SessionID) || s.desktopWaiting(99) {
		t.Fatal("invalid handover retained ownership")
	}
	if _, ok := s.sessionMgr.GetSession(m.SessionID); ok {
		t.Fatal("failed resume left an orphaned call")
	}
}
