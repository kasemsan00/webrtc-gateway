package session

import "strings"

var knownCodecNames = map[string]string{
	"opus": "Opus",
	"red":  "Opus/RED",
	"h264": "H264",
	"h265": "H265",
	"hevc": "H265",
	"vp8":  "VP8",
	"vp9":  "VP9",
	"av1":  "AV1",
	"pcmu": "PCMU",
	"pcma": "PCMA",
	"g722": "G722",
}

func normalizeCodecName(mimeType string) string {
	trimmed := strings.TrimSpace(mimeType)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"audio/", "video/"} {
		if strings.HasPrefix(lower, prefix) {
			trimmed = strings.TrimSpace(trimmed[len(prefix):])
			break
		}
	}
	if trimmed == "" {
		return ""
	}
	if canonical, ok := knownCodecNames[strings.ToLower(trimmed)]; ok {
		return canonical
	}
	return trimmed
}

func resolveMediaCodecs(audioCodec string, sipOpusPT uint8, videoCodec, sipVideoCodec string, sipVideoPT uint8) (string, string) {
	if audioCodec == "" && sipOpusPT > 0 {
		audioCodec = "Opus"
	}
	if videoCodec == "" {
		if canonical := NormalizeVideoCodecName(sipVideoCodec); canonical != "" {
			videoCodec = canonical
		} else if sipVideoPT > 0 {
			videoCodec = "H264"
		}
	}
	return audioCodec, videoCodec
}

// SetMediaCodec records the negotiated WebRTC track codec name for audio or video.
func (s *Session) SetMediaCodec(kind, mimeType string) {
	name := normalizeCodecName(mimeType)
	if name == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case strings.EqualFold(kind, "audio"):
		s.AudioCodec = name
	case strings.EqualFold(kind, "video"):
		s.VideoCodec = name
	}
}

// GetMediaCodecs returns the negotiated audio and video codec names for the session,
// falling back to SIP payload type negotiation when WebRTC tracks have not arrived yet.
func (s *Session) GetMediaCodecs() (audioCodec, videoCodec string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return resolveMediaCodecs(s.AudioCodec, s.SIPOpusPT, s.VideoCodec, s.SIPVideoCodec, s.SIPVideoPT)
}
