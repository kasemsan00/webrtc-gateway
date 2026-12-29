package session

import (
	"math"
	"sync/atomic"
)

// The video element callback, delivery to a native video sink, and a decoded
// frame are different milestones. Do not substitute a native sink's relative
// timestamp for a confirmed WebRTC RTP presentation.
type RendererSnapshot struct {
	Stage  string `json:"stage"`
	Frames uint32 `json:"frames"`
	First  uint32 `json:"firstMs"`
	Gap    uint32 `json:"maxGapMs"`
}

func (s *Session) RecordRenderer(platform string, sample *RendererSnapshot) {
	if sample == nil || sample.Frames == 0 || sample.Frames > 100000000 || sample.First > 3600000 || sample.Gap > 3600000 || !s.PathEnabled() {
		return
	}
	if (sample.Stage != "native-sink" || (platform != "android" && platform != "ios")) && (sample.Stage != "video-element" || platform != "browser") {
		return
	}
	q := s.queueVideo.Load()
	if q == nil || q.leg == nil {
		return
	}
	prev := q.leg.renderer.Load()
	if prev != nil && (prev.Stage != sample.Stage || prev.Frames > sample.Frames || prev.Gap > sample.Gap) {
		return
	}
	next := *sample
	q.leg.renderer.Store(&next)
}

type ReceiverStall struct {
	At         int64  `json:"atMs"`
	Span       int64  `json:"spanMs"`
	Evidence   string `json:"evidence"`
	SIPPackets uint64 `json:"sipPackets"`
	Missing    uint64 `json:"sipMissing"`
	Local      uint64 `json:"localDrops"`
	Received   int64  `json:"received"`
	Lost       int64  `json:"lost"`
	Decoded    int64  `json:"decoded"`
}

type receiverObservations struct {
	// One writer under insights.mu. No additional work in the RTP reader.
	last         [5]uint64
	epoch        uint64
	initialized  bool
	lastIncident atomic.Pointer[ReceiverStall]
}

func counterDelta(a, b *float64) int64 {
	if a == nil || b == nil || *a < 0 || *b < *a || *b > 1<<53 || *a != math.Trunc(*a) || *b != math.Trunc(*b) || math.IsNaN(*a) || math.IsNaN(*b) {
		return -1
	}
	return int64(*b - *a)
}

// Classify a sampled receiver stall only when the receiver actually
// stopped progressing. These are observations, never input to recovery.
func (s *Session) observeReceiverInterval(prev *ClientSample, v ClientVideo, now int64) {
	q := s.queueVideo.Load()
	if q == nil || q.leg == nil || !s.PathEnabled() {
		return
	}
	q.leg.observeRate(v, now)
	if v.Window != nil && livePictureView(q) {
		q.leg.observeEncoder(prev, v, now)
	}
	o := &q.leg.observations
	rx := &s.path.rx[1]
	rx.mu.Lock()
	a, b, c := rx.totals[1], rx.totals[2], rx.totals[6]
	rx.mu.Unlock()
	current := [5]uint64{a, b, c, s.path.overflow[1].Load(), s.pacing.dropped.Load()}
	before, valid := o.last, o.initialized && o.epoch == s.path.epoch.Load()
	o.last, o.initialized, o.epoch = current, true, s.path.epoch.Load()
	if !valid || prev == nil || prev.Video.Platform != v.Platform || now-prev.At < 750 || now-prev.At > 3500 ||
		c != before[2] || a < before[0] || b < before[1] || current[3] < before[3] || current[4] < before[4] {
		return
	}
	// The prompt pause has its own packet-accurate evidence. Do not turn
	// it into a false decoder stall, or blame a sample spanning the handoff.
	if q.peerView == nil && q.evidence.Load() != flowDirect && (q.delivered.Load() == 0 || prev.At < q.delivered.Load()) {
		return
	}
	d := counterDelta(prev.Video.Decoded, v.Decoded)
	r := counterDelta(prev.Video.Received, v.Received)
	lost := counterDelta(prev.Video.Lost, v.Lost)
	shown := counterDelta(prev.Video.Rendered, v.Rendered)
	if d < 0 || r < 0 || lost < 0 || shown != 0 || v.Rendered == nil || *v.Rendered < 1 {
		return
	}
	stall := ReceiverStall{At: now, Span: now - prev.At, SIPPackets: a - before[0], Missing: b - before[1], Local: current[3] - before[3] + current[4] - before[4], Received: r, Lost: lost, Decoded: d}
	switch {
	case stall.Local > 0:
		stall.Evidence = "gateway-drop"
	case stall.Missing > 0:
		stall.Evidence = "sip-loss"
	case lost > 0:
		stall.Evidence = "downlink-loss"
	case d > 0:
		stall.Evidence = "render-stall"
	case r > 0:
		stall.Evidence = "decode-stall"
	case a == before[0]:
		stall.Evidence = "no-ingress"
	default:
		return
	}
	// Keep the last measured incident, not a per-interval history.
	o.lastIncident.Store(&stall)
}

type ActionGap struct {
	Before uint32 `json:"beforeMs"`
	After  uint32 `json:"afterMs"`
	Error  uint32 `json:"uncertaintyMs"`
}

type HandoffObservation struct {
	// Only a confirmed sender pause spanning the paired answer qualifies.
	Waiting  *ActionGap `json:"waitingRtp,omitempty"`
	Action   *ActionGap `json:"answerAction,omitempty"`
	Evidence string     `json:"evidence,omitempty"`
	Before   uint32     `json:"beforeAnswerMs"`
	After    uint32     `json:"afterAnswerMs"`
	Split    bool       `json:"split"`
}

func handoffObservation(v *QueueVideoSnapshot) *HandoffObservation {
	if v == nil || v.PeerView || v.State == "direct" {
		return nil
	}
	h := HandoffObservation{}
	if g := v.WireGap; g != nil {
		switch {
		case g.Evictions > 0 || (g.SocketDrops != nil && *g.SocketDrops > 0):
			h.Evidence = "gateway-drop"
		case g.InProgress:
			h.Evidence = "no-ingress"
		case !g.SameSource || !g.SamePeer || g.Step == nil:
			h.Evidence = "source-change"
		case *g.Step > 1 && *g.Step <= 512:
			h.Evidence = "sequence-gap"
		case *g.Step == 1 && g.Marked && g.SocketDrops != nil && g.Audio > 0 && g.Sender != nil &&
			g.Sender.After > 0 && uint64(g.Sender.Packets) == g.Before:
			h.Evidence = "sender-pause"
			if g.Start > 0 && g.Start < v.Answer && v.Answer <= g.End && g.End-g.Start <= math.MaxUint32 {
				h.Waiting = &ActionGap{Before: uint32(v.Answer - g.Start), After: uint32(g.End - v.Answer)}
			}
		default:
			h.Evidence = "no-ingress"
		}
	}
	if v.Playout != nil && v.Playout.Caller != nil && v.Answer > 0 {
		p := v.Playout.Caller.Presentation
		if p != nil && p.FromPrompt && p.Gap != nil && p.Skipped != nil && *p.Skipped == 0 && p.At >= v.Answer {
			h.After = uint32(min(int64(*p.Gap), p.At-v.Answer))
			h.Before = *p.Gap - h.After
			h.Split = true
			// Use the recipient's own clock observation for the answer action.
			// Combine both transport error bounds when comparing two devices.
			if r := v.Playout.Recipient; r != nil && r.Presentation != nil {
				a := r.Presentation
				if a.Action > 0 && a.Action <= v.Answer && p.At-a.Action <= int64(*p.Gap) {
					after := uint32(p.At - a.Action)
					h.Action = &ActionGap{Before: *p.Gap - after, After: after, Error: p.Error + a.ActionError}
				}
			}
		}
	}
	if !h.Split && h.Evidence == "" {
		return nil
	}
	return &h
}
