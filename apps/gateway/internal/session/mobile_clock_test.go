package session

import (
	"testing"
	"time"
)

func TestMobileClockReplayAndLive(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		on := func() bool { return enabled }
		n := &H264AccessUnitNormalizer{config: H264AccessUnitNormalizerConfig{MobileRecovery: on}}
		now := time.Unix(100, 0)
		n.mapTimestampLocked(100, 1, now)
		out, _, _ := n.mapTimestampLocked(324100, 2, now.Add(33*time.Millisecond))
		if (out < 10000) != enabled {
			t.Fatalf("enabled=%v got %d", enabled, out)
		}
		next, _, _ := n.mapTimestampLocked(327100, 3, now.Add(66*time.Millisecond))
		if next-out != 3000 {
			t.Fatal("normal cadence lost")
		}
		if mobileClockJump(on, 360000, 4*time.Second) {
			t.Fatal("real slide pause")
		}
	}
}
