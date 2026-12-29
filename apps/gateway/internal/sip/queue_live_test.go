package sip

import (
	"bytes"
	"encoding/binary"
	"github.com/pion/rtp"
	"net"
	"testing"
	"time"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

func TestQueueLiveBoundaryForwardJumpAndRealLoss(t *testing.T) {
	a := newPromptAudio()
	a.auto = &session.Session{}
	at := time.Now()
	r := a.ring
	for i := range 3 {
		p := handoffAudio(uint16(65532+i), uint32(i*960), 12)
		b, _ := p.Marshal()
		a.forward(b, p, at.Add(time.Duration(i)*time.Millisecond), func([]byte) bool { t.Fatal("released early"); return false })
	}
	if len(a.pop(at.Add(promptLead))) == 0 || r.size != 2 {
		t.Fatal("no pending prompt")
	}
	probe := handoffAudio(2, 5760, 12)
	if a.liveBoundary(probe, true) {
		t.Fatal("jump alone triggered switch")
	}
	a.agentOpus = true
	if a.liveBoundary(handoffAudio(65533, 200, 12), true) || a.liveBoundary(probe, false) || !a.liveBoundary(probe, true) {
		t.Fatal("unsupported, old or invalid switch")
	}
	probe.Payload = append([]byte{0xf8, 0x13}, bytes.Repeat([]byte{22}, 48)...)
	b, _ := probe.Marshal()
	n := 0
	ok := a.forwardOpus(b, probe, true, at.Add(100*time.Millisecond), func(data []byte) bool {
		n++
		if binary.BigEndian.Uint16(data[2:]) != 65533 || binary.BigEndian.Uint32(data[4:]) != 960 || !bytes.Equal(data[12:], probe.Payload) {
			t.Fatal("queued music burst or corrupted live audio")
		}
		return true
	})
	if !ok || n != 1 || a.ring != nil {
		t.Fatal("first voice not immediate")
	}
	next := handoffAudio(4, 7680, 12)
	raw, _ := next.Marshal()
	a.mapLive(raw, next)
	if binary.BigEndian.Uint16(raw[2:]) != 65535 || binary.BigEndian.Uint32(raw[4:]) != 2880 {
		t.Fatal("masked a later live loss")
	}
}

func TestQueueLiveOpusSpacingBothWays(t *testing.T) {
	for _, caller := range []bool{true, false} {
		for _, pace := range []bool{true, false} {
			p := liveOpus{policy: &session.OpusPolicy{Caller: caller, Queue: true, Pace: pace}}
			at := time.Now()
			now := at
			var n int
			send := func(raw []byte) bool {
				want := time.Duration(n*20) * time.Millisecond
				if !pace && n%2 == 1 {
					want -= 10 * time.Millisecond
				}
				if now.Sub(at) != want || binary.BigEndian.Uint16(raw[2:]) != uint16(n) {
					t.Fatal("wrong cadence, order or extra startup wait", n, now.Sub(at), want)
				}
				n++
				return true
			}
			for i := range 7 {
				now = at.Add(time.Duration(i*20) * time.Millisecond)
				if i%2 == 1 {
					now = now.Add(-10 * time.Millisecond)
				}
				pkt := handoffAudio(uint16(i), uint32(i*960), 2)
				raw, _ := pkt.Marshal()
				p.forward(raw, pkt, now, send)
				clear(raw)
				if !p.due.IsZero() {
					now = p.due
					p.flush(send)
				}
			}
			if n != 7 {
				t.Fatal("lost voice")
			}
		}
	}
}

func TestPictureClockEmptyQueueDiscardsOnlyStaleSignal(t *testing.T) {
	q := newVideoQueue(4)
	q.push(videoUDPIngress{data: []byte{1}}, false)
	if q.depth.Load() != 1 {
		t.Fatal("depth")
	}
	// Simulate a second wake-up racing with select and the next pop.
	<-q.ready
	q.signal()
	if _, ok, _ := q.pop(func(time.Time) bool { return false }); !ok || q.depth.Load() != 0 {
		t.Fatal("empty")
	}
	select {
	case <-q.ready:
		t.Fatal("stale wake")
	default:
	}
	q.push(videoUDPIngress{data: []byte{2}}, false)
	select {
	case <-q.ready:
	default:
		t.Fatal("lost datagram")
	}
}

func TestPictureClockReaderWakeup(t *testing.T) {
	q := newVideoQueue(8)
	done := make(chan struct{})
	q.signal()
	if !q.waitForPicture(done, time.Second) {
		t.Fatal("stopped on media")
	}
	select {
	case <-q.ready:
	default:
		t.Fatal("lost a wakeup")
	}
	close(done)
	if q.waitForPicture(done, time.Second) {
		t.Fatal("ignored teardown")
	}
}

// Use the real reader and a loopback-only datagram stream. The prompt
// leaves offsets behind and the live deadline must still fire on silence.
func TestQueueLiveUDPDeadlineAfterPrompt(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{rtpConfig: config.RTPConfig{BufferSize: 1500}}
	track := &promptTestTrack{writes: make(chan []byte, 8)}
	s := &session.Session{ID: "caller", Direction: "outbound", From: "client", To: "queue", AudioTrack: track, State: session.StateActive}
	s.WatchCallFlow(true, false, false)
	s.SetQueueAudioPacing(true)
	s.SetSIPOpusPT(107)
	s.NoteFlowPacket(512, time.Now().Add(-time.Second))
	s.DetectQueuePrompt(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleAudioRTPPacketsForSession(conn, s, queueHandoffOptions{automatic: true, paceAudio: true})
	}()
	defer func() {
		s.SetState(session.StateEnded)
		conn.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("reader did not exit")
		}
	}()
	sender, err := net.DialUDP("udp4", nil, conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	step := func(seq uint16, ts, src uint32, expected uint16) time.Duration {
		t.Helper()
		p := handoffAudio(seq, ts, src)
		p.PayloadType = 107
		raw, _ := p.Marshal()
		at := time.Now()
		if _, err := sender.Write(raw); err != nil {
			t.Fatal(err)
		}
		select {
		case data := <-track.writes:
			var pkt rtp.Packet
			if pkt.Unmarshal(data) != nil || pkt.PayloadType != 111 || pkt.SequenceNumber != expected || pkt.Timestamp != uint32(expected-50)*960 || !bytes.Equal(p.Payload, pkt.Payload) {
				t.Fatal("wrong offset", pkt.Header)
			}
		case <-done:
			t.Fatal("reader stopped")
		case <-time.After(time.Second):
			t.Fatal("live packet stranded")
		}
		return time.Since(at)
	}
	if step(50, 0, 2, 50) < promptLead {
		t.Fatal("not in prompt")
	}
	agent := &session.Session{ID: "callee", From: "client", To: "callee", Direction: "inbound", State: session.StateActive}
	s.NoteBridgeOffer(agent)
	at := time.Now()
	s.NoteBridgeAnswer(agent, at)
	s.NoteQueueSource("ssrc", at)
	s.NoteFlowGate(true, at)
	s.NoteFlowDelivery(at)
	if p := s.QueueOpusPolicy(time.Now()); p == nil || !p.Pace || p.Monitor {
		t.Fatal("monitor required to pace")
	}
	step(100, 90000, 3, 51)
	step(101, 90960, 3, 52)
	time.Sleep(7 * time.Millisecond)
	step(102, 91920, 3, 53)
	step(104, 93840, 3, 55)
}
