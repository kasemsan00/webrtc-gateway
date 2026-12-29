package session

import (
	"testing"
	"time"
)

func TestEncoderWindowsBoundedAndWeighted(t *testing.T) {
	a, _, at := observedPair(t, true)
	l := a.flow().leg
	l.upIDR.Store(at.UnixMilli())
	add := func(sec, frames, keys int, w *EncoderWindow) {
		t.Helper()
		f, k := float64(frames), float64(keys)
		if !a.RecordClientVideo(ClientVideo{Encoded: &f, TxKeys: &k, Window: w, Policy: "fixed2"}, at.Add(time.Duration(sec)*time.Second)) {
			t.Fatal("video report dropped")
		}
		if a.insights.client.Video.Window != nil {
			t.Fatal("window retained")
		}
	}
	add(1, 20, 1, nil)
	send, qp := 10.0, 19.0
	w := &EncoderWindow{MS: 1000, Frames: 25, Keys: 1, Packets: 100, Bytes: 100000, Encode: 4, Send: &send, QP: &qp}
	add(2, 45, 2, w)
	first := l.snapshot().Encoder
	if first == nil || first.Key.Windows != 1 || first.Other.Windows != 0 || first.Key.Send == nil || *first.Key.Send != 10 || *first.Key.QP != 19 {
		t.Fatal(first)
	}
	send, qp = 5, 70
	w.Packets, w.Frames, w.Encode = 25, 15, 2
	add(3, 60, 3, w)
	w.Keys, w.Send, w.QP = 0, nil, nil
	add(4, 75, 3, w)
	add(5, 79, 3, w)
	w.MS = 5000
	add(6, 94, 3, w)
	w.MS = 1000
	add(7, 109, 4, w)
	final := l.snapshot().Encoder
	if first.Key.Encode != 4 || *first.Key.Send != 10 || final.Key.Encode != 3.25 || final.Key.Windows != 2 || *final.Key.Send != 9 || *final.Key.QP != 19 || final.Other.Windows != 1 || final.Other.Send != nil || final.Other.QP != nil || final.Other.Encode != 2 {
		t.Fatal(final)
	}
}
