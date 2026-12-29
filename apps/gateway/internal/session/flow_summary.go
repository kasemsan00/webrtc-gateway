package session

import (
	"math"
	"slices"
	"sync"
	"time"
)

// A completed, paired outbound call occupies one slot. No session IDs,
// addresses, phone numbers or time series are retained in this window.
// The normal per-call samples remain in call_stats.
const flowCapacity = 256
const minP95 = 20
const (
	flowSilence = iota
	flowGap
	flowIDR
	flowWrite
	flowPresentation
	flowCallerPLC
	flowRecipientPLC
	flowBefore
	flowAfter
	flowAudioWrite
	flowBeforeAction
	flowActionFrame
	flowActionAudioWrite
	flowLiveGap
	flowPostAnswerRTP
	flowSourceIDR
	flowIDRWrite
	flowWriteRender
	flowCallerJitter
	flowRecipientJitter
	flowCallerSpacing
	flowRecipientSpacing
	flowToSource
	flowToMatch
	flowOpusTransit
	flowAudioRelay
	flowMaxVideoIn
	flowMaxVideoOut
	flowMaxIDRSpan
	flowMaxVideoLocal
	flowOffer
	flowGather
	flowCameraSpan
	flowCameraGap
	flowLiveP95
	flowMetricCount
)

var flowMetrics = [flowMetricCount]string{
	"sipSilence", "frameGap", "answerIdr", "answerWrite", "answerRender", "callerPLC", "recipientPLC",
	"beforeAnswer", "afterAnswer", "answerAudioWrite", "beforeAction", "actionFrame", "actionAudioWrite",
	"liveMaxGap", "afterAnswerRtp", "sourceIdr", "idrWrite", "writeRender", "callerJitter", "recipientJitter",
	"callerSpacing", "recipientSpacing", "answerSource", "sourceToMatch", "opusTransit", "audioRelay",
	"maxVideoIn", "maxVideoOut", "maxIdrSpan", "maxVideoLocal",
	"offerTotal", "offerGather", "maxCameraSpan", "maxCameraGap", "liveFrameP95",
}

type flowRow struct {
	ended  int64
	values [flowMetricCount]float64
}
type flowWindow struct {
	mu    sync.Mutex
	rows  [2][]flowRow
	next  [2]int
	store *flowJournal
}

type Distribution struct {
	N    int      `json:"n"`
	Mean *float64 `json:"meanMs,omitempty"`
	P95  *float64 `json:"p95Ms,omitempty"`
}
type FlowGroup struct {
	Calls    int                     `json:"calls"`
	Earliest int64                   `json:"earliestMs,omitempty"`
	Latest   int64                   `json:"latestMs,omitempty"`
	Metrics  map[string]Distribution `json:"metrics"`
}
type FlowSummary struct {
	Retained bool      `json:"retained,omitempty"`
	Limit    int       `json:"limit"`
	Minimum  int       `json:"minimumP95"`
	Queue    FlowGroup `json:"queue"`
	Direct   FlowGroup `json:"direct"`
}

// Compare milestones only. An increasing audio sample count with unchanged
// concealment must not by itself create another terminal database row.
type flowProgress struct {
	discarded                       [2]uint64
	lateCopies                      [2]bool
	data                            [flowMetricCount]float64
	reverseIDR, reversePresentation int64
	callerStall, recipientStall     int64
	callerSink, recipientSink       bool
}

func progress(v *QueueVideoSnapshot) flowProgress {
	if v == nil || v.Playout == nil {
		return flowProgress{}
	}
	direct := v.Evidence == "direct-peer"
	k := flowProgress{data: flowValues(v, direct)}
	// Changing cadence averages and peaks alone must not force additional
	// database rows. Preserve first availability for short calls.
	for _, metric := range [...]int{flowCallerSpacing, flowRecipientSpacing, flowMaxVideoIn, flowMaxVideoOut, flowMaxIDRSpan, flowMaxVideoLocal, flowCameraSpan, flowCameraGap, flowLiveP95} {
		if k.data[metric] >= 0 {
			k.data[metric] = 0
		}
	}
	// An updated RTCP average alone must not create a terminal DB sample.
	for i, leg := range []*LegSnapshot{v.Playout.Caller, v.Playout.Recipient} {
		if k.data[flowCallerJitter+i] >= 0 {
			k.data[flowCallerJitter+i] = 0
		}
		k.lateCopies[i] = leg != nil && leg.LateCopies > 0
		if leg != nil && leg.Discards != nil {
			k.discarded[i] = leg.Discards.Total
		}
	}
	if c := v.Playout.Caller; c != nil {
		if c.Stall != nil {
			k.callerStall = c.Stall.At
		}
		k.callerSink = c.Renderer != nil
	}
	if r := v.Playout.Recipient; r != nil {
		if r.Stall != nil {
			k.recipientStall = r.Stall.At
		}
		k.recipientSink = r.Renderer != nil
	}
	leg := v.Playout.Recipient
	if direct {
		leg = v.Playout.Caller
	}
	if leg != nil {
		k.reverseIDR = leg.IDR
		if leg.Presentation != nil {
			k.reversePresentation = leg.Presentation.At
		}
	}
	return k
}
func flowDelta(a, b int64) float64 {
	if a <= 0 || b < a {
		return -1
	}
	return float64(b - a)
}

func flowValues(v *QueueVideoSnapshot, direct bool) [flowMetricCount]float64 {
	var values [flowMetricCount]float64
	for i := range values {
		values[i] = -1
	}
	if v == nil || v.Playout == nil {
		return values
	}
	legs := v.Playout
	if !direct {
		values[flowSilence] = flowDelta(v.LastPromptRTP, v.Agent)
	}
	for i, leg := range []*LegSnapshot{legs.Caller, legs.Recipient} {
		if leg != nil && leg.Jitter != nil && leg.Jitter.Reports != 0 {
			values[flowCallerJitter+i] = leg.Jitter.Mean
		}
		if leg != nil && leg.Cadence != nil && leg.Cadence.Intervals >= 10 {
			values[flowCallerSpacing+i] = leg.Cadence.Output
		}
		if leg != nil && leg.Audio != nil {
			values[flowCallerPLC+i] = float64(leg.Audio.Concealed) / 48
		}
	}
	view, base := legs.Caller, v.Answer
	if direct {
		view = legs.Recipient
		if view != nil {
			base = view.OK
		}
	}
	if view == nil {
		return values
	}
	if r := legs.Recipient; r != nil && r.Offer != nil {
		values[flowOffer], values[flowGather] = r.Offer.Total, r.Offer.Gather
	}
	sender := legs.Recipient
	if direct {
		sender = legs.Caller
	}
	if sender != nil && sender.Camera != nil {
		if sender.Camera.IDRs > 0 {
			values[flowCameraSpan] = sender.Camera.MaxIDRSpan
		}
		if sender.Camera.Intervals > 0 {
			values[flowCameraGap] = sender.Camera.MaxGap
		}
	}
	if p := view.Pictures; p != nil && p.Intervals > 0 {
		values[flowMaxVideoIn], values[flowMaxVideoOut], values[flowMaxVideoLocal] = p.MaxIn, p.MaxOut, p.MaxLocal
		if p.IDRs > 0 {
			values[flowMaxIDRSpan] = p.MaxIDRSpan
		}
	}
	if a := view.Source; a != nil {
		values[flowToSource] = flowDelta(base, a.Read)
		if match := view.Match; match != nil {
			values[flowToMatch] = flowDelta(a.Sent, match.Sent)
		}
	}
	if match := view.Match; match != nil {
		values[flowOpusTransit] = flowDelta(match.Sent, match.Returned)
	}
	values[flowAudioRelay] = flowDelta(view.FirstAudio, view.AudioWrite)
	if !direct && v.Handoff != nil && v.Handoff.Split {
		values[flowBefore] = float64(v.Handoff.Before)
		values[flowAfter] = float64(v.Handoff.After)
		if g := v.Handoff.Action; g != nil {
			values[flowBeforeAction], values[flowActionFrame] = float64(g.Before), float64(g.After)
		}
	}
	if p := view.Presentation; direct && p != nil && p.Action > 0 {
		values[flowActionFrame] = float64(p.ActionDelay)
	}
	if view.Live != nil && view.Live.Intervals != 0 {
		values[flowLiveGap] = float64(view.Live.MaxGap)
		if x := view.Live.Cadence; x != nil && x.P95 != nil {
			values[flowLiveP95] = float64(*x.P95)
		}
	}
	if !direct && v.Handoff != nil && v.Handoff.Waiting != nil {
		values[flowPostAnswerRTP] = float64(v.Handoff.Waiting.After)
	}
	if r := legs.Recipient; r != nil && r.Presentation != nil && r.Presentation.Action > 0 {
		values[flowActionAudioWrite] = flowDelta(r.Presentation.Action, view.AudioWrite)
	}
	source := v.Agent
	if direct {
		source = view.FirstRTP
	}
	if base != 0 && source >= base {
		values[flowSourceIDR] = flowDelta(source, view.IDR)
	}
	values[flowIDRWrite] = flowDelta(view.IDR, view.Write)
	values[flowAudioWrite] = flowDelta(base, view.AudioWrite)
	values[flowIDR] = flowDelta(base, view.IDR)
	values[flowWrite] = flowDelta(base, view.Write)
	if p := view.Presentation; p != nil {
		values[flowPresentation] = flowDelta(base, p.At)
		// A replay or a later P-frame has its own write time.
		values[flowWriteRender] = flowDelta(p.Written, p.At)
		if !direct && p.Gap != nil && p.FromPrompt {
			values[flowGap] = float64(*p.Gap)
		}
	}
	return values
}

func (w *flowWindow) finish(s *Session, now time.Time) {
	q := s.flow()
	if q == nil || !q.monitor || !s.PathEnabled() || q.matched.Load() == nil {
		return
	}
	v := s.queueSnapshotAt(now)
	if v == nil {
		return
	}
	kind := 0
	if v.Evidence == "direct-peer" {
		kind = 1
	} else if v.Answer == 0 {
		return
	}
	row := flowRow{ended: now.UnixMilli(), values: flowValues(v, kind == 1)}
	w.add(kind, row)
}

func (w *flowWindow) add(kind int, row flowRow) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.rows[kind]) < flowCapacity {
		w.rows[kind] = append(w.rows[kind], row)
	} else {
		w.rows[kind][w.next[kind]] = row
		w.next[kind] = (w.next[kind] + 1) % flowCapacity
	}
	if j := w.store; j != nil && !j.closed && !j.pending {
		j.pending = true
		j.timer = time.AfterFunc(5*time.Second, func() { w.checkpoint(j) })
	}
}

func flowDistribution(values []float64) Distribution {
	d := Distribution{N: len(values)}
	if d.N == 0 {
		return d
	}
	total := 0.0
	for _, v := range values {
		total += v
	}
	mean := math.Round(total*1000/float64(d.N)) / 1000
	d.Mean = &mean
	if d.N >= minP95 {
		slices.Sort(values)
		p := math.Round(values[(95*d.N-1)/100]*1000) / 1000
		d.P95 = &p
	}
	return d
}

func (w *flowWindow) group(k int) FlowGroup {
	w.mu.Lock()
	rows := slices.Clone(w.rows[k])
	w.mu.Unlock()
	g := FlowGroup{Calls: len(rows), Metrics: make(map[string]Distribution, flowMetricCount)}
	for _, row := range rows {
		if g.Earliest == 0 || row.ended < g.Earliest {
			g.Earliest = row.ended
		}
		g.Latest = max(g.Latest, row.ended)
	}
	values := make([]float64, 0, len(rows))
	for i, key := range flowMetrics {
		if k == 1 && (i == flowGap || i == flowSilence || i == flowBefore || i == flowAfter || i == flowBeforeAction || i == flowPostAnswerRTP) {
			continue
		}
		values = values[:0]
		for _, row := range rows {
			if v := row.values[i]; v >= 0 {
				values = append(values, v)
			}
		}
		g.Metrics[key] = flowDistribution(values)
	}
	return g
}

func (m *Manager) FlowSummary() FlowSummary {
	m.flows.mu.Lock()
	j := m.flows.store
	retained := j != nil && j.saved && !j.failed
	m.flows.mu.Unlock()
	return FlowSummary{Limit: flowCapacity, Minimum: minP95, Queue: m.flows.group(0), Direct: m.flows.group(1), Retained: retained}
}
