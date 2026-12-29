package session

import "math"

// EncoderWindow is optional in the existing, rate-limited video report.
// One window can contain a mixture of IDR and delta frames. Do not infer
// the encoding or network latency of a specific picture from this sample.
type EncoderWindow struct {
	MS      uint32   `json:"ms"`
	Frames  uint32   `json:"frames"`
	Keys    uint32   `json:"keys"`
	Packets uint32   `json:"packets"`
	Bytes   uint32   `json:"bytes"`
	Encode  float64  `json:"encodeMs"`
	Send    *float64 `json:"sendMs,omitempty"`
	QP      *float64 `json:"qp,omitempty"`
}

type EncoderGroup struct {
	Windows uint32   `json:"windows"`
	Frames  uint64   `json:"frames"`
	Keys    uint64   `json:"keys"`
	Packets uint64   `json:"packets"`
	Bytes   uint64   `json:"bytes"`
	Encode  float64  `json:"encodeMs"`
	Send    *float64 `json:"sendMs,omitempty"`
	QP      *float64 `json:"qp,omitempty"`
}
type EncoderSummary struct {
	Key   EncoderGroup `json:"withKey"`
	Other EncoderGroup `json:"withoutKey"`
}

// Updated only under videoInsights.mu. Give each optional mean its own
// denominator. A missing value must not be interpreted as zero delay.
type encoderTotals struct {
	group            EncoderGroup
	encode, send, qp float64
	sendN, qpN       uint64
}

func encoderMean(sum float64, n uint64) float64 { return math.Round(sum*1000/float64(n)) / 1000 }
func (t *encoderTotals) add(w *EncoderWindow) {
	g := &t.group
	if g.Windows >= 1000000 {
		return
	}
	g.Windows++
	g.Frames += uint64(w.Frames)
	g.Keys += uint64(w.Keys)
	g.Packets += uint64(w.Packets)
	g.Bytes += uint64(w.Bytes)
	t.encode += w.Encode * float64(w.Frames)
	g.Encode = encoderMean(t.encode, g.Frames)
	if w.Send != nil && *w.Send >= 0 && *w.Send <= 6000 {
		t.send += *w.Send * float64(w.Packets)
		t.sendN += uint64(w.Packets)
		v := encoderMean(t.send, t.sendN)
		g.Send = &v
	}
	if w.QP != nil && *w.QP >= 0 && *w.QP <= 51 {
		t.qp += *w.QP * float64(w.Frames)
		t.qpN += uint64(w.Frames)
		v := encoderMean(t.qp, t.qpN)
		g.QP = &v
	}
}

func (l *legTiming) observeEncoder(prev *ClientSample, v ClientVideo, now int64) {
	w := v.Window
	from := l.upIDR.Load()
	if w == nil || from == 0 || prev == nil || prev.At < from || now-prev.At < 750 || now-prev.At > 2500 ||
		prev.Video.Platform != v.Platform || w.MS < 750 || w.MS > 2200 || w.Frames == 0 || w.Frames > w.MS/4+2 ||
		w.Keys > w.Frames || w.Packets == 0 || w.Packets > 100000 || w.Bytes == 0 || w.Bytes > 100000000 ||
		!(w.Encode >= 0 && w.Encode <= 2000) || counterDelta(prev.Video.Encoded, v.Encoded) != int64(w.Frames) ||
		counterDelta(prev.Video.TxKeys, v.TxKeys) != int64(w.Keys) {
		return
	}
	if l.encoderTotals == nil {
		l.encoderTotals = new([2]encoderTotals)
	}
	t := l.encoderTotals
	if w.Keys > 0 {
		t[0].add(w)
	} else {
		t[1].add(w)
	}
	l.encoder.Store(&EncoderSummary{Key: t[0].group, Other: t[1].group})
}
