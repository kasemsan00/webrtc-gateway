package session

import (
	"testing"
	"time"
)

func TestLiveRecoveryPreservesLegAndClientSample(t *testing.T) {
	now := time.Now()
	s := new(Session)
	s.LastSipPLISent = now.Add(-350 * time.Millisecond)
	s.LastPLISent = now.Add(-55 * time.Millisecond)
	s.LastKeyframe = now
	count, duration := 2.0, 732.0
	if !s.RecordClientVideo(ClientVideo{Policy: "adaptive", Freezes: &count, FrozenMs: &duration}, now) {
		t.Fatal("client report rejected")
	}
	s.liveMedia.inGaps.count.Store(4)
	r := s.LiveRecovery(s.Observability())
	if r.KeyframeMS-r.RequestMS != 350 || r.ClientAt != now.UnixMilli() || r.Gaps != 4 ||
		r.Freezes == nil || *r.Freezes != count || r.FrozenMS == nil || *r.FrozenMS != duration {
		t.Fatalf("invalid recovery sample %+v", r)
	}
}
