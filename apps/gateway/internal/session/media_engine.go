package session

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/config"
)

const (
	h264ConstrainedBaselineProfile = "42e028"
	h264BaselineProfile            = "420028"

	mimeTypeAudioRED   = "audio/red"
	opusSDPFmtpLine    = "minptime=10;useinbandfec=1"
	audioOpusDefaultPT = webrtc.PayloadType(111)
	audioREDDefaultPT  = webrtc.PayloadType(63)
)

func h264CodecParameters(payloadType webrtc.PayloadType, profile string, packetizationMode uint8, feedback []webrtc.RTCPFeedback) webrtc.RTPCodecParameters {
	return webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:     webrtc.MimeTypeH264,
			ClockRate:    90000,
			SDPFmtpLine:  fmt.Sprintf("level-asymmetry-allowed=1;packetization-mode=%d;profile-level-id=%s", packetizationMode, profile),
			RTCPFeedback: feedback,
		},
		PayloadType: payloadType,
	}
}

func vp8CodecParameters(payloadType webrtc.PayloadType, feedback []webrtc.RTCPFeedback) webrtc.RTPCodecParameters {
	return webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:     webrtc.MimeTypeVP8,
			ClockRate:    90000,
			RTCPFeedback: feedback,
		},
		PayloadType: payloadType,
	}
}

func vp9CodecParameters(payloadType webrtc.PayloadType, profileID string, feedback []webrtc.RTCPFeedback) webrtc.RTPCodecParameters {
	return webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:     webrtc.MimeTypeVP9,
			ClockRate:    90000,
			SDPFmtpLine:  fmt.Sprintf("profile-id=%s", profileID),
			RTCPFeedback: feedback,
		},
		PayloadType: payloadType,
	}
}

func videoRTXCodecParameters(payloadType, associatedPayloadType webrtc.PayloadType) webrtc.RTPCodecParameters {
	return webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeRTX,
			ClockRate:   90000,
			SDPFmtpLine: fmt.Sprintf("apt=%d", associatedPayloadType),
		},
		PayloadType: payloadType,
	}
}

// videoRTCPFeedback is the H.264 feedback set advertised to the phone.
// REMB carries the bridged receiver ceiling alongside TWCC. transport-cc is
// advertised only when the TWCC sender interceptor is installed with it.
func videoRTCPFeedback(twccEnabled bool) []webrtc.RTCPFeedback {
	feedback := []webrtc.RTCPFeedback{
		{Type: "nack"},
		{Type: "nack", Parameter: "pli"},
		{Type: "ccm", Parameter: "fir"},
	}
	if twccEnabled {
		feedback = append(feedback, webrtc.RTCPFeedback{Type: "transport-cc"}, webrtc.RTCPFeedback{Type: "goog-remb"})
	}
	return feedback
}

func createCustomMediaEngineWithTWCC(twccEnabled bool) (*webrtc.MediaEngine, error) {
	m := &webrtc.MediaEngine{}

	feedback := videoRTCPFeedback(twccEnabled)

	// Register H.264 mode 1 first to preserve the outbound-call default, followed
	// by VP8 and VP9 (profile-id=0) for Asterisk 15–23 / WebRTC interoperability.
	// Incoming SIP calls override transceiver preference before CreateAnswer based
	// on the codec and H.264 mode negotiated with the SIP peer. Each primary video
	// payload type is paired with an RFC 4588 video/rtx codec so WebRTC NACK
	// retransmissions use a dedicated RTX SSRC instead of resending on the primary
	// media SSRC.
	videoCodecs := []webrtc.RTPCodecParameters{
		h264CodecParameters(96, h264ConstrainedBaselineProfile, 1, feedback),
		videoRTXCodecParameters(100, 96),
		h264CodecParameters(97, h264BaselineProfile, 1, feedback),
		videoRTXCodecParameters(101, 97),
		h264CodecParameters(98, h264ConstrainedBaselineProfile, 0, feedback),
		videoRTXCodecParameters(102, 98),
		h264CodecParameters(99, h264BaselineProfile, 0, feedback),
		videoRTXCodecParameters(103, 99),
		vp8CodecParameters(104, feedback),
		videoRTXCodecParameters(105, 104),
		vp9CodecParameters(106, "0", feedback),
		videoRTXCodecParameters(107, 106),
	}
	for _, codec := range videoCodecs {
		if err := m.RegisterCodec(codec, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
	}

	// Audio codecs: Opus (with In-band FEC enabled) and RFC 2198 Opus RED.
	// PCMU is intentionally omitted because the gateway's audio track and SIP
	// leg are Opus-only (no PCMU<->Opus transcoder).
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: opusSDPFmtpLine,
		},
		PayloadType: audioOpusDefaultPT,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}

	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    mimeTypeAudioRED,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: fmt.Sprintf("%d/%d", audioOpusDefaultPT, audioOpusDefaultPT),
		},
		PayloadType: audioREDDefaultPT,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}

	return m, nil
}

// newGatewayWebRTCAPI builds the PeerConnection API used for a new call and for
// a replacement PeerConnection. NACK retransmission stays on the gateway's
// own cache. RTCP SR/RR come from ConfigureRTCPReports. TWCC sender feedback
// is what lets the phone's availableOutgoingBitrate move. The SettingEngine
// carries the ICE gathering limits (interface/IP filters, NAT1To1, network
// types) so every PeerConnection advertises only reachable candidates.
func newGatewayWebRTCAPI(twccEnabled bool, sessionID string, ice config.WebRTCICEConfig) (*webrtc.API, error) {
	return newGatewayWebRTCAPIWithMux(twccEnabled, sessionID, ice, nil)
}

func newGatewayWebRTCAPIWithMux(twccEnabled bool, sessionID string, ice config.WebRTCICEConfig, mux *iceMuxSet, delivery ...*downlinkTWCC) (*webrtc.API, error) {
	mediaEngine, err := createCustomMediaEngineWithTWCC(twccEnabled)
	if err != nil {
		return nil, err
	}
	registry, err := gatewayInterceptorRegistry(twccEnabled, sessionID)
	if err != nil {
		return nil, err
	}
	if twccEnabled {
		if len(delivery) > 0 && delivery[0] != nil {
			registry.Add(delivery[0])
		}
		if err := registerTransportCC(mediaEngine); err != nil {
			return nil, err
		}
	}
	settingEngine, err := gatewaySettingEngineWithMux(ice, mux)
	if err != nil {
		return nil, err
	}
	// Each PeerConnection creates its own dedicated MediaEngine above, so skip
	// Pion's redundant deep copy on NewPeerConnection.
	settingEngine.DisableMediaEngineCopy(true)
	return webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(registry),
		webrtc.WithSettingEngine(settingEngine),
	), nil
}

// gatewayInterceptorRegistry is the interceptor chain installed on every
// gateway PeerConnection. browserFeedback is first so it sees RTP before the
// report interceptor and so RR writes pass through its accounting wrapper.
// rtxBypass brackets ConfigureRTCPReports so RFC 4588 RTX packets bypass
// SenderInterceptor and go straight to the SRTP writer without skewing primary
// SSRC SenderReport counters.
func gatewayInterceptorRegistry(twccEnabled bool, sessionID string) (*interceptor.Registry, error) {
	registry := &interceptor.Registry{}
	rtxBypass := newRTXBypassBridge()
	registry.Add(rtxBypass.innerFactory())
	registry.Add(&browserFeedbackFactory{sessionID: sessionID, twcc: twccEnabled})
	if err := webrtc.ConfigureRTCPReports(registry); err != nil {
		return nil, err
	}
	registry.Add(rtxBypass.outerFactory())
	return registry, nil
}

func registerTransportCC(mediaEngine *webrtc.MediaEngine) error {
	mediaEngine.RegisterFeedback(webrtc.RTCPFeedback{Type: webrtc.TypeRTCPFBTransportCC}, webrtc.RTPCodecTypeVideo)
	if err := mediaEngine.RegisterHeaderExtension(
		webrtc.RTPHeaderExtensionCapability{URI: transportCCURI}, webrtc.RTPCodecTypeVideo,
	); err != nil {
		return err
	}
	mediaEngine.RegisterFeedback(webrtc.RTCPFeedback{Type: webrtc.TypeRTCPFBTransportCC}, webrtc.RTPCodecTypeAudio)
	return mediaEngine.RegisterHeaderExtension(
		webrtc.RTPHeaderExtensionCapability{URI: transportCCURI}, webrtc.RTPCodecTypeAudio,
	)
}

type offeredVideoSection struct {
	mid       string
	rejected  bool
	payloads  []webrtc.PayloadType
	rtpMaps   map[webrtc.PayloadType]string
	fmtpLines map[webrtc.PayloadType]string
}

type preferredCodecTrack interface {
	SetPreferredCodec(webrtc.RTPCodecParameters)
}

type preferredRTXTrack interface {
	SetPreferredRTXPayloadType(webrtc.PayloadType)
}

func parseOfferedVideoSections(sdpText string) []offeredVideoSection {
	var sections []offeredVideoSection
	var current *offeredVideoSection
	for _, rawLine := range strings.Split(sdpText, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if strings.HasPrefix(line, "m=") {
			fields := strings.Fields(line)
			if len(fields) >= 4 && fields[0] == "m=video" {
				sec := offeredVideoSection{
					rejected:  fields[1] == "0",
					rtpMaps:   make(map[webrtc.PayloadType]string),
					fmtpLines: make(map[webrtc.PayloadType]string),
				}
				for _, field := range fields[3:] {
					value, err := strconv.Atoi(field)
					if err == nil && value >= 0 && value <= 127 {
						sec.payloads = append(sec.payloads, webrtc.PayloadType(value))
					}
				}
				sections = append(sections, sec)
				current = &sections[len(sections)-1]
			} else {
				current = nil
			}
			continue
		}
		if current == nil {
			continue
		}
		if current.mid == "" && strings.HasPrefix(line, "a=mid:") {
			current.mid = strings.TrimSpace(strings.TrimPrefix(line, "a=mid:"))
			continue
		}
		if payloadType, value, ok := parseSDPPayloadAttribute(line, "a=rtpmap:"); ok {
			current.rtpMaps[payloadType] = value
			continue
		}
		if payloadType, value, ok := parseSDPPayloadAttribute(line, "a=fmtp:"); ok {
			current.fmtpLines[payloadType] = value
		}
	}
	return sections
}

func (s offeredVideoSection) h264CodecForMode(mode uint8, preferredPT webrtc.PayloadType) (webrtc.RTPCodecParameters, bool) {
	if mode != 0 {
		mode = 1
	}
	feedback := videoRTCPFeedback(true)
	var first webrtc.RTPCodecParameters
	foundFirst := false
	for _, payloadType := range s.payloads {
		rtpMap := strings.Fields(s.rtpMaps[payloadType])
		if len(rtpMap) == 0 || !strings.EqualFold(rtpMap[0], "H264/90000") {
			continue
		}
		fmtpLine := s.fmtpLines[payloadType]
		if h264PacketizationModeFromFMTP(fmtpLine) != mode {
			continue
		}
		codec := webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:     webrtc.MimeTypeH264,
				ClockRate:    90000,
				SDPFmtpLine:  fmtpLine,
				RTCPFeedback: feedback,
			},
			PayloadType: payloadType,
		}
		if preferredPT != 0 && payloadType == preferredPT {
			return codec, true
		}
		if !foundFirst {
			first = codec
			foundFirst = true
		}
	}
	return first, foundFirst
}

func (s offeredVideoSection) vp8Codec(preferredPT webrtc.PayloadType) (webrtc.RTPCodecParameters, bool) {
	feedback := videoRTCPFeedback(true)
	var first webrtc.RTPCodecParameters
	foundFirst := false
	for _, payloadType := range s.payloads {
		rtpMap := strings.Fields(s.rtpMaps[payloadType])
		if len(rtpMap) == 0 || !strings.EqualFold(rtpMap[0], "VP8/90000") {
			continue
		}
		codec := webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:     webrtc.MimeTypeVP8,
				ClockRate:    90000,
				SDPFmtpLine:  s.fmtpLines[payloadType],
				RTCPFeedback: feedback,
			},
			PayloadType: payloadType,
		}
		if preferredPT != 0 && payloadType == preferredPT {
			return codec, true
		}
		if !foundFirst {
			first = codec
			foundFirst = true
		}
	}
	return first, foundFirst
}

func vp9ProfileIDFromFMTP(fmtpLine string) string {
	for _, parameter := range strings.Split(fmtpLine, ";") {
		parts := strings.SplitN(parameter, "=", 2)
		if len(parts) == 2 && strings.EqualFold(strings.TrimSpace(parts[0]), "profile-id") {
			return strings.TrimSpace(parts[1])
		}
	}
	return "0"
}

func (s offeredVideoSection) vp9Codec(preferredPT webrtc.PayloadType) (webrtc.RTPCodecParameters, bool) {
	feedback := videoRTCPFeedback(true)
	var firstProfile0 webrtc.RTPCodecParameters
	foundProfile0 := false
	var firstAny webrtc.RTPCodecParameters
	foundAny := false
	for _, payloadType := range s.payloads {
		rtpMap := strings.Fields(s.rtpMaps[payloadType])
		if len(rtpMap) == 0 || !strings.EqualFold(rtpMap[0], "VP9/90000") {
			continue
		}
		fmtpLine := s.fmtpLines[payloadType]
		profileID := vp9ProfileIDFromFMTP(fmtpLine)
		codec := webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:     webrtc.MimeTypeVP9,
				ClockRate:    90000,
				SDPFmtpLine:  fmtpLine,
				RTCPFeedback: feedback,
			},
			PayloadType: payloadType,
		}
		if preferredPT != 0 && payloadType == preferredPT && profileID == "0" {
			return codec, true
		}
		if profileID == "0" && !foundProfile0 {
			firstProfile0 = codec
			foundProfile0 = true
		}
		if !foundAny {
			firstAny = codec
			foundAny = true
		}
	}
	if foundProfile0 {
		return firstProfile0, true
	}
	return firstAny, foundAny
}

func (s offeredVideoSection) codecForName(codecName string, h264Mode uint8, preferredPT webrtc.PayloadType) (webrtc.RTPCodecParameters, bool) {
	switch NormalizeVideoCodecName(codecName) {
	case VideoCodecVP8:
		return s.vp8Codec(preferredPT)
	case VideoCodecVP9:
		return s.vp9Codec(preferredPT)
	case VideoCodecH264:
		return s.h264CodecForMode(h264Mode, preferredPT)
	default:
		return webrtc.RTPCodecParameters{}, false
	}
}

func (s offeredVideoSection) orderedSupportedCodecNames() []string {
	seen := make(map[string]bool, 3)
	var ordered []string
	for _, payloadType := range s.payloads {
		rtpMap := strings.Fields(s.rtpMaps[payloadType])
		if len(rtpMap) == 0 {
			continue
		}
		var name string
		switch {
		case strings.EqualFold(rtpMap[0], "H264/90000"):
			name = VideoCodecH264
		case strings.EqualFold(rtpMap[0], "VP8/90000"):
			name = VideoCodecVP8
		case strings.EqualFold(rtpMap[0], "VP9/90000"):
			name = VideoCodecVP9
		}
		if name != "" && !seen[name] {
			seen[name] = true
			ordered = append(ordered, name)
		}
	}
	return ordered
}

func (s offeredVideoSection) rtxCodecForPrimary(primaryPT webrtc.PayloadType) (webrtc.RTPCodecParameters, bool) {
	if primaryPT == 0 {
		return webrtc.RTPCodecParameters{}, false
	}
	for _, payloadType := range s.payloads {
		rtpMap := strings.Fields(s.rtpMaps[payloadType])
		if len(rtpMap) == 0 || !strings.EqualFold(rtpMap[0], "rtx/90000") {
			continue
		}
		fmtpLine := s.fmtpLines[payloadType]
		aptPT, ok := rtxAssociatedPayloadTypeFromFMTP(fmtpLine)
		if !ok || aptPT != primaryPT {
			continue
		}
		return webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:    webrtc.MimeTypeRTX,
				ClockRate:   90000,
				SDPFmtpLine: fmtpLine,
			},
			PayloadType: payloadType,
		}, true
	}
	return webrtc.RTPCodecParameters{}, false
}

func rtxAssociatedPayloadTypeFromFMTP(fmtpLine string) (webrtc.PayloadType, bool) {
	for _, parameter := range strings.Split(fmtpLine, ";") {
		parts := strings.SplitN(parameter, "=", 2)
		if len(parts) == 2 && strings.EqualFold(strings.TrimSpace(parts[0]), "apt") {
			value, err := strconv.Atoi(strings.TrimSpace(parts[1]))
			if err == nil && value >= 0 && value <= 127 {
				return webrtc.PayloadType(value), true
			}
		}
	}
	return 0, false
}

func offeredH264CodecForPacketizationMode(offerSDP string, mode uint8) (webrtc.RTPCodecParameters, error) {
	if mode != 0 {
		mode = 1
	}
	sections := parseOfferedVideoSections(offerSDP)
	var first webrtc.RTPCodecParameters
	foundAny := false
	for _, sec := range sections {
		if sec.rejected {
			continue
		}
		codec, ok := sec.h264CodecForMode(mode, 0)
		if !ok {
			return webrtc.RTPCodecParameters{}, fmt.Errorf("WebRTC offer has no H264 packetization-mode=%d codec", mode)
		}
		if !foundAny {
			first = codec
			foundAny = true
		}
	}
	if !foundAny {
		return webrtc.RTPCodecParameters{}, fmt.Errorf("WebRTC offer has no H264 packetization-mode=%d codec", mode)
	}
	return first, nil
}

func localVideoPayloadByMid(pc *webrtc.PeerConnection) map[string]webrtc.PayloadType {
	if pc == nil {
		return nil
	}
	local := pc.LocalDescription()
	if local == nil || local.SDP == "" {
		return nil
	}
	byMid := make(map[string]webrtc.PayloadType)
	for _, sec := range parseOfferedVideoSections(local.SDP) {
		if sec.rejected || sec.mid == "" || len(sec.payloads) == 0 {
			continue
		}
		for _, pt := range sec.payloads {
			rtpMap := strings.Fields(sec.rtpMaps[pt])
			if len(rtpMap) > 0 && (strings.EqualFold(rtpMap[0], "H264/90000") ||
				strings.EqualFold(rtpMap[0], "VP8/90000") ||
				strings.EqualFold(rtpMap[0], "VP9/90000")) {
				byMid[sec.mid] = pt
				break
			}
		}
	}
	return byMid
}

func parseSDPPayloadAttribute(line, prefix string) (webrtc.PayloadType, string, bool) {
	if !strings.HasPrefix(strings.ToLower(line), prefix) {
		return 0, "", false
	}
	parts := strings.SplitN(line[len(prefix):], " ", 2)
	if len(parts) != 2 {
		return 0, "", false
	}
	value, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || value < 0 || value > 127 {
		return 0, "", false
	}
	return webrtc.PayloadType(value), strings.TrimSpace(parts[1]), true
}

func h264PacketizationModeFromFMTP(fmtpLine string) uint8 {
	for _, parameter := range strings.Split(fmtpLine, ";") {
		parts := strings.SplitN(parameter, "=", 2)
		if len(parts) == 2 && strings.EqualFold(strings.TrimSpace(parts[0]), "packetization-mode") {
			if strings.TrimSpace(parts[1]) == "1" {
				return 1
			}
			return 0
		}
	}
	return 0
}

// PreferWebRTCH264PacketizationMode restricts every active video transceiver to
// a compatible codec/PT from its own m=video section in the WebRTC offer for
// the RFC 6184 mode negotiated on the SIP leg, preserving any previously
// answered payload type on that mid when still offered. This must run after
// SetRemoteDescription and before CreateAnswer so both the answer SDP and
// bound local tracks use the offerer's exact per-section payload mapping.
// Audio-only offers have no video m-line and must not fail H264 selection.
func PreferWebRTCH264PacketizationMode(pc *webrtc.PeerConnection, offerSDP string, mode uint8) error {
	_, err := PreferWebRTCH264PacketizationModeForSession(nil, pc, offerSDP, mode)
	return err
}

func offeredVideoCodecForAllActiveSections(sections []offeredVideoSection, codecName string, h264Mode uint8) (webrtc.RTPCodecParameters, bool) {
	var first webrtc.RTPCodecParameters
	foundAny := false
	for _, sec := range sections {
		if sec.rejected {
			continue
		}
		codec, ok := sec.codecForName(codecName, h264Mode, 0)
		if !ok {
			return webrtc.RTPCodecParameters{}, false
		}
		if !foundAny {
			first = codec
			foundAny = true
		}
	}
	return first, foundAny
}

func selectWebRTCVideoCodec(s *Session, sections []offeredVideoSection, mode uint8) (selectedCodec string, effectiveMode uint8, fallbackCodec webrtc.RTPCodecParameters, err error) {
	effectiveMode = mode
	if effectiveMode != 0 {
		effectiveMode = 1
	}

	tryCodec := func(codecName string) (webrtc.RTPCodecParameters, uint8, bool) {
		canonical := NormalizeVideoCodecName(codecName)
		if canonical == "" {
			return webrtc.RTPCodecParameters{}, effectiveMode, false
		}
		if canonical == VideoCodecH264 {
			if c, ok := offeredVideoCodecForAllActiveSections(sections, VideoCodecH264, effectiveMode); ok {
				return c, effectiveMode, true
			}
			if effectiveMode == 0 {
				// Clients such as Android Hardware MediaCodec H.264 often advertise only
				// packetization-mode=1. Fall back to mode=1 on the WebRTC leg and let the
				// WebRTC->SIP path forward MTU-safe FU-A packets directly instead of
				// reassembling oversized >MTU UDP datagrams.
				if c, ok := offeredVideoCodecForAllActiveSections(sections, VideoCodecH264, 1); ok {
					return c, 1, true
				}
			}
			return webrtc.RTPCodecParameters{}, effectiveMode, false
		}
		if c, ok := offeredVideoCodecForAllActiveSections(sections, canonical, 1); ok {
			return c, effectiveMode, true
		}
		return webrtc.RTPCodecParameters{}, effectiveMode, false
	}

	// 1. If the session already locked a video codec (mid-call renegotiation,
	// resume, or inbound call after codec lock), keep that codec.
	if s != nil && s.HasExplicitSIPVideoCodec() {
		locked := s.GetSIPVideoCodec()
		if c, resolvedMode, ok := tryCodec(locked); ok {
			return locked, resolvedMode, c, nil
		}
		return "", effectiveMode, webrtc.RTPCodecParameters{}, fmt.Errorf("WebRTC offer has no %s video codec", locked)
	}

	// Collect client-offered supported codecs in m=video preference order from
	// the first active video section.
	var clientOrder []string
	for _, sec := range sections {
		if !sec.rejected {
			clientOrder = sec.orderedSupportedCodecNames()
			break
		}
	}

	// 2. If an inbound SIP INVITE already listed its offered codecs, pick the
	// first client-preferred codec that the SIP peer also offered.
	if s != nil {
		if sipOffered := s.GetSIPOfferedVideoCodecs(); len(sipOffered) > 0 {
			allowed := make(map[string]bool, len(sipOffered))
			for _, name := range sipOffered {
				allowed[name] = true
			}
			for _, candidate := range clientOrder {
				if !allowed[candidate] {
					continue
				}
				if c, resolvedMode, ok := tryCodec(candidate); ok {
					return candidate, resolvedMode, c, nil
				}
			}
			return "", effectiveMode, webrtc.RTPCodecParameters{}, fmt.Errorf("WebRTC offer has no video codec matching SIP offer (%s)", strings.Join(sipOffered, ","))
		}
	}

	// 3. Outbound call (or session-less helper): honor the client's first
	// supported video codec in SDP order (H264, VP8, or VP9).
	for _, candidate := range clientOrder {
		if c, resolvedMode, ok := tryCodec(candidate); ok {
			return candidate, resolvedMode, c, nil
		}
	}

	return "", effectiveMode, webrtc.RTPCodecParameters{}, fmt.Errorf("WebRTC offer has no supported video codec (H264/VP8/VP9) for mode=%d", effectiveMode)
}

func PreferWebRTCH264PacketizationModeForSession(s *Session, pc *webrtc.PeerConnection, offerSDP string, mode uint8) (uint8, error) {
	if pc != nil {
		preferWebRTCAudioCodecs(pc, offerSDP)
	}
	if !AnalyzeOfferVideo(offerSDP).HasVideoMLine {
		return mode, nil
	}
	if pc == nil {
		return mode, fmt.Errorf("peer connection not available")
	}
	sections := parseOfferedVideoSections(offerSDP)
	selectedCodec, effectiveMode, fallbackCodec, err := selectWebRTCVideoCodec(s, sections, mode)
	if err != nil {
		return mode, err
	}
	if s != nil {
		s.SetSIPVideoCodec(selectedCodec)
		s.SetMediaCodec("video", fallbackCodec.MimeType)
		s.SetWebRTCMode0FallbackToMode1(selectedCodec == VideoCodecH264 && mode == 0 && effectiveMode == 1)
	}
	sectionByMid := make(map[string]offeredVideoSection, len(sections))
	var activeSections []offeredVideoSection
	for _, sec := range sections {
		if sec.mid != "" {
			sectionByMid[sec.mid] = sec
		}
		if !sec.rejected {
			activeSections = append(activeSections, sec)
		}
	}
	existingPTByMid := localVideoPayloadByMid(pc)

	videoIndex := 0
	for _, transceiver := range pc.GetTransceivers() {
		if transceiver.Kind() != webrtc.RTPCodecTypeVideo {
			continue
		}
		mid := transceiver.Mid()
		codec := fallbackCodec
		var rtxCodec webrtc.RTPCodecParameters
		hasRTX := false
		matchedSection := false
		if mid != "" {
			if sec, ok := sectionByMid[mid]; ok {
				if sec.rejected {
					videoIndex++
					continue
				}
				if c, ok := sec.codecForName(selectedCodec, effectiveMode, existingPTByMid[mid]); ok {
					codec = c
					rtxCodec, hasRTX = sec.rtxCodecForPrimary(c.PayloadType)
					matchedSection = true
				}
			}
		}
		if !matchedSection && videoIndex < len(activeSections) {
			sec := activeSections[videoIndex]
			if c, ok := sec.codecForName(selectedCodec, effectiveMode, existingPTByMid[sec.mid]); ok {
				codec = c
				rtxCodec, hasRTX = sec.rtxCodecForPrimary(c.PayloadType)
			}
		}
		videoIndex++

		prefs := []webrtc.RTPCodecParameters{codec}
		if hasRTX {
			prefs = append(prefs, rtxCodec)
		}
		if err := transceiver.SetCodecPreferences(prefs); err != nil {
			return effectiveMode, fmt.Errorf("set %s video codec preference: %w", selectedCodec, err)
		}
		if sender := transceiver.Sender(); sender != nil {
			if pinned, ok := sender.Track().(preferredCodecTrack); ok {
				pinned.SetPreferredCodec(codec)
			}
			if rtxPinned, ok := sender.Track().(preferredRTXTrack); ok {
				if hasRTX {
					rtxPinned.SetPreferredRTXPayloadType(rtxCodec.PayloadType)
				} else {
					rtxPinned.SetPreferredRTXPayloadType(0)
				}
			}
		}
	}
	return effectiveMode, nil
}
