package session

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Client fields are optional. No device labels, addresses, SDP or arbitrary maps.
type ClientVideo struct {
	Window        *EncoderWindow `json:"encoderWindow,omitempty"`
	Platform      string         `json:"platform,omitempty"`
	TxKeys        *float64       `json:"TxKeys,omitempty"`
	Received      *float64       `json:"Received,omitempty"`
	Policy        string         `json:"policy"`
	Encoder       string         `json:"encoder,omitempty"`
	Decoder       string         `json:"decoder,omitempty"`
	Limit         string         `json:"limit,omitempty"`
	Capture       *float64
	Encoded       *float64
	Decoded       *float64
	Rendered      *float64
	Dropped       *float64
	Freezes       *float64
	FrozenMs      *float64
	BufferMs      *float64
	Available     *float64
	Width         *float64
	Height        *float64
	TxWidth       *float64
	TxHeight      *float64
	FirstDecoded  *float64
	FirstRendered *float64
	FirstHD       *float64
	FrameGap      *float64
	Lost          *float64
	Keys          *float64
	PLI           *float64
	Nack          *float64
	DecodeFPS     *float64
	EncodeFPS     *float64
	RenderFPS     *float64
	Target        *float64
}
type ClientSample struct {
	At    int64
	Video ClientVideo
}
type KeyMetric struct{ Sent, Responses, LastMs, TotalMs int64 }
type videoInsights struct {
	accept                                                                               atomic.Int64
	mu                                                                                   sync.Mutex
	client                                                                               *ClientSample
	keys                                                                                 map[string]KeyMetric
	pending                                                                              string
	sent                                                                                 time.Time
	offer, invite, ok, ice, connected, firstTx, firstRx, firstIDR, firstWrite, gateStart atomic.Int64
	idrs, held, injected, repacked, pendingQueue, oldDrops, timeouts                     atomic.Int64
	up, down                                                                             latencyBins
}
type latencyBins [24]atomic.Uint64

// Log2 histogram, in microseconds. Report inclusive bucket upper bounds.
func (h *latencyBins) add(d time.Duration) {
	if d < 0 {
		return
	}
	us := d.Microseconds() + 1
	i := 0
	for us > 1 && i < len(h)-1 {
		i++
		us >>= 1
	}
	h[i].Add(1)
}
func (h *latencyBins) snapshot() [4]uint64 {
	var b [24]uint64
	var result [4]uint64
	for i := range b {
		b[i] = h[i].Load()
		result[0] += b[i]
	}
	if result[0] == 0 {
		return result
	}
	for j, p := range []uint64{50, 95, 99} {
		var n uint64
		for i, v := range b {
			n += v
			if n*100 >= result[0]*p {
				result[j+1] = 1 << (i + 1)
				break
			}
		}
	}
	return result
}
func (s *Session) RecordClientVideo(v ClientVideo, now time.Time) bool {
	if v.Platform != "" && v.Platform != "android" && v.Platform != "ios" && v.Platform != "browser" {
		return false
	}
	switch v.Policy {
	case "fixed2", "fixed5", "adaptive":
	default:
		return false
	}
	for _, str := range []string{v.Encoder, v.Decoder, v.Limit} {
		if len(str) > 80 || strings.ContainsAny(str, "\r\n") {
			return false
		}
	}
	m := &s.insights
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client != nil && now.UnixMilli()-m.client.At < 750 {
		return false
	}
	s.observeReceiverInterval(m.client, v, now.UnixMilli())
	// Store only the validated aggregates, never retain a raw window.
	v.Window = nil
	m.client = &ClientSample{now.UnixMilli(), v}
	return true
}
func (m *videoInsights) feedback(reason string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.keys == nil {
		m.keys = make(map[string]KeyMetric)
	}
	if reason == "" {
		reason = "other"
	}
	if _, ok := m.keys[reason]; !ok && len(m.keys) >= 24 {
		reason = "other"
	}
	k := m.keys[reason]
	k.Sent++
	m.keys[reason] = k
	m.pending = reason
	m.sent = now
}
func (m *videoInsights) idr(now time.Time) {
	m.idrs.Add(1)
	m.firstIDR.CompareAndSwap(0, now.UnixMilli())
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending != "" && !now.Before(m.sent) {
		k := m.keys[m.pending]
		k.Responses++
		k.LastMs = now.Sub(m.sent).Milliseconds()
		k.TotalMs += k.LastMs
		m.keys[m.pending] = k
		m.pending = ""
	}
}
func (s *Session) VideoStage(stage string) {
	m := &s.insights
	now := time.Now().UnixMilli()
	switch stage {
	case "accept":
		m.accept.CompareAndSwap(0, now)
	case "offer":
		m.offer.CompareAndSwap(0, now)
	case "invite":
		m.invite.CompareAndSwap(0, now)
	case "ok":
		m.ok.CompareAndSwap(0, now)
		s.observeAnswer(now)
	case "connected":
		m.connected.CompareAndSwap(0, now)
	}
}
func (s *Session) VideoQueue(depth int, old, timeout int64) {
	m := &s.insights
	m.pendingQueue.Store(int64(depth))
	m.oldDrops.Store(old)
	m.timeouts.Store(timeout)
}
func (s *Session) ObserveVideoRelease(elapsed time.Duration) { s.insights.down.add(elapsed) }

type VideoInsights struct {
	Client                                                            *ClientSample
	Feedback                                                          map[string]KeyMetric
	Timeline                                                          map[string]int64
	IDRs, Held, GateMs, Injected, Repacked, Queue, OldDrops, Timeouts int64
	UpUs, DownUs                                                      [4]uint64
}

func (s *Session) videoInsightsSnapshot() VideoInsights {
	m := &s.insights
	m.mu.Lock()
	v := VideoInsights{Client: m.client, Feedback: map[string]KeyMetric{}, Timeline: map[string]int64{}}
	for name, k := range m.keys {
		v.Feedback[name] = k
	}
	m.mu.Unlock()
	base := s.CreatedAt.UnixMilli()
	for key, t := range map[string]int64{"offer": m.offer.Load(), "invite": m.invite.Load(), "sip200": m.ok.Load(), "ice": m.ice.Load(), "connected": m.connected.Load(), "webRtp": m.firstTx.Load(), "sipRtp": m.firstRx.Load(), "uplinkIDR": m.firstIDR.Load(), "webWrite": m.firstWrite.Load()} {
		if t >= base && t > 0 {
			v.Timeline[key] = t - base
		}
	}
	v.IDRs = m.idrs.Load()
	v.Held = m.held.Load()
	v.Injected = m.injected.Load()
	v.Repacked = m.repacked.Load()
	if start := m.gateStart.Load(); start > 0 {
		end := m.firstIDR.Load()
		if end == 0 {
			end = time.Now().UnixMilli()
		}
		if end > start {
			v.GateMs = end - start
		}
	}
	v.Queue = m.pendingQueue.Load()
	v.OldDrops = m.oldDrops.Load()
	v.Timeouts = m.timeouts.Load()
	v.UpUs = m.up.snapshot()
	v.DownUs = m.down.snapshot()
	return v
}
