package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

func TestHandleGetSessionDiagnostics(t *testing.T) {
	mgr := session.NewManager(nil)
	sess, err := mgr.CreateIncomingSession(config.TURNConfig{Server: "turn:example.com:3478"})
	if err != nil {
		t.Fatalf("CreateIncomingSession: %v", err)
	}
	sess.SetCallInfo("outbound", "00025", "9999", "sip-diag-1")
	sess.SetMediaCodec("audio", "audio/opus")
	sess.SetMediaCodec("video", "video/H264")

	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, nil, nil, nil, nil)

	router := mux.NewRouter()
	router.HandleFunc("/api/sessions/{sessionId}/diagnostics", srv.handleGetSessionDiagnostics).Methods("GET")

	t.Run("returns live diagnostics for active session", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+sess.ID+"/diagnostics", nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
		}
		var resp SessionDiagnosticsResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if resp.SessionID != sess.ID || resp.To != "9999" || resp.Direction != "outbound" {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if !resp.Transport.TURNConfigured {
			t.Fatalf("expected TURNConfigured=true")
		}
	})

	t.Run("returns 404 for unknown session", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/sessions/does-not-exist/diagnostics", nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rr.Code)
		}
	})
}
