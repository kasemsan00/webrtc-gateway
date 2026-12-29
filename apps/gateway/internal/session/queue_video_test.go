package session

import (
	"context"
	"encoding/binary"
	"testing"
	"time"
)

func TestQueueVideoSplit(t *testing.T) {
	for _, ssrc := range []uint32{5, 7} {
		s := &Session{}
		if s.queueSnapshot() != nil {
			t.Fatal("unrelated session")
		}
		s.WatchCallFlow(false, true, true)
		start := time.Unix(400, 0)
		packet := func(at time.Duration, src, stamp uint32) {
			b := make([]byte, 100)
			b[0] = 0x80
			b[1] = 102
			binary.BigEndian.PutUint32(b[4:], stamp)
			binary.BigEndian.PutUint32(b[8:], src)
			s.NoteFlowPacket(len(b), start.Add(at))
		}
		packet(0, 5, 0)
		packet(time.Second, 5, 90000)
		packet(2*time.Second, 5, 180000)
		if s.queueSnapshot().Agent != 0 {
			t.Fatal("premature cutoff")
		}
		s.NoteQueueSource("timestamp-jump", start.Add(3*time.Second))
		packet(3*time.Second, ssrc, 5400000)
		packet(4*time.Second, ssrc, 5490000)
		got := s.queueSnapshot()
		if got.First != 400000 || got.Agent != 403000 || got.Waiting != 300 || got.Live != 200 || got.State != "switching" {
			t.Fatalf("split %#v", got)
		}
	}
}

func TestQueueRTPAndRescue(t *testing.T) {
	s := &Session{}
	s.WatchCallFlow(false, true, true)
	q := s.queueVideo.Load()
	start := time.Unix(555, 0)
	b := make([]byte, 100)
	s.NoteFlowPacket(len(b), start)
	done := make(chan struct{}, 2)
	for i := 0; i < 2; i++ {
		go func() {
			for n := 0; n < 512; n++ {
				s.NoteFlowPacket(len(b), start.Add(time.Duration(n)*time.Millisecond))
			}
			done <- struct{}{}
		}()
	}
	<-done
	<-done
	if q.waiting.Load() != 102500 || q.agent.Load() != 0 {
		t.Fatal("lost concurrent RTP accounting")
	}
}

func TestQueuePacingAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{ctx: ctx}
	s.pacing.rate.Store(800000)
	s.pacing.expires.Store(time.Now().Add(time.Minute).UnixNano())
	cancel()
	if s.paceVideo(256) || s.pacing.packets.Load() != 0 {
		t.Fatal("reserved queue bytes after cancel")
	}
}
