package session

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestFirstVideoDestination(t *testing.T) {
	for _, mode := range []string{"ready", "cancel", "timeout", "active", "inbound"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := &Session{ctx: ctx, Direction: "outbound", State: StateConnecting, mediaForwardReady: true}
			if mode == "active" {
				s.State = StateActive
			}
			if mode == "inbound" {
				s.Direction = "inbound"
			}
			limit := 5 * time.Second
			if mode == "timeout" {
				limit = 10 * time.Millisecond
			}
			done := make(chan struct{})
			go func() { s.waitForFirstVideoDestination(limit); close(done) }()
			if mode == "ready" || mode == "cancel" {
				deadline := time.Now().Add(time.Second)
				for {
					s.mu.RLock()
					waiting := s.firstVideoDest != nil
					s.mu.RUnlock()
					if waiting {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("reader did not arm")
					}
					time.Sleep(time.Millisecond)
				}
				if mode == "cancel" {
					cancel()
				} else {
					s.SetAsteriskEndpoints(nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1234})
				}
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("reader blocked")
			}
			s.mu.RLock()
			defer s.mu.RUnlock()
			if s.firstVideoDest != nil || s.uplinkVideoOpenLocked() {
				t.Fatal("stale waiter or IDR gate bypassed")
			}
		})
	}
}
