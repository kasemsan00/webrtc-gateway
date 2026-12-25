package session

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

func TestTransportDelivery(t *testing.T) {
	d := &downlinkTWCC{sequence: 65533}
	info := &interceptor.StreamInfo{RTPHeaderExtensions: []interceptor.RTPHeaderExtension{{URI: transportCCURI, ID: 4}}}
	seq := uint16(65533)
	w := d.BindLocalStream(info, interceptor.RTPWriterFunc(func(h *rtp.Header, p []byte, a interceptor.Attributes) (int, error) {
		if binary.BigEndian.Uint16(h.GetExtension(4)) != seq {
			t.Fatal("sequence")
		}
		seq++
		return len(p), nil
	}))
	h := &rtp.Header{Version: 2}
	for range 6 {
		if _, err := w.Write(h, make([]byte, 952), nil); err != nil {
			t.Fatal(err)
		}
	}
	if h.Extension {
		t.Fatal("mutated source header")
	}
	f := &rtcp.TransportLayerCC{BaseSequenceNumber: 65533, PacketStatusCount: 6, PacketChunks: []rtcp.PacketStatusChunk{
		&rtcp.RunLengthChunk{PacketStatusSymbol: 1, RunLength: 3},
		&rtcp.StatusVectorChunk{Type: 1, SymbolList: []uint16{0, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}},
	}}
	for range 5 {
		f.RecvDeltas = append(f.RecvDeltas, &rtcp.RecvDelta{Type: 1, Delta: 10000})
	}
	f.Header = rtcp.Header{Type: rtcp.TypeTransportSpecificFeedback, Count: rtcp.FormatTCC, Length: uint16(f.MarshalSize()/4 - 1), Padding: true}
	raw, err := f.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	read := d.BindRTCPReader(interceptor.RTCPReaderFunc(func(p []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		return copy(p, raw), a, nil
	}))
	if _, _, err = read.Read(make([]byte, 1500), nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	m := d.sample(now)
	if m.bps != 800000 || m.loss != 16 {
		t.Fatal(m)
	}
	d.record(f, now.Add(time.Second))
	if d.sample(now.Add(2*time.Second)).bps != 0 {
		t.Fatal("duplicate refreshed estimate")
	}
}
func TestDeliveryGuidesRecovery(t *testing.T) {
	now := time.Now()
	p := DefaultBandwidth()
	run := func(rate int, loss int, rtt time.Duration, distress bool) BandwidthStats {
		old := videoSample{at: now, agent: "a", source: 1, receiver: 2}
		c := downlinkController{previous: old, target: 1000000, peak: 4000000, baseRTT: 10 * time.Millisecond, clean: 5}
		v := old
		v.at = now.Add(time.Second)
		v.rtt = rtt
		v.bytes = 125000
		v.audio = &audioFeedback{at: now}
		if distress {
			v.audio.loss = 9
		}
		v.delivery = deliverySample{rate, loss, now}
		st, _ := c.update(v, 0, p)
		return st
	}
	if run(1100000, 0, 10*time.Millisecond, false).Target != 1600 || run(0, 0, 10*time.Millisecond, false).Target != 1400 || run(1100000, 0, 10*time.Millisecond, true).Target != 1000 || run(700000, 25, 40*time.Millisecond, false).Target != 550 {
		t.Fatal("transport recovery or congestion guard")
	}
}
func TestPacerLeavesAudioSlot(t *testing.T) {
	var p videoPacing
	now := time.Now()
	p.audioDue.Store(now.Add(2 * time.Millisecond).UnixNano())
	if got := p.reserve(now, 1200, 256000); got != 3*time.Millisecond {
		t.Fatal(got)
	}
	if p.reserve(now.Add(time.Second), 1200, 256000) != 0 {
		t.Fatal("stale audio deadline")
	}
}
func TestQueueRecoveryCoalesces(t *testing.T) {
	s := &Session{}
	c := &s.downlinkRate
	now := time.Now()
	v := videoSample{at: now, agent: "a", source: 1, receiver: 2}
	p := DefaultBandwidth()
	c.update(v, 0, p)
	for i := 0; i < 4; i++ {
		s.NoteVideoEviction(1)
	}
	for i := 0; i < 2; i++ {
		v.at = v.at.Add(time.Second)
		v.bytes += 40000
		_, request := c.update(v, 0, p)
		if request != (i == 0) {
			t.Fatal("unexpected refresh", i)
		}
	}
}

func TestRecoveryToHDHeadroom(t *testing.T) {
	// Synthetic clean reports at 1 s intervals, encoder following its cap.
	recoverAt := func(withTransport bool) int {
		now := time.Now()
		v := videoSample{at: now, agent: "a", source: 1, receiver: 2, rtt: 10 * time.Millisecond}
		c := downlinkController{previous: v, target: 140000, peak: 4000000, baseRTT: v.rtt}
		for i := 1; i <= 30; i++ {
			v.at = v.at.Add(time.Second)
			v.bytes += uint64(c.target / 8)
			v.audio = &audioFeedback{at: v.at}
			if withTransport {
				v.delivery = deliverySample{c.target, 0, v.at}
			}
			st, _ := c.update(v, 0, DefaultBandwidth())
			if st.Target >= 3000 {
				return i
			}
		}
		return 31
	}
	plain, fast := recoverAt(false), recoverAt(true)
	t.Logf("reports to >=3 Mbps without/with fresh TWCC: %d/%d", plain, fast)
	if fast >= plain || fast < 5 {
		t.Fatal(plain, fast)
	}
}

func TestLiveFeedbackExpires(t *testing.T) {
	s := &Session{State: StateActive}
	s.pacing.stats.Store(&BandwidthStats{})
	now := time.Now()
	s.pacing.expires.Store(now.Add(time.Second).UnixNano())
	s.pacing.audio.Store(&audioFeedback{at: now, jitter: 7 * time.Millisecond})
	s.pacing.delivery.Store(&downlinkTWCC{last: deliverySample{358000, 2, now}})
	s.NoteVideoEviction(2)
	m, ok := s.BandwidthStats()
	if !ok || m.Dropped != 2 || m.Delivery == nil || *m.Delivery != 358 || m.AudioLoss == nil || *m.AudioLoss != 0 || m.AudioJitter == nil || *m.AudioJitter != 7 {
		t.Fatal(m)
	}
	s.pacing.delivery.Store(&downlinkTWCC{last: deliverySample{358000, 2, now.Add(-4 * time.Second)}})
	s.pacing.audio.Store(&audioFeedback{at: now.Add(-4 * time.Second)})
	m, _ = s.BandwidthStats()
	if m.Delivery != nil || m.AudioJitter != nil || m.AudioLoss != nil || m.TransportLoss != nil {
		t.Fatal("stale")
	}
}
