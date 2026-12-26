package session

import (
	"strings"

	"github.com/pion/webrtc/v4"
)

const (
	VideoCodecH264 = "H264"
	VideoCodecVP8  = "VP8"
	VideoCodecVP9  = "VP9"
)

// NormalizeVideoCodecName maps a MIME type, rtpmap encoding name, or codec
// label to one of the gateway's supported canonical video codec names
// ("H264", "VP8", "VP9"), or "" if unsupported.
func NormalizeVideoCodecName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	lower = strings.TrimPrefix(lower, "video/")
	if idx := strings.IndexByte(lower, '/'); idx >= 0 {
		lower = lower[:idx]
	}
	switch strings.TrimSpace(lower) {
	case "h264":
		return VideoCodecH264
	case "vp8":
		return VideoCodecVP8
	case "vp9":
		return VideoCodecVP9
	default:
		return ""
	}
}

// VideoCodecMimeType returns the pion WebRTC MIME type for a canonical video codec.
func VideoCodecMimeType(codec string) string {
	switch NormalizeVideoCodecName(codec) {
	case VideoCodecVP8:
		return webrtc.MimeTypeVP8
	case VideoCodecVP9:
		return webrtc.MimeTypeVP9
	default:
		return webrtc.MimeTypeH264
	}
}

// DefaultSIPVideoPayloadType returns the default dynamic RTP payload type used
// on outbound SIP offers before a peer assigns one.
func DefaultSIPVideoPayloadType(codec string) uint8 {
	switch NormalizeVideoCodecName(codec) {
	case VideoCodecVP8:
		return 100
	case VideoCodecVP9:
		return 108
	default:
		return defaultSIPVideoPayloadType
	}
}

// IsVP8Keyframe inspects an RFC 7741 VP8 RTP payload and returns true when it
// begins a keyframe (S=1, PID=0, and bitstream frame_type P=0).
func IsVP8Keyframe(payload []byte) bool {
	if len(payload) < 2 {
		return false
	}
	b0 := payload[0]
	// S (Start of VP8 partition) must be 1 and PID must be 0.
	if b0&0x10 == 0 || b0&0x07 != 0 {
		return false
	}
	offset := 1
	if b0&0x80 != 0 { // X: extended control bits present
		if offset >= len(payload) {
			return false
		}
		ext := payload[offset]
		offset++
		if ext&0x80 != 0 { // I: PictureID present
			if offset >= len(payload) {
				return false
			}
			if payload[offset]&0x80 != 0 { // M: 15-bit PictureID
				offset += 2
			} else {
				offset++
			}
		}
		if ext&0x40 != 0 { // L: TL0PICIDX present
			offset++
		}
		if ext&0x30 != 0 { // T or K: TID/Y/KEYIDX present
			offset++
		}
	}
	if offset >= len(payload) {
		return false
	}
	// First bit (LSB) of VP8 bitstream payload is P: 0 = keyframe, 1 = interframe.
	return payload[offset]&0x01 == 0
}

// IsVP9Keyframe inspects an RFC 9628 VP9 RTP payload descriptor and returns true
// when it begins a keyframe (P=0 inter-picture predicted flag clear, and B=1
// start of frame).
func IsVP9Keyframe(payload []byte) bool {
	if len(payload) < 1 {
		return false
	}
	b0 := payload[0]
	isInterFrame := b0&0x40 != 0
	isStartOfFrame := b0&0x08 != 0
	return !isInterFrame && isStartOfFrame
}

// IsH264Keyframe inspects an RFC 6184 H.264 RTP payload and returns true when
// it starts an IDR slice (single NAL type 5, FU-A start of type 5, or STAP-A
// containing type 5).
func IsH264Keyframe(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	nalType := payload[0] & 0x1F
	switch nalType {
	case 5:
		return true
	case 28:
		return len(payload) > 1 && (payload[1]&0x80) != 0 && (payload[1]&0x1F) == 5
	case 24:
		for _, nal := range splitSTAPA(payload[1:]) {
			if len(nal) > 0 && (nal[0]&0x1F) == 5 {
				return true
			}
		}
	}
	return false
}

// IsVideoKeyframe returns true when payload starts a keyframe for the given codec.
func IsVideoKeyframe(codec string, payload []byte) bool {
	switch NormalizeVideoCodecName(codec) {
	case VideoCodecVP8:
		return IsVP8Keyframe(payload)
	case VideoCodecVP9:
		return IsVP9Keyframe(payload)
	default:
		return IsH264Keyframe(payload)
	}
}

// SetSIPVideoCodec stores the canonical video codec ("H264", "VP8", "VP9")
// negotiated for the session. Empty or unsupported values are ignored.
func (s *Session) SetSIPVideoCodec(codec string) {
	if s == nil {
		return
	}
	canonical := NormalizeVideoCodecName(codec)
	if canonical == "" {
		return
	}
	s.mu.Lock()
	s.SIPVideoCodec = canonical
	s.mu.Unlock()
}

// GetSIPVideoCodec returns the canonical video codec negotiated for the
// session, defaulting to "H264" when unset.
func (s *Session) GetSIPVideoCodec() string {
	if s == nil {
		return VideoCodecH264
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sipVideoCodecLocked()
}

func (s *Session) sipVideoCodecLocked() string {
	if canonical := NormalizeVideoCodecName(s.SIPVideoCodec); canonical != "" {
		return canonical
	}
	return VideoCodecH264
}

// HasExplicitSIPVideoCodec reports whether a video codec has already been
// locked on this session.
func (s *Session) HasExplicitSIPVideoCodec() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return NormalizeVideoCodecName(s.SIPVideoCodec) != ""
}

// IsNonH264Video reports whether this session is actively using VP8 or VP9
// rather than H.264.
func (s *Session) IsNonH264Video() bool {
	codec := s.GetSIPVideoCodec()
	return codec == VideoCodecVP8 || codec == VideoCodecVP9
}

// SetSIPOfferedVideoCodecs records the ordered list of supported video codecs
// advertised by an inbound SIP INVITE so WebRTC answer negotiation can pick
// the best intersection with the client's offer.
func (s *Session) SetSIPOfferedVideoCodecs(codecs []string) {
	if s == nil {
		return
	}
	seen := make(map[string]bool, len(codecs))
	normalized := make([]string, 0, len(codecs))
	for _, raw := range codecs {
		c := NormalizeVideoCodecName(raw)
		if c != "" && !seen[c] {
			seen[c] = true
			normalized = append(normalized, c)
		}
	}
	s.mu.Lock()
	s.sipOfferedVideoCodecs = normalized
	s.mu.Unlock()
}

// GetSIPOfferedVideoCodecs returns a copy of the inbound SIP INVITE's
// supported video codec list.
func (s *Session) GetSIPOfferedVideoCodecs() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.sipOfferedVideoCodecs) == 0 {
		return nil
	}
	return append([]string(nil), s.sipOfferedVideoCodecs...)
}
