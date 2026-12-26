package api

import (
	"net/http"
	"testing"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
	"webrtc-sip-gateway/internal/sip"
)

func TestSessionsExposeNegotiatedCodecs(t *testing.T) {
	trunk := makeTestTrunk(57, "57575757-5757-4575-8575-575757575757")
	tm := &apiHandlerTrunkManagerStub{byID: map[int64]*sip.Trunk{57: trunk}}
	srv, mgr := newAPIHandlerTestServer(t, tm, nil, nil)

	sess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	sess.SetCallInfo("outbound", "1001", "0812345678", "call-codecs")
	sess.SetSIPAuthContext("trunk", "", 57, "sip.example.com", "1001", "secret", 5060)
	sess.SetState(session.StateActive)
	sess.SetMediaCodec("audio", "audio/opus")
	sess.SetMediaCodec("video", "video/H264")

	rr := doRequest(t, srv.handleListSessions, http.MethodGet, "/sessions", "", nil)
	items := assertJSONDecode[[]SessionResponse](t, rr, http.StatusOK)
	if len(items) != 1 {
		t.Fatalf("expected 1 session, got %d", len(items))
	}
	if items[0].AudioCodec != "Opus" || items[0].VideoCodec != "H264" {
		t.Fatalf("list sessions codecs = (%q, %q), want (Opus, H264)", items[0].AudioCodec, items[0].VideoCodec)
	}

	rr = doRequest(t, srv.handleGetSession, http.MethodGet, "/sessions/x", "", map[string]string{"sessionId": sess.ID})
	out := assertJSONDecode[SessionResponse](t, rr, http.StatusOK)
	if out.AudioCodec != "Opus" || out.VideoCodec != "H264" {
		t.Fatalf("get session codecs = (%q, %q), want (Opus, H264)", out.AudioCodec, out.VideoCodec)
	}
}
