package session

import (
	"testing"
	"time"
)

func TestPulseAndCallEvidence(t *testing.T) {
	now := time.Now()
	s := &Session{State: StateActive, answeredAt: now.Add(-time.Minute)}
	if p := s.MediaPulse(now, true); p.AudioIn != -1 || p.AudioGap || p.VideoGap {
		t.Fatal(p)
	}
	s.liveMedia.audioInLastAt.Store(now.Add(-10 * time.Second).UnixNano())
	s.Held = true
	if s.MediaPulse(now, true).AudioGap {
		t.Fatal("hold")
	}
	s.Held = false
	if !s.MediaPulse(now, true).AudioGap {
		t.Fatal("missing signal")
	}
	s.liveMedia.audioInLastAt.Store(now.UnixNano())
	if s.MediaPulse(now, true).AudioGap {
		t.Fatal("recovered")
	}
	m := map[string]any{}
	s.AddCallEvidence(m)
	if m["audioGap"] != true || m["answeredAt"] == nil {
		t.Fatal(m)
	}
}
