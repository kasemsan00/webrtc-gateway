package sip

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"time"
)

// Prefer draining an in-flight frame up to the hard queue bound.
// RTP markers separate access units even when a sender reuses a timestamp.
// Packet order remains unchanged for the downstream reorder buffer.
type frameKey struct{ source, ts uint32 }

func keyFor(p videoUDPIngress) frameKey {
	return frameKey{binary.BigEndian.Uint32(p.data[8:]), binary.BigEndian.Uint32(p.data[4:])}
}

type ingressFrame struct {
	key                    frameKey
	packets                []videoUDPIngress
	media, started, closed bool
}
type videoQueue struct {
	prompt *promptVideo
	// Only the serialized access unit writer owns this reusable timer.
	pictureTimer *time.Timer
	depth        atomic.Int64
	mu           sync.Mutex
	ready        chan struct{}
	frames       []*ingressFrame
	count, limit int
	discard      *frameKey
	inFlight     *frameKey
}

func newVideoQueue(limit int) *videoQueue {
	return &videoQueue{limit: limit, ready: make(chan struct{}, 1)}
}
func (q *videoQueue) signal() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// No worker or second queue. Stop waiting on any new datagram (including
// the beginning of an IDR) and restore the reader's notification. Never
// take the queue lock while the reorder buffer serializes a picture.
func (q *videoQueue) waitForPicture(done <-chan struct{}, delay time.Duration) bool {
	if delay <= 0 {
		return true
	}
	if q.pictureTimer == nil {
		q.pictureTimer = time.NewTimer(delay)
	} else {
		q.pictureTimer.Reset(delay)
	}
	defer q.pictureTimer.Stop()
	select {
	case <-done:
		return false
	case <-q.ready:
		q.signal()
	case <-q.pictureTimer.C:
	}
	return true
}

func (q *videoQueue) remove(i int) {
	q.count -= len(q.frames[i].packets)
	q.depth.Store(int64(q.count))
	copy(q.frames[i:], q.frames[i+1:])
	q.frames[len(q.frames)-1] = nil
	q.frames = q.frames[:len(q.frames)-1]
}
func (q *videoQueue) push(p videoUDPIngress, group bool) (dropped bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	media := isLikelyRTPPacket(p.data)
	var key frameKey
	end := !media || !group || p.data[1]&128 != 0
	if media {
		key = keyFor(p)
		if q.prompt != nil {
			q.observePrompt(p, key, group)
		}
		if q.discard != nil {
			same := *q.discard == key
			if !same || end {
				q.discard = nil
			}
			if same {
				return false
			}
		}
	}
	var tail *ingressFrame
	if media && group {
		// Out-of-band control datagrams must not split a single access unit.
		for i := len(q.frames) - 1; i >= 0; i-- {
			f := q.frames[i]
			if !f.media {
				continue
			}
			if !f.closed && f.key == key {
				tail = f
			}
			break
		}
	}
	if q.count >= q.limit {
		victim := -1
		for i, f := range q.frames {
			if f.media && !f.started && f != tail {
				victim = i
				break
			}
		}
		if victim >= 0 {
			if evicted := q.frames[victim]; !evicted.closed && !media {
				q.discard = &evicted.key
			}
			q.remove(victim)
			dropped = true
		} else if tail != nil && tail.started && q.count < 2*q.limit {
			// Allow one large in-flight IDR to finish within a hard memory bound.
		} else {
			if tail != nil {
				for i, f := range q.frames {
					if f == tail {
						q.remove(i)
						break
					}
				}
			}
			if media && !end {
				q.discard = &key
			}
			return media
		}
	}
	if tail == nil {
		tail = &ingressFrame{key: key, media: media, started: media && group && q.inFlight != nil && key == *q.inFlight}
		q.frames = append(q.frames, tail)
		if !media && q.prompt != nil {
			// Do not schedule ICE/RTCP on the prompt's presentation clock.
			i := 0
			for i < len(q.frames)-1 && !q.frames[i].media {
				i++
			}
			copy(q.frames[i+1:], q.frames[i:len(q.frames)-1])
			q.frames[i] = tail
		}
	}
	tail.packets = append(tail.packets, p)
	tail.closed = end
	q.count++
	q.depth.Store(int64(q.count))
	q.signal()
	return
}
func (q *videoQueue) pop(late func(time.Time) bool) (videoUDPIngress, bool, int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	dropped := 0
	for len(q.frames) > 0 {
		f := q.frames[0]
		p := f.packets[0]
		// A deliberately paced file can be over 750 ms old by design. Its
		// original arrival still belongs in ingress metrics.
		pacedPrompt := q.prompt != nil && (q.prompt.auto == nil || q.prompt.auto.pacing)
		if f.media && !f.started && !pacedPrompt && late(p.arrived) {
			if !f.closed {
				q.discard = &f.key
			}
			q.remove(0)
			dropped++
			continue
		}
		if f.media && !f.started && q.prompt != nil && !q.promptReady(f.key, time.Now()) {
			return videoUDPIngress{}, false, dropped
		}
		f.started = true
		f.packets[0] = videoUDPIngress{}
		f.packets = f.packets[1:]
		q.count--
		q.depth.Store(int64(q.count))
		if len(f.packets) == 0 {
			if f.media {
				q.inFlight = nil
				if !f.closed {
					q.inFlight = &f.key
				}
			}
			q.remove(0)
		}
		if q.count > 0 {
			q.signal()
		} else {
			// The producer can wake us again between receiving ready and
			// taking mu. At depth zero only that stale wake can remain. Never
			// drain the channel outside the lock or consume a new IDR signal.
			select {
			case <-q.ready:
			default:
			}
		}
		return p, true, dropped
	}
	return videoUDPIngress{}, false, dropped
}
