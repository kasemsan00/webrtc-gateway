package session

import (
	"testing"
	"time"
)

func TestVideoIngressValidation(t *testing.T) {
	s := &Session{}
	p := []byte{128, 224, 0, 1, 0, 0, 0, 1, 0, 0, 0, 2, 65}
	if !s.CheckVideoRTP(p) {
		t.Fatal("valid marker")
	}
	s.SetSIPVideoPayloadType(99)
	if !s.CheckVideoRTP(p) {
		t.Fatal("asymmetric PT")
	}
	for _, bad := range [][]byte{nil, p[:12], append([]byte{129}, p[1:]...), append([]byte{144}, p[1:]...), append([]byte{160}, p[1:]...), append([]byte{128, 206}, p[2:]...)} {
		if s.CheckVideoRTP(bad) {
			t.Fatalf("accepted %v", bad)
		}
	}
	pli := []byte{129, 206, 0, 2, 0, 0, 0, 1, 0, 0, 0, 2}
	if !s.CheckVideoRTCP(pli) || s.CheckVideoRTCP(pli[:9]) || s.CheckVideoRTCP(p) {
		t.Fatal("RTCP classification")
	}
	s.noteVideoInRawRTP(p)
	s.noteUplinkRTP("video", len(p), true, 1, 1)
	v := s.VideoQualityCounters()
	if v.BadRTP != 6 || v.BadRTCP != 2 || v.UnexpectedPT != 1 || v.In.Frames != 1 || v.Out.Frames != 1 {
		t.Fatalf("%+v", v)
	}
}
func TestVideoFrameGap(t *testing.T) {
	var g frameGaps
	for _, ms := range []int64{1, 251, 502, 503} {
		g.mark(ms * int64(time.Millisecond))
	}
	if g.count.Load() != 1 {
		t.Fatal(g.count.Load())
	}
}
