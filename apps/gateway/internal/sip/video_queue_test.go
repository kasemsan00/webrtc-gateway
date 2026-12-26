package sip

import (
	"testing"
	"time"
)

func TestFrameQueue(t *testing.T) {
	packet := func(ts byte, end bool) videoUDPIngress {
		p := videoUDPIngress{data: []byte{128, 96, 0, 0, 0, 0, 0, ts, 0, 0, 0, 1}}
		if end {
			p.data[1] |= 128
		}
		return p
	}
	never := func(time.Time) bool { return false }
	late := func(time.Time) bool { return true }
	q := newVideoQueue(3)
	q.push(packet(1, false), true)
	q.push(packet(1, true), true)
	q.push(packet(2, true), true)
	if !q.push(packet(3, true), true) || q.count != 2 {
		t.Fatal("partial eviction")
	}
	if p, ok, _ := q.pop(never); !ok || p.data[7] != 2 {
		t.Fatal("old fragment survived")
	}
	q.pop(never)
	q.push(packet(4, false), true)
	q.push(packet(4, true), true)
	q.pop(never)
	if _, ok, _ := q.pop(late); !ok {
		t.Fatal("dropped tail of started frame")
	}
	q.push(packet(5, false), true)
	if _, ok, n := q.pop(late); ok || n != 1 {
		t.Fatal("stale frame")
	}
	q.push(packet(5, true), true)
	q.push(videoUDPIngress{data: []byte{128, 200}}, true)
	if p, ok, _ := q.pop(late); !ok || p.data[1] != 200 {
		t.Fatal("control")
	}
	q.push(packet(6, true), true)
	q.push(packet(6, true), true)
	if len(q.frames) != 2 {
		t.Fatal("merged reused timestamp")
	}
}
