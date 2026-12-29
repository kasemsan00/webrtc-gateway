package session

import (
	"encoding/binary"
	"time"
)

// Count raw ingress before filtering. A late RTX copy can arrive after a
// complete IDR and masquerade as the start of a second, incomplete picture.
// Direct cameras never wait here. Only a paired queue uses FU-A assembly.
type queueIDRReader struct {
	rtpByteReader
	sess                   *Session
	chain                  *queueFU
	lastPLI                time.Time
	first                  time.Time
	history                k2VideoHistory
	camera                 cameraClock
	view                   *queueTrace
	startupEnded           bool
	expiredSSRC, expiredTS uint32
	ignoreTail             bool
}

const (
	maxQueueFragments = 192
	// A paced keyframe can span several bursts, especially on a
	// high-motion camera. Limit inactivity separately from total age.
	queueFragmentIdle = 150 * time.Millisecond
	queueFragmentAge  = 300 * time.Millisecond
)

type queueFU struct {
	view                  *queueTrace
	started, lastProgress time.Time
	ssrc, ts              uint32
	first, last           uint16
	start, end            bool
	packets               map[uint16][]byte
	reading               bool
	outOfOrder            bool
	previous              uint16
}

func (c *queueFU) expired(now time.Time) bool {
	return now.Sub(c.started) > queueFragmentAge || now.Sub(c.lastProgress) > queueFragmentIdle
}

func (r *queueIDRReader) clearChain() {
	if c := r.chain; c != nil {
		if c.view != nil && c.view.peerView != nil {
			c.view.peerView.assemblingUntil.Store(0)
		}
		r.chain = nil
	}
}

// Check the RTP envelope without allocating extension objects. The
// ordinary forwarder still owns full parsing and codec validation.
func validCameraPacket(b []byte) bool {
	off := rtpHeaderLen(b)
	if off < 0 || off >= len(b) || (b[1] >= 192 && b[1] <= 223) {
		return false
	}
	if b[0]&0x20 != 0 {
		n := int(b[len(b)-1])
		return n > 0 && off+n < len(b)
	}
	return true
}

// Keep the original two-second guard for unpaired media. A confirmed
// live pair may still receive copies later (also on a legacy AVP path).
// Filter on the original RTP identity before the SIP sequence is assigned.
// K2 sessions already have a long-running guard in the primary forwarder.
func (r *queueIDRReader) duplicate(view *queueTrace, b []byte, now time.Time) bool {
	if r.view != view {
		r.view, r.history, r.first, r.startupEnded = view, k2VideoHistory{}, now, false
		r.ignoreTail = false
	}
	if view == nil || len(b) < 13 {
		return false
	}
	if !r.startupEnded && now.Sub(r.first) > 2*time.Second {
		r.startupEnded = true
	}
	if r.startupEnded && (!livePictureView(view) || r.sess.k2VideoRecovery.Load()) {
		if r.history.recent != nil {
			r.history = k2VideoHistory{}
		}
		return false
	}
	id := videoPacketID{ssrc: binary.BigEndian.Uint32(b[8:]), timestamp: binary.BigEndian.Uint32(b[4:]),
		seq: binary.BigEndian.Uint16(b[2:]), pt: b[1] & 0x7f, present: true}
	if !r.history.seen(id) {
		return false
	}
	if r.startupEnded && view.leg != nil && r.sess.PathEnabled() {
		view.leg.lateCopies.Add(1)
	}
	if q := view.peerView; q != nil && q.monitor && q.answer.Load() != 0 && q.delivered.Load() == 0 {
		q.duplicates.Add(1)
	}
	return true
}

// Late, non-marker SPS/PPS are safe to cache ahead of a pending slice.
// Never treat an unrelated slice or a malformed STAP as a parameter set.
func onlyParameterSets(p []byte) bool {
	if len(p) < 2 {
		return false
	}
	switch p[0] & 31 {
	case 7, 8:
		return true
	case 24:
		p = p[1:]
		any := false
		for len(p) > 2 {
			n := int(binary.BigEndian.Uint16(p))
			p = p[2:]
			if n < 2 || n > len(p) || (p[0]&31 != 7 && p[0]&31 != 8) {
				return false
			}
			any = true
			p = p[n:]
		}
		return any && len(p) == 0
	}
	return false
}

func (r *queueIDRReader) abandon() {
	if r.chain == nil {
		return
	}
	view := r.chain.view
	r.clearChain()
	if r.sess.queueVideo.Load() != view || view.peerView.delivered.Load() != 0 || r.sess.GetState() != StateActive {
		return
	}
	view.peerView.dropped.Add(1)
	if time.Since(r.lastPLI) > time.Second {
		r.lastPLI = time.Now()
		r.sess.SendBrowserPLIImmediate("incomplete_queue_idr")
	}
}

func (r *queueIDRReader) Read(b []byte) (int, error) {
	for {
		if c := r.chain; c != nil && c.reading {
			if r.sess.queueVideo.Load() != c.view {
				r.clearChain()
				continue
			}
			n := copy(b, c.packets[c.first])
			if c.first == c.last {
				r.clearChain()
			} else {
				c.first++
			}
			return n, nil
		}
		n, err := r.rtpByteReader.Read(b)
		if err != nil {
			r.clearChain()
			return n, err
		}
		view := r.sess.queueVideo.Load()
		now := time.Now()
		if n >= 13 && n <= len(b) && validCameraPacket(b[:n]) {
			r.sess.noteBrowserIngress(true, b[:n], now)
			if r.duplicate(view, b[:n], now) {
				continue
			}
			r.camera.track(view, b[:n], now, r.sess.PathEnabled())
		} else {
			return n, nil
		}
		if view == nil || view.peerView == nil || view.peerView.answer.Load() == 0 || view.peerView.delivered.Load() != 0 {
			r.clearChain()
			return n, nil
		}
		if now.UnixMilli()-view.peerView.answer.Load() > 2000 || n < 15 || n > len(b) || n > 2048 {
			r.abandon()
			return n, nil
		}
		payload := rtpPayload(b[:n])
		if c := r.chain; c != nil && c.expired(now) {
			r.ignoreTail, r.expiredSSRC, r.expiredTS = c.view == view, c.ssrc, c.ts
			if c.view == view && view.peerView.monitor {
				view.peerView.assemblyTimeouts.Add(1)
			}
			r.abandon()
		}
		if c := r.chain; c != nil && c.view == view &&
			b[1]&128 == 0 && c.ssrc == binary.BigEndian.Uint32(b[8:]) && c.ts == binary.BigEndian.Uint32(b[4:]) &&
			int16(binary.BigEndian.Uint16(b[2:])-c.previous) < 0 && onlyParameterSets(payload) {
			c.outOfOrder = true
			return n, nil
		}
		if len(payload) < 3 || payload[0]&31 != 28 || payload[1]&31 != 5 || r.sess.IsNonH264Video() {
			r.abandon()
			return n, nil
		}
		seq := binary.BigEndian.Uint16(b[2:])
		ts, ssrc := binary.BigEndian.Uint32(b[4:]), binary.BigEndian.Uint32(b[8:])
		// An expired FU's tail cannot form another IDR. Discard only its
		// continuations and count one timeout, even on the end fragment.
		if r.ignoreTail {
			if ts == r.expiredTS && ssrc == r.expiredSSRC && payload[1]&128 == 0 {
				continue
			}
			r.ignoreTail = false
		}
		if c := r.chain; c != nil && (view != c.view || ts != c.ts || ssrc != c.ssrc ||
			(c.start && payload[1]&128 != 0 && seq != c.first)) {
			r.abandon()
		}
		if r.chain == nil {
			r.chain = &queueFU{view: view, started: now, ssrc: ssrc, ts: ts, packets: make(map[uint16][]byte, 8)}
			view.peerView.assemblingUntil.Store(now.Add(queueFragmentAge).UnixMilli())
		}
		c := r.chain
		if _, dup := c.packets[seq]; dup {
			continue
		}
		if len(c.packets) > 0 && seq != c.previous+1 {
			c.outOfOrder = true
		}
		c.previous = seq
		if len(c.packets) >= maxQueueFragments || payload[1]&0xc0 == 0xc0 || (payload[1]&64 == 0 && b[1]&128 != 0) {
			r.abandon()
			continue
		}
		if payload[1]&128 != 0 {
			c.start, c.first = true, seq
		}
		if payload[1]&64 != 0 {
			c.end, c.last = true, seq
		}
		c.packets[seq] = append([]byte(nil), b[:n]...)
		c.lastProgress = now
		if !c.start || !c.end {
			continue
		}
		size := int(uint16(c.last-c.first)) + 1
		if size > maxQueueFragments || len(c.packets) > size {
			r.abandon()
			continue
		}
		if len(c.packets) != size {
			continue
		}
		complete := true
		for i := 0; i < size; i++ {
			if c.packets[c.first+uint16(i)] == nil {
				complete = false
				break
			}
		}
		if !complete {
			r.abandon()
			continue
		}
		if c.packets[c.last][1]&128 != 0 && !r.sess.alignFirstPicture(view, now) {
			r.clearChain()
			continue
		}
		c.reading = true
		// Single video reader. This is arrival span, not a playout delay.
		if q := view.peerView; q.monitor && now.Sub(c.started).Milliseconds() > int64(q.assemblyPeak.Load()) {
			q.assemblyPeak.Store(uint32(now.Sub(c.started).Milliseconds()))
		}
		if c.outOfOrder && view.peerView.monitor {
			view.peerView.reordered.Add(1)
		}
	}
}
