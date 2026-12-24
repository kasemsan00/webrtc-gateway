package session

import (
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"sync/atomic"
	"time"
)

type frameGaps struct {
	last  atomic.Int64
	count atomic.Uint64
}

func (g *frameGaps) mark(ns int64) {
	if prev := g.last.Swap(ns); prev > 0 && ns-prev > int64(250*time.Millisecond) {
		g.count.Add(1)
	}
}

type VideoTotals struct {
	Frames  uint64 `json:"frames"`
	Bytes   uint64 `json:"bytes"`
	Packets uint64 `json:"packets"`
	Lost    uint64 `json:"lost"`
	Gaps    uint64 `json:"gaps"`
	RR      bool   `json:"rr"`
}

// Packet counts across checkpoints can differ after reassembly, injection
// or gating. A successful write does not confirm remote delivery.
type videoCheckpoint struct {
	packets, frames atomic.Uint64
	gaps            frameGaps
}

func (c *videoCheckpoint) record(marker bool) {
	c.packets.Add(1)
	if marker {
		c.frames.Add(1)
		c.gaps.mark(time.Now().UnixNano())
	}
}

type VideoPoint struct {
	Packets      uint64 `json:"packets"`
	Frames       uint64 `json:"frames"`
	Gaps         uint64 `json:"gaps"`
	LastMarkerMs int64  `json:"lastMarkerMs"`
}

func point(packets, frames uint64, g *frameGaps) VideoPoint {
	return VideoPoint{packets, frames, g.count.Load(), g.last.Load() / int64(time.Millisecond)}
}

type VideoPath struct {
	Read        VideoPoint `json:"read"`
	Written     VideoPoint `json:"written"`
	WriteErrors uint64     `json:"writeErrors"`
}
type VideoQuality struct {
	Insights     VideoInsights `json:"insights"`
	Downlink     VideoPath     `json:"downlink"`
	Uplink       VideoPath     `json:"uplink"`
	In           VideoTotals   `json:"in"`
	Out          VideoTotals   `json:"out"`
	BadRTP       uint64        `json:"badRtp"`
	BadRTCP      uint64        `json:"badRtcp"`
	UnexpectedPT uint64        `json:"unexpectedPt"`
}

func (s *Session) VideoQualityCounters() VideoQuality {
	m := &s.liveMedia
	return VideoQuality{
		Insights: s.videoInsightsSnapshot(),
		Downlink: VideoPath{
			Read:        point(m.sipRead.packets.Load(), m.sipRead.frames.Load(), &m.sipRead.gaps),
			Written:     point(m.videoInPackets.Load(), m.videoInFrames.Load(), &m.inGaps),
			WriteErrors: m.webWriteErrors.Load(),
		},
		Uplink: VideoPath{
			Read:        point(m.videoOutPackets.Load(), m.videoOutFrames.Load(), &m.outGaps),
			Written:     point(m.sipWritten.packets.Load(), m.sipWritten.frames.Load(), &m.sipWritten.gaps),
			WriteErrors: m.sipWriteErrors.Load(),
		},
		In:     VideoTotals{m.videoInFrames.Load(), m.videoInBytes.Load(), m.videoInPackets.Load(), m.videoInLost.Load(), m.inGaps.count.Load(), m.videoInRRSeen.Load()},
		Out:    VideoTotals{m.videoOutFrames.Load(), m.videoOutBytes.Load(), m.videoOutPackets.Load(), m.videoOutLost.Load(), m.outGaps.count.Load(), m.videoOutRRSeen.Load()},
		BadRTP: m.badRTP.Load(), BadRTCP: m.badRTCP.Load(), UnexpectedPT: m.unexpectedPT.Load(),
	}
}

// Validate before learning a symmetric endpoint. The peer's SDP receive PT
// can differ from its transmit PT, so diagnose mismatches without blocking legacy calls.
func ValidVideoRTP(data []byte) bool {
	if len(data) < 13 || data[0]>>6 != 2 || (data[1] >= 192 && data[1] <= 223) {
		return false
	}
	var h rtp.Header
	n, err := h.Unmarshal(data)
	if err != nil || n >= len(data) {
		return false
	}
	if h.Padding {
		pad := int(data[len(data)-1])
		if pad == 0 || n+pad >= len(data) {
			return false
		}
	}
	return true
}
func ValidVideoRTCP(data []byte) bool {
	if len(data) < 8 {
		return false
	}
	for rest := data; len(rest) > 0; {
		if len(rest) < 4 || rest[0]>>6 != 2 || rest[1] < 192 || rest[1] > 223 {
			return false
		}
		n := (int(rest[2])*256 + int(rest[3]) + 1) * 4
		if n > len(rest) {
			return false
		}
		if rest[0]&32 != 0 && (n != len(rest) || rest[n-1] == 0 || int(rest[n-1]) > n-4) {
			return false
		}
		rest = rest[n:]
	}
	packets, err := rtcp.Unmarshal(data)
	return err == nil && len(packets) > 0
}
func (s *Session) CheckVideoRTCP(data []byte) bool {
	if ValidVideoRTCP(data) {
		return true
	}
	s.liveMedia.badRTCP.Add(1)
	return false
}
func (s *Session) CheckVideoRTP(data []byte) bool {
	if !ValidVideoRTP(data) {
		s.liveMedia.badRTP.Add(1)
		return false
	}
	if s.insights.firstRx.Load() == 0 {
		s.insights.firstRx.CompareAndSwap(0, time.Now().UnixMilli())
	}
	s.liveMedia.sipRead.record(data[1]&0x80 != 0)
	s.mu.RLock()
	pt := s.SIPVideoPT
	s.mu.RUnlock()
	if pt != 0 && data[1]&127 != pt {
		s.liveMedia.unexpectedPT.Add(1)
	}
	return true
}
