package session

import (
	"sync/atomic"
	"time"
)

// Observe a short, paired Opus handoff on the existing audio reader. The
// bridge may change the SIP source while Pion binds a single outgoing SSRC.
// Keep the boundary separate from subsequent forward jumps. A jump is not
// proof of network loss (late packets and DTX are possible).
type OpusBridge struct {
	Matched      bool    `json:"matched"`
	Pending      uint32  `json:"pendingPrompt"`
	InputChanged bool    `json:"inputChanged"`
	InputStep    int32   `json:"inputSeqStep"`
	InputTicks   int32   `json:"inputTicks"`
	Compared     bool    `json:"compared"`
	OutputStep   int32   `json:"outputSeqStep"`
	OutputTicks  int32   `json:"outputTicks"`
	OutputGap    float64 `json:"outputGapMs"`
	FirstDelay   float64 `json:"firstDelayMs"`
	WritesFailed uint32  `json:"writesFailed"`
	In           OpusRun `json:"in"`
	Out          OpusRun `json:"out"`
}

type OpusRun struct {
	Packets    uint32  `json:"packets"`
	Skipped    uint32  `json:"skipped"`
	Late       uint32  `json:"late"`
	ClockSteps uint32  `json:"clockSteps"`
	Restarts   uint32  `json:"restarts"`
	MaxGap     float64 `json:"maxGapMs"`
}

type opusBridgeClock struct {
	at       time.Time
	data     OpusBridge
	snapshot atomic.Pointer[OpusBridge]
}

func (b *opusBridgeClock) publish() {
	v := b.data
	b.snapshot.Store(&v)
}

// Called once for validated 20 ms Opus during automatic queue cutover.
// seq and ticks describe the previous and current INPUT headers, before
// mapping. Do not compare unrelated SSRCs or export absolute RTP values.
func (a *QueueAudioTiming) BeginBridge(at time.Time, pending int, matched, changed bool, seq int16, ticks int32) {
	if a == nil || !a.bridge.at.IsZero() || pending < 0 || pending > 255 || at.IsZero() ||
		a.q == nil || a.q.evidence.Load() <= flowManual || a.q.answer.Load() == 0 || a.Finished(at) {
		return
	}
	b := &a.bridge
	b.at = at
	v := &b.data
	v.Matched, v.InputChanged, v.Pending = matched, changed, uint32(pending)
	if !changed {
		v.InputStep = int32(seq)
		v.InputTicks = ticks
	}
	v.In.Packets = 1
	b.publish()
}

func (b *opusBridgeClock) active(at time.Time) bool {
	return !b.at.IsZero() && !at.Before(b.at) && at.Sub(b.at) <= 500*time.Millisecond
}

func (a *QueueAudioTiming) BridgeWriteFailed(now time.Time) {
	if a != nil && a.bridge.active(now) && a.bridge.data.WritesFailed < 25 {
		a.bridge.data.WritesFailed++
		a.bridge.publish()
	}
}

func (b *opusBridgeClock) observe(in bool, prev *queueAudioClock, at time.Time, seq uint16, ts, source uint32) {
	if !b.active(at) || at.Before(prev.last) {
		return
	}
	v := &b.data
	run := &v.Out
	if in {
		run = &v.In
	}
	if run.Packets >= 25 {
		return
	}
	run.Packets++
	step, ticks := int32(int16(seq-prev.seq)), int32(ts-prev.ts)
	gap := pictureMS(at.Sub(prev.last))
	if !in && run.Packets == 1 {
		v.FirstDelay = pictureMS(at.Sub(b.at))
		if !prev.last.IsZero() {
			v.Compared = true
			v.OutputStep, v.OutputTicks, v.OutputGap = step, ticks, gap
		}
	} else {
		run.MaxGap = max(run.MaxGap, gap)
		switch {
		case in && source != prev.source:
			run.Restarts++
		case step <= 0:
			run.Late++
		case step > 1:
			run.Skipped += uint32(step - 1)
		case ticks != 960:
			run.ClockSteps++
		}
	}
	// Immutable snapshots for readers. Only a handful of publications per
	// call. Emit a partial window on Finish if the handoff is short.
	if !in && (run.Packets == 1 || run.Packets == 6 || run.Packets == 12 || run.Packets == 25) {
		b.publish()
	}
}

func (a *QueueAudioTiming) EndBridge() {
	if a != nil && !a.bridge.at.IsZero() {
		a.bridge.publish()
		a.bridge.at = time.Time{}
	}
}
