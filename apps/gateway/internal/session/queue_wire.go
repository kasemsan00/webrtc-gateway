package session

import (
	"encoding/binary"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// Observe the UDP readers before the pacing queue, RTP policy and decoder
// gate. The later delivery counters cannot distinguish a quiet socket from
// a local queue discard. Keep header facts, never packet bodies or addresses
// in the samples. The two possible video readers share a short lock.
type promptWire struct {
	audio, reports atomic.Uint64
	mu             sync.Mutex
	firstTS        uint32
	last           wireEnd
	gap            *PromptGap
	sender         *PromptSender
}

type wireEnd struct {
	ms                                         int64
	ssrc, ts                                   uint32
	marker                                     bool
	seq                                        uint16
	peer                                       netip.AddrPort
	audio, reports, video, overflow, evictions uint64
}

type PromptSender struct {
	After   uint32 `json:"afterMs"`
	Packets uint32 `json:"packets"`
	Octets  uint32 `json:"octets"`
}
type PromptGap struct {
	Sender      *PromptSender `json:"sender,omitempty"`
	Start       int64         `json:"startMs"`
	End         int64         `json:"endMs"`
	InProgress  bool          `json:"inProgress,omitempty"`
	Audio       uint64        `json:"audioPackets"`
	Reports     uint64        `json:"senderReports"`
	Before      uint64        `json:"videoBefore"`
	Marked      bool          `json:"lastMarked"`
	ClockTicks  uint32        `json:"clockTicks"`
	SocketDrops *uint64       `json:"socketDrops,omitempty"`
	Evictions   uint64        `json:"localEvictions"`
	SameSource  bool          `json:"sameSource"`
	SamePeer    bool          `json:"samePeer"`
	Step        *int16        `json:"sequenceStep,omitempty"`
}

// Counters describe the observed interval only. Linux reports receive
// overflows on the next delivered datagram, so omit them while still waiting.
func (w *promptWire) interval(next wireEnd, open, dropsKnown bool) *PromptGap {
	last := w.last
	g := &PromptGap{Start: last.ms, End: next.ms, InProgress: open, Audio: next.audio - last.audio,
		Reports: next.reports - last.reports, Before: last.video, Marked: last.marker, Evictions: next.evictions - last.evictions,
		ClockTicks: last.ts - w.firstTS}
	if w.sender != nil && int64(w.sender.After) <= next.ms-last.ms {
		g.Sender = w.sender
	}
	if open {
		return g
	}
	g.SameSource, g.SamePeer = next.ssrc == last.ssrc, next.peer == last.peer
	if g.SameSource && g.SamePeer {
		step := int16(next.seq - last.seq)
		g.Step = &step
	}
	if dropsKnown {
		delta := next.overflow - last.overflow
		g.SocketDrops = &delta
	}
	return g
}

func (s *Session) wireObserver() *promptWire {
	q := s.flow()
	if q == nil || !q.monitor || q.agent.Load() != 0 || q.evidence.Load() == flowDirect || (q.directStream.Load() && q.evidence.Load() == flowUnclassified) {
		return nil
	}
	return &q.wire
}
func (s *Session) NotePromptSenderReport(ssrc, packets, octets uint32, at time.Time) {
	if w := s.wireObserver(); w != nil {
		w.mu.Lock()
		w.reports.Add(1)
		if w.last.ms > 0 && w.last.ssrc == ssrc && at.UnixMilli() >= w.last.ms {
			w.sender = &PromptSender{After: uint32(at.UnixMilli() - w.last.ms), Packets: packets, Octets: octets}
		}
		w.mu.Unlock()
	}
}
func (w *promptWire) point(s *Session, ms int64) wireEnd {
	return wireEnd{ms: ms, audio: w.audio.Load(), reports: w.reports.Load(), overflow: s.path.overflow[1].Load(), evictions: s.pacing.dropped.Load()}
}

func (s *Session) notePromptWire(video bool, b []byte, addr netip.AddrPort, now time.Time) {
	w := s.wireObserver()
	if w == nil {
		return
	}
	if !video {
		if b[1]&127 != 101 {
			w.audio.Add(1)
		}
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	p := w.point(s, now.UnixMilli())
	if p.ms < w.last.ms {
		return
	}
	p.video = w.last.video + 1
	p.ts = binary.BigEndian.Uint32(b[4:])
	p.seq = binary.BigEndian.Uint16(b[2:])
	p.ssrc = binary.BigEndian.Uint32(b[8:])
	p.peer, p.marker = addr, b[1]&128 != 0
	if w.last.ms == 0 {
		w.firstTS = p.ts
	} else if p.ms-w.last.ms >= 250 {
		w.gap = w.interval(p, false, s.path.available[1].Load())
	}
	w.sender = nil
	w.last = p
}

// Publish only a gap that touches the last processed prompt packet and,
// when known, the actual source transition. Never substitute a prior stall.
func (s *Session) promptGap(q *queueTrace, v *QueueVideoSnapshot, now time.Time) *PromptGap {
	if v.PeerView || v.LastPromptRTP == 0 {
		return nil
	}
	w := &q.wire
	w.mu.Lock()
	defer w.mu.Unlock()
	if g := w.gap; g != nil && g.Start == v.LastPromptRTP && v.Agent != 0 && g.End == v.Agent {
		return g
	}
	if v.Agent == 0 && w.last.ms == v.LastPromptRTP && now.UnixMilli()-w.last.ms >= 250 {
		return w.interval(w.point(s, now.UnixMilli()), true, false)
	}
	return nil
}
