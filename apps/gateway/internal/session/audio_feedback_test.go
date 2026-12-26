package session

import (
	"testing"
	"time"
)

func TestAudioPressure(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		a            *audioFeedback
		busy, severe bool
	}{
		{nil, false, false},
		{&audioFeedback{now, 6 * time.Millisecond, 0}, true, false},
		{&audioFeedback{now, 18 * time.Millisecond, 0}, true, true},
		{&audioFeedback{now, 0, 5}, true, true},
		{&audioFeedback{now.Add(-3 * time.Second), time.Second, 255}, false, false},
		{&audioFeedback{now.Add(time.Second), time.Second, 255}, false, false},
	} {
		if busy, severe := tt.a.pressure(now); busy != tt.busy || severe != tt.severe {
			t.Errorf("%+v: %v %v", tt.a, busy, severe)
		}
	}
}

func TestAudioAwareProbe(t *testing.T) {
	p := DefaultBandwidth()
	run := func(jitter time.Duration) (BandwidthStats, bool) {
		now := time.Now()
		old := videoSample{at: now, agent: "agent", source: 1, receiver: 2, rtt: time.Millisecond * 10}
		c := downlinkController{previous: old, baseRTT: old.rtt, target: 300000, peak: 2000000, clean: p.CleanReports - 1}
		v := old
		v.at = now.Add(time.Second)
		v.bytes = 37500
		v.audio = &audioFeedback{at: now, jitter: jitter}
		return c.update(v, 0, p)
	}
	good, req := run(0)
	busy, burst := run(8 * time.Millisecond)
	bad, _ := run(22 * time.Millisecond)
	if good.Target != 360 || !req || busy.Target >= good.Target || busy.Target <= 300 || burst || bad.Target != 300 {
		t.Fatal(good, busy, bad, req, burst)
	}
}

func TestSlowPathRepairBurst(t *testing.T) {
	now := time.Now()
	b := repairBudget{pacing: &videoPacing{}}
	b.pacing.expires.Store(now.Add(time.Second).UnixNano())
	b.pacing.rate.Store(168000)
	for i := 0; i < 3; i++ {
		r := b.record(1200, now)
		r.key = true
		if b.allow(&r, 1200, now) != (i < 2) {
			t.Fatal("burst", i)
		}
	}
}

func TestEarlyPacingOncePerLoss(t *testing.T) {
	now := time.Now()
	p := DefaultBandwidth()
	v := videoSample{at: now, agent: "a", source: 1, receiver: 2, bytes: 200000, nacked: 12000}
	c := downlinkController{previous: v}
	stats := BandwidthStats{Agent: "a", Rate: 3000}
	for _, tc := range []struct {
		n    uint64
		want int
	}{{12000, 0}, {17999, 0}, {18000, 1350000}, {31000, 0}} {
		if got := c.startPacing(now.Add(100*time.Millisecond), stats, 320000, tc.n, p); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	v.at = now.Add(time.Second)
	v.nacked = 18000
	v.bytes = 450000
	if st, _ := c.update(v, 0, p); st.Phase != "hold" || st.Loss != 0 {
		t.Fatal(st)
	}
}
