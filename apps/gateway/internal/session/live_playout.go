package session

import (
	"math"
	"time"
)

// The callback sampling starts at a validated WebRTC presentation. The
// submitter is the owning receiver, never an observer of another session.
type LiveFrames struct {
	Cadence   *FrameCadence `json:"cadence,omitempty"`
	At        int64         `json:"atMs"`
	Intervals uint32        `json:"intervals"`
	MaxGap    uint32        `json:"maxGapMs"`
	Gaps      uint32        `json:"gaps250"`
	Excluded  uint32        `json:"excluded"`
}

// Cadence is measured over adjacent callbacks after the presentation
// receipt. Gap categories describe observed clocks, not causes. Nil may mean
// a legacy client, missing metadata or too few observations for a percentile.
type FrameCadence struct {
	Short          uint32  `json:"short"`
	Long           uint32  `json:"long"`
	RTP            uint32  `json:"rtpLate"`
	Receive        uint32  `json:"receivedLate"`
	Local          uint32  `json:"afterReceive"`
	Display        uint32  `json:"displayPairs"`
	DisplayGaps    uint32  `json:"displayGaps"`
	ArrivalDisplay uint32  `json:"arrivalDisplayGaps,omitempty"`
	ArrivalLong    uint32  `json:"arrivalDisplayLong,omitempty"`
	Decode         *uint32 `json:"maxDecodeMs,omitempty"`
	P95            *uint32 `json:"p95Ms,omitempty"`
	Buffer         *uint32 `json:"bufferMs,omitempty"`
	Requested      uint32  `json:"requestedMs,omitempty"`
}

func (x *FrameCadence) validated(v, prev *LiveFrames, ms int64, pace bool) *FrameCadence {
	if x == nil {
		return nil
	}
	slow := uint64(x.Short) + uint64(x.Long)
	if slow > uint64(v.Intervals) || x.Long < v.Gaps || (slow > 0) != (v.MaxGap >= 60) || (x.Long > 0) != (v.MaxGap >= 100) ||
		uint64(x.RTP)+uint64(x.Receive)+uint64(x.Local) > slow || x.Display > v.Intervals || x.DisplayGaps > x.Display ||
		int64(x.Short)*59+int64(x.Long)*99+int64(v.Gaps)*150 > ms ||
		(x.Decode != nil && *x.Decode > 6000) || (x.Buffer != nil && *x.Buffer > 6000) ||
		x.ArrivalDisplay > min(x.Receive, x.DisplayGaps) || x.ArrivalLong > min(x.ArrivalDisplay, x.Long) || x.ArrivalDisplay-x.ArrivalLong > x.Short ||
		(x.Requested != 0 && (!pace || x.Requested < 17 || x.Requested > 42 || x.Buffer == nil)) {
		return nil
	}
	// Nearest rank. A percentile in the overflow bin is omitted.
	if x.P95 != nil {
		n := uint64(v.Intervals) / 20
		if v.Intervals < minP95 || *x.P95 > v.MaxGap || *x.P95 >= 250 || uint64(v.Gaps) > n ||
			(*x.P95 >= 60) != (slow > n) || (*x.P95 >= 100) != (uint64(x.Long) > n) {
			return nil
		}
	}
	if prev != nil && prev.Cadence != nil {
		old := prev.Cadence
		if x.Short < old.Short || x.Long < old.Long || x.RTP < old.RTP || x.Receive < old.Receive || x.Local < old.Local ||
			x.Display < old.Display || x.DisplayGaps < old.DisplayGaps || x.DisplayGaps-old.DisplayGaps > x.Display-old.Display ||
			x.Long-old.Long < v.Gaps-prev.Gaps || x.Display-old.Display > v.Intervals-prev.Intervals ||
			(old.Decode != nil && (x.Decode == nil || *x.Decode < *old.Decode)) {
			return nil
		}
		if x.ArrivalDisplay < old.ArrivalDisplay || x.ArrivalLong < old.ArrivalLong ||
			x.ArrivalDisplay-old.ArrivalDisplay > min(x.Receive-old.Receive, x.DisplayGaps-old.DisplayGaps) ||
			x.ArrivalLong-old.ArrivalLong > min(x.ArrivalDisplay-old.ArrivalDisplay, x.Long-old.Long) ||
			(x.ArrivalDisplay-old.ArrivalDisplay)-(x.ArrivalLong-old.ArrivalLong) > x.Short-old.Short {
			return nil
		}
		added := uint64(x.Short-old.Short) + uint64(x.Long-old.Long)
		if added > uint64(v.Intervals-prev.Intervals) || uint64(x.RTP-old.RTP)+uint64(x.Receive-old.Receive)+uint64(x.Local-old.Local) > added {
			return nil
		}
	}
	// Detach optional values from the request before publishing to readers.
	copyValue := func(src *uint32) *uint32 {
		if src == nil {
			return nil
		}
		dst := *src
		return &dst
	}
	res := *x
	res.Decode, res.P95, res.Buffer = copyValue(x.Decode), copyValue(x.P95), copyValue(x.Buffer)
	return &res
}

// RecordLiveFrames is called only for a rate-limited video_metrics report.
// A receipt may arrive in the same report. Validate it first. Never use
// the report to control media or to identify the sender.
func (s *Session) RecordLiveFrames(sample *LiveFrames, now time.Time) {
	if sample == nil || sample.Intervals == 0 || sample.Intervals > 100000000 || sample.Excluded > 100000000 ||
		sample.MaxGap > 3600000 || sample.Gaps > sample.Intervals || (sample.MaxGap >= 250) != (sample.Gaps > 0) || !s.PathEnabled() {
		return
	}
	q := s.queueVideo.Load()
	if q == nil || q.leg == nil {
		return
	}
	p := q.leg.firstPicture.Load()
	if p == nil {
		return
	}
	probe, shown := p.probe.Load(), p.shown.Load()
	if probe == nil || probe.At != sample.At || shown == nil {
		return
	}
	ms := now.UnixMilli() - shown.At + int64(shown.Error) + 2
	if ms < 0 || int64(sample.MaxGap) > ms || int64(sample.Gaps)*249 > ms ||
		(int64(sample.Intervals)+int64(sample.Excluded)) > ms/2+2 {
		return
	}
	prev := p.live.Load()
	if prev != nil && (sample.Intervals < prev.Intervals || sample.MaxGap < prev.MaxGap || sample.Excluded < prev.Excluded ||
		sample.Gaps < prev.Gaps || sample.Gaps-prev.Gaps > sample.Intervals-prev.Intervals ||
		(sample.Intervals == prev.Intervals && sample.MaxGap != prev.MaxGap)) {
		return
	}
	next := *sample
	next.Cadence = sample.Cadence.validated(sample, prev, ms, probe.PaceVideo)
	if next.Cadence == nil && (sample.Cadence != nil || (prev != nil && prev.Cadence != nil)) {
		return
	}
	p.live.Store(&next)
}

// Capture and encode averages refer to the same sender, same reports and
// same interval after its first IDR left the SIP socket. These are sampled
// rates, not a device's requested FPS or an estimate from the other leg.
type CameraRate struct {
	Samples uint32  `json:"samples"`
	Capture float64 `json:"capture"`
	Encode  float64 `json:"encode"`
}

// Only the existing video_metrics writer updates these bounded sums.
func (l *legTiming) observeRate(v ClientVideo, ms int64) {
	if v.Capture == nil || v.EncodeFPS == nil {
		return
	}
	from := l.upIDR.Load()
	if from == 0 || ms-from < 1000 {
		return
	}
	a, b := *v.Capture, *v.EncodeFPS
	if !(a >= 0 && b >= 0 && a <= 240 && b <= 240) || l.rateN >= 1000000 {
		return
	}
	l.rateN++
	l.capture += a
	l.encoded += b
	avg := func(n float64) float64 { return math.Round(10*n/float64(l.rateN)) / 10 }
	l.rate.Store(&CameraRate{Samples: l.rateN, Capture: avg(l.capture), Encode: avg(l.encoded)})
}
