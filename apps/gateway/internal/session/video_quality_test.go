package session

import (
	"net"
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
	if v.Downlink.Read.Packets != 2 || v.Downlink.Written.Frames != 1 || v.Uplink.Read.Frames != 1 || v.Uplink.Written.Packets != 0 {
		t.Fatalf("unexpected checkpoints %+v", v)
	}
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

type failedVideoTrack struct{ VideoEgressTrack }

func (failedVideoTrack) Write([]byte) (int, error) { return 0, net.ErrClosed }

func TestVideoPathWriteOutcomes(t *testing.T) {
	s := &Session{VideoTrack: failedVideoTrack{}}
	data := testRTP(123, true, []byte{0x41, 1})
	if _, err := s.WriteVideoToWebRTC(data); err == nil {
		t.Fatal("expected track error")
	}
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	pkt := heldUplinkVideo{conn: conn, addr: *conn.LocalAddr().(*net.UDPAddr), data: data, marker: true, rtpTS: 123}
	s.deliverUplinkVideo(pkt)
	conn.Close()
	s.deliverUplinkVideo(pkt)
	q := s.VideoQualityCounters()
	if q.Downlink.WriteErrors != 1 || q.Downlink.Written.Packets != 0 || q.Uplink.WriteErrors != 1 || q.Uplink.Written.Packets != 1 || q.Uplink.Written.Frames != 1 || q.Uplink.Written.LastMarkerMs <= 0 {
		t.Fatalf("write outcomes %+v", q)
	}
}
