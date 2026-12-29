package session

import (
	"sync/atomic"
	"time"
)

type AgentStartSnapshot struct {
	In     int64  `json:"firstInMs"`
	Out    int64  `json:"firstOutMs,omitempty"`
	InGap  uint32 `json:"secondGapMs"`
	OutGap uint32 `json:"secondWriteGapMs"`
	Second bool   `json:"second"`
	Paired bool   `json:"consecutive"`
}

// All mutations come from the agent's one audio reader. Published samples
// are immutable so the caller and peer can inspect them concurrently.
type AgentAudioStart struct {
	sample  atomic.Pointer[AgentStartSnapshot]
	pace    bool
	monitor bool
}

func (s *Session) SetQueueAudioPacing(enabled bool) {
	if q := s.flow(); q != nil {
		q.paceAgent.Store(enabled)
	}
}

// Only the receiving, uniquely paired queue peer may prime Opus. Keep
// direct, unpaired, manual, unsupported and already running calls untouched.
func (s *Session) BeginQueueAgentAudio(at time.Time) *AgentAudioStart {
	view := s.queueVideo.Load()
	if view == nil || view.peerView == nil {
		return nil
	}
	q := view.peerView
	age := at.UnixMilli() - q.answer.Load()
	if q.evidence.Load() <= flowManual || q.answer.Load() == 0 || age < 0 || age > 1500 || (!q.paceAgent.Load() && !q.monitor) {
		return nil
	}
	a := &AgentAudioStart{pace: q.paceAgent.Load(), monitor: q.monitor}
	if a.monitor {
		a.sample.Store(&AgentStartSnapshot{In: at.UnixMilli()})
	}
	if !q.startAudio.CompareAndSwap(nil, a) {
		return nil
	}
	return a
}
func (a *AgentAudioStart) Enabled() bool { return a != nil && a.pace }
func (a *AgentAudioStart) Written(at time.Time) {
	if a == nil || !a.monitor {
		return
	}
	v := *a.sample.Load()
	v.Out = at.UnixMilli()
	a.sample.Store(&v)
}
func (a *AgentAudioStart) Second(arrival, write time.Time, consecutive bool) {
	if a == nil || !a.monitor {
		return
	}
	v := *a.sample.Load()
	if v.Out == 0 {
		return
	}
	v.Second = true
	v.InGap = uint32(max(0, arrival.UnixMilli()-v.In))
	v.OutGap = uint32(max(0, write.UnixMilli()-v.Out))
	v.Paired = consecutive
	a.sample.Store(&v)
}
