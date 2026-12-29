package session

import (
	"math"
	"time"
)

// A live connection must have been paired at accept, not inferred from
// the dial string or an early offer. Monitoring never enables pacing.
type OpusPolicy struct {
	view                         *queueTrace
	root                         *queueTrace
	Caller, Pace, Monitor, Queue bool
}

func (s *Session) DirectOpusPolicy(at time.Time) *OpusPolicy {
	v := s.queueVideo.Load()
	if v == nil {
		return nil
	}
	q := v
	if v.peerView != nil {
		q = v.peerView
	}
	accepted := q.directAccepted.Load()
	if accepted == 0 || at.UnixMilli() < accepted || q.evidence.Load() != flowDirect || q.signal.Load() || s.GetState() != StateActive || s.IsSFUMode() {
		return nil
	}
	pace := q.paceAgent.Load()
	monitor := v.leg != nil && s.PathEnabled()
	if !pace && !monitor {
		return nil
	}
	return &OpusPolicy{view: v, root: q, Caller: v == q, Pace: pace, Monitor: monitor}
}

// Queue callers can continue to receive music after SIP answer. Only an
// exact Opus bridge match or an actual committed live video switch permits
// pacing that direction. The inbound leg has its own two-packet primer.
func (s *Session) QueueOpusPolicy(at time.Time) *OpusPolicy {
	v := s.queueVideo.Load()
	if v == nil {
		return nil
	}
	q := v
	if v.peerView != nil {
		q = v.peerView
	}
	answered := q.answer.Load()
	if answered == 0 || at.UnixMilli() < answered || q.evidence.Load() <= flowManual ||
		(v == q && !q.liveOpus.Load() && (q.agent.Load() < answered || q.delivered.Load() < answered)) {
		return nil
	}
	pace, monitor := q.paceAgent.Load(), v.leg != nil && s.PathEnabled()
	if (!pace && !monitor) || s.GetState() != StateActive || s.IsSFUMode() {
		return nil
	}
	return &OpusPolicy{view: v, root: q, Caller: v == q, Pace: pace, Monitor: monitor, Queue: true}
}

// Pending audio must never be carried into the next call.
func (p *OpusPolicy) SameLeg(s *Session) bool {
	return p != nil && p.view != nil && p.view == s.queueVideo.Load() && s.GetState() == StateActive && !s.IsSFUMode()
}

func (p *OpusPolicy) Current(s *Session) bool {
	if p == nil || p.view != s.queueVideo.Load() || p.root.paceAgent.Load() != p.Pace {
		return false
	}
	if p.Queue {
		return p.root.evidence.Load() > flowManual && p.root.answer.Load() != 0
	}
	return p.root.evidence.Load() == flowDirect && !p.root.signal.Load()
}

// The audio reader publishes a handful of immutable observations during
// startup. The counters describe packet spacing, not decoded sound quality.
type OpusCadence struct {
	Queue     bool    `json:"queueLive,omitempty"`
	Paired    bool    `json:"firstPair"`
	Intervals int     `json:"intervals"`
	FirstHold float64 `json:"firstHoldMs"`
	SecondIn  float64 `json:"secondInMs"`
	SecondOut float64 `json:"secondOutMs"`
	Input     float64 `json:"meanInDeviationMs"`
	Output    float64 `json:"meanOutDeviationMs"`
	MeanHold  float64 `json:"meanHoldMs"`
	Paced     int     `json:"paced"`
}

func (p *OpusPolicy) Record(a OpusCadence) {
	if p != nil && p.Monitor && a.Intervals > 0 {
		a.Queue = p.Queue
		p.view.leg.cadence.Store(&a)
	}
}

type ReceiverAudioJitter struct {
	Reports uint32  `json:"reports"`
	Mean    float64 `json:"meanMs"`
}

// Called inside the current PeerConnection check for its negotiated
// audio SSRC. Pack count and sum into one word. Skip prompt-only reports.
func (s *Session) noteReceiverAudioJitter(ticks uint32) {
	v := s.queueVideo.Load()
	if v == nil || v.leg == nil || !s.PathEnabled() || ticks > 48000*60 {
		return
	}
	q := v
	if v.peerView != nil {
		q = v.peerView
	}
	if q.evidence.Load() == flowDirect {
		if q.directAccepted.Load() == 0 || v.leg.audioWrite.Load() == 0 {
			return
		}
	} else if q.answer.Load() == 0 || q.delivered.Load() == 0 {
		return
	}
	for {
		prior := v.leg.audioJitter.Load()
		if prior>>48 >= 65535 {
			return
		}
		if v.leg.audioJitter.CompareAndSwap(prior, prior+(1<<48)+uint64(ticks)) {
			return
		}
	}
}
func (l *legTiming) jitterSnapshot() *ReceiverAudioJitter {
	a := l.audioJitter.Load()
	count := uint32(a >> 48)
	if count == 0 {
		return nil
	}
	return &ReceiverAudioJitter{Reports: count, Mean: math.Round(float64(a&((1<<48)-1))*1000/(48*float64(count))) / 1000}
}
