package session

import (
	"encoding/binary"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

const liveReceivingWindow = 3 * time.Second

// LiveMediaStreamStats holds cumulative RTP/RTCP counters and observed video
// dimensions for one media stream direction.
//
// Perspective matches the WebRTC client (e.g. Electron debug panel):
//   - *In  = SIP -> WebRTC (media arriving at client)
//   - *Out = WebRTC -> SIP (media sent by client)
type LiveMediaStreamStats struct {
	Packets      uint64  `json:"packets"`
	Bytes        uint64  `json:"bytes"`
	Frames       uint64  `json:"frames,omitempty"`
	Lost         uint64  `json:"lost"`
	JitterMs     float64 `json:"jitterMs"`
	Width        int     `json:"width,omitempty"`
	Height       int     `json:"height,omitempty"`
	LastPacketAt string  `json:"lastPacketAt,omitempty"`
	Receiving    bool    `json:"receiving"`
}

// LiveTransportDiagnostics summarizes the current WebRTC ICE/PeerConnection
// state and SIP media ports for an active session.
type LiveTransportDiagnostics struct {
	ConnectionState     string   `json:"connectionState"`
	ICEConnectionState  string   `json:"iceConnectionState"`
	ICEGatheringState   string   `json:"iceGatheringState"`
	TURNConfigured      bool     `json:"turnConfigured"`
	Route               string   `json:"route"` // "direct", "relay", or "unknown"
	LocalCandidateType  string   `json:"localCandidateType,omitempty"`
	LocalProtocol       string   `json:"localProtocol,omitempty"`
	RemoteCandidateType string   `json:"remoteCandidateType,omitempty"`
	RemoteProtocol      string   `json:"remoteProtocol,omitempty"`
	RTTMs               *float64 `json:"rttMs,omitempty"`
	RTPAudioPort        int      `json:"rtpAudioPort,omitempty"`
	RTPVideoPort        int      `json:"rtpVideoPort,omitempty"`
	RTCPAudioPort       int      `json:"rtcpAudioPort,omitempty"`
	RTCPVideoPort       int      `json:"rtcpVideoPort,omitempty"`
}

// LiveDiagnosticsSnapshot is an on-demand real-time snapshot of an active
// session's media and transport telemetry.
type LiveDiagnosticsSnapshot struct {
	SessionID         string                   `json:"sessionId"`
	SIPCallID         string                   `json:"sipCallId,omitempty"`
	State             string                   `json:"state"`
	Direction         string                   `json:"direction,omitempty"`
	From              string                   `json:"from,omitempty"`
	To                string                   `json:"to,omitempty"`
	CreatedAt         string                   `json:"createdAt"`
	AnsweredAt        string                   `json:"answeredAt,omitempty"`
	SampledAt         string                   `json:"sampledAt"`
	SampledAtMs       int64                    `json:"sampledAtMs"`
	AudioCodec        string                   `json:"audioCodec,omitempty"`
	VideoCodec        string                   `json:"videoCodec,omitempty"`
	VideoQuality      VideoQuality             `json:"videoQuality"`
	VideoIn           LiveMediaStreamStats     `json:"videoIn"`
	VideoOut          LiveMediaStreamStats     `json:"videoOut"`
	AudioIn           LiveMediaStreamStats     `json:"audioIn"`
	AudioOut          LiveMediaStreamStats     `json:"audioOut"`
	Transport         LiveTransportDiagnostics `json:"transport"`
	PLISent           int                      `json:"pliSent"`
	PLIResponse       int                      `json:"pliResponse"`
	LastPLISentAt     string                   `json:"lastPliSentAt,omitempty"`
	LastKeyframeAt    string                   `json:"lastKeyframeAt,omitempty"`
	AudioRTCPRR       int                      `json:"audioRtcpRr"`
	AudioRTCPSR       int                      `json:"audioRtcpSr"`
	VideoRTCPRR       int                      `json:"videoRtcpRr"`
	VideoRTCPSR       int                      `json:"videoRtcpSr"`
	MediaForwardReady bool                     `json:"mediaForwardReady"`
	VideoRecovery     bool                     `json:"videoRecoveryActive"`
	SwitchVideoGate   bool                     `json:"switchVideoGateActive"`
	Held              bool                     `json:"held"`
	RemoteHeld        bool                     `json:"remoteHeld"`
}

type rtpJitterTracker struct {
	mu            sync.Mutex
	initialized   bool
	lastSeq       uint16
	lastTS        uint32
	lastArrivalNs int64
	jitterTicks   float64
	seqLost       uint64
}

func (t *rtpJitterTracker) observe(seq uint16, ts uint32, arrivalNs int64, clockRate float64) (lost uint64, jitterMs float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.initialized {
		t.initialized = true
		t.lastSeq = seq
		t.lastTS = ts
		t.lastArrivalNs = arrivalNs
		return 0, 0
	}

	// Track forward sequence gaps (ignore small out-of-order / wraparound backwards).
	diff := int16(seq - t.lastSeq)
	if diff > 1 && diff < 1000 {
		t.seqLost += uint64(diff - 1)
	}
	if diff > 0 {
		t.lastSeq = seq
	}

	// RFC 3550 interarrival jitter estimator.
	if clockRate > 0 && arrivalNs >= t.lastArrivalNs {
		arrivalDeltaTicks := float64(arrivalNs-t.lastArrivalNs) * clockRate / 1e9
		tsDelta := float64(int32(ts - t.lastTS))
		d := math.Abs(arrivalDeltaTicks - tsDelta)
		// Guard against huge timestamp discontinuities (e.g. source switch).
		if d < clockRate*2 {
			t.jitterTicks += (d - t.jitterTicks) / 16.0
		}
	}
	t.lastTS = ts
	t.lastArrivalNs = arrivalNs

	if clockRate > 0 {
		jitterMs = (t.jitterTicks / clockRate) * 1000.0
	}
	return t.seqLost, jitterMs
}

type liveMediaMetrics struct {
	sipRead, sipWritten            videoCheckpoint
	webWriteErrors, sipWriteErrors atomic.Uint64
	inGaps, outGaps                frameGaps
	badRTP, badRTCP, unexpectedPT  atomic.Uint64
	videoInPackets                 atomic.Uint64
	videoInBytes                   atomic.Uint64
	videoInFrames                  atomic.Uint64
	videoInLost                    atomic.Uint64
	videoInJitterUs                atomic.Uint64
	videoInLastAt                  atomic.Int64
	videoInRRSeen                  atomic.Bool
	videoInTracker                 rtpJitterTracker

	videoOutPackets  atomic.Uint64
	videoOutBytes    atomic.Uint64
	videoOutFrames   atomic.Uint64
	videoOutLost     atomic.Uint64
	videoOutJitterUs atomic.Uint64
	videoOutLastAt   atomic.Int64
	videoOutRRSeen   atomic.Bool
	videoOutTracker  rtpJitterTracker

	audioInPackets atomic.Uint64
	audioInBytes   atomic.Uint64
	audioInLastAt  atomic.Int64

	audioOutPackets atomic.Uint64
	audioOutBytes   atomic.Uint64
	audioOutLastAt  atomic.Int64
}

// noteVideoInRawRTP records one SIP->WebRTC video RTP packet (client inbound).
func (s *Session) noteVideoInRawRTP(data []byte) {
	if s == nil || len(data) < 12 {
		return
	}
	nowNs := time.Now().UnixNano()
	s.liveMedia.videoInPackets.Add(1)
	s.liveMedia.videoInBytes.Add(uint64(len(data)))
	s.liveMedia.videoInLastAt.Store(nowNs)
	if (data[1] & 0x80) != 0 {
		s.liveMedia.inGaps.mark(nowNs)
		s.liveMedia.videoInFrames.Add(1)
	}
	seq := binary.BigEndian.Uint16(data[2:4])
	ts := binary.BigEndian.Uint32(data[4:8])
	lost, jitterMs := s.liveMedia.videoInTracker.observe(seq, ts, nowNs, 90000.0)
	if !s.liveMedia.videoInRRSeen.Load() {
		s.liveMedia.videoInLost.Store(lost)
		s.liveMedia.videoInJitterUs.Store(uint64(math.Round(jitterMs * 1000.0)))
	}
}

// noteAudioInRawRTP records one SIP->WebRTC audio RTP packet (client inbound).
func (s *Session) noteAudioInRawRTP(n int) {
	if s == nil || n <= 0 {
		return
	}
	s.liveMedia.audioInPackets.Add(1)
	s.liveMedia.audioInBytes.Add(uint64(n))
	s.liveMedia.audioInLastAt.Store(time.Now().UnixNano())
}

// noteUplinkRTP records one WebRTC->SIP RTP packet (client outbound).
func (s *Session) noteUplinkRTP(kind string, n int, marker bool, seq uint16, ts uint32) {
	if s == nil || n <= 0 {
		return
	}
	nowNs := time.Now().UnixNano()
	if kind == "video" {
		s.liveMedia.videoOutPackets.Add(1)
		s.liveMedia.videoOutBytes.Add(uint64(n))
		s.liveMedia.videoOutLastAt.Store(nowNs)
		if marker {
			s.liveMedia.outGaps.mark(nowNs)
			s.liveMedia.videoOutFrames.Add(1)
		}
		lost, jitterMs := s.liveMedia.videoOutTracker.observe(seq, ts, nowNs, 90000.0)
		if !s.liveMedia.videoOutRRSeen.Load() {
			s.liveMedia.videoOutLost.Store(lost)
			s.liveMedia.videoOutJitterUs.Store(uint64(math.Round(jitterMs * 1000.0)))
		}
		return
	}
	s.liveMedia.audioOutPackets.Add(1)
	s.liveMedia.audioOutBytes.Add(uint64(n))
	s.liveMedia.audioOutLastAt.Store(nowNs)
}

// NoteBrowserVideoReceiverReport records RTCP RR stats sent by the WebRTC
// client about the SIP->WebRTC video stream (client inbound).
func (s *Session) NoteBrowserVideoReceiverReport(rr *rtcp.ReceiverReport) {
	if s == nil || rr == nil || len(rr.Reports) == 0 {
		return
	}
	rep := rr.Reports[0]
	s.liveMedia.videoInRRSeen.Store(true)
	s.liveMedia.videoInLost.Store(uint64(rep.TotalLost))
	jitterMs := float64(rep.Jitter) / 90.0
	s.liveMedia.videoInJitterUs.Store(uint64(math.Round(jitterMs * 1000.0)))
}

// NoteSIPVideoReceiverReport records RTCP RR stats sent by the SIP peer about
// the WebRTC->SIP video stream (client outbound).
func (s *Session) NoteSIPVideoReceiverReport(rr *rtcp.ReceiverReport) {
	if s == nil || rr == nil || len(rr.Reports) == 0 {
		return
	}
	rep := rr.Reports[0]
	s.liveMedia.videoOutRRSeen.Store(true)
	s.liveMedia.videoOutLost.Store(uint64(rep.TotalLost))
	jitterMs := float64(rep.Jitter) / 90.0
	s.liveMedia.videoOutJitterUs.Store(uint64(math.Round(jitterMs * 1000.0)))
}

// LiveDiagnostics builds an on-demand real-time diagnostics snapshot for this
// session. PeerConnection.GetStats() is invoked outside s.mu to avoid holding
// the session lock across Pion internals.
func (s *Session) LiveDiagnostics() LiveDiagnosticsSnapshot {
	now := time.Now()
	nowNs := now.UnixNano()

	s.mu.RLock()
	pc := s.PeerConnection
	state := string(s.State)
	direction := s.Direction
	from := s.From
	to := s.To
	sipCallID := s.SIPCallID
	createdAt := s.CreatedAt
	answeredAt := s.answeredAt
	audioCodec := s.AudioCodec
	videoCodec := s.VideoCodec
	turnConfigured := strings.TrimSpace(s.turnConfig.Server) != ""
	rtpAudioPort := s.RTPPort
	rtpVideoPort := s.VideoRTPPort
	rtcpAudioPort := s.AudioRTCPPort
	rtcpVideoPort := s.VideoRTCPPort
	pliSent := s.PLISent
	pliResponse := s.PLIResponse
	lastPLISent := s.LastPLISent
	lastKeyframe := s.LastKeyframe
	mediaForwardReady := s.mediaForwardReady
	videoRecovery := s.VideoRecoveryBurstUntil.After(now)
	switchVideoGate := s.SwitchVideoGateActive
	held := s.Held
	remoteHeld := s.RemoteHeld

	var inSPS, outSPS []byte
	if len(s.SIPCachedSPS) > 0 {
		inSPS = append([]byte(nil), s.SIPCachedSPS...)
	}
	if len(s.CachedSPS) > 0 {
		outSPS = append([]byte(nil), s.CachedSPS...)
	}
	outWidth := s.uplinkSPSWidth
	outHeight := s.uplinkSPSHeight
	s.mu.RUnlock()

	var inWidth, inHeight int
	if len(inSPS) > 0 {
		if w, h, ok := h264SPSPictureSize(inSPS); ok {
			inWidth, inHeight = w, h
		}
	}
	if (outWidth == 0 || outHeight == 0) && len(outSPS) > 0 {
		if w, h, ok := h264SPSPictureSize(outSPS); ok {
			outWidth, outHeight = w, h
		}
	}

	transport := LiveTransportDiagnostics{
		ConnectionState:    "none",
		ICEConnectionState: "none",
		ICEGatheringState:  "none",
		TURNConfigured:     turnConfigured,
		Route:              "unknown",
		RTPAudioPort:       rtpAudioPort,
		RTPVideoPort:       rtpVideoPort,
		RTCPAudioPort:      rtcpAudioPort,
		RTCPVideoPort:      rtcpVideoPort,
	}
	if pc != nil {
		transport.ConnectionState = pc.ConnectionState().String()
		transport.ICEConnectionState = pc.ICEConnectionState().String()
		transport.ICEGatheringState = pc.ICEGatheringState().String()
		populateICETransportDiagnostics(&transport, pc.GetStats())
	}

	snap := LiveDiagnosticsSnapshot{
		SessionID:    s.ID,
		SIPCallID:    sipCallID,
		State:        state,
		Direction:    direction,
		From:         from,
		To:           to,
		CreatedAt:    createdAt.Format(time.RFC3339),
		SampledAt:    now.UTC().Format(time.RFC3339Nano),
		SampledAtMs:  now.UnixMilli(),
		AudioCodec:   audioCodec,
		VideoCodec:   videoCodec,
		VideoQuality: s.VideoQualityCounters(),
		VideoIn: LiveMediaStreamStats{
			Packets:      s.liveMedia.videoInPackets.Load(),
			Bytes:        s.liveMedia.videoInBytes.Load(),
			Frames:       s.liveMedia.videoInFrames.Load(),
			Lost:         s.liveMedia.videoInLost.Load(),
			JitterMs:     round2(float64(s.liveMedia.videoInJitterUs.Load()) / 1000.0),
			Width:        inWidth,
			Height:       inHeight,
			LastPacketAt: formatUnixNanoOptional(s.liveMedia.videoInLastAt.Load()),
			Receiving:    isRecentlyActive(s.liveMedia.videoInLastAt.Load(), nowNs),
		},
		VideoOut: LiveMediaStreamStats{
			Packets:      s.liveMedia.videoOutPackets.Load(),
			Bytes:        s.liveMedia.videoOutBytes.Load(),
			Frames:       s.liveMedia.videoOutFrames.Load(),
			Lost:         s.liveMedia.videoOutLost.Load(),
			JitterMs:     round2(float64(s.liveMedia.videoOutJitterUs.Load()) / 1000.0),
			Width:        outWidth,
			Height:       outHeight,
			LastPacketAt: formatUnixNanoOptional(s.liveMedia.videoOutLastAt.Load()),
			Receiving:    isRecentlyActive(s.liveMedia.videoOutLastAt.Load(), nowNs),
		},
		AudioIn: LiveMediaStreamStats{
			Packets:      s.liveMedia.audioInPackets.Load(),
			Bytes:        s.liveMedia.audioInBytes.Load(),
			LastPacketAt: formatUnixNanoOptional(s.liveMedia.audioInLastAt.Load()),
			Receiving:    isRecentlyActive(s.liveMedia.audioInLastAt.Load(), nowNs),
		},
		AudioOut: LiveMediaStreamStats{
			Packets:      s.liveMedia.audioOutPackets.Load(),
			Bytes:        s.liveMedia.audioOutBytes.Load(),
			LastPacketAt: formatUnixNanoOptional(s.liveMedia.audioOutLastAt.Load()),
			Receiving:    isRecentlyActive(s.liveMedia.audioOutLastAt.Load(), nowNs),
		},
		Transport:         transport,
		PLISent:           pliSent,
		PLIResponse:       pliResponse,
		AudioRTCPRR:       int(s.AudioRTCPRRCount.Load()),
		AudioRTCPSR:       int(s.AudioRTCPSRCount.Load()),
		VideoRTCPRR:       int(s.VideoRTCPRRCount.Load()),
		VideoRTCPSR:       int(s.VideoRTCPSRCount.Load()),
		MediaForwardReady: mediaForwardReady,
		VideoRecovery:     videoRecovery,
		SwitchVideoGate:   switchVideoGate,
		Held:              held,
		RemoteHeld:        remoteHeld,
	}
	if !answeredAt.IsZero() {
		snap.AnsweredAt = answeredAt.Format(time.RFC3339)
	}
	if !lastPLISent.IsZero() {
		snap.LastPLISentAt = lastPLISent.Format(time.RFC3339)
	}
	if !lastKeyframe.IsZero() {
		snap.LastKeyframeAt = lastKeyframe.Format(time.RFC3339)
	}
	return snap
}

func populateICETransportDiagnostics(dst *LiveTransportDiagnostics, stats webrtc.StatsReport) {
	if dst == nil || len(stats) == 0 {
		return
	}
	var selectedPair *webrtc.ICECandidatePairStats
	candidates := make(map[string]webrtc.ICECandidateStats)
	for _, stat := range stats {
		switch typed := stat.(type) {
		case webrtc.ICECandidatePairStats:
			if typed.Nominated {
				c := typed
				selectedPair = &c
			}
		case webrtc.ICECandidateStats:
			candidates[typed.ID] = typed
		}
	}
	if selectedPair == nil {
		return
	}
	if selectedPair.CurrentRoundTripTime > 0 {
		rttMs := round2(selectedPair.CurrentRoundTripTime * 1000.0)
		dst.RTTMs = &rttMs
	}
	local, localOK := candidates[selectedPair.LocalCandidateID]
	remote, remoteOK := candidates[selectedPair.RemoteCandidateID]
	if localOK {
		dst.LocalCandidateType = local.CandidateType.String()
		dst.LocalProtocol = local.Protocol
	}
	if remoteOK {
		dst.RemoteCandidateType = remote.CandidateType.String()
		dst.RemoteProtocol = remote.Protocol
	}
	if localOK || remoteOK {
		if local.CandidateType == webrtc.ICECandidateTypeRelay || remote.CandidateType == webrtc.ICECandidateTypeRelay {
			dst.Route = "relay"
		} else {
			dst.Route = "direct"
		}
	}
}

func isRecentlyActive(lastNs, nowNs int64) bool {
	if lastNs <= 0 || nowNs < lastNs {
		return false
	}
	return time.Duration(nowNs-lastNs) <= liveReceivingWindow
}

func formatUnixNanoOptional(ns int64) string {
	if ns <= 0 {
		return ""
	}
	return time.Unix(0, ns).UTC().Format(time.RFC3339)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
