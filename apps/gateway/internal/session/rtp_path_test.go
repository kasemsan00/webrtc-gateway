package session

import (
	"encoding/binary"
	"encoding/json"
	"github.com/pion/rtcp"
	"net"
	"net/netip"
	"testing"
	"time"
	"unsafe"
)

func pathPacket(seq uint16, ts uint32) []byte {
	data := make([]byte, 32)
	data[0], data[1] = 128, 111
	binary.BigEndian.PutUint16(data[2:], seq)
	binary.BigEndian.PutUint32(data[4:], ts)
	data[11] = 1
	return data
}
func TestPathSequenceAndReports(t *testing.T) {
	s := &Session{bandwidth: &bandwidthStore{}}
	now := time.Now()
	addr := &net.UDPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 7777}
	send := func(seq uint16, ts uint32) {
		s.NoteSIPIngress(false, pathPacket(seq, ts), addr, now)
		now = now.Add(20 * time.Millisecond)
	}
	send(65534, 0xfffffc40)
	send(65535, 0)
	send(1, 1920)
	send(0, 960)
	send(1, 1920)
	send(3, 3840)
	s.NoteSocketDrops(false, 2)
	s.noteSIPWrite(false, pathPacket(1, 123), addr)
	s.NoteSIPReports(false, []rtcp.ReceptionReport{{SSRC: 5, Jitter: 999}, {SSRC: 1, Jitter: 480, FractionLost: 64}})
	a := s.SamplePath(now, time.Second)
	if a.RX[0] != [7]uint64{192, 6, 0, 1, 1, 0, 0} || a.Peer[0] != "10.0.0.1:7777" || a.TX[0] != 32 || *a.Overflow[0] != 2 || a.Overflow[1] != nil || *a.Reports[0] != [2]float64{25, 10} || a.Reports[3] != nil {
		t.Fatal(a)
	}
	if s.SamplePath(now.Add(100*time.Millisecond), time.Second) != nil {
		t.Fatal("too early")
	}
	now = now.Add(time.Second)
	b := s.SamplePath(now, time.Second)
	if b.RX[0][2] != 1 {
		t.Fatal(b)
	}
	send(2, 2880)
	addr.Port++
	send(100, 0)
	s.SetHeld(true)
	if s.path.reports[0].Load() != nil {
		t.Fatal("stale receiver report on hold")
	}
	send(999, 0)
	c := s.SamplePath(now.Add(time.Second), time.Second)
	if c.RX[0][2] != 1 || c.RX[0][5] != 1 || c.RX[0][6] != 2 {
		t.Fatal(c)
	}
}
func TestPathJitterAndReset(t *testing.T) {
	var r pathStream
	addr := netip.MustParseAddrPort("127.0.0.1:5134")
	now := time.Now()
	r.observe(pathPacket(5, 0), addr, now, 48000, 0)
	r.observe(pathPacket(6, 960), addr, now.Add(36*time.Millisecond), 48000, 0)
	if r.jitter != 1 {
		t.Fatal(r.jitter)
	}
	r.observe(pathPacket(140, 1920), addr, now.Add(56*time.Millisecond), 48000, 0)
	if r.totals[2] != 70 {
		t.Fatal(r.totals)
	}
	r.observe(pathPacket(204, 2880), addr, now.Add(76*time.Millisecond), 48000, 0)
	if r.totals[2] != 133 {
		t.Fatal(r.totals)
	}
	p := pathPacket(205, 100)
	p[11] = 2
	r.observe(p, addr, now.Add(80*time.Millisecond), 48000, 0)
	if r.hasJitter || r.pending != 0 || r.totals[6] != 1 {
		t.Fatal("ssrc change")
	}
}
func TestPathOffAndControl(t *testing.T) {
	s := &Session{bandwidth: &bandwidthStore{}}
	addr := &net.UDPAddr{}
	p := pathPacket(1, 1)
	s.bandwidth.snapshot.Store(&BandwidthPolicy{})
	s.NoteSIPIngress(true, p, addr, time.Now())
	s.bandwidth.snapshot.Store(nil)
	p[1] = 200
	s.NoteSIPIngress(true, p, addr, time.Now())
	if s.SamplePath(time.Now(), time.Second) != nil {
		t.Fatal("captured control or disabled data")
	}
}
func BenchmarkPathIngress(b *testing.B) {
	s := &Session{bandwidth: &bandwidthStore{}}
	a := &net.UDPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 9000}
	p := pathPacket(0, 0)
	now := time.Now()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		binary.BigEndian.PutUint16(p[2:], uint16(i))
		binary.BigEndian.PutUint32(p[4:], uint32(i*300))
		s.NoteSIPIngress(true, p, a, now)
		now = now.Add(3 * time.Millisecond)
	}
	b.StopTimer()
	b.ReportMetric(float64(unsafe.Sizeof(s.path)), "B/session")
	sample, _ := json.Marshal(s.SamplePath(now, time.Second))
	b.ReportMetric(float64(len(sample)), "B/sample")
}
func BenchmarkPathWrite(b *testing.B) {
	s := &Session{bandwidth: &bandwidthStore{}}
	a := &net.UDPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 9000}
	p := pathPacket(0, 0)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		s.noteSIPWrite(true, p, a)
	}
}
