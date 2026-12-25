package session

import (
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

// Per stream, under the history lock. A repair consumes both media credit
// and paced credit. Both limits apply independently.
const repairBurst = 6000
const maxNACKPairs = 16

type repairBudget struct {
	policy       *bandwidthStore
	pacing       *videoPacing
	last         time.Time
	paced, media float64
	limited      uint64
}
type packetRetry struct {
	stored, last time.Time
	key          bool
	requested    bool
	attempts     uint8
}

func (b *repairBudget) record(size int, now time.Time) packetRetry {
	p := b.policy.load()
	burst := float64(p.Burst)
	if b.last.IsZero() {
		b.last = now
		b.paced = burst
		b.media = burst
	}
	b.media = min(burst, b.media+float64(size*p.RepairPercent)/100)
	return packetRetry{stored: now}
}
func (b *repairBudget) allow(r *packetRetry, size int, now time.Time) bool {
	p := b.policy.load()
	rate := p.RepairKbps * 1000
	burst := float64(p.Burst)
	reserve := 0.0
	if p.AdaptiveRTX && b.pacing != nil && now.UnixNano() < b.pacing.expires.Load() {
		if pace := int(b.pacing.rate.Load()); pace > 0 {
			rate = min(rate, max(16000, pace*p.RepairPercent/100))
			// Bound immediate repairs to roughly two packets on slow paths.
			burst = min(burst, max(2700, float64(pace)/200))
			if !r.key {
				reserve = min(1300, float64(p.Burst)/3)
			}
		}
	}
	b.media = min(b.media, float64(p.Burst))
	if now.After(b.last) {
		b.paced = min(burst, b.paced+now.Sub(b.last).Seconds()*float64(rate)/8)
		b.last = now
	}
	b.paced = min(b.paced, burst)
	cost := float64(size + 2) // include RTX original sequence number
	if now.Before(r.stored) || now.Sub(r.stored) > time.Duration(p.AgeMS)*time.Millisecond || int(r.attempts) >= p.Retries ||
		(r.attempts > 0 && now.Sub(r.last) < time.Duration(p.RetryMS)*time.Millisecond) || cost+reserve > b.paced || cost+reserve > b.media {
		b.limited++
		return false
	}
	b.media -= cost
	b.paced -= cost
	r.attempts++
	r.last = now
	return true
}

func importantH264(raw []byte) bool {
	var h rtp.Header
	n, err := h.Unmarshal(raw)
	if err != nil || len(raw) <= n {
		return false
	}
	typ := raw[n] & 31
	if typ == 28 && len(raw) > n+1 {
		typ = raw[n+1] & 31
	}
	return typ == 5 || typ == 7 || typ == 8 || typ == 24
}

const videoRTPHistorySize = 1024

func (s *Session) initVideoRTPHistory() {
	s.VideoRTPHistorySize = videoRTPHistorySize
	s.VideoRTPHistoryPackets = make([][]byte, videoRTPHistorySize)
	s.VideoRTPHistorySeq = make([]uint16, videoRTPHistorySize)
}

// CacheVideoRTPPacket stores a copy of the RTP packet for NACK-based retransmission.
func (s *Session) CacheVideoRTPPacket(seq uint16, data []byte) {
	if len(data) == 0 || s.VideoRTPHistorySize == 0 {
		return
	}

	index := int(seq % uint16(s.VideoRTPHistorySize))

	s.videoRTPHistoryMu.Lock()
	if cap(s.VideoRTPHistoryPackets[index]) < len(data) {
		s.VideoRTPHistoryPackets[index] = make([]byte, len(data))
	} else {
		s.VideoRTPHistoryPackets[index] = s.VideoRTPHistoryPackets[index][:len(data)]
	}
	copy(s.VideoRTPHistoryPackets[index], data)
	s.VideoRTPHistorySeq[index] = seq
	if len(s.videoRetries) != s.VideoRTPHistorySize {
		s.videoRetries = make([]packetRetry, s.VideoRTPHistorySize)
	}
	s.videoRepair.policy = s.bandwidth
	s.videoRepair.pacing = &s.pacing
	s.videoRetries[index] = s.videoRepair.record(len(data), time.Now())
	s.videoRetries[index].key = importantH264(data)
	s.videoOriginalBytes += uint64(len(data))
	s.videoRTPHistoryMu.Unlock()
}

// A suppressed packet is a cache hit. Never request it again upstream.
func (s *Session) reserveRepair(seq uint16, now time.Time) (packet []byte, miss bool) {
	s.videoRTPHistoryMu.Lock()
	defer s.videoRTPHistoryMu.Unlock()
	if len(s.videoRetries) == 0 {
		return nil, true
	}
	i := int(seq) % len(s.videoRetries)
	data := s.VideoRTPHistoryPackets[i]
	if s.VideoRTPHistorySeq[i] != seq || len(data) == 0 {
		return nil, true
	}
	if !s.videoRetries[i].requested && !now.Before(s.videoRetries[i].stored) && now.Sub(s.videoRetries[i].stored) <= 500*time.Millisecond {
		s.videoRetries[i].requested = true
		s.videoNACKBytes += uint64(len(data))
	}
	if !s.videoRepair.allow(&s.videoRetries[i], len(data), now) {
		return nil, false
	}
	return append([]byte(nil), data...), false
}

func (s *Session) RetransmitVideoNACK(nacks []rtcp.NackPair) (int, int) {
	sent, misses := s.repairVideo(nacks, time.Now())
	return sent, len(misses)
}

func (s *Session) repairVideo(nacks []rtcp.NackPair, now time.Time) (sent int, misses []uint16) {
	if !s.HasVideoTrack() {
		return
	}
	defer s.reactToBurst(now)
	for _, pair := range nacks[:min(len(nacks), maxNACKPairs)] {
		for _, seq := range pair.PacketList() {
			data, miss := s.reserveRepair(seq, now)
			if miss {
				misses = append(misses, seq)
			}
			if data != nil {
				if _, err := s.WriteVideoRetransmitToWebRTC(data); err == nil {
					if pace := int(s.pacing.rate.Load()); pace > 0 && now.UnixNano() < s.pacing.expires.Load() {
						s.pacing.reserve(time.Now(), len(data), pace)
					}
					s.pacing.repairs.Add(1)
					sent++
				}
			}
		}
	}
	return
}
