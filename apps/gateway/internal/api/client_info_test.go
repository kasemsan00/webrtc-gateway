package api

import (
	"net/http/httptest"
	"testing"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

func TestCallClientInfo(t *testing.T) {
	for _, v := range []struct {
		query, ua, want string
		inferred        bool
	}{
		{"devicePlatform=ios", "Mozilla/5.0 AppleWebKit/1", "ios", false},
		{"devicePlatform=android", "okhttp", "android", false},
		{"", "Mozilla/5.0 AppleWebKit/1 Electron/35", "electron", true},
		{"", "Mozilla/5.0 (Android) AppleWebKit/1", "web", true},
		{"clientPlatform=rust&clientOS=windows", "", "rust", false},
		{"clientPlatform=invalid", "", "", false},
	} {
		r := httptest.NewRequest("GET", "/ws?"+v.query, nil)
		r.Header.Set("User-Agent", v.ua)
		info := requestClientInfo(r)
		if info.ClientPlatform != v.want || info.ClientInferred != v.inferred {
			t.Errorf("%+v: %+v", v, info)
		}
	}
	c := &WSClient{legacyNative: true}
	c.applyAgentInfo(WSMessage{DesktopResume: true, MultiVideo: true, SFUVideo: true, FastDialV1: true, ScreenRecoveryV1: true})
	if c.clientInfo.ClientPlatform != "rust" || !c.clientInfo.ClientInferred {
		t.Fatal(c.clientInfo)
	}
	c.applyAgentInfo(WSMessage{ClientPlatform: "rust", ClientOS: "windows", ClientVersion: "0.3.0"})
	s := &Server{sessionMgr: session.NewManager(&config.Config{}), wsClients: map[string]*WSClient{}}
	sess, err := s.sessionMgr.CreateIncomingSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	s.bindClientSession(c, sess.ID)
	s.unbindClientSession(c, sess.ID)
	meta := s.buildSessionMeta(sess, "api")
	saved := overviewFromRecord(&logstore.SessionRecord{Meta: meta})
	if saved.ClientInfo != c.clientInfo || saved.ClientInferred || saved.ClientVersion != "0.3.0" {
		t.Fatal(saved.ClientInfo)
	}
}

func TestWSClientPlatformBeforeCall(t *testing.T) {
	s := &Server{}
	c := &WSClient{clientInfo: session.ClientInfo{ClientPlatform: "electron", ClientInferred: true}}
	if resp := s.buildWSClientResponse(c); resp.ClientPlatform != "electron" || !resp.ClientInferred {
		t.Fatal(resp)
	}
	c.devicePlatform = "ios"
	if resp := s.buildWSClientResponse(c); resp.ClientPlatform != "ios" || resp.ClientInferred {
		t.Fatal(resp)
	}
}
