package callstats

import (
	"net"
	"sync"
	"testing"
	"time"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

type sink struct {
	mu      sync.Mutex
	samples []*logstore.StatsRecord
}

func (s *sink) RecordStats(v *logstore.StatsRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.samples = append(s.samples, v)
}

func TestFinalPathOnlyPersistsNewEvidence(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		prior, changed, off, noRTP bool
		want                       int
	}{
		{"before first tick", false, false, false, false, 1},
		{"already sampled", true, false, false, false, 1},
		{"source changed", true, true, false, false, 2},
		{"disabled during call", true, true, true, false, 1},
		{"no RTP", false, false, false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := session.NewManager(&config.Config{DB: config.DBConfig{Enable: true}})
			defer m.Close()
			a, err := m.CreateIncomingSession(config.TURNConfig{})
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			now := time.Now()
			packet := []byte{128, 111, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 1}
			peer := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 12000}
			store := new(sink)
			if !tc.noRTP {
				a.NoteSIPIngress(false, packet, peer, now)
			}
			if tc.prior {
				Record(store, a, now, 5*time.Second, false)
			}
			if tc.changed {
				peer.Port = 14000
				a.NoteSIPIngress(false, packet, peer, now.Add(20*time.Millisecond))
			}
			if tc.off {
				p := session.DefaultBandwidth()
				p.PathEvery = 0
				p.Revision = 1
				m.PublishBandwidth(p)
			}
			a.SetState(session.StateEnded)
			Record(store, a, now.Add(30*time.Millisecond), 5*time.Second, false)
			// A read by a live viewer must never count as a persistent sample.
			a.LivePath(now.Add(50*time.Millisecond), time.Second)
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() { Record(store, a, now.Add(100*time.Millisecond), 0, true) })
			}
			wg.Wait()
			Record(store, a, now.Add(20*time.Second), 5*time.Second, false)
			if len(store.samples) != tc.want {
				t.Fatalf("got %d stats, want %d", len(store.samples), tc.want)
			}
			if tc.want != 0 && (!tc.prior || tc.changed && !tc.off) {
				v := store.samples[tc.want-1]
				path, ok := v.Data["rtpPath"].(*session.PathSnapshot)
				if !ok || path.Peer[0] != peer.String() || v.Data["terminalPath"] != true || path.StepMS <= 0 {
					t.Fatalf("terminal path %#v", path)
				}
				if a.SamplePath(now.Add(10*time.Second), time.Second) != nil {
					t.Fatal("periodic duplicate after close")
				}
			}
		})
	}
}
