package session

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

const (
	maxAudioREDRedundancy = 2
	maxAudioREDTSOffset   = (1 << 14) - 1 // 16383 ticks (~341ms at 48kHz)
	maxAudioREDBlockLen   = (1 << 10) - 1 // 1023 bytes
)

// AudioEgressTrack is a local WebRTC audio track that accepts raw RTP bytes.
// Both *RedAudioTrack (production) and *webrtc.TrackLocalStaticRTP (tests)
// satisfy it.
type AudioEgressTrack interface {
	webrtc.TrackLocal
	Write(b []byte) (int, error)
}

type redOpusFrame struct {
	timestamp uint32
	payload   []byte
}

type redAudioBlock struct {
	payloadType uint8
	timestamp   uint32
	payload     []byte
}

type redAudioBinding struct {
	id           string
	ssrc         webrtc.SSRC
	opusPT       webrtc.PayloadType
	redPT        webrtc.PayloadType
	maxRedundant int
	writeStream  webrtc.TrackLocalWriter
}

var redAudioPacketPool = sync.Pool{
	New: func() any {
		return &rtp.Packet{}
	},
}

// RedAudioTrack is a pion webrtc.TrackLocal for audio that wraps outbound SIP
// Opus frames in RFC 2198 audio/red when the WebRTC peer negotiated RED, and
// writes plain Opus RTP identically to TrackLocalStaticRTP when RED was not
// negotiated.
type RedAudioTrack struct {
	mu       sync.Mutex
	id       string
	streamID string
	bindings []redAudioBinding
	history  []redOpusFrame
}

func newRedAudioTrack(id, streamID string) *RedAudioTrack {
	return &RedAudioTrack{
		id:       id,
		streamID: streamID,
	}
}

func (t *RedAudioTrack) Bind(ctx webrtc.TrackLocalContext) (webrtc.RTPCodecParameters, error) {
	codecs := ctx.CodecParameters()

	var opusCodec webrtc.RTPCodecParameters
	hasOpus := false
	for _, c := range codecs {
		if strings.EqualFold(c.MimeType, webrtc.MimeTypeOpus) {
			opusCodec = c
			hasOpus = true
			break
		}
	}
	if !hasOpus {
		return webrtc.RTPCodecParameters{}, webrtc.ErrUnsupportedCodec
	}

	var redCodec webrtc.RTPCodecParameters
	hasRED := false
	maxRedundant := 1
	for _, c := range codecs {
		if !strings.EqualFold(c.MimeType, mimeTypeAudioRED) {
			continue
		}
		if depth, ok := audioREDRedundancyForOpus(c.SDPFmtpLine, opusCodec.PayloadType); ok {
			redCodec = c
			hasRED = true
			maxRedundant = depth
			break
		}
	}

	binding := redAudioBinding{
		id:           ctx.ID(),
		ssrc:         ctx.SSRC(),
		opusPT:       opusCodec.PayloadType,
		maxRedundant: maxRedundant,
		writeStream:  ctx.WriteStream(),
	}
	chosen := opusCodec
	if hasRED {
		binding.redPT = redCodec.PayloadType
		chosen = redCodec
	}

	t.mu.Lock()
	t.bindings = append(t.bindings, binding)
	t.mu.Unlock()

	return chosen, nil
}

func (t *RedAudioTrack) Unbind(ctx webrtc.TrackLocalContext) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	for i := range t.bindings {
		if t.bindings[i].id == ctx.ID() {
			t.bindings[i] = t.bindings[len(t.bindings)-1]
			t.bindings = t.bindings[:len(t.bindings)-1]
			return nil
		}
	}
	return webrtc.ErrUnbindFailed
}

func (t *RedAudioTrack) ID() string              { return t.id }
func (t *RedAudioTrack) RID() string             { return "" }
func (t *RedAudioTrack) StreamID() string        { return t.streamID }
func (t *RedAudioTrack) Kind() webrtc.RTPCodecType { return webrtc.RTPCodecTypeAudio }

func (t *RedAudioTrack) Write(b []byte) (int, error) {
	packet := redAudioPacketPool.Get().(*rtp.Packet)
	defer func() {
		*packet = rtp.Packet{}
		redAudioPacketPool.Put(packet)
	}()
	if err := packet.Unmarshal(b); err != nil {
		return 0, err
	}
	if err := t.writeRTP(packet); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (t *RedAudioTrack) WriteRTP(p *rtp.Packet) error {
	packet := redAudioPacketPool.Get().(*rtp.Packet)
	defer func() {
		*packet = rtp.Packet{}
		redAudioPacketPool.Put(packet)
	}()
	*packet = *p
	return t.writeRTP(packet)
}

func (t *RedAudioTrack) writeRTP(packet *rtp.Packet) error {
	t.mu.Lock()
	if len(t.bindings) == 0 {
		t.mu.Unlock()
		return nil
	}
	bindings := append([]redAudioBinding(nil), t.bindings...)
	var prevFrames []redOpusFrame
	if len(t.history) > 0 {
		prevFrames = append([]redOpusFrame(nil), t.history...)
	}
	if len(packet.Payload) > 0 {
		t.recordHistoryLocked(packet.Header.Timestamp, packet.Payload)
	}
	t.mu.Unlock()

	var writeErrs []error
	for _, binding := range bindings {
		header := packet.Header
		header.SSRC = uint32(binding.ssrc)
		if packet.PaddingSize != 0 && header.PaddingSize == 0 {
			header.PaddingSize = packet.PaddingSize
		}
		if binding.redPT != 0 && len(packet.Payload) > 0 {
			header.PayloadType = uint8(binding.redPT)
			redPayload := packAudioRED(uint8(binding.opusPT), header.Timestamp, packet.Payload, prevFrames, binding.maxRedundant)
			if _, err := binding.writeStream.WriteRTP(&header, redPayload); err != nil {
				writeErrs = append(writeErrs, err)
			}
			continue
		}
		header.PayloadType = uint8(binding.opusPT)
		if _, err := binding.writeStream.WriteRTP(&header, packet.Payload); err != nil {
			writeErrs = append(writeErrs, err)
		}
	}
	return errors.Join(writeErrs...)
}

func (t *RedAudioTrack) recordHistoryLocked(ts uint32, payload []byte) {
	if len(payload) == 0 || len(payload) > maxAudioREDBlockLen {
		return
	}
	copied := make([]byte, len(payload))
	copy(copied, payload)
	frame := redOpusFrame{timestamp: ts, payload: copied}
	if len(t.history) < maxAudioREDRedundancy {
		t.history = append(t.history, frame)
		return
	}
	copy(t.history, t.history[1:])
	t.history[len(t.history)-1] = frame
}

// audioREDRedundancyForOpus validates an RFC 2198 audio/red fmtp line (e.g.
// "111/111" or "111/111/111") against the negotiated Opus payload type and
// returns how many redundant blocks (1..maxAudioREDRedundancy) to include.
func audioREDRedundancyForOpus(fmtpLine string, opusPT webrtc.PayloadType) (int, bool) {
	trimmed := strings.TrimSpace(fmtpLine)
	if trimmed == "" {
		return 1, true
	}
	// Format per RFC 2198 Section 5: "<pt>/<pt>[/<pt>...]"
	token := strings.Fields(trimmed)[0]
	parts := strings.Split(token, "/")
	if len(parts) < 2 {
		return 0, false
	}
	for _, part := range parts {
		pt, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || pt < 0 || pt > 127 || webrtc.PayloadType(pt) != opusPT {
			return 0, false
		}
	}
	redundant := len(parts) - 1
	if redundant > maxAudioREDRedundancy {
		redundant = maxAudioREDRedundancy
	}
	return redundant, true
}

// packAudioRED encodes an RFC 2198 RED payload carrying up to maxRedundant
// previous Opus frames (oldest first) followed by primaryPayload.
func packAudioRED(opusPT uint8, primaryTS uint32, primaryPayload []byte, history []redOpusFrame, maxRedundant int) []byte {
	pt7 := opusPT & 0x7F
	if maxRedundant > maxAudioREDRedundancy {
		maxRedundant = maxAudioREDRedundancy
	}

	var selected []redOpusFrame
	if maxRedundant > 0 && len(history) > 0 {
		start := 0
		if len(history) > maxRedundant {
			start = len(history) - maxRedundant
		}
		for _, frame := range history[start:] {
			delta := primaryTS - frame.timestamp
			if delta == 0 || delta > maxAudioREDTSOffset {
				continue
			}
			if len(frame.payload) == 0 || len(frame.payload) > maxAudioREDBlockLen {
				continue
			}
			selected = append(selected, frame)
		}
	}

	totalLen := len(selected)*4 + 1 + len(primaryPayload)
	for _, f := range selected {
		totalLen += len(f.payload)
	}
	out := make([]byte, 0, totalLen)

	for _, f := range selected {
		delta := primaryTS - f.timestamp
		blen := len(f.payload)
		out = append(out,
			0x80|pt7,
			byte(delta>>6),
			byte(((delta&0x3F)<<2)|uint32((blen>>8)&0x03)),
			byte(blen&0xFF),
		)
	}
	out = append(out, pt7)
	for _, f := range selected {
		out = append(out, f.payload...)
	}
	out = append(out, primaryPayload...)
	return out
}

// unpackAudioRED decodes an RFC 2198 RED payload into blocks ordered from
// oldest redundant block to newest primary block.
func unpackAudioRED(primaryTS uint32, payload []byte) ([]redAudioBlock, error) {
	if len(payload) == 0 {
		return nil, fmt.Errorf("empty RED payload")
	}

	type redHeader struct {
		pt       uint8
		tsOffset uint32
		length   int
	}

	var headers []redHeader
	offset := 0
	var primaryPT uint8
	foundPrimary := false

	for offset < len(payload) {
		b0 := payload[offset]
		if (b0 & 0x80) == 0 {
			primaryPT = b0 & 0x7F
			offset++
			foundPrimary = true
			break
		}
		if offset+4 > len(payload) {
			return nil, fmt.Errorf("truncated RED block header at offset %d", offset)
		}
		tsOffset := (uint32(payload[offset+1]) << 6) | (uint32(payload[offset+2]) >> 2)
		blen := (int(payload[offset+2]&0x03) << 8) | int(payload[offset+3])
		headers = append(headers, redHeader{
			pt:       b0 & 0x7F,
			tsOffset: tsOffset,
			length:   blen,
		})
		offset += 4
	}

	if !foundPrimary {
		return nil, fmt.Errorf("RED payload missing primary block header")
	}

	blocks := make([]redAudioBlock, 0, len(headers)+1)
	for _, h := range headers {
		if offset+h.length > len(payload) {
			return nil, fmt.Errorf("truncated RED redundant block (need %d, have %d)", h.length, len(payload)-offset)
		}
		blocks = append(blocks, redAudioBlock{
			payloadType: h.pt,
			timestamp:   primaryTS - h.tsOffset,
			payload:     payload[offset : offset+h.length],
		})
		offset += h.length
	}

	blocks = append(blocks, redAudioBlock{
		payloadType: primaryPT,
		timestamp:   primaryTS,
		payload:     payload[offset:],
	})
	return blocks, nil
}

// audioREDDecoder unwraps uplink RFC 2198 audio/red RTP packets into plain Opus
// RTP packets (with PT normalized to 111 for downstream SIP PT rewriting) and
// recovers any missed Opus frames carried in redundant blocks.
// Single-goroutine owned by forwardRTPToAsteriskFrom.
type audioREDDecoder struct {
	redPT     uint8
	opusPT    uint8
	hasLastTS bool
	lastTS    uint32
	malformed int
}

func newAudioREDDecoder(redPT, opusPT uint8) audioREDDecoder {
	if opusPT == 0 {
		opusPT = uint8(audioOpusDefaultPT)
	}
	return audioREDDecoder{
		redPT:  redPT,
		opusPT: opusPT,
	}
}

func extractAudioREDConfig(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) (redPT, opusPT uint8) {
	if receiver != nil {
		for _, c := range receiver.GetParameters().Codecs {
			switch {
			case strings.EqualFold(c.MimeType, webrtc.MimeTypeOpus) && opusPT == 0:
				opusPT = uint8(c.PayloadType)
			case strings.EqualFold(c.MimeType, mimeTypeAudioRED) && redPT == 0:
				redPT = uint8(c.PayloadType)
			}
		}
	}
	if track != nil {
		codec := track.Codec()
		switch {
		case strings.EqualFold(codec.MimeType, mimeTypeAudioRED):
			redPT = uint8(track.PayloadType())
			if opusPT == 0 {
				if pt, ok := firstPTFromREDFMTP(codec.SDPFmtpLine); ok {
					opusPT = pt
				}
			}
		case strings.EqualFold(codec.MimeType, webrtc.MimeTypeOpus) && opusPT == 0:
			opusPT = uint8(track.PayloadType())
		}
	}
	if opusPT == 0 {
		opusPT = uint8(audioOpusDefaultPT)
	}
	return redPT, opusPT
}

func firstPTFromREDFMTP(fmtpLine string) (uint8, bool) {
	trimmed := strings.TrimSpace(fmtpLine)
	if trimmed == "" {
		return 0, false
	}
	first := strings.SplitN(strings.Fields(trimmed)[0], "/", 2)[0]
	pt, err := strconv.Atoi(strings.TrimSpace(first))
	if err != nil || pt < 0 || pt > 127 {
		return 0, false
	}
	return uint8(pt), true
}

func (d *audioREDDecoder) Expand(sessionID string, packet *rtp.Packet) []*rtp.Packet {
	if packet == nil {
		return nil
	}
	if d.redPT == 0 || packet.Header.PayloadType != d.redPT {
		// Plain Opus (or RED not negotiated): normalize non-111 WebRTC Opus PT
		// to 111 so downstream SIPOpusPT rewriting always triggers consistently.
		if d.opusPT != 0 && packet.Header.PayloadType == d.opusPT {
			packet.Header.PayloadType = uint8(audioOpusDefaultPT)
		}
		if !d.hasLastTS || int32(packet.Header.Timestamp-d.lastTS) > 0 {
			d.lastTS = packet.Header.Timestamp
			d.hasLastTS = true
		}
		return []*rtp.Packet{packet}
	}

	blocks, err := unpackAudioRED(packet.Header.Timestamp, packet.Payload)
	if err != nil {
		d.malformed++
		if d.malformed <= 5 || d.malformed%200 == 0 {
			fmt.Printf("[%s] ⚠️ Dropped malformed audio/red packet (#%d): %v\n", sessionID, d.malformed, err)
		}
		return nil
	}

	primaryIdx := len(blocks) - 1
	primary := blocks[primaryIdx]
	out := make([]*rtp.Packet, 0, len(blocks))

	// Recover missed Opus frames from redundant blocks (oldest first).
	for i := 0; i < primaryIdx; i++ {
		blk := blocks[i]
		if blk.payloadType != d.opusPT || len(blk.payload) == 0 {
			continue
		}
		if !d.hasLastTS {
			continue
		}
		// Only emit frames strictly newer than the last forwarded timestamp
		// and strictly older than the primary block.
		if int32(blk.timestamp-d.lastTS) <= 0 || int32(primary.timestamp-blk.timestamp) <= 0 {
			continue
		}
		recoveredPayload := make([]byte, len(blk.payload))
		copy(recoveredPayload, blk.payload)
		recovered := &rtp.Packet{
			Header:  packet.Header,
			Payload: recoveredPayload,
		}
		recovered.Header.PayloadType = uint8(audioOpusDefaultPT)
		recovered.Header.Timestamp = blk.timestamp
		recovered.Header.Marker = false
		out = append(out, recovered)
		d.lastTS = blk.timestamp
	}

	if primary.payloadType == d.opusPT && len(primary.payload) > 0 {
		primaryPayload := make([]byte, len(primary.payload))
		copy(primaryPayload, primary.payload)
		primaryPkt := &rtp.Packet{
			Header:  packet.Header,
			Payload: primaryPayload,
		}
		primaryPkt.Header.PayloadType = uint8(audioOpusDefaultPT)
		primaryPkt.Header.Timestamp = primary.timestamp
		out = append(out, primaryPkt)
		if !d.hasLastTS || int32(primary.timestamp-d.lastTS) > 0 {
			d.lastTS = primary.timestamp
			d.hasLastTS = true
		}
	}

	return out
}

type offeredAudioSection struct {
	rejected  bool
	payloads  []webrtc.PayloadType
	rtpMaps   map[webrtc.PayloadType]string
	fmtpLines map[webrtc.PayloadType]string
}

func parseOfferedAudioSection(sdpText string) (offeredAudioSection, bool) {
	var sec offeredAudioSection
	inAudio := false
	found := false
	for _, rawLine := range strings.Split(sdpText, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if strings.HasPrefix(line, "m=") {
			if inAudio {
				break
			}
			fields := strings.Fields(line)
			if len(fields) >= 4 && fields[0] == "m=audio" {
				inAudio = true
				found = true
				sec = offeredAudioSection{
					rejected:  fields[1] == "0",
					rtpMaps:   make(map[webrtc.PayloadType]string),
					fmtpLines: make(map[webrtc.PayloadType]string),
				}
				for _, field := range fields[3:] {
					if value, err := strconv.Atoi(field); err == nil && value >= 0 && value <= 127 {
						sec.payloads = append(sec.payloads, webrtc.PayloadType(value))
					}
				}
			}
			continue
		}
		if !inAudio {
			continue
		}
		if payloadType, value, ok := parseSDPPayloadAttribute(line, "a=rtpmap:"); ok {
			sec.rtpMaps[payloadType] = value
			continue
		}
		if payloadType, value, ok := parseSDPPayloadAttribute(line, "a=fmtp:"); ok {
			sec.fmtpLines[payloadType] = value
		}
	}
	return sec, found
}

// preferWebRTCAudioCodecs places audio/red ahead of audio/opus on active audio
// transceivers when the remote offer advertises RFC 2198 RED wrapping Opus.
// Browsers (Chromium/libwebrtc) send the first codec in the answer SDP, so
// listing RED before Opus activates bidirectional RED automatically while
// keeping Opus-only offers completely untouched.
func preferWebRTCAudioCodecs(pc *webrtc.PeerConnection, offerSDP string) {
	sec, ok := parseOfferedAudioSection(offerSDP)
	if !ok || sec.rejected {
		return
	}

	var opusCodec webrtc.RTPCodecParameters
	hasOpus := false
	for _, pt := range sec.payloads {
		rtpMap := strings.Fields(sec.rtpMaps[pt])
		if len(rtpMap) == 0 {
			continue
		}
		lower := strings.ToLower(rtpMap[0])
		if lower == "opus/48000/2" || lower == "opus/48000" {
			opusCodec = webrtc.RTPCodecParameters{
				RTPCodecCapability: webrtc.RTPCodecCapability{
					MimeType:    webrtc.MimeTypeOpus,
					ClockRate:   48000,
					Channels:    2,
					SDPFmtpLine: opusSDPFmtpLine,
				},
				PayloadType: pt,
			}
			hasOpus = true
			break
		}
	}
	if !hasOpus {
		return
	}

	var redCodec webrtc.RTPCodecParameters
	hasRED := false
	for _, pt := range sec.payloads {
		rtpMap := strings.Fields(sec.rtpMaps[pt])
		if len(rtpMap) == 0 {
			continue
		}
		lower := strings.ToLower(rtpMap[0])
		if lower != "red/48000/2" && lower != "red/48000" {
			continue
		}
		fmtpLine := sec.fmtpLines[pt]
		if _, ok := audioREDRedundancyForOpus(fmtpLine, opusCodec.PayloadType); !ok {
			continue
		}
		if strings.TrimSpace(fmtpLine) == "" {
			fmtpLine = fmt.Sprintf("%d/%d", opusCodec.PayloadType, opusCodec.PayloadType)
		}
		redCodec = webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:    mimeTypeAudioRED,
				ClockRate:   48000,
				Channels:    2,
				SDPFmtpLine: fmtpLine,
			},
			PayloadType: pt,
		}
		hasRED = true
		break
	}
	if !hasRED {
		return
	}

	prefs := []webrtc.RTPCodecParameters{redCodec, opusCodec}
	for _, transceiver := range pc.GetTransceivers() {
		if transceiver.Kind() != webrtc.RTPCodecTypeAudio {
			continue
		}
		_ = transceiver.SetCodecPreferences(prefs)
	}
}
