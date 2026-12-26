package api

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"
	"webrtc-sip-gateway/internal/policy"
)

func TestRouteCacheAdminAndMembership(t *testing.T) {
	s := &Server{adminPassword: "test-only", MediaPolicies: &policy.Cache{}}
	a := &sessionMedia{Detail: policy.Detail{ID: "a"}}
	s.activeRoutes.rows = map[string]*sessionMedia{"a": a, "b": {Detail: policy.Detail{ID: "b"}}}
	s.activeRoutes.expires = time.Now().Add(time.Second)
	ids := []string{"b", "a"}
	r := httptest.NewRequest("GET", "/sessions", nil)
	if s.activeSessionProfiles(r, ids) != nil {
		t.Fatal("anonymous cache access")
	}
	r.Header.Set("Authorization", "Bearer test-only")
	if rows := s.activeSessionProfiles(r, ids); rows["a"] != a {
		t.Fatal("missing cached row")
	}
	if sameActiveSet(s.activeRoutes.rows, []string{"b", "c"}) || sameActiveSet(s.activeRoutes.rows, []string{"b"}) {
		t.Fatal("cache mismatch")
	}
	s.activeRoutes.invalidate()
	if rows := s.activeSessionProfiles(r, ids); rows != nil {
		t.Fatal("stale cache")
	}
	s.activeRoutes.loading = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if rows := s.activeSessionProfiles(r.WithContext(ctx), ids); rows != nil {
		t.Fatal("cancelled reader")
	}
}
