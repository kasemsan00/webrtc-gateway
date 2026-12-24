package session

import (
	"time"
	"webrtc-sip-gateway/internal/buildinfo"
)

type incidentState struct {
	iceRoute                         string
	highRTT                          bool
	terminal                         string
	instance                         string
	sipCode                          int
	audioGap, videoGap, reconnecting bool
}
type Pulse struct {
	AudioAsymmetric bool     `json:"audioAsymmetric"`
	ICERoute        string   `json:"iceRoute,omitempty"`
	RTT             *float64 `json:"rtt,omitempty"`
	HighRTT         bool     `json:"highRTT"`

	ICE          string    `json:"ice,omitempty"`
	Held         bool      `json:"held"`
	RemoteHeld   bool      `json:"remoteHeld"`
	AudioIn      int64     `json:"audioIn"`
	AudioOut     int64     `json:"audioOut"`
	VideoIn      int64     `json:"videoIn"`
	VideoOut     int64     `json:"videoOut"`
	Bytes        [4]uint64 `json:"bytes"`
	Frames       [2]uint64 `json:"frames"`
	AudioGap     bool      `json:"audioGap"`
	VideoGap     bool      `json:"videoGap"`
	Reconnecting bool      `json:"reconnecting"`
}

func (s *Session) SetDecision(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.incident.terminal = reason
}
func (s *Session) SetInviteResult(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.incident.sipCode = code
}
func (s *Session) SetGatewayInstance(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.incident.instance = id
}

// Only compare packet ages. This does not claim a decoder failure or audible silence.
// An unseen direction may be intentionally disabled. -1 means no sample.
func (s *Session) MediaPulse(now time.Time, record bool) Pulse {
	s.mu.RLock()
	held, remote, pc, state, answered := s.Held, s.RemoteHeld, s.PeerConnection, s.State, s.answeredAt
	s.mu.RUnlock()
	age := func(t int64) int64 {
		if t == 0 {
			return -1
		}
		return max(0, now.Sub(time.Unix(0, t)).Milliseconds())
	}
	m := &s.liveMedia
	p := Pulse{Held: held, RemoteHeld: remote, Reconnecting: state == StateReconnecting,
		AudioIn: age(m.audioInLastAt.Load()), AudioOut: age(m.audioOutLastAt.Load()), VideoIn: age(m.videoInLastAt.Load()), VideoOut: age(m.videoOutLastAt.Load()),
		Bytes: [4]uint64{m.audioInBytes.Load(), m.audioOutBytes.Load(), m.videoInBytes.Load(), m.videoOutBytes.Load()}, Frames: [2]uint64{m.videoInFrames.Load(), m.videoOutFrames.Load()}}
	if pc != nil {
		p.ICE = pc.ICEConnectionState().String()
		if sc := pc.SCTP(); sc != nil {
			if dt := sc.Transport(); dt != nil {
				if ice := dt.ICETransport(); ice != nil {
					if pair, err := ice.GetSelectedCandidatePair(); err == nil && pair != nil && pair.Local != nil && pair.Remote != nil {
						p.ICERoute = "direct"
						if pair.Local.Typ.String() == "relay" || pair.Remote.Typ.String() == "relay" {
							p.ICERoute = "relay"
						}
					}
					if st, ok := ice.GetSelectedCandidatePairStats(); ok && st.CurrentRoundTripTime > 0 {
						ms := round2(st.CurrentRoundTripTime * 1000)
						p.RTT = &ms
						p.HighRTT = ms > 300
					}
				}
			}
		}
	}
	if state == StateActive && !held && !remote && !answered.IsZero() && now.Sub(answered) >= 8*time.Second {
		p.AudioAsymmetric = (p.AudioIn < 0 && p.AudioOut >= 0 && p.AudioOut < 2000) || (p.AudioOut < 0 && p.AudioIn >= 0 && p.AudioIn < 2000)
		p.AudioGap = p.AudioIn >= 8000 || p.AudioOut >= 8000
		p.VideoGap = p.VideoIn >= 8000 || p.VideoOut >= 8000
	}
	if record {
		s.mu.Lock()
		if p.ICERoute != "" {
			s.incident.iceRoute = p.ICERoute
		}
		s.incident.highRTT = s.incident.highRTT || p.HighRTT
		s.incident.audioGap = s.incident.audioGap || p.AudioGap || p.AudioAsymmetric
		s.incident.videoGap = s.incident.videoGap || p.VideoGap
		s.incident.reconnecting = s.incident.reconnecting || p.Reconnecting
		s.mu.Unlock()
	}
	return p
}

var releaseVersion = buildinfo.Get().Version

func (s *Session) AddCallEvidence(meta map[string]any) {
	s.ClientInfo().AddToMeta(meta)
	s.mu.RLock()
	defer s.mu.RUnlock()
	meta["gatewayVersion"] = releaseVersion
	if s.SIPDomain != "" && s.SIPAuthMode == "trunk" {
		meta["sipServer"] = s.SIPDomain
	}
	if !s.answeredAt.IsZero() {
		meta["answeredAt"] = s.answeredAt.UTC().Format(time.RFC3339Nano)
	}
	if s.AudioCodec != "" {
		meta["audioCodec"] = s.AudioCodec
	}
	if s.VideoCodec != "" {
		meta["videoCodec"] = s.VideoCodec
	}
	i := s.incident
	if i.iceRoute != "" {
		meta["iceRoute"] = i.iceRoute
	}
	if i.highRTT {
		meta["highRTT"] = true
	}
	if s.EndReason != "" {
		meta["cause"] = s.EndReason
	}
	if i.terminal != "" {
		meta["decision"] = i.terminal
	}
	if i.instance != "" {
		meta["instance"] = i.instance
	}
	if i.sipCode != 0 {
		meta["sipCode"] = i.sipCode
	}
	if i.audioGap {
		meta["audioGap"] = true
	}
	if i.videoGap {
		meta["videoGap"] = true
	}
	if i.reconnecting {
		meta["reconnecting"] = true
	}
}

func (s *Session) OperatorState() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.State == StateActive {
		if s.Held {
			return "held"
		}
		if s.RemoteHeld {
			return "remote hold"
		}
	}
	return string(s.State)
}
