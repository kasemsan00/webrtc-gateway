package session

import (
	"bytes"
	"encoding/binary"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"io"
	"testing"
	"time"
)

// Move only the test reader's arrival timestamps. No sleeping or real media.
type timedCameraStep struct {
	source    sliceReader
	reader    *queueIDRReader
	n         int
	age, idle time.Duration
}

func (r *timedCameraStep) Read(b []byte) (int, error) {
	if r.n == 2 && r.reader.chain != nil {
		t := time.Now()
		r.reader.chain.started = t.Add(-r.age)
		r.reader.chain.lastProgress = t.Add(-r.idle)
	}
	r.n++
	return r.source.Read(b)
}
func TestQueuePacedKeyframeRetainsOnlyCompleteBoundedNAL(t *testing.T) {
	for _, tc := range []struct {
		name      string
		age, idle int
		accept    bool
	}{
		{"ordinary", 23, 8, true},
		{"measured", 127, 45, true},
		{"spaced", 245, 82, true},
		{"stalled", 211, 181, false},
		{"repeated-progress", 360, 21, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fragments := fuaIDR(paddedNAL(0x65, 3000), 1000)
			input := &timedCameraStep{age: time.Duration(tc.age) * time.Millisecond, idle: time.Duration(tc.idle) * time.Millisecond}
			for i, f := range fragments {
				input.source.packets = append(input.source.packets, mode0SlicePacket(uint16(65000+i), 90000, i == 2, f))
			}
			input.source.packets = append(input.source.packets, mode0SlicePacket(65003, 93000, true, paddedNAL(0x41, 120)))
			s := &Session{State: StateActive}
			q := &queueTrace{monitor: true}
			q.answer.Store(time.Now().UnixMilli())
			s.queueVideo.Store(&queueTrace{peerView: q})
			r := &queueIDRReader{rtpByteReader: input, sess: s, lastPLI: time.Now()}
			input.reader = r
			buf := make([]byte, 2048)
			var seq []uint16
			for {
				n, err := r.Read(buf)
				if err == io.EOF {
					break
				}
				if err != nil || n < 12 {
					t.Fatal(err, n)
				}
				seq = append(seq, binary.BigEndian.Uint16(buf[2:]))
			}
			if q.assemblingUntil.Load() != 0 {
				t.Fatal("stuck PLI timer")
			}
			if tc.accept {
				if len(seq) != 4 || seq[0] != 65000 || seq[1] != 65001 || seq[2] != 65002 || q.dropped.Load() != 0 || q.assemblyTimeouts.Load() != 0 || q.assemblyPeak.Load() < uint32(tc.age) {
					t.Fatal(seq, q.dropped.Load(), q.assemblyPeak.Load())
				}
			} else if len(seq) != 1 || seq[0] != 65003 || q.dropped.Load() != 1 || q.assemblyTimeouts.Load() != 1 || q.assemblyPeak.Load() != 0 {
				t.Fatal("partial IDR forwarded", seq)
			}
		})
	}
}
func TestQueuePacedReplacementDefersOnlyPendingRetry(t *testing.T) {
	s, a := flowPair(t, "queue", true)
	sent := make(chan time.Time, 4)
	a.writeWebRTCRTCP = func(_ []rtcp.Packet) error { sent <- time.Now(); return nil }
	now := time.Now()
	s.NoteBridgeAnswer(a, now)
	a.noteQueueCameraIDR(now)
	raw := bytes.Repeat([]byte{0x66}, 89)
	raw[0], raw[1] = 128, 111
	a.notePairedAudio(raw)
	s.ObserveLiveOpus(raw[12:], now.Add(9*time.Millisecond))
	if s.flow().audioBridge.Load() {
		t.Fatal("early speculative PLI")
	}
	s.NoteQueueSource("timestamp-jump", now)
	select {
	case <-sent:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("missing first PLI")
	}
	s.flow().assemblingUntil.Store(time.Now().Add(queueFragmentAge).UnixMilli())
	select {
	case <-sent:
		t.Fatal("retry during replacement")
	case <-time.After(queueCameraRetry + 40*time.Millisecond):
	}
	s.NoteFlowGate(true, time.Now())
	s.NoteFlowDelivery(time.Now())
	select {
	case <-sent:
		t.Fatal("retry after delivery")
	case <-time.After(queueCameraRetry + 20*time.Millisecond):
	}
}

func TestQueueIDRProvesFirstCameraPicture(t *testing.T) {
	for _, scenario := range []string{"missing-sps", "missing-pps", "both-missing", "other-slice", "no-marker", "conflict", "unpaired", "late", "old-generation", "partial-proof", "other-timestamp", "invalid-set", "cache-conflict"} {
		t.Run(scenario, func(t *testing.T) {
			s, a := flowPair(t, "queue", true)
			now := time.Now()
			s.VideoAUNormalizeEnabled = true
			s.CacheSIPSPS([]byte{0x67, 1, 1})
			s.CacheSIPPPS([]byte{0x68, 2, 1})
			s.NoteBridgeAnswer(a, now)
			s.NoteQueueSource("timestamp-jump", now)
			if _, _, ok := s.GetSIPCachedSPSPPS(); ok || s.SeedSIPCachedSPSPPSFromSDP([]byte{0x67, 1}, []byte{0x68, 1}, "late") {
				t.Fatal("prompt cache survived transition")
			}
			s.SwitchVideoGateActive = true
			sps, pps := []byte{0x67, 14, 20, 1}, []byte{0x68, 12, 25}
			one := append([]byte{0x7c, 0x85}, bytes.Repeat([]byte{0x81}, 80)...)
			two := append([]byte{0x7c, 0x45}, bytes.Repeat([]byte{0xff}, 100)...)
			if scenario == "unpaired" {
				_, a = flowPair(t, "queue", true)
			}
			for i, p := range [][]byte{sps, pps, one, two} {
				if i == 0 && scenario == "partial-proof" {
					continue
				}
				ts := uint32(555)
				if i == 0 && scenario == "other-timestamp" {
					ts = 554
				}
				if i == 0 && scenario == "invalid-set" {
					p = append(p, make([]byte, queueSetLimit)...)
				}
				a.noteCameraParameterProof(p, ts, i == 3 && scenario != "no-marker", now)
			}
			// The PBX is allowed to rewrite all transport identifiers.
			if scenario == "other-slice" {
				two[5] ^= 0x08
			}
			if scenario == "conflict" {
				pps[1]++
			}
			if scenario == "late" {
				now = now.Add(queueIDRProofTTL + 1)
			}
			var result *NormalizedH264AccessUnit
			norm := NewH264AccessUnitNormalizer(H264AccessUnitNormalizerConfig{}, func(au NormalizedH264AccessUnit) {
				if au.ParameterSetsReady {
					t.Fatal("stale mixed pair before verification")
				}
				if scenario == "old-generation" {
					au.Generation++
				}
				s.RestoreQueueIDRParameters(&au, now)
				result = &au
			})
			s.BindH264AUParameterSetSeeder(norm.SetParameterSets)
			norm.ResetForStreamSwitch(0, "timestamp-jump")
			start := []byte(nil)
			if scenario == "missing-pps" {
				start = sps
				s.CacheSIPSPS(sps)
			} else if scenario != "both-missing" {
				start = pps
				s.CacheSIPPPS(pps)
			}
			if scenario == "cache-conflict" {
				s.mu.Lock()
				s.SIPCachedSPS = []byte{0x67, 0xff}
				s.mu.Unlock()
			}
			for i, p := range [][]byte{start, one, two} {
				if p != nil {
					norm.Push(&rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(4199 + i), SSRC: 11, Timestamp: 3180, Marker: i == 2}, Payload: p})
				}
			}
			if result == nil || !result.IsIDR {
				t.Fatal("no full IDR")
			}
			ok := scenario == "missing-sps" || scenario == "missing-pps" || scenario == "both-missing"
			if result.ParameterSetsReady != ok || s.queueSnapshot().RestoredSets != ok {
				t.Fatalf("recovered=%v want=%v", result.ParameterSetsReady, ok)
			}
			if !ok {
				if s.EvaluateSwitchVideoAccessUnit(*result, now).Emit {
					t.Fatal("unverified IDR opened gate")
				}
				return
			}
			if len(result.Packets) != 4 || !result.InjectedParameterSets || !bytes.Equal(result.Packets[0].Payload, sps) || !bytes.Equal(result.Packets[1].Payload, pps) || !result.Packets[3].Marker {
				t.Fatal("unexpected prefix/marker")
			}
			b, c, ok := s.GetSIPCachedSPSPPS()
			if !ok || !bytes.Equal(b, sps) || !bytes.Equal(c, pps) {
				t.Fatal("fresh pair not cached")
			}
			s.NoteFlowGate(true, now)
			s.NoteFlowDelivery(now)
			if s.flow().idrProof.Load() != nil {
				t.Fatal("retained completed proof")
			}
		})
	}
}

func TestQueueProofDoesNotChangeDirectOrDisabledCamera(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		dst := "callee"
		if !enabled {
			dst = "queue"
		}
		s, a := flowPair(t, dst, enabled)
		s.CacheSIPSPS([]byte{0x67, 2})
		s.CacheSIPPPS([]byte{0x68, 1})
		s.NoteBridgeAnswer(a, time.Now())
		s.NoteQueueSource("ssrc", time.Now())
		if _, _, ok := s.GetSIPCachedSPSPPS(); !ok || s.flow().idrProof.Load() != nil {
			t.Fatal("unexpected camera change")
		}
	}
}

func TestQueuePairedAudioAdvancesOnlyFirstRefresh(t *testing.T) {
	s, a := flowPair(t, "queue", true)
	shots := make(chan time.Time, 4)
	a.writeWebRTCRTCP = func(_ []rtcp.Packet) error { shots <- time.Now(); return nil }
	now := time.Now()
	s.NoteBridgeAnswer(a, now)
	a.noteQueueCameraIDR(now)
	raw := bytes.Repeat([]byte{0x55}, 99)
	raw[0], raw[1] = 128, 111
	a.notePairedAudio(raw)
	s.ObserveLiveOpus(raw[13:], now)
	if s.flow().audioBridge.Load() {
		t.Fatal("unmatched audio")
	}
	s.ObserveLiveOpus(raw[12:], now.Add(queueOpusRefreshMinAge))
	select {
	case <-shots:
	case <-time.After(queueCameraFallback):
		t.Fatal("missed matched audio")
	}
	if !s.flow().audioBridge.Load() || s.QueueSourceChanged() || s.queueSnapshot().Delivered != 0 {
		t.Fatal("audio is not a video switch")
	}
	select {
	case <-shots:
		t.Fatal("spent retry on audio alone")
	case <-time.After(220 * time.Millisecond):
	}
	s.NoteQueueSource("timestamp-jump", time.Now())
	select {
	case <-shots:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("missing source retry")
	}
}

func TestQueueRescueAfterPreviousRetryWindow(t *testing.T) {
	s, a := flowPair(t, "queue", true)
	shots := make(chan time.Time, 4)
	a.writeWebRTCRTCP = func(_ []rtcp.Packet) error { shots <- time.Now(); return nil }
	now := time.Now()
	s.NoteBridgeAnswer(a, now)
	a.noteQueueCameraIDR(now)
	select {
	case <-shots:
	case <-time.After(time.Second):
		t.Fatal("lost fallback")
	}
	select {
	case <-shots:
		t.Fatal("spent final PLI before actual source")
	case <-time.After(240 * time.Millisecond):
	}
	if a.reserveQueueCameraFeedback(time.Now()) {
		t.Fatal("ordinary feedback blocked")
	}
	switched := time.Now()
	s.NoteQueueSource("timestamp-jump", switched)
	select {
	case at := <-shots:
		if at.Before(switched) {
			t.Fatal("early rescue")
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("no late rescue")
	}
}
