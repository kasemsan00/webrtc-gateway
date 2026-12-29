package session

import (
	"sync/atomic"
	"time"
)

// Only the small observation is shared with the paired call. It never
// retains a Session, a media track, client credentials, or payload bytes.
type legTiming struct {
	offer                  *OfferTiming
	discards               discardMeter
	cadence                atomic.Pointer[OpusCadence]
	pictureCadence         atomic.Pointer[PictureCadence]
	lateCopies             atomic.Uint32
	audioJitter            atomic.Uint64
	accept                 int64
	observations           receiverObservations
	encoderTotals          *[2]encoderTotals
	encoder                atomic.Pointer[EncoderSummary]
	camera                 atomic.Pointer[CameraCadence]
	rate                   atomic.Pointer[CameraRate]
	rateN                  uint32
	capture, encoded       float64
	firstAudio, audioWrite atomic.Int64
	audioSource            atomic.Pointer[AudioSource]
	audioMatch             atomic.Pointer[AudioMatch]
	earlyPLI               atomic.Int64
	renderer               atomic.Pointer[RendererSnapshot]
	ok, firstRTP, upIDR    atomic.Int64
	firstPicture           atomic.Pointer[pictureWindow]
	prompt                 [8]atomic.Uint64
	audio                  atomic.Pointer[ClientAudio]
}

type LegSnapshot struct {
	Encoder      *EncoderSummary      `json:"encoderWindows,omitempty"`
	Offer        *OfferTiming         `json:"offerTiming,omitempty"`
	Discards     *DiscardSnapshot     `json:"discardedH264,omitempty"`
	Cadence      *OpusCadence         `json:"opusCadence,omitempty"`
	Pictures     *PictureCadence      `json:"videoCadence,omitempty"`
	LateCopies   uint32               `json:"lateCameraCopies,omitempty"`
	Jitter       *ReceiverAudioJitter `json:"receiverJitter,omitempty"`
	Camera       *CameraCadence       `json:"cameraCadence,omitempty"`
	Rate         *CameraRate          `json:"cameraRate,omitempty"`
	Live         *LiveFrames          `json:"liveFrames,omitempty"`
	Accept       int64                `json:"acceptMs,omitempty"`
	FirstAudio   int64                `json:"audioRtpMs,omitempty"`
	Source       *AudioSource         `json:"audioSource,omitempty"`
	Match        *AudioMatch          `json:"audioMatch,omitempty"`
	AudioWrite   int64                `json:"audioWriteMs,omitempty"`
	EarlyPLI     int64                `json:"earlyPliMs,omitempty"`
	Renderer     *RendererSnapshot    `json:"renderer,omitempty"`
	Stall        *ReceiverStall       `json:"stall,omitempty"`
	OK           int64                `json:"sipAnswerMs,omitempty"`
	FirstRTP     int64                `json:"sipRtpMs,omitempty"`
	UpIDR        int64                `json:"sentIdrMs,omitempty"`
	IDR          int64                `json:"idrReadyMs,omitempty"`
	Write        int64                `json:"writtenMs,omitempty"`
	Presentation *Presentation        `json:"presentation,omitempty"`
	Audio        *ClientAudio         `json:"audio,omitempty"`
}

// Handoff timestamps refer to the client-facing downlink of this leg.
// In a queue the outbound caller is the viewer, in a direct call the
// inbound recipient sees the caller's camera. The reverse leg is distinct.
type PlayoutSnapshot struct {
	Caller    *LegSnapshot `json:"caller,omitempty"`
	Recipient *LegSnapshot `json:"recipient,omitempty"`
}

// Receiver counters refer to one inbound Opus track. Loss is signed
// because late copies may reduce the estimate. No stream identifiers.
type AudioPackets struct {
	Received  uint32  `json:"received"`
	Lost      int32   `json:"lost"`
	Discarded *uint32 `json:"discarded,omitempty"`
}
type ClientAudio struct {
	Packets   *AudioPackets `json:"packets,omitempty"`
	Samples   uint64        `json:"samples"`
	Concealed uint64        `json:"concealed"`
	Events    uint32        `json:"events"`
}

type Presentation struct {
	Width       uint32  `json:"width,omitempty"`
	Height      uint32  `json:"height,omitempty"`
	Action      int64   `json:"answerActionMs,omitempty"`
	ActionError uint32  `json:"actionUncertaintyMs,omitempty"`
	ActionDelay uint32  `json:"actionToFrameMs,omitempty"`
	Written     int64   `json:"matchedWriteMs,omitempty"`
	Kind        string  `json:"frameKind,omitempty"`
	Receive     *uint32 `json:"receiveToRenderMs,omitempty"`
	Decode      *uint32 `json:"decodeMs,omitempty"`
	Ordinal     *uint32 `json:"callbackOrdinal,omitempty"`
	At          int64   `json:"atMs"`
	Error       uint32  `json:"uncertaintyMs"`
	Index       uint32  `json:"frameIndex"`
	Gap         *uint32 `json:"gapMs,omitempty"`
	FromPrompt  bool    `json:"fromPrompt,omitempty"`
	Skipped     *uint32 `json:"skippedCallbacks,omitempty"`
}

// At most one targeted challenge per receiver, in response to an
// explicitly opted-in, rate-limited video_metrics sample. No extra timer.
type FrameProbe struct {
	PaceVideo bool     `json:"paceVideo,omitempty"`
	At        int64    `json:"atMs"`
	RTP       []uint32 `json:"rtp"`
}
type FrameReceipt struct {
	Width     uint32  `json:"width,omitempty"`
	Height    uint32  `json:"height,omitempty"`
	ActionAge *uint32 `json:"answerAgeMs,omitempty"`
	Receive   *uint32 `json:"receiveToRenderMs,omitempty"`
	Decode    *uint32 `json:"decodeMs,omitempty"`
	Ordinal   *uint32 `json:"callbackOrdinal,omitempty"`
	At        int64   `json:"atMs"`
	RTP       uint32  `json:"rtp"`
	Age       uint32  `json:"ageMs"`
	Elapsed   uint32  `json:"elapsedMs"`
	Gap       *uint32 `json:"gapMs,omitempty"`
	Previous  *uint32 `json:"previousRtp,omitempty"`
	Skipped   *uint32 `json:"skippedCallbacks,omitempty"`
}

const firstPictures = 12

type pictureWindow struct {
	ready, written int64
	// One normalized video writer, published to the metrics reader by count.
	frame  [firstPictures]uint32
	kind   [firstPictures]string
	writes [firstPictures]int64
	count  atomic.Uint32
	probe  atomic.Pointer[FrameProbe]
	shown  atomic.Pointer[Presentation]
	live   atomic.Pointer[LiveFrames]
}

func (l *legTiming) snapshot() *LegSnapshot {
	if l == nil {
		return nil
	}
	v := &LegSnapshot{Offer: l.offer, OK: l.ok.Load(), FirstRTP: l.firstRTP.Load(), UpIDR: l.upIDR.Load(), Audio: l.audio.Load()}
	v.Accept, v.FirstAudio, v.AudioWrite, v.EarlyPLI = l.accept, l.firstAudio.Load(), l.audioWrite.Load(), l.earlyPLI.Load()
	v.Renderer, v.Stall = l.renderer.Load(), l.observations.lastIncident.Load()
	v.Rate, v.Camera = l.rate.Load(), l.camera.Load()
	v.Encoder = l.encoder.Load()
	v.Discards = l.discards.snapshot()
	v.Cadence, v.Jitter = l.cadence.Load(), l.jitterSnapshot()
	v.Pictures = l.pictureCadence.Load()
	v.LateCopies = l.lateCopies.Load()
	v.Source, v.Match = l.audioSource.Load(), l.audioMatch.Load()
	if p := l.firstPicture.Load(); p != nil {
		v.IDR, v.Write, v.Presentation = p.ready, p.written, p.shown.Load()
		v.Live = p.live.Load()
	}
	if v.OK == 0 && v.FirstRTP == 0 && v.UpIDR == 0 && v.IDR == 0 && v.Audio == nil {
		return nil
	}
	return v
}
func (q *queueTrace) playout() *PlayoutSnapshot {
	if !q.monitor || (q.evidence.Load() < flowManual && q.evidence.Load() != flowDirect) {
		return nil
	}
	out, in := q.leg.snapshot(), q.matched.Load().snapshot()
	if out == nil && in == nil {
		return nil
	}
	return &PlayoutSnapshot{Caller: out, Recipient: in}
}

func (s *Session) observeAnswer(ms int64) {
	if q := s.queueVideo.Load(); q != nil && q.leg != nil {
		q.leg.ok.CompareAndSwap(0, ms)
	}
}

// Only the first RTP following a confirmed answer is a direct-call sample.
// Never use early media or the first prompt IDR as the agent picture.
func (s *Session) observeFirstRTP(at time.Time) {
	q := s.queueVideo.Load()
	if q == nil || q.leg == nil || q.leg.firstRTP.Load() != 0 {
		return
	}
	if ok := q.leg.ok.Load(); ok > 0 && at.UnixMilli() >= ok {
		q.leg.firstRTP.CompareAndSwap(0, at.UnixMilli())
	}
}

func (s *Session) observeCameraWrite(at time.Time) {
	q := s.queueVideo.Load()
	if q == nil || q.leg == nil || q.leg.upIDR.Load() != 0 {
		return
	}
	if ok := q.leg.ok.Load(); ok > 0 && at.UnixMilli() >= ok {
		q.leg.upIDR.CompareAndSwap(0, at.UnixMilli())
	}
}

// Called only after all normalized packets and the decoder gate commit
// succeeded. The RTP timestamp is the post-normalization WebRTC clock.
func (s *Session) NotePictureWritten(ts uint32, idr bool, ready, written time.Time) {
	if !idr {
		if q := s.queueVideo.Load(); q != nil {
			s.retireDirectReference(q, ts)
		}
	}
	s.notePicture(ts, idr, false, ready, written)
}

func (s *Session) notePicture(ts uint32, idr, replay bool, ready, written time.Time) {
	q := s.queueVideo.Load()
	if q == nil || q.leg == nil {
		return
	}
	p := q.leg.firstPicture.Load()
	if p == nil {
		if q.peerView == nil && q.agent.Load() == 0 && q.evidence.Load() >= flowManual {
			// Keep the tail of the written prompt only. A coalesced callback
			// can skip both its last P-frame and the first camera IDR.
			q.leg.prompt[q.frames.Load()%uint32(len(q.leg.prompt))].Store(1<<32 | uint64(ts))
			return
		}
		if !idr || q.leg.ok.Load() == 0 || ready.UnixMilli() < q.leg.ok.Load() {
			return
		}
		if q.peerView == nil && q.evidence.Load() != flowDirect && (q.agent.Load() == 0 || q.delivered.Load() == 0) {
			return
		}
		p = &pictureWindow{ready: ready.UnixMilli(), written: written.UnixMilli()}
		p.frame[0], p.kind[0], p.writes[0] = ts, "idr", written.UnixMilli()
		if replay {
			p.kind[0] = "replay"
		}
		p.count.Store(1)
		q.leg.firstPicture.CompareAndSwap(nil, p)
		return
	}
	if n := p.count.Load(); n < firstPictures && p.frame[n-1] != ts {
		p.frame[n], p.writes[n] = ts, written.UnixMilli()
		switch {
		case replay:
			p.kind[n] = "replay"
		case idr:
			p.kind[n] = "idr"
		default:
			p.kind[n] = "delta"
		}
		p.count.Store(n + 1)
	}
}

// Called only after RecordClientVideo has accepted this socket's sample.
// Telemetry is optional and is never used by the media forwarding logic.
func (s *Session) RecordPlayout(optIn bool, receipt *FrameReceipt, audio *ClientAudio, now time.Time) *FrameProbe {
	q := s.queueVideo.Load()
	if q == nil || q.leg == nil || !s.PathEnabled() {
		return nil
	}
	if audio != nil && audio.Samples > 0 && audio.Samples <= 48000*60*60*24*7 && audio.Concealed <= audio.Samples && uint64(audio.Events) <= audio.Concealed {
		next := *audio
		next.Packets = nil
		if p := audio.Packets; p != nil && p.Received > 0 && p.Received <= 250000000 && p.Lost >= -int32(p.Received) && p.Lost <= 250000000 {
			v := *p
			v.Discarded = nil
			if p.Discarded != nil && *p.Discarded <= p.Received {
				n := *p.Discarded
				v.Discarded = &n
			}
			next.Packets = &v
		}
		q.leg.audio.Store(&next)
	}
	p := q.leg.firstPicture.Load()
	if p == nil || p.shown.Load() != nil {
		return nil
	}
	ms := now.UnixMilli()
	if receipt != nil {
		p.receive(q.leg, receipt, ms)
		return nil
	}
	if !optIn || p.probe.Load() != nil || ms-p.written < 120 || ms-p.written > 4000 {
		return nil
	}
	n := p.count.Load()
	probe := &FrameProbe{PaceVideo: s.bandwidth.load().Pacing && !s.IsSFUMode() && !s.IsNonH264Video(), At: ms, RTP: append([]uint32(nil), p.frame[:n]...)}
	if !p.probe.CompareAndSwap(nil, probe) {
		return nil
	}
	return probe
}

func (p *pictureWindow) receive(leg *legTiming, r *FrameReceipt, now int64) {
	probe := p.probe.Load()
	if probe == nil || probe.At != r.At || r.Elapsed > 4000 || r.Age > 6000 || (r.Gap != nil && *r.Gap > 3600000) {
		return
	}
	// No wall-clock sync assumption. Server sends probe at T0, sees next
	// sample at T1. Subtract time spent on client to bound transport delay.
	// The callback can precede the probe (age > elapsed).
	transit := now - probe.At - int64(r.Elapsed)
	if transit < -2 || transit > 500 {
		return
	}
	upper := now - int64(r.Age) + 1
	lower := max(p.written, upper-2-max(0, transit))
	if upper < lower || upper > p.written+6000 {
		return
	}
	for i, ts := range probe.RTP {
		if ts != r.RTP {
			continue
		}
		// A replay has its own RTP timestamp and writer time. Never attribute
		// its latency to the first IDR or accept a receipt predating its write.
		lower = max(lower, p.writes[i])
		if upper < lower {
			return
		}
		v := &Presentation{At: lower + (upper-lower)/2, Error: uint32((upper - lower + 1) / 2), Index: uint32(i), Kind: p.kind[i], Written: p.writes[i]}
		// The remote action and this callback use the same monotonic clock.
		// Estimate the action in Gateway time only on the actual answering leg.
		// Bad action metadata must not cause a valid frame to be discarded.
		if age := r.ActionAge; age != nil && leg.accept > 0 && *age >= r.Age && *age <= 15000 {
			hi := now - int64(*age) + 1
			lo := hi - 2 - max(0, transit)
			hi = min(hi, leg.accept)
			if hi >= lo && leg.accept-lo <= 10000 {
				v.Action = lo + (hi-lo)/2
				v.ActionError = uint32((hi - lo + 1) / 2)
				v.ActionDelay = *age - r.Age
			}
		}
		if r.Width > 0 && r.Width <= 16384 && r.Height > 0 && r.Height <= 16384 {
			v.Width, v.Height = r.Width, r.Height
		}
		if r.Receive != nil && *r.Receive <= 6000 {
			n := *r.Receive
			v.Receive = &n
		}
		if r.Decode != nil && *r.Decode <= 6000 {
			n := *r.Decode
			v.Decode = &n
		}
		if r.Ordinal != nil && *r.Ordinal > 0 && *r.Ordinal <= 10000000 {
			n := *r.Ordinal
			v.Ordinal = &n
		}
		if r.Gap != nil {
			g := *r.Gap
			v.Gap = &g
			if r.Skipped != nil && *r.Skipped <= 60000 {
				n := *r.Skipped
				v.Skipped = &n
			}
			if r.Previous != nil && *r.Previous != r.RTP {
				for j := range leg.prompt {
					if leg.prompt[j].Load() == 1<<32|uint64(*r.Previous) {
						v.FromPrompt = true
						break
					}
				}
			}
		}
		p.shown.CompareAndSwap(nil, v)
		return
	}
}
