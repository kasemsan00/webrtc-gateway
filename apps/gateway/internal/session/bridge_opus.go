package session

import (
	"hash/maphash"
	"sync/atomic"
	"time"
)

// A bridged PBX can preserve the waiting music's SSRC, sequence and
// timestamp while forwarding live Opus. Correlate the incoming payload
// with an actual successful SIP write on the paired agent leg. Store no
// audio. This short-lived window is never used to choose or route a peer.
type bridgeOpus struct {
	seed   maphash.Seed
	until  time.Time
	direct bool
	pos    atomic.Uint32
	recent [16]atomic.Pointer[opusStamp]
}

type opusStamp struct {
	hash uint64
	sent int64
}

// Both times belong to the Gateway clock. Sent is the first successful
// primary Opus write from the paired sender after accept, not audible sound.
type AudioSource struct {
	Read int64 `json:"readMs"`
	Sent int64 `json:"sentMs"`
}
type AudioMatch struct {
	Sent     int64 `json:"sentMs"`
	Returned int64 `json:"returnedMs"`
}

func (s *Session) notePairedAudio(raw []byte) {
	s.notePairedAudioFrom(raw, time.Time{})
}

func (s *Session) notePairedAudioFrom(raw []byte, read time.Time) {
	view := s.queueVideo.Load()
	if view == nil {
		return
	}
	q := view
	if view.peerView != nil {
		q = view.peerView
	}
	m := q.opus.Load()
	if m == nil || m.direct != (q == view) {
		return
	}
	now := time.Now()
	if now.After(m.until) {
		q.opus.CompareAndSwap(m, nil)
		return
	}
	// The outgoing primary Opus writer removes extensions and CSRCs.
	if len(raw) < 48 || len(raw) > 1512 || raw[0] != 128 || raw[1]&127 == 101 {
		return
	}
	leg := q.leg
	accepted := q.answer.Load()
	if m.direct {
		leg = q.matched.Load()
		accepted = q.directAccepted.Load()
	}
	if leg != nil && leg.audioSource.Load() == nil && !read.IsZero() && read.UnixMilli() >= accepted && !read.After(now) {
		leg.audioSource.CompareAndSwap(nil, &AudioSource{Read: read.UnixMilli(), Sent: now.UnixMilli()})
	}
	if value := maphash.Bytes(m.seed, raw[12:]); value != 0 {
		// A single atomic publication prevents a concurrent wrap from
		// pairing a signature with the timestamp of a different packet.
		m.recent[m.pos.Add(1)%uint32(len(m.recent))].Store(&opusStamp{hash: value, sent: now.UnixMilli()})
	}
}

// Only an unambiguous signature in the short window has a transit time.
// Repeated content still proves an existing bridge as in previous builds.
func (m *bridgeOpus) find(payload []byte) (int64, bool) {
	sig := maphash.Bytes(m.seed, payload)
	if sig == 0 {
		return 0, false
	}
	var sent int64
	for j := range m.recent {
		if v := m.recent[j].Load(); v != nil && v.hash == sig {
			if sent != 0 {
				return 0, true
			}
			sent = v.sent
		}
	}
	return sent, sent != 0
}

// Called before the prompt buffer. True permits a passthrough switch only for
// a positive match. The caller must exclude translation, gain and non-Opus.
func (s *Session) ObserveLiveOpus(payload []byte, at time.Time) bool {
	view := s.queueVideo.Load()
	if view == nil {
		return false
	}
	q := view
	if q.peerView != nil {
		q = q.peerView
	}
	if q.evidence.Load() == flowDirect {
		if view.leg != nil && view.leg.firstAudio.Load() == 0 && view.leg.ok.Load() > 0 && at.UnixMilli() >= view.leg.ok.Load() {
			view.leg.firstAudio.CompareAndSwap(0, at.UnixMilli())
		}
		if q == view {
			return false
		}
	} else if q != view {
		return false
	}
	m := q.opus.Load()
	if m == nil || m.direct != (q != view) {
		return false
	}
	if at.After(m.until) {
		q.opus.CompareAndSwap(m, nil)
		return false
	}
	accepted := q.answer.Load()
	if m.direct {
		accepted = q.directAccepted.Load()
	}
	if len(payload) < 36 || len(payload) > 1500 || at.UnixMilli() < accepted {
		return false
	}
	if sent, ok := m.find(payload); ok {
		if !q.opus.CompareAndSwap(m, nil) {
			return false
		}
		if view.leg != nil && sent >= accepted && sent <= at.UnixMilli() {
			view.leg.audioMatch.Store(&AudioMatch{Sent: sent, Returned: at.UnixMilli()})
		}
		if m.direct {
			return false
		}
		q.liveOpus.Store(true)
		q.cameraCue(cueAudio)
		if q.leg != nil {
			q.leg.firstAudio.CompareAndSwap(0, at.UnixMilli())
		}
		// This exact Opus packet traversed the paired SIP bridge. If an
		// IDR already left the camera but no video has returned, the first
		// refresh need not wait for a delta frame or a silent video timeout.
		// Audio alone never opens the video gate or changes its counters.
		if first := q.firstCameraIDR.Load(); q.camera && first != 0 &&
			at.UnixMilli()-first >= queueOpusRefreshMinAge.Milliseconds() &&
			q.requests.Load() == 0 && q.agent.Load() == 0 && q.delivered.Load() == 0 {
			q.audioBridge.Store(true)
			q.wakeCamera()
		}
		return q.paceAgent.Load()
	}
	return false
}

// This timestamp is the local write to WebRTC. The remote party's actual
// time to hearing a tone must be measured at the receiving client.
func (s *Session) NoteLiveAudioWritten() {
	v := s.queueVideo.Load()
	if v != nil && v.leg != nil && v.leg.audioWrite.Load() == 0 && v.leg.firstAudio.Load() != 0 {
		v.leg.audioWrite.CompareAndSwap(0, time.Now().UnixMilli())
	}
}
