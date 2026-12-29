package session

import (
	"encoding/binary"
	"sync/atomic"
	"time"
)

// A fast camera can finish its first IDR just before the queue begins
// relaying packets. Synchronize only that completed, already-assembled FU-A
// with evidence from the other SIP leg. No timer ever closes a partial NAL.
const queueFirstBudget = 48 * time.Millisecond

type firstPictureCue struct {
	done   <-chan struct{}
	ready  chan struct{}
	reason atomic.Uint32
	used   atomic.Bool
	result atomic.Pointer[FirstPictureSync]
}

const (
	cueAudio uint32 = iota + 1
	cueVideo
)

type FirstPictureSync struct {
	Wait   uint32 `json:"waitMs"`
	Reason string `json:"reason"`
}

func (q *queueTrace) cameraCue(why uint32) {
	if c := q.cue.Load(); c != nil && c.reason.CompareAndSwap(0, why) {
		close(c.ready)
	}
}

// After a uniquely paired queue answer, keep the first SPS with its
// adjacent PPS. The old one-packet marker hold otherwise sends the SPS
// before the camera data is ready, while the PBX still plays the prompt.
// This does not repacketize, synthesize or duplicate either header.
func (s *Session) keepCameraHeaders(prev, next heldUplinkVideo) bool {
	if prev.marker || prev.prefix != nil || prev.rtpTS != next.rtpTS || next.marker || prev.conn != next.conn ||
		len(prev.data) < 14 || len(next.data) < 14 || len(prev.data) > queueSetLimit+12 || len(next.data) > queueSetLimit+12 ||
		prev.data[0] != 0x80 || next.data[0] != 0x80 || prev.data[12]&31 != 7 || next.data[12]&31 != 8 ||
		prev.data[1]&127 != next.data[1]&127 || binary.BigEndian.Uint16(prev.data[2:])+1 != binary.BigEndian.Uint16(next.data[2:]) ||
		binary.BigEndian.Uint32(prev.data[8:]) != binary.BigEndian.Uint32(next.data[8:]) ||
		prev.addr.Port != next.addr.Port || !prev.addr.IP.Equal(next.addr.IP) || prev.addr.Zone != next.addr.Zone {
		return false
	}
	view := s.queueVideo.Load()
	if view == nil || view.peerView == nil {
		return false
	}
	q := view.peerView
	c := q.cue.Load()
	return c != nil && !c.used.Load() && q.firstCameraIDR.Load() == 0 && q.agent.Load() == 0 &&
		q.delivered.Load() == 0
}

func (s *Session) alignFirstPicture(view *queueTrace, now time.Time) bool {
	q := view.peerView
	c := q.cue.Load()
	if c == nil || q.agent.Load() != 0 || q.firstCameraIDR.Load() != 0 || q.delivered.Load() != 0 || q.requests.Load() != 0 ||
		!c.used.CompareAndSwap(false, true) {
		return true
	}
	// Never push this wait past the ordinary PLI fallback.
	wait := min(queueFirstBudget, time.UnixMilli(q.answer.Load()).Add(queueCameraFallback).Sub(now))
	if wait <= 0 {
		return true
	}
	reason := "deadline"
	if c.reason.Load() == 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-c.ready:
		case <-c.done:
			return false
		case <-s.Done():
			return false
		case <-timer.C:
		}
	}
	// If a match and teardown arrived together, teardown wins.
	select {
	case <-c.done:
		return false
	case <-s.Done():
		return false
	default:
	}
	switch c.reason.Load() {
	case cueAudio:
		reason = "matched-opus"
	case cueVideo:
		reason = "video"
	}
	if q.monitor {
		c.result.Store(&FirstPictureSync{Wait: uint32(max(0, time.Since(now).Round(time.Millisecond).Milliseconds())), Reason: reason})
	}
	return s.queueVideo.Load() == view && s.GetState() == StateActive
}
