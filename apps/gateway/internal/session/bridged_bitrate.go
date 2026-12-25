package session

import (
	"fmt"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

const (
	releaseVideoRate = 10_000_000
)

// Sample original bytes only. Count a packet at most once toward NACK
// pressure, even if RTX later hides the loss from the receiver report.
type videoSample struct {
	at               time.Time
	bytes, nacked    uint64
	source, receiver uint32
	agent            string
	rtt              time.Duration
	audio            *audioFeedback
	delivery         deliverySample
}
type downlinkController struct {
	mu                       sync.Mutex
	previous                 videoSample
	baseRTT                  time.Duration
	lastIDR                  time.Time
	lastBurst                time.Time
	lastCut                  time.Time
	pendingRefresh           bool
	target, peak, clean, bad int
}

// Queue delay above the best observed RTCP RTT is an early warning even
// before a full video frame is lost. LSR and DLSR use compact NTP units.
func reportRTT(now time.Time, r rtcp.ReceptionReport) time.Duration {
	if r.LastSenderReport == 0 {
		return 0
	}
	compact := uint32((now.Unix()+2208988800)<<16) + uint32(int64(now.Nanosecond())*65536/1e9)
	delta := compact - r.LastSenderReport - r.Delay
	if delta > 5*65536 {
		return 0
	}
	return time.Duration(delta) * time.Second / 65536
}

func (c *downlinkController) update(v videoSample, fraction uint8, p BandwidthPolicy) (out BandwidthStats, request bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	last := c.previous
	elapsed := v.at.Sub(last.at)
	if last.at.IsZero() || elapsed > time.Duration(p.TimeoutSeconds)*time.Second || v.source != last.source || v.receiver != last.receiver || v.agent != last.agent {
		c.previous = v
		c.target, c.peak, c.clean, c.bad = 0, 0, 0, 0
		c.baseRTT = v.rtt
		c.lastIDR = time.Time{}
		c.lastBurst = time.Time{}
		c.lastCut = time.Time{}
		c.pendingRefresh = false
		return
	}
	if elapsed < 650*time.Millisecond {
		return
	}
	c.previous = v
	if v.bytes <= last.bytes {
		return
	}
	sent := v.bytes - last.bytes
	rate := int(float64(sent) * 8 / elapsed.Seconds())
	loss := min(1.0, max(float64(fraction)/256, float64(v.nacked-last.nacked)/float64(sent)))
	if v.rtt > 0 && (c.baseRTT == 0 || v.rtt < c.baseRTT) {
		c.baseRTT = v.rtt
	}
	delay := v.rtt - c.baseRTT
	out = BandwidthStats{Agent: v.agent, Rate: rate / 1000, Loss: int(loss*100 + .5), Phase: "normal"}
	if !p.ABR {
		if c.target != 0 {
			out.Target = releaseVideoRate / 1000
		}
		c.target = 0
		c.lastCut = time.Time{}
		c.pendingRefresh = false
		return
	}
	floor, ceiling := p.MinKbps*1000, p.MaxKbps*1000
	if c.target != 0 {
		if c.peak > ceiling {
			c.peak = ceiling
		}
		c.target = max(floor, min(c.target, ceiling))
	}
	busy, distress := v.audio.pressure(v.at)
	// Use transport loss with queue growth, never cap a clean, application-limited stream.
	if v.delivery.bps > 0 && delay > 25*time.Millisecond && v.delivery.loss >= p.LossPercent {
		loss = max(loss, float64(v.delivery.loss)/100)
		out.Loss = int(loss*100 + .5)
	}
	if loss*100 >= float64(p.LossPercent) || delay > 65*time.Millisecond || (distress && delay > 25*time.Millisecond) {
		c.clean = 0
		c.bad++
		if loss*100 < float64(p.SeverePercent) && c.bad < 2 && delay < 80*time.Millisecond && !distress {
			return BandwidthStats{}, false
		}
		base := c.target
		if base == 0 {
			base = min(ceiling, max(floor, rate))
			c.peak = base
		}
		// Estimate the whole path, then protect the audio budget and repair margin.
		delivered := int(float64(rate) * (1 - loss))
		usable := (delivered+p.AudioKbps*1000)*85/100 - p.AudioKbps*1000
		if v.delivery.bps > 0 && v.delivery.loss >= p.LossPercent {
			usable = min(usable, v.delivery.bps*9/10-p.AudioKbps*1000)
		}
		// A deep loss burst needs a fast cut. A delay-only report can
		// precede any measurable packet loss, so reduce the peak too.
		cut, limit := 55, 80
		if loss >= 0.35 || delay >= 95*time.Millisecond {
			cut, limit = 30, 60
		}
		// Feedback can still describe the queue from before the last
		// reduction. Allow one encoder round trip before another deep cut.
		if v.at.Sub(c.lastCut) < 1600*time.Millisecond {
			cut = max(cut, 85)
		}
		c.target = max(floor, max(base*cut/100, min(base*limit/100, usable)))
		if c.target*4 <= base*3 {
			c.lastCut = v.at
		}
		c.pendingRefresh = true
		out.Phase = "congested"
	} else {
		c.bad = 0
		if c.target == 0 {
			if c.pendingRefresh && p.RecoverIDR && loss < 0.02 && !distress && delay < 40*time.Millisecond && v.at.Sub(c.lastIDR) >= 3*time.Second && rate <= ceiling {
				c.pendingRefresh = false
				c.lastIDR = v.at
				return out, true
			}
			if rate > ceiling {
				c.target = ceiling
				c.peak = ceiling
			} else {
				return
			}
		}
		out.Phase = "hold"
		if p.RecoverIDR && c.pendingRefresh && delay < 40*time.Millisecond && loss < 0.02 {
			request = !distress && v.at.Sub(c.lastIDR) >= 3*time.Second
			if request {
				c.pendingRefresh = false
			}
		}
		if loss < 0.02 && delay < 32*time.Millisecond && !distress {
			c.clean++
		} else {
			c.clean = 0
		}
		if c.clean >= p.CleanReports {
			growth := p.GrowthPercent
			if busy || delay >= 16*time.Millisecond {
				growth = max(1, growth/3)
			} else if p.FastRecovery && c.clean >= p.CleanReports+2 && delay < 8*time.Millisecond {
				growth = max(growth, min(40, growth*2))
				freshAudio := v.audio != nil && !v.at.Before(v.audio.at) && v.at.Sub(v.audio.at) <= 2500*time.Millisecond
				delivered := v.delivery.loss == 0 && v.delivery.bps >= c.target*9/10
				if freshAudio && v.audio.jitter < 3*time.Millisecond && delivered && v.rtt > 0 {
					growth = min(65, growth+p.GrowthPercent)
				}
			}
			c.target += max(6000, c.target*growth/100)
			out.Phase = "recovering"
			if c.target >= ceiling && c.peak >= ceiling {
				c.target = ceiling
				c.clean = 0
				out.Phase = "capped"
			} else if c.target >= min(c.peak, ceiling) {
				c.target, c.clean = 0, 0
				out.Target = releaseVideoRate / 1000
				out.Phase = "released"
			} else if c.clean == p.CleanReports && !busy {
				request = true
			}
		}
	}
	if c.target > 0 {
		out.Target = c.target / 1000
		if p.Pacing && out.Phase != "capped" {
			out.Pace = max(100, c.target*12/10000)
		}
	}
	request = p.RecoverIDR && (request || out.Phase == "released") && v.at.Sub(c.lastIDR) >= 3*time.Second
	if request {
		c.lastIDR = v.at
	}
	return
}

// A queue eviction invalidates dependent pictures. Coalesce drops until
// the next clean video report instead of sending a PLI per lost frame.
func (s *Session) NoteVideoEviction(count int) {
	s.pacing.dropped.Add(uint64(count))
	c := &s.downlinkRate
	c.mu.Lock()
	c.pendingRefresh = true
	c.mu.Unlock()
}

// A cluster of distinct missing bytes arrives before the next periodic
// receiver report. Start pacing immediately on an uncapped stream. Take
// a fresh counter baseline so the same loss cannot trigger a second cut.
func (c *downlinkController) startPacing(now time.Time, stats BandwidthStats, sent, nacked uint64, p BandwidthPolicy) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.previous
	if !p.ABR || !p.Pacing || c.target != 0 || v.agent == "" || v.agent != stats.Agent || v.at.IsZero() ||
		now.Before(v.at) || now.Sub(v.at) > time.Duration(p.TimeoutSeconds)*time.Second ||
		now.Sub(c.lastBurst) < 3*time.Second || stats.Rate < 2*p.MinKbps || nacked < v.nacked || nacked-v.nacked < 6000 || sent <= v.bytes {
		return 0
	}
	c.peak = min(stats.Rate, p.MaxKbps) * 1000
	c.target = max(p.MinKbps*1000, c.peak*45/100)
	c.clean, c.bad = 0, 0
	c.lastBurst = now
	c.lastCut = now
	c.pendingRefresh = true
	c.previous.at, c.previous.bytes, c.previous.nacked = now, sent, nacked
	return c.target
}

func (s *Session) reactToBurst(now time.Time) {
	prev := s.pacing.stats.Load()
	if prev == nil || prev.Target != 0 || now.UnixNano() > s.pacing.expires.Load() {
		return
	}
	s.videoRTPHistoryMu.RLock()
	sent, nacked := s.videoOriginalBytes, s.videoNACKBytes
	s.videoRTPHistoryMu.RUnlock()
	policy := s.bandwidth.load()
	agent := s.bitratePeer()
	if agent == nil || agent.ID != prev.Agent {
		return
	}
	target := s.downlinkRate.startPacing(now, *prev, sent, nacked, policy)
	if target == 0 {
		return
	}
	ttl := time.Duration(policy.TimeoutSeconds) * time.Second
	stats := *prev
	stats.Target, stats.Pace, stats.Phase = target/1000, target*12/10000, "burst"
	s.pacing.expires.Store(now.Add(ttl).UnixNano())
	s.pacing.rate.Store(int64(stats.Pace * 1000))
	if err := agent.applyVideoCeiling(target, ttl); err != nil {
		stats.Phase = "feedback error"
		fmt.Printf("[%s] bridged_remb_error agent=%s err=%v\n", s.ID, agent.ID, err)
	} else {
		fmt.Printf("[%s] bridged_burst agent=%s bps=%d pace=%d\n", s.ID, agent.ID, target, stats.Pace)
	}
	s.pacing.stats.Store(&stats)
}

// Use both lookups so a second call from the same caller cannot take
// control of an agent already linked by @switch.
func (s *Session) bitratePeer() *Session {
	if s.listBridgeSessions == nil || !s.WebRTCTWCCEnabled || s.GetState() != StateActive || s.IsSFUMode() {
		return nil
	}
	dir, _, _, _ := s.GetCallInfo()
	if dir != "outbound" {
		return nil
	}
	sessions := s.listBridgeSessions()
	agent := FindBridgedGatewayPeer(sessions, s)
	if agent == nil || !agent.WebRTCTWCCEnabled || agent.GetState() != StateActive || agent.IsSFUMode() || FindBridgedGatewayPeer(sessions, agent) != s {
		return nil
	}
	// A browser may apply REMB to the entire transport. Avoid throttling screen share.
	if agent.AuxVideo().HasUplink() {
		return nil
	}
	return agent
}

func (s *Session) adaptAgentVideo(sender *webrtc.RTPSender, rr *rtcp.ReceiverReport, now time.Time) {
	if s.listBridgeSessions == nil || !s.WebRTCTWCCEnabled || len(rr.Reports) == 0 {
		return
	}
	enc := sender.GetParameters().Encodings
	if len(enc) != 1 {
		return
	}
	for _, rep := range rr.Reports {
		if rep.SSRC != uint32(enc[0].SSRC) {
			continue
		}
		agent := s.bitratePeer()
		if agent == nil {
			s.pacing.rate.Store(0)
			s.pacing.stats.Store(nil)
			return
		}
		sample := videoSample{at: now, source: s.GetRemoteVideoSSRC(), receiver: rep.SSRC, agent: agent.ID}
		if sample.source == 0 {
			return
		}
		s.videoRTPHistoryMu.RLock()
		sample.bytes, sample.nacked = s.videoOriginalBytes, s.videoNACKBytes
		limited := s.videoRepair.limited
		s.videoRTPHistoryMu.RUnlock()
		policy := s.bandwidth.load()
		sample.delivery = s.pacing.delivery.Load().sample(now)
		sample.audio = s.pacing.audio.Load()
		sample.rtt = reportRTT(now, rep)
		stats, request := s.downlinkRate.update(sample, rep.FractionLost, policy)
		if stats.Agent == "" {
			return
		}
		stats.ID = s.ID
		audioMS := -1
		if sample.audio != nil && now.Sub(sample.audio.at) < 2500*time.Millisecond {
			audioMS = int(sample.audio.jitter.Milliseconds())
		}
		s.pacing.expires.Store(now.Add(time.Duration(policy.TimeoutSeconds) * time.Second).UnixNano())
		s.pacing.rate.Store(int64(stats.Pace * 1000))
		target := stats.Target * 1000
		if target == 0 && request {
			agent.SendPLItoWebRTC()
			s.pacing.requests.Add(1)
		}
		if target > 0 {
			if err := agent.applyVideoCeiling(target, time.Duration(policy.TimeoutSeconds)*time.Second); err != nil {
				stats.Phase = "feedback error"
				fmt.Printf("[%s] bridged_remb_error agent=%s err=%v\n", s.ID, agent.ID, err)
			} else {
				fmt.Printf("[%s] bridged_remb agent=%s bps=%d pace=%d phase=%s rtt_ms=%d fraction_lost_256=%d repair_limited_total=%d audio_jitter_ms=%d\n", s.ID, agent.ID, target, stats.Pace, stats.Phase, sample.rtt.Milliseconds(), rep.FractionLost, limited, audioMS)
				if request {
					agent.SendPLItoWebRTC()
					s.pacing.requests.Add(1)
				}
			}
		}
		if target == releaseVideoRate {
			stats.Target = 0
		}
		s.pacing.stats.Store(&stats)
		return
	}
}

// A ceiling is leased on the sending PeerConnection. If reports stop or
// pairing changes, release it even when the receiving call has disappeared.
type agentCeiling struct {
	mu    sync.Mutex
	timer *time.Timer
}

func (s *Session) applyVideoCeiling(bps int, ttl time.Duration) error {
	a := &s.agentRate
	a.mu.Lock()
	defer a.mu.Unlock()
	s.mu.RLock()
	pc := s.PeerConnection
	s.mu.RUnlock()
	if pc == nil {
		return fmt.Errorf("no agent connection")
	}
	var media uint32
	for _, r := range pc.GetReceivers() {
		track := r.Track()
		if track == nil || track.Kind() != webrtc.RTPCodecTypeVideo {
			continue
		}
		if media != 0 {
			return fmt.Errorf("multiple video receivers")
		}
		for _, fb := range track.Codec().RTCPFeedback {
			if fb.Type == "goog-remb" {
				media = uint32(track.SSRC())
				break
			}
		}
		if media == 0 {
			return fmt.Errorf("REMB not negotiated")
		}
	}
	if media == 0 {
		return fmt.Errorf("no agent video")
	}
	senderSSRC := uint32(0)
	for _, sender := range pc.GetSenders() {
		if track := sender.Track(); track != nil && track.Kind() == webrtc.RTPCodecTypeVideo {
			if enc := sender.GetParameters().Encodings; len(enc) > 0 {
				senderSSRC = uint32(enc[0].SSRC)
			}
			break
		}
	}
	write := func(rate int) error {
		return pc.WriteRTCP([]rtcp.Packet{&rtcp.ReceiverEstimatedMaximumBitrate{SenderSSRC: senderSSRC, Bitrate: float32(rate), SSRCs: []uint32{media}}})
	}
	if err := write(bps); err != nil {
		return err
	}
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
	if bps != releaseVideoRate {
		var timer *time.Timer
		timer = time.AfterFunc(ttl, func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.timer != timer {
				return
			}
			a.timer = nil
			if pc.ConnectionState() == webrtc.PeerConnectionStateConnected {
				if err := write(releaseVideoRate); err != nil {
					fmt.Printf("[%s] bridged_remb_release_error err=%v\n", s.ID, err)
				}
			}
		})
		a.timer = timer
	}
	return nil
}
