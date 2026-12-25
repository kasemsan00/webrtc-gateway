package session

import (
	"github.com/pion/rtcp"
	"testing"
	"time"
	"webrtc-sip-gateway/internal/config"
)

func TestBandwidthPolicyAndPacer(t *testing.T) {
	m := &Manager{}
	p := DefaultBandwidth()
	if !p.Valid() {
		t.Fatal(p)
	}
	p.Revision = 2
	p.AudioKbps = 100
	m.PublishBandwidth(p)
	p.Revision = 1
	p.AudioKbps = 120
	m.PublishBandwidth(p)
	if m.Bandwidth().AudioKbps != 100 {
		t.Fatal("stale revision")
	}
	p.Retries = 9
	if p.Valid() {
		t.Fatal("invalid retries")
	}
	var q videoPacing
	now := time.Now()
	if q.reserve(now, 1190, 250000) != 0 || q.reserve(now, 1190, 250000) != 40*time.Millisecond || q.reserve(now.Add(time.Second), 1190, 250000) != 0 {
		t.Fatal("pacing")
	}
}
func TestBandwidthPriority(t *testing.T) {
	now := time.Now()
	b := repairBudget{pacing: &videoPacing{}}
	b.pacing.expires.Store(now.Add(time.Second).UnixNano())
	b.pacing.rate.Store(240000)
	r := b.record(1100, now)
	b.media = 1500
	if b.allow(&r, 1100, now) {
		t.Fatal("spent IDR reserve")
	}
	r.key = true
	if !b.allow(&r, 1100, now) {
		t.Fatal("IDR not admitted")
	}
	if !importantH264([]byte{128, 96, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1, 124, 133}) {
		t.Fatal("IDR FU-A")
	}
}
func TestBandwidthRTT(t *testing.T) {
	now := time.Unix(1700000000, 0)
	lsr := uint32((now.Unix()+2208988800)<<16) - 32768
	if reportRTT(now, rtcp.ReceptionReport{LastSenderReport: lsr, Delay: 16384}) != 250*time.Millisecond {
		t.Fatal("RTT")
	}
}

func TestPacedIngressAgeAndCancellation(t *testing.T) {
	s := newBaseSession("pace-test", nil, config.TURNConfig{})
	defer s.Close()
	now := time.Now()
	stale := now.Add(-time.Second)
	if s.DropLatePacedVideo(stale) {
		t.Fatal("dropped unpaced RTP")
	}
	s.pacing.expires.Store(now.Add(10 * time.Second).UnixNano())
	s.pacing.rate.Store(180000)
	if !s.DropLatePacedVideo(stale) || s.DropLatePacedVideo(now) || s.DropLatePacedVideo(time.Time{}) {
		t.Fatal("age guard")
	}
	s.pacing.reserve(now, 12000, 180000)
	s.cancel()
	if s.paceVideo(1100) {
		t.Fatal("pacing continued after cancellation")
	}
}

func TestAdaptiveDelayAndRelease(t *testing.T) {
	var c downlinkController
	p := DefaultBandwidth()
	v := videoSample{at: time.Now(), source: 1, receiver: 2, agent: "agent"}
	step := func(rtt time.Duration, loss uint8) (BandwidthStats, bool) {
		v.at = v.at.Add(time.Second)
		v.rtt = rtt
		v.bytes += 250000
		return c.update(v, loss, p)
	}
	step(15*time.Millisecond, 0)
	stats, _ := step(150*time.Millisecond, 0)
	if stats.Target == 0 || stats.Pace <= stats.Target {
		t.Fatal("no response to RTT", stats)
	}
	_, req := step(130*time.Millisecond, 0)
	if req || c.target < stats.Target*850 {
		t.Fatal("another deep cut or IDR while the queue is full")
	}
	_, req = step(15*time.Millisecond, 0)
	if !req {
		t.Fatal("missing IDR after queue drained")
	}
	p.ABR = false
	stats, _ = step(15*time.Millisecond, 0)
	if stats.Target != releaseVideoRate/1000 || stats.Pace != 0 {
		t.Fatal("disabled ABR held ceiling")
	}
	p.ABR = true
	p.MaxKbps = 600
	for i := 0; i < 12; i++ {
		stats, _ = step(15*time.Millisecond, 0)
		if stats.Target > 600 {
			t.Fatal("clean report bypassed max bitrate")
		}
	}
}

func TestAudioBudget(t *testing.T) {
	measure := func(reserve int) int {
		var c downlinkController
		p := DefaultBandwidth()
		p.AudioKbps = reserve
		v := videoSample{at: time.Now(), source: 1, receiver: 2}
		c.update(v, 0, p)
		v.bytes = 125000
		v.at = v.at.Add(time.Second)
		stats, _ := c.update(v, 45, p)
		return stats.Target
	}
	if measure(160) >= measure(40) {
		t.Fatal("no audio headroom")
	}
}
