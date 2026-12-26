package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"webrtc-sip-gateway/internal/session"
)

func TestBandwidthAdmin(t *testing.T) {
	s := &Server{adminPassword: "fixture"}
	for _, tc := range []struct {
		body  string
		admin bool
		want  int
	}{{"{}", false, 403}, {"{}", true, 400}, {`{"revision":1,"minKbps":1}`, true, 400}, {`{"unknown":2}`, true, 400}} {
		r := httptest.NewRequest("PUT", "/", strings.NewReader(tc.body))
		if tc.admin {
			r.Header.Set("Authorization", "Bearer fixture")
		}
		w := httptest.NewRecorder()
		s.handleBandwidth(w, r)
		if w.Code != tc.want {
			t.Fatal(w.Code)
		}
	}
}

func TestAgentVideoProfileFields(t *testing.T) {
	s := &Server{sessionMgr: &session.Manager{}}
	w := httptest.NewRecorder()
	s.handleAgentVideoProfile(w, httptest.NewRequest("GET", "/", nil))
	var profile map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &profile); err != nil {
		t.Fatal(err)
	}
	if len(profile) != 5 || profile["minBitrateKbps"] != float64(140) || profile["videoDegradationPreference"] != "maintain-framerate" {
		t.Fatal(profile)
	}
	w = httptest.NewRecorder()
	s.handleBandwidthLive(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 403 {
		t.Fatal("live data exposed")
	}
}
