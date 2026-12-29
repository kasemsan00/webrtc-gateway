package sip

import (
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/pion/rtp"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

func TestQueueHandoffPolicy(t *testing.T) {
	srv := &Server{}
	if srv.queueHandoffFor("14131").paceAudio {
		t.Fatal("queues enabled before configuration")
	}
	p, err := NewQueuePolicy(2, []QueueNumber{{"14131", "continuous"}, {"001", "single"}})
	if err != nil {
		t.Fatal(err)
	}
	srv.PublishQueuePolicy(p)
	for dest, want := range map[string]queueHandoffOptions{
		"14131": {paceAudio: true, continuous: true}, "001": {paceAudio: true, stretchVideo: true},
		"1": {}, "141310": {}, "sip:14131@pbx": {}, "": {}, "9999": {},
	} {
		if got := srv.queueHandoffFor(dest); got != want {
			t.Errorf("%q = %+v, want %+v", dest, got, want)
		}
	}
	active := srv.queueHandoffFor("14131")
	empty, _ := NewQueuePolicy(3, []QueueNumber{})
	srv.PublishQueuePolicy(empty)
	srv.PublishQueuePolicy(p)
	if !active.continuous || srv.queueHandoffFor("14131").paceAudio {
		t.Fatal("call snapshot or revision guard")
	}
}

func handoffAudio(seq uint16, ts, ssrc uint32) *rtp.Packet {
	return &rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 111, SequenceNumber: seq, Timestamp: ts, SSRC: ssrc}, Payload: []byte{0xf8, 0xff, 0xfe}}
}

func TestQueueHandoffMatchedOpusSkipsPendingPromptWithStableClock(t *testing.T) {
	for _, matched := range []bool{false, true} {
		a := newPromptAudio()
		a.auto = &session.Session{}
		start := time.Now()
		// Keep a continuous SSRC and clock across the bridge, including sequence wrap.
		first := uint16(65534)
		sent := 0
		send := func(b []byte) bool {
			t.Helper()
			if b[12] != 0xf8 || len(b) < 14 || b[13] != byte(10+sent) ||
				binary.BigEndian.Uint16(b[2:]) != first+uint16(sent) ||
				binary.BigEndian.Uint32(b[4:]) != uint32(sent+1)*opusStep {
				t.Fatal("live audio continuity or stale prompt", sent)
			}
			sent++
			return true
		}
		for i := 0; i < 4; i++ {
			p := handoffAudio(first+uint16(i), uint32(i+1)*opusStep, 1)
			if i >= 2 {
				p.Payload = append([]byte{0xf8, byte(8 + i)}, make([]byte, 36)...)
				a.agentOpus = matched
			}
			data, _ := p.Marshal()
			if a.ring != nil {
				if !a.forwardOpus(data, p, true, start.Add(time.Duration(i)*time.Millisecond), send) {
					t.Fatal("unexpected write failure")
				}
			} else {
				a.mapLive(data, p)
				send(data)
			}
		}
		if matched && (sent != 2 || a.ring != nil) || !matched && (sent != 0 || a.ring == nil || a.ring.size != 4) {
			t.Fatalf("matched=%v sent=%d", matched, sent)
		}
	}
}

func TestQueueHandoffAudio(t *testing.T) {
	for _, ssrc := range []uint32{1, 2} {
		a := newPromptAudio()
		start := time.Now()
		sent := 0
		first := uint16(65520)
		send := func(data []byte) bool {
			want := first + uint16(sent)
			if binary.BigEndian.Uint16(data[2:]) != want || binary.BigEndian.Uint32(data[4:]) != uint32(sent+1)*opusStep || data[12] != 0xf8 {
				t.Fatalf("packet %d lost continuity: %x", sent, data)
			}
			sent++
			return true
		}
		input := func(ms, n int, ts, source uint32) {
			now := start.Add(time.Duration(ms) * time.Millisecond)
			for {
				b := a.pop(now)
				if b == nil {
					break
				}
				send(b)
			}
			p := handoffAudio(first+uint16(n), ts, source)
			data, _ := p.Marshal()
			a.forward(data, p, now, send)
			clear(data) // receive buffer is reused after every read
		}
		// Header timing captured from the PBX (no media from a real call).
		for i := 0; i < 49; i++ {
			input(i*20, i, uint32(i+1)*960, 1)
		}
		for i := 0; i < 7; i++ {
			input(1049+i, 49+i, 51264+uint32(i)*48, 1)
		}
		if sent != 49 || a.ring.size != 7 || a.deadline() != start.Add(1060*time.Millisecond) {
			t.Fatalf("bad burst pacing %d", sent)
		}
		for i := 1; i <= 9; i++ {
			input(1059+i*20, 55+i, 51696+uint32(i)*960, 1)
		}
		// The first live Opus packet arrives with an unrelated source clock.
		input(1310, 65, 0xffffff00, ssrc)
		if a.ring != nil || !a.deadline().IsZero() || sent != 63 {
			t.Fatalf("live packet delayed or buffered: %d", sent)
		}
		lost := handoffAudio(first+67, 1664, ssrc)
		b, _ := lost.Marshal()
		a.mapLive(b, lost)
		if binary.BigEndian.Uint16(b[2:]) != first+64 || binary.BigEndian.Uint32(b[4:]) != 65*960 {
			t.Fatal("loss or wrap was hidden")
		}
		if alloc := testing.AllocsPerRun(100, func() { a.mapLive(b, lost) }); alloc != 0 {
			t.Fatal("live allocations", alloc)
		}
	}
}

func TestQueueHandoffAudioUnsupportedAndLoss(t *testing.T) {
	for _, v := range []byte{0, 0x80, 0xf0, 0xf9, 0x18, 0xfa} {
		if singleOpus20([]byte{v}) {
			t.Fatalf("unsupported TOC %x", v)
		}
	}
	for _, v := range []byte{8, 0x68, 0x98, 0xf8} {
		if !singleOpus20([]byte{v}) {
			t.Fatalf("TOC %x", v)
		}
	}
	otherCodec := handoffAudio(1, 960, 1)
	otherCodec.PayloadType = 8
	otherFrame := handoffAudio(1, 960, 1)
	otherFrame.Payload[0] = 0xf0
	for _, p := range []*rtp.Packet{handoffAudio(1, 12345, 1), otherCodec, otherFrame} {
		a := newPromptAudio()
		b, _ := p.Marshal()
		sent := false
		a.forward(b, p, time.Now(), func(_ []byte) bool { sent = true; return true })
		if a.ring != nil || !sent {
			t.Fatal("unsupported stream buffered")
		}
	}
	a := newPromptAudio()
	start := time.Now()
	var got []uint16
	for _, seq := range []uint16{1, 2, 4} {
		p := handoffAudio(seq, uint32(seq)*960, 1)
		b, _ := p.Marshal()
		a.forward(b, p, start, func(b []byte) bool { got = append(got, binary.BigEndian.Uint16(b[2:])); return true })
	}
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 4 || a.ring != nil {
		t.Fatal("unexpected loss handling", got)
	}
}

func handoffFrame(at time.Time, ts, ssrc uint32, nal byte, end bool) videoUDPIngress {
	p := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 96, Timestamp: ts, SSRC: ssrc, Marker: end}, Payload: []byte{nal, 1, 2, 3}}
	data, _ := p.Marshal()
	return videoUDPIngress{data: data, arrived: at}
}

func TestQueueHandoffVideo(t *testing.T) {
	never := func(time.Time) bool { return false }
	q := newVideoQueue(32)
	q.prompt = &promptVideo{}
	start := time.Now().Add(-time.Second)
	q.push(handoffFrame(start, 0, 1, 7, true), true)
	if _, ok, _ := q.pop(never); !ok {
		t.Fatal("no initial frame")
	}
	q.push(handoffFrame(start.Add(500*time.Millisecond), 45000, 1, 1, false), true)
	q.push(handoffFrame(start.Add(500*time.Millisecond), 45000, 1, 1, true), true)
	p, ok, _ := q.pop(never)
	if !ok || keyFor(p).ts != 56250 {
		t.Fatal("frame timestamp")
	}
	q.push(handoffFrame(start.Add(963*time.Millisecond), 86670, 1, 1, true), true)
	q.push(handoffFrame(time.Now(), 130002, 2, 5, true), true)
	tail, ok, _ := q.pop(never)
	if !ok || keyFor(tail).ts != 56250 {
		t.Fatal("truncated in-flight frame")
	}
	live, ok, _ := q.pop(never)
	if !ok || keyFor(live).source != 2 || keyFor(live).ts != 130002 || q.prompt != nil || q.count != 0 {
		t.Fatal("delayed live video")
	}
}

func TestQueueHandoffVideoWakeupAndBypass(t *testing.T) {
	never := func(time.Time) bool { return false }
	for _, p := range []videoUDPIngress{handoffFrame(time.Now(), 100, 2, 7, true), handoffFrame(time.Now(), 0, 1, 5, true)} {
		q := newVideoQueue(32)
		q.prompt = &promptVideo{}
		q.push(p, true)
		if _, ok, _ := q.pop(never); !ok || q.prompt != nil {
			t.Fatal("non-clip held")
		}
	}
	q := newVideoQueue(32)
	q.prompt = &promptVideo{}
	start := time.Now()
	q.push(handoffFrame(start, 0, 1, 7, true), true)
	<-q.ready
	if _, ok, _ := q.pop(never); ok {
		t.Fatal("frame sent early")
	}
	select {
	case <-q.ready:
		if _, ok, _ := q.pop(never); !ok || time.Since(start) < promptLead {
			t.Fatal("timer did not release")
		}
	case <-time.After(time.Second):
		t.Fatal("missed wakeup")
	}
}

func TestQueueHandoffAudioInitialClockAndLongHold(t *testing.T) {
	for _, initial := range []uint32{0, 48, 192, 960, 1920} {
		a := newPromptAudio()
		start := time.Now()
		count := 0
		send := func(b []byte) bool {
			ts, seq := binary.BigEndian.Uint32(b[4:]), binary.BigEndian.Uint16(b[2:])
			if ts != initial+uint32(count)*opusStep || seq != uint16(10+count) {
				t.Fatalf("start=%d, output %d, seq=%d ts=%d", initial, count, seq, ts)
			}
			count++
			return true
		}
		put := func(n, ms int, ts, ssrc uint32) {
			now := start.Add(time.Duration(ms) * time.Millisecond)
			for {
				b := a.pop(now)
				if b == nil {
					break
				}
				send(b)
			}
			p := handoffAudio(uint16(10+n), ts, ssrc)
			p.Marker = n == 0 || n == 49
			b, _ := p.Marshal()
			a.forward(b, p, now, send)
		}
		for i := 0; i < 49; i++ {
			put(i, i*20, initial+uint32(i)*960, 4)
		}
		for i := 0; i < 7; i++ {
			put(i+49, 1049+i, 51000+uint32(i)*48, 4)
		}
		for i := 0; i < 180; i++ {
			put(56+i, 1075+i*20, 52248+uint32(i)*960, 4)
		}
		if a.ring == nil || !a.ring.hold || a.ring.size < 1 || a.ring.size >= maxPromptPackets {
			t.Fatal("failed to pace long hold", initial)
		}
		put(236, 4700, 12345678, 7)
		if a.ring != nil {
			t.Fatal("missed live switch")
		}
	}
}

func TestQueueHandoffVideoControlAndEarlyAnswer(t *testing.T) {
	q := newVideoQueue(32)
	q.prompt = &promptVideo{}
	start := time.Now()
	never := func(time.Time) bool { return false }
	q.push(handoffFrame(start, 0, 1, 7, true), true)
	q.push(videoUDPIngress{data: []byte{128, 200}}, true)
	if p, ok, _ := q.pop(never); !ok || p.data[1] != 200 {
		t.Fatal("RTCP held behind prompt")
	}
	if _, ok, _ := q.pop(never); ok {
		t.Fatal("early prompt")
	}
	q.push(handoffFrame(start, 130000, 1, 5, true), true)
	if p, ok, _ := q.pop(never); !ok || keyFor(p).ts != 130000 || q.count != 0 || q.prompt != nil {
		t.Fatal("same-SSRC handoff delayed")
	}
}

func TestQueueHandoffAudioBounded(t *testing.T) {
	a := newPromptAudio()
	start := time.Now()
	sent := 0
	send := func(b []byte) bool { sent++; return true }
	for i := 1; i <= maxPromptPackets+1; i++ {
		p := handoffAudio(uint16(i), uint32(i)*960, 12)
		b, _ := p.Marshal()
		a.forward(b, p, start, send)
	}
	if a.ring != nil || sent != maxPromptPackets+1 {
		t.Fatal("overflow or data loss", sent)
	}
}

// Exercise the real socket loop. In particular, a silent gap must still
// release the last buffered packet, and an expired deadline must not end
// the reader when live audio resumes.
type promptTestTrack struct {
	session.AudioEgressTrack
	writes chan []byte
}

func (s *promptTestTrack) Write(b []byte) (int, error) {
	s.writes <- append([]byte(nil), b...)
	return len(b), nil
}

func TestQueueHandoffUDPReader(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{rtpConfig: config.RTPConfig{BufferSize: 1500}}
	track := &promptTestTrack{writes: make(chan []byte, 8)}
	sess := &session.Session{ID: "prompt-udp", AudioTrack: track, State: session.StateActive}
	sess.SetSIPOpusPT(107)
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleAudioRTPPacketsForSession(conn, sess, queueHandoffOptions{paceAudio: true})
	}()
	defer func() {
		sess.SetState(session.StateEnded)
		conn.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("RTP reader did not stop")
		}
	}()
	sender, err := net.DialUDP("udp4", nil, conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	write := func(seq uint16, ts, ssrc uint32) {
		t.Helper()
		p := handoffAudio(seq, ts, ssrc)
		p.PayloadType = 107
		b, err := p.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sender.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	read := func(seq uint16, ts uint32) {
		t.Helper()
		select {
		case b := <-track.writes:
			var p rtp.Packet
			if err := p.Unmarshal(b); err != nil {
				t.Fatal(err)
			}
			if p.PayloadType != 111 || p.SequenceNumber != seq || p.Timestamp != ts {
				t.Fatalf("wrong egress header %+v", p.Header)
			}
		case <-done:
			t.Fatal("RTP reader ended on timeout")
		case <-time.After(2 * time.Second):
			t.Fatal("RTP not released")
		}
	}
	start := time.Now()
	write(21, 192, 1)
	read(21, 192)
	if time.Since(start) < promptLead {
		t.Fatal("first packet sent before playout lead")
	}
	write(22, 1152, 1)
	read(22, 1152)
	write(3000, 300000, 2)
	read(23, 2112)
	// The live sender loses one packet. Preserve the new source's gap.
	write(3002, 301920, 2)
	read(25, 4032)
}

func TestQueueHandoffRollingClock(t *testing.T) {
	start := time.Now().Add(-42 * time.Second)
	for _, src := range []uint32{1, 2} {
		q := newVideoQueue(48)
		q.prompt = &promptVideo{continuous: true}
		for k := 0; k < 40; k++ {
			ts := uint32(k * 90000)
			q.push(handoffFrame(start.Add(time.Duration(k)*time.Second), ts, 1, 7, true), true)
			p, ok, _ := q.pop(func(time.Time) bool { return false })
			if !ok || q.prompt == nil || binary.BigEndian.Uint32(p.data[4:]) != ts {
				t.Fatalf("changed clock after %d seconds", k)
			}
		}
		q.push(handoffFrame(time.Now().Add(time.Second), 3600000, 1, 1, true), true)
		if _, ok, _ := q.pop(func(time.Time) bool { return false }); ok {
			t.Fatal("no prompt lead")
		}
		q.push(handoffFrame(time.Now(), 5400000, src, 5, true), true)
		p, ok, _ := q.pop(func(time.Time) bool { return false })
		if !ok || q.prompt != nil || binary.BigEndian.Uint32(p.data[4:]) != 5400000 {
			t.Fatal("agent was held back")
		}
	}
}
