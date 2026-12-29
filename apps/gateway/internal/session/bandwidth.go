package session

import (
	"sync"
	"sync/atomic"
	"time"
)

// BandwidthPolicy is an immutable snapshot shared by all calls on this gateway.
type BandwidthPolicy struct {
	GraphSeconds       int   `json:"graphSeconds"`
	GraphFineDays      int   `json:"graphFineDays"`
	GraphRollupSeconds int   `json:"graphRollupSeconds"`
	GraphDays          int   `json:"graphDays"`
	DiagnosticsDays    int   `json:"diagnosticsDays"`
	LiveSeconds        int   `json:"liveSeconds"`
	LiveLimit          int   `json:"liveLimit"`
	PathEvery          int   `json:"pathEvery"`
	PathRetentionDays  int   `json:"pathRetentionDays"`
	AgentMotion        bool  `json:"agentMotion"`
	AgentFPS           int   `json:"agentFps"`
	AgentHeight        int   `json:"agentHeight"`
	Revision           int64 `json:"revision"`
	ABR                bool  `json:"abr"`
	Pacing             bool  `json:"pacing"`
	AdaptiveRTX        bool  `json:"adaptiveRtx"`
	RecoverIDR         bool  `json:"recoverIdr"`
	FastRecovery       bool  `json:"fastRecovery"`
	MinKbps            int   `json:"minKbps"`
	MaxKbps            int   `json:"maxKbps"`
	AudioKbps          int   `json:"audioKbps"`
	RepairPercent      int   `json:"repairPercent"`
	RepairKbps         int   `json:"repairKbps"`
	RetryMS            int   `json:"retryMs"`
	AgeMS              int   `json:"ageMs"`
	Retries            int   `json:"retries"`
	Burst              int   `json:"burst"`
	LossPercent        int   `json:"lossPercent"`
	SeverePercent      int   `json:"severePercent"`
	CleanReports       int   `json:"cleanReports"`
	GrowthPercent      int   `json:"growthPercent"`
	TimeoutSeconds     int   `json:"timeoutSeconds"`
}

func DefaultBandwidth() BandwidthPolicy {
	return BandwidthPolicy{GraphSeconds: 1, GraphFineDays: 30, GraphRollupSeconds: 15, GraphDays: 90, DiagnosticsDays: 30, LiveSeconds: 1, LiveLimit: 100, PathEvery: 1, AgentMotion: true, AgentFPS: 30, AgentHeight: 720, ABR: true,
		Pacing:         true,
		AdaptiveRTX:    true,
		RecoverIDR:     true,
		FastRecovery:   true,
		MinKbps:        140,
		MaxKbps:        4000,
		AudioKbps:      80,
		RepairPercent:  15,
		RepairKbps:     400,
		RetryMS:        60,
		AgeMS:          500,
		Retries:        2,
		Burst:          6000,
		LossPercent:    5,
		SeverePercent:  15,
		CleanReports:   3,
		GrowthPercent:  20,
		TimeoutSeconds: 6,
	}
}
func (p BandwidthPolicy) Valid() bool {
	in := func(v, lo, hi int) bool { return v >= lo && v <= hi }
	return in(p.GraphSeconds, 0, 10) && in(p.GraphFineDays, 1, 730) &&
		in(p.GraphDays, p.GraphFineDays, 730) && in(p.GraphRollupSeconds, max(1, p.GraphSeconds), 60) &&
		in(p.DiagnosticsDays, 1, 730) && in(p.LiveSeconds, 0, 10) && in(p.LiveLimit, 1, 500) && in(p.PathEvery, 0, 60) && in(p.PathRetentionDays, 0, 730) && (p.AgentFPS == 15 || p.AgentFPS == 20 || p.AgentFPS == 24 || p.AgentFPS == 30) && (p.AgentHeight == 360 || p.AgentHeight == 540 || p.AgentHeight == 720 || p.AgentHeight == 1080) && p.Revision >= 0 &&
		in(p.MinKbps, 96, 2000) &&
		in(p.MaxKbps, p.MinKbps, 10000) &&
		in(p.AudioKbps, 32, 256) &&
		in(p.RepairPercent, 1, 30) &&
		in(p.RepairKbps, 32, 1500) &&
		in(p.RetryMS, 30, 300) &&
		in(p.AgeMS, p.RetryMS, 1500) &&
		in(p.Retries, 1, 4) &&
		in(p.Burst, 1500, 12000) &&
		in(p.LossPercent, 2, 20) &&
		in(p.SeverePercent, p.LossPercent+1, 60) &&
		in(p.CleanReports, 2, 10) &&
		in(p.GrowthPercent, 5, 50) &&
		in(p.TimeoutSeconds, 4, 30)
}

type bandwidthStore struct {
	snapshot atomic.Pointer[BandwidthPolicy]
}

func (b *bandwidthStore) load() BandwidthPolicy {
	if b != nil {
		if p := b.snapshot.Load(); p != nil {
			return *p
		}
	}
	return DefaultBandwidth()
}
func (m *Manager) PublishBandwidth(p BandwidthPolicy) {
	if !p.Valid() {
		return
	}
	for {
		old := m.bandwidth.snapshot.Load()
		if old != nil && old.Revision >= p.Revision {
			return
		}
		if m.bandwidth.snapshot.CompareAndSwap(old, &p) {
			return
		}
	}
}
func (m *Manager) Bandwidth() BandwidthPolicy { return m.bandwidth.load() }
func (m *Manager) ABRAvailable() bool {
	return m.config != nil && m.config.SIP.BridgedABREnabled && m.config.SIP.WebRTCTWCCEnabled
}

type BandwidthStats struct {
	AudioJitter   *float64 `json:"audioJitterMs"`
	AudioLoss     *float64 `json:"audioLossPct"`
	Delivery      *int     `json:"deliveredKbps"`
	TransportLoss *int     `json:"transportLossPct"`
	Dropped       uint64   `json:"droppedFrames"`
	ID            string   `json:"id"`
	Agent         string   `json:"agent"`
	Target        int      `json:"targetKbps"`
	Rate          int      `json:"videoKbps"`
	Pace          int      `json:"paceKbps"`
	Loss          int      `json:"lossPercent"`
	Phase         string   `json:"phase"`
	Repairs       uint64   `json:"repairs"`
	Limited       uint64   `json:"limited"`
	Paced         uint64   `json:"paced"`
	IDR           uint64   `json:"idrRequests"`
}
type videoPacing struct {
	mu                         sync.Mutex
	next                       time.Time
	rate                       atomic.Int64
	expires                    atomic.Int64
	packets, repairs, requests atomic.Uint64
	delivery                   atomic.Pointer[downlinkTWCC]
	audioDue                   atomic.Int64
	dropped                    atomic.Uint64
	audio                      atomic.Pointer[audioFeedback]
	stats                      atomic.Pointer[BandwidthStats]
}

func (s *Session) BandwidthStats() (BandwidthStats, bool) {
	v := s.pacing.stats.Load()
	if v == nil || s.GetState() != StateActive {
		return BandwidthStats{}, false
	}
	out := *v
	now := time.Now()
	if a := s.pacing.audio.Load(); a != nil && !now.Before(a.at) && now.Sub(a.at) <= 2500*time.Millisecond {
		jitter, loss := float64(a.jitter)/1e6, float64(a.loss)*100/256
		out.AudioJitter, out.AudioLoss = &jitter, &loss
	}
	if m := s.pacing.delivery.Load().sample(now); m.bps > 0 {
		kbps := m.bps / 1000
		out.Delivery, out.TransportLoss = &kbps, &m.loss
	}
	out.Dropped = s.pacing.dropped.Load()
	if time.Now().UnixNano() > s.pacing.expires.Load() {
		out.Phase = "stale"
		out.Target = 0
		out.Pace = 0
	}
	out.Paced = s.pacing.packets.Load()
	out.Repairs = s.pacing.repairs.Load()
	out.IDR = s.pacing.requests.Load()
	s.videoRTPHistoryMu.RLock()
	out.Limited = s.videoRepair.limited
	s.videoRTPHistoryMu.RUnlock()
	return out, true
}

// Serialize primary and repair byte reservations, never audio or RTCP.
// A late timer cannot accumulate credit for a burst. The UDP reader runs
// separately and the call context interrupts waits on hangup.
func (p *videoPacing) reserve(now time.Time, bytes, bps int) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.next.Before(now) {
		p.next = now
	}
	// Protect a narrow window before the next observed Opus deadline.
	// Bound the shift so video cannot be starved by an irregular audio source.
	if bps <= 800000 {
		due := p.audioDue.Load()
		until := time.Duration(due - p.next.UnixNano())
		if until >= 0 && until <= 3*time.Millisecond && due != 0 {
			p.next = p.next.Add(until + time.Millisecond)
		}
	}
	wait := p.next.Sub(now)
	p.next = p.next.Add(time.Duration(bytes+60) * 8 * time.Second / time.Duration(bps))
	return wait
}
func (s *Session) paceVideo(size int) bool {
	p := &s.pacing
	rate := int(p.rate.Load())
	now := time.Now()
	if rate == 0 || now.UnixNano() > p.expires.Load() {
		return true
	}
	// A nil store uses the default bandwidth policy.
	if !s.bandwidth.load().Pacing || s.ctx == nil {
		return true
	}
	if s.ctx.Err() != nil {
		return false
	}
	wait := p.reserve(now, size, rate)
	p.packets.Add(1)
	if wait <= 0 {
		return true
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return s.ctx.Err() == nil
	case <-s.ctx.Done():
		return false
	}
}

// DropLatePacedVideo bounds SIP ingress age only during downlink adaptation.
func (s *Session) DropLatePacedVideo(arrived time.Time) bool {
	if arrived.IsZero() || s.pacing.rate.Load() == 0 || !s.bandwidth.load().Pacing {
		return false
	}
	now := time.Now()
	return now.UnixNano() < s.pacing.expires.Load() && now.Sub(arrived) > 750*time.Millisecond
}
