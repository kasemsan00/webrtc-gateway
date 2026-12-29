package session

import (
	"encoding/binary"
	"math"
	"math/bits"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
)

// Stream order throughout the wire format: SIP audio, SIP video,
// browser audio, browser video. Measurements are passive and never hold RTP.
type pathStream struct {
	mu            sync.Mutex
	addr          netip.AddrPort
	ssrc, ts, hz  uint32
	epoch         uint64
	at, gapAt     time.Time
	high          uint16
	seen, pending uint64
	jitter        float64
	hasJitter     bool
	totals        [7]uint64 // bytes, packets, confirmed gaps, reordered, duplicate, late, resets
}
type pathSender struct {
	dest  atomic.Pointer[netip.AddrPort]
	bytes atomic.Uint64
	ssrc  atomic.Uint32
	hz    atomic.Uint32
}
type pathRR struct {
	at     time.Time
	loss   float64
	jitter float64
}
type mediaPath struct {
	rx          [4]pathStream
	tx          [2]pathSender
	reports     [4]atomic.Pointer[pathRR]
	overflow    [2]atomic.Uint64
	available   [2]atomic.Bool
	epoch       atomic.Uint64
	route       atomic.Uint32
	asteriskSDP atomic.Pointer[asteriskPath]
	queuePeak   atomic.Int64
	queueDepth  atomic.Int64
	queueDelay  atomic.Int64
	next        atomic.Int64
	interval    atomic.Int64
	disabled    bool
	// Only touched by the periodic sampler and terminal log snapshots.
	// Packet processing and live viewers never acquire this lock.
	sampleMu           sync.Mutex
	lastPeer, lastDest [2]string
	lastFlow           string
	lastProgress       flowProgress
	lastRoute          string
	finalized          bool
}
type PathSnapshot struct {
	QueueVideo  *QueueVideoSnapshot `json:"queueVideo,omitempty"`
	RX          [4][7]uint64        `json:"rx"`
	TX          [2]uint64           `json:"tx"`
	Jitter      [4]*float64         `json:"j"`
	Reports     [4]*[2]float64      `json:"rr"`
	Peer        [2]string           `json:"peer"`
	Destination [2]string           `json:"dest"`
	Route       string              `json:"route"`
	AsteriskSDP bool                `json:"asteriskSDP,omitempty"`
	Overflow    [2]*uint64          `json:"udp"`
	Queue       [4]int64            `json:"q"` // depth, peak, max dequeue ms, cumulative evictions
	Errors      [2]uint64           `json:"errors"`
	StepMS      int64               `json:"step"`
}

// Invalidate reports immediately, even before the new source sends its first RTP.
func (p *mediaPath) reset() {
	p.epoch.Add(1)
	for i := range p.reports {
		p.reports[i].Store(nil)
	}
}

func (s *Session) PathEnabled() bool {
	if s.bandwidth == nil || s.path.disabled {
		return false
	}
	p := s.bandwidth.snapshot.Load()
	return p == nil || p.PathEvery != 0
}
func (s *Session) SetPathRoute(actual, requested string) {
	var mode uint32
	switch {
	case actual == "relay":
		mode = 1
	case actual == "direct":
		mode = 2
	case requested == "direct PBX":
		mode = 3
	}
	s.path.route.Store(mode)
}

// An SDP fingerprint is a diagnostic hint only. Never use it to set the
// SIP address, approve a bypass, negotiate a profile, or send feedback.
type asteriskPath struct {
	announced [2]string
	rx, tx    [2]uint64
}

// Require fresh observations in both directions after every new peer SDP.
// Only the periodic sampler compares endpoints. No extra work on RTP writes.
func (s *Session) SetAsteriskPathHint(ep [2]netip.AddrPort) {
	p := &s.path
	if !s.PathEnabled() || ep == [2]netip.AddrPort{} {
		p.asteriskSDP.Store(nil)
		return
	}
	var a asteriskPath
	for i, v := range ep {
		if v.IsValid() {
			a.announced[i] = v.String()
		}
		r := &p.rx[i]
		r.mu.Lock()
		a.rx[i] = r.totals[1]
		r.mu.Unlock()
		a.tx[i] = p.tx[i].bytes.Load()
	}
	p.asteriskSDP.Store(&a)
}

func (a *asteriskPath) matches(out *PathSnapshot) bool {
	if a == nil || out.Route != "unknown" {
		return false
	}
	seen := false
	for i, ep := range a.announced {
		in, outgoing := out.RX[i][1] > a.rx[i], out.TX[i] > a.tx[i]
		if ep == "" {
			if in || outgoing {
				return false
			}
			continue
		}
		if !in || !outgoing || out.Peer[i] != ep || out.Destination[i] != ep {
			return false
		}
		seen = true
	}
	return seen
}
func pathClock(video bool, pt byte) uint32 {
	if video {
		return 90000
	}
	switch pt & 127 {
	case 0, 8, 9:
		return 8000
	case 101:
		return 0
	}
	// Primary dynamic audio on this gateway is Opus/RED.
	return 48000
}
func (s *Session) NoteSIPIngress(video bool, data []byte, addr *net.UDPAddr, now time.Time) {
	if len(data) < 12 || data[0]>>6 != 2 || data[1] >= 192 && data[1] <= 223 || 12+4*int(data[0]&15) > len(data) {
		return
	}
	i := 0
	if video {
		i = 1
	}
	if !s.PathEnabled() {
		return
	}
	if video {
		s.observeFirstRTP(now)
	}
	s.notePromptWire(video, data, addr.AddrPort(), now)
	s.path.rx[i].observe(data, addr.AddrPort(), now, pathClock(video, data[1]), s.path.epoch.Load())
}
func (s *Session) noteBrowserIngress(video bool, data []byte, now time.Time) {
	if !s.PathEnabled() || len(data) < 12 {
		return
	}
	i := 2
	if video {
		i = 3
	}
	s.path.rx[i].observe(data, netip.AddrPort{}, now, pathClock(video, data[1]), s.path.epoch.Load())
}
func (r *pathStream) observe(data []byte, addr netip.AddrPort, now time.Time, hz uint32, epoch uint64) {
	seq := binary.BigEndian.Uint16(data[2:])
	ts := binary.BigEndian.Uint32(data[4:])
	ssrc := binary.BigEndian.Uint32(data[8:])
	r.mu.Lock()
	defer r.mu.Unlock()
	r.totals[0] += uint64(len(data))
	r.totals[1]++
	diff := int(int16(seq - r.high))
	elapsed := now.Sub(r.at)
	if r.at.IsZero() || ssrc != r.ssrc || addr != r.addr || epoch != r.epoch || elapsed > 2*time.Second || diff > 3000 || diff < -3000 {
		if !r.at.IsZero() {
			r.totals[6]++
		}
		r.addr, r.ssrc, r.epoch = addr, ssrc, epoch
		r.high, r.seen, r.pending = seq, 1, 0
		r.at, r.ts, r.hz = now, ts, hz
		r.jitter, r.hasJitter = 0, false
		return
	}
	if diff <= 0 {
		mask := uint64(1) << uint(-diff)
		switch {
		case mask == 0:
			r.totals[5]++
		case r.seen&mask != 0:
			r.totals[4]++
		case r.pending&mask != 0:
			r.totals[3]++
			r.pending &^= mask
		default:
			r.totals[5]++
		}
		r.seen |= mask
		return
	}
	// A hole is provisional until it leaves the 64-packet history or
	// ages out at a snapshot. Packets arriving later are counted separately.
	if r.pending != 0 {
		r.totals[2] += uint64(bits.OnesCount64(r.pending) - bits.OnesCount64(r.pending<<diff))
		r.pending <<= diff
	}
	if diff > 1 {
		if diff > 64 {
			r.totals[2] += uint64(diff - 64)
		}
		r.pending |= (uint64(1) << diff) - 2
		r.gapAt = now
	}
	r.seen = r.seen<<diff | 1
	r.high = seq
	// RFC 3550 clock units, including timestamp wrap. Ignore clock changes,
	// DTMF and timestamp discontinuities rather than plotting a jitter spike.
	dt := int64(int32(ts - r.ts))
	if hz != 0 && hz == r.hz && dt >= 0 && dt <= 2*int64(hz) && elapsed >= 0 {
		d := math.Abs(float64(elapsed)/1e6 - float64(dt)*1000/float64(hz))
		r.jitter += (d - r.jitter) / 16
		r.hasJitter = true
	} else {
		r.hasJitter = false
		r.jitter = 0
	}
	r.at, r.ts, r.hz = now, ts, hz
}
func (s *Session) noteSIPWrite(video bool, data []byte, dest *net.UDPAddr) {
	if !s.PathEnabled() || len(data) < 12 {
		return
	}
	i := 0
	if video {
		i = 1
	}
	p := &s.path.tx[i]
	p.bytes.Add(uint64(len(data)))
	if hz := pathClock(video, data[1]); hz != 0 && p.hz.Load() != hz {
		p.hz.Store(hz)
	}
	ssrc := binary.BigEndian.Uint32(data[8:])
	if p.ssrc.Load() != ssrc {
		p.ssrc.Store(ssrc)
		s.path.reports[i].Store(nil)
	}
	addr := dest.AddrPort()
	if prev := p.dest.Load(); prev == nil || *prev != addr {
		p.saveDest(addr)
		s.path.reports[i].Store(nil)
	}
}
func (p *pathSender) saveDest(addr netip.AddrPort) { p.dest.Store(&addr) }
func (s *Session) NoteSIPReports(video bool, reps []rtcp.ReceptionReport) {
	i := 0
	if video {
		i = 1
	}
	tx := &s.path.tx[i]
	if tx.bytes.Load() == 0 {
		return
	}
	s.notePathReports(i, reps, tx.ssrc.Load(), tx.hz.Load())
}
func (s *Session) notePathReports(i int, reps []rtcp.ReceptionReport, ssrc, hz uint32) {
	if hz == 0 || !s.PathEnabled() {
		return
	}
	for _, r := range reps {
		if r.SSRC == ssrc {
			now := time.Now()
			loss, jitter := float64(r.FractionLost)*100/256, float64(r.Jitter)*1000/float64(hz)
			s.path.reports[i].Store(&pathRR{now, loss, jitter})
			return
		}
	}
}
func (s *Session) NoteSocketDrops(video bool, delta uint32) {
	i := 0
	if video {
		i = 1
	}
	if !s.path.available[i].Load() {
		s.path.available[i].Store(true)
	}
	if delta != 0 {
		s.path.overflow[i].Add(uint64(delta))
	}
}
func pathMax(dst *atomic.Int64, v int64) {
	for old := dst.Load(); v > old; old = dst.Load() {
		if dst.CompareAndSwap(old, v) {
			return
		}
	}
}
func (s *Session) NoteQueueRead(depth int, arrived time.Time) {
	if !s.PathEnabled() {
		return
	}
	s.path.queueDepth.Store(int64(depth))
	pathMax(&s.path.queuePeak, int64(depth+1))
	if !arrived.IsZero() {
		pathMax(&s.path.queueDelay, time.Since(arrived).Milliseconds())
	}
}
func (s *Session) SamplePath(now time.Time, step time.Duration) *PathSnapshot {
	p := &s.path
	if step <= 0 || p.disabled || (p.interval.Load() == step.Milliseconds() && now.UnixMilli() < p.next.Load()) {
		return nil
	}
	p.sampleMu.Lock()
	defer p.sampleMu.Unlock()
	if p.finalized {
		return nil
	}
	p.interval.Store(step.Milliseconds())
	p.next.Store(now.Add(step - 50*time.Millisecond).UnixMilli())
	out := s.readPath(now, step, true)
	if out != nil {
		p.lastPeer, p.lastDest = out.Peer, out.Destination
		p.lastRoute = out.Route
		if out.QueueVideo != nil {
			p.lastFlow = out.QueueVideo.State
			p.lastProgress = progress(out.QueueVideo)
		}
	}
	return out
}

// FinalPath preserves a first or changed SIP endpoint between periodic samples.
// A concurrent BYE and WS hangup must not enqueue the same terminal observation.
func (s *Session) FinalPath(now time.Time) *PathSnapshot {
	if !s.PathEnabled() {
		return nil
	}
	p := &s.path
	p.sampleMu.Lock()
	defer p.sampleMu.Unlock()
	if p.finalized {
		return nil
	}
	p.finalized = true
	step := time.Duration(p.interval.Load()) * time.Millisecond
	if step <= 0 {
		step = max(time.Millisecond, now.Sub(s.CreatedAt))
	}
	out := s.readPath(now, step, false)
	// Preserve a handoff between samples even on a relay that keeps
	// both endpoints unchanged. At most one existing terminal sample.
	if out == nil || (out.Peer == p.lastPeer && out.Destination == p.lastDest && out.Route == p.lastRoute &&
		(out.QueueVideo == nil || (out.QueueVideo.State == p.lastFlow && progress(out.QueueVideo) == p.lastProgress))) {
		return nil
	}
	return out
}

// A viewer must never advance the persistent sampler or clear interval peaks.
func (s *Session) LivePath(now time.Time, step time.Duration) *PathSnapshot {
	if !s.PathEnabled() {
		return nil
	}
	return s.readPath(now, step, false)
}
func (s *Session) readPath(now time.Time, step time.Duration, record bool) *PathSnapshot {
	p := &s.path
	out := &PathSnapshot{QueueVideo: s.queueSnapshotAt(now), StepMS: step.Milliseconds(), Route: [...]string{"unknown", "relay", "direct", "direct PBX"}[p.route.Load()]}
	anyMedia := false
	for i := range p.rx {
		r := &p.rx[i]
		r.mu.Lock()
		if record && r.pending != 0 && now.Sub(r.gapAt) >= 250*time.Millisecond {
			r.totals[2] += uint64(bits.OnesCount64(r.pending))
			r.pending = 0
		}
		out.RX[i] = r.totals
		if r.totals[1] > 0 {
			anyMedia = true
		}
		addr := r.addr
		if r.hasJitter && r.epoch == p.epoch.Load() && now.Sub(r.at) <= 2*time.Second {
			v := math.Round(r.jitter*100) / 100
			out.Jitter[i] = &v
		}
		r.mu.Unlock()
		if i < 2 {
			if addr.IsValid() {
				out.Peer[i] = netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port()).String()
			}
			if dest := p.tx[i].dest.Load(); dest != nil {
				out.Destination[i] = netip.AddrPortFrom(dest.Addr().Unmap(), dest.Port()).String()
			}
			out.TX[i] = p.tx[i].bytes.Load()
			if p.available[i].Load() {
				v := p.overflow[i].Load()
				out.Overflow[i] = &v
			}
		}
		if rr := p.reports[i].Load(); rr != nil && now.Sub(rr.at) >= -100*time.Millisecond && now.Sub(rr.at) <= 6*time.Second {
			out.Reports[i] = &[2]float64{math.Round(rr.loss*100) / 100, math.Round(rr.jitter*100) / 100}
		}
	}
	if !anyMedia && out.TX == [2]uint64{} {
		return nil
	}
	if p.asteriskSDP.Load().matches(out) {
		out.Route, out.AsteriskSDP = "matched", true
	}
	peak, delay := p.queuePeak.Load(), p.queueDelay.Load()
	if record {
		peak, delay = p.queuePeak.Swap(0), p.queueDelay.Swap(0)
	}
	out.Queue = [4]int64{p.queueDepth.Load(), peak, delay, int64(s.pacing.dropped.Load())}
	out.Errors = [2]uint64{s.liveMedia.sipWriteErrors.Load(), s.liveMedia.webWriteErrors.Load()}
	return out
}
