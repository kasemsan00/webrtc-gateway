package session

import (
	"bytes"
	"hash/maphash"
	"sync"
	"time"
)

// A relay can switch to a new timeline on the PPS or first slice, losing
// the camera SPS. A prompt SPS is never a valid substitute. Correlate a
// complete IDR already written to SIP by this exact paired camera. Do not
// assume that SSRC, sequence or timestamp survive the bridge.
const (
	queueIDRProofTTL = 2 * time.Second
	queueSetLimit    = 1024
)

type queueIDRProof struct {
	seed      maphash.Seed
	until     time.Time
	mu        sync.Mutex
	timestamp uint32
	active    bool
	current   cameraPicture
	recent    [2]cameraPicture
}

type cameraPicture struct {
	sps, pps    []byte
	fingerprint uint64
	size        int
	invalid     bool
}

// Retain only the two small NAL headers and a per-call, order-sensitive
// fingerprint of every IDR fragment. No compressed picture or RTP header.
func (p *cameraPicture) add(seed maphash.Seed, payload []byte) {
	if len(payload) < 2 || p.invalid {
		p.invalid = true
		return
	}
	switch payload[0] & 31 {
	case 7, 8:
		dst := &p.sps
		if payload[0]&31 == 8 {
			dst = &p.pps
		}
		if *dst != nil || len(payload) > queueSetLimit || p.size != 0 {
			p.invalid = true
			return
		}
		*dst = bytes.Clone(payload)
		return
	case 6, 9, 12:
		return
	case 28:
		if payload[1]&31 != 5 || len(payload) < 3 {
			p.invalid = true
			return
		}
	case 5:
	default:
		// Aggregation, mixed slices and unfamiliar packetizations use the
		// ordinary gate and recovery PLI. Never guess a missing configuration.
		p.invalid = true
		return
	}
	p.fingerprint = maphash.Comparable(seed, [2]uint64{p.fingerprint, maphash.Bytes(seed, payload)})
	p.size += len(payload)
}

func (s *Session) noteCameraParameterProof(payload []byte, ts uint32, marker bool, now time.Time) {
	view := s.queueVideo.Load()
	if view == nil || view.peerView == nil {
		return
	}
	q := view.peerView
	m := q.idrProof.Load()
	if m == nil {
		return
	}
	if now.After(m.until) || q.delivered.Load() != 0 {
		q.idrProof.CompareAndSwap(m, nil)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.active || ts != m.timestamp {
		m.active = true
		m.timestamp = ts
		m.current = cameraPicture{}
	}
	m.current.add(m.seed, payload)
	if !marker {
		return
	}
	p := m.current
	m.active = false
	m.current = cameraPicture{}
	if !p.invalid && p.size >= 128 && p.sps != nil && p.pps != nil {
		m.recent[1] = m.recent[0]
		m.recent[0] = p
	}
}

// RestoreQueueIDRParameters runs once per incomplete IDR, before the switch
// gate reserves an AU or assigns any outgoing sequence numbers. Matching is
// optional: a missed proof simply waits for the next self-contained IDR.
func (s *Session) RestoreQueueIDRParameters(au *NormalizedH264AccessUnit, now time.Time) {
	if au == nil || !au.IsIDR || au.ParameterSetsReady || len(au.Packets) == 0 {
		return
	}
	q := s.flow()
	if q == nil || q.agent.Load() == 0 || q.delivered.Load() != 0 {
		return
	}
	m := q.idrProof.Load()
	if m == nil || now.After(m.until) || now.UnixMilli() < q.agent.Load() {
		return
	}
	var in cameraPicture
	for _, pkt := range au.Packets {
		if pkt == nil {
			return
		}
		in.add(m.seed, pkt.Payload)
		if in.invalid {
			return
		}
	}
	if in.size < 128 {
		return
	}
	m.mu.Lock()
	recent := m.recent
	m.mu.Unlock()
	for _, p := range recent {
		if p.size != in.size || p.fingerprint != in.fingerprint {
			continue
		}
		if (in.sps != nil && !bytes.Equal(in.sps, p.sps)) || (in.pps != nil && !bytes.Equal(in.pps, p.pps)) {
			return
		}
		s.mu.Lock()
		if !s.SwitchVideoGateActive || s.SwitchVideoGateGeneration != au.Generation || s.flow() != q || q.idrProof.Load() != m ||
			(len(s.SIPCachedSPS) > 0 && !bytes.Equal(s.SIPCachedSPS, p.sps)) ||
			(len(s.SIPCachedPPS) > 0 && !bytes.Equal(s.SIPCachedPPS, p.pps)) {
			s.mu.Unlock()
			return
		}
		s.SIPCachedSPS, s.SIPCachedPPS = bytes.Clone(p.sps), bytes.Clone(p.pps)
		s.sipSPSPPSFromRTP = true
		seed := s.h264AUParameterSetSeeder
		s.mu.Unlock()
		if seed != nil {
			seed(p.sps, p.pps)
		}
		au.Packets, au.InjectedParameterSets = prefixParameterSets(au.Packets, p.sps, p.pps, false, false, true)
		au.ParameterSetsReady = true
		q.restoredSets.Store(true)
		return
	}
}
