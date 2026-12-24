package session

import (
	"testing"
	"time"
)

func TestVideoInsights(t *testing.T) {
	s := &Session{CreatedAt: time.Now()}
	now := s.CreatedAt
	v := ClientVideo{Policy: "adaptive"}
	if !s.RecordClientVideo(v, now) || s.RecordClientVideo(v, now) || s.RecordClientVideo(ClientVideo{Policy: "unknown"}, now.Add(time.Second)) {
		t.Fatal("validation")
	}
	s.insights.feedback("pli/client", now)
	s.insights.idr(now.Add(55 * time.Millisecond))
	s.insights.idr(now.Add(time.Second))
	for i := 0; i < 99; i++ {
		s.insights.up.add(5 * time.Microsecond)
	}
	s.insights.up.add(time.Millisecond)
	x := s.VideoQualityCounters().Insights
	if x.Feedback["pli/client"].LastMs != 55 || x.IDRs != 2 || x.UpUs != [4]uint64{100, 8, 8, 8} || x.Client.Video.Policy != "adaptive" {
		t.Fatal(x)
	}
	s.insights.feedback("pli/client", now.Add(time.Second))
	if x.Feedback["pli/client"].Sent != 1 {
		t.Fatal("aliased snapshot")
	}
}
