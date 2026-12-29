package session

import (
	"sync"
	"time"

	"github.com/pion/rtp"
)

const (
	defaultH264AUMaxPackets  = 2048
	defaultH264AUMaxBytes    = 4 * 1024 * 1024
	defaultH264AUMaxAge      = 500 * time.Millisecond
	defaultH264TimestampStep = uint32(3000)
	// 10s at 90 kHz. Larger source gaps are a new stream (Asterisk stills
	// near ts 2700, then the agent clock near 1e9), not a frame interval.
	maxReasonableH264TimestampGap = uint32(900000)
	// Keep a discontinuity step inside the positive int32 range so a later
	// signed delta check cannot treat a wrapped step as going backwards.
	maxH264TimestampStep = uint32(0x7fffffff)
	h264ClockRate        = int64(90000)
	// Reassembled parameter sets are reinjected as one RTP payload, so keep
	// them below the common WebRTC path-MTU-safe payload size.
	maxCachedFUAParameterSetPayload = 1200
	// Prefix SPS/PPS on the first post-@switch IDR only when the AU itself
	// is missing them. Forcing a rewrite when they are already present
	// duplicates STAP-A/FU-A parameter sets and blacks n1669 (28C0e8PMWgRx).
	defaultSwitchParameterSetPrefixCount = 1
)

// H264AccessUnitNormalizerConfig bounds memory and latency while an H.264
// access unit is assembled from reordered RTP packets.
type H264AccessUnitNormalizerConfig struct {
	DropSession    *Session // optional, atomics only on discarded AUs
	MobileRecovery func() bool
	MaxPackets     int
	MaxBytes       int
	MaxAge         time.Duration
	// ReuseSameSourceTimestamp (SIP_VIDEO_SAME_TS_REUSE) gives an access unit
	// whose source timestamp equals the previous one that same outbound
	// timestamp. False keeps the old wall-clock step (reason=source-gap).
	ReuseSameSourceTimestamp bool
}

// NormalizedH264AccessUnit is emitted only after the source marker and H.264
// fragmentation have proved that the whole access unit is present.
type NormalizedH264AccessUnit struct {
	// Earliest and latest actual ingress of this complete AU, even if the
	// marker preceded a reordered slice. A zero time is an untimed source.
	FirstIngress, LastIngress time.Time
	Packets                   []*rtp.Packet
	IsIDR                     bool
	InjectedParameterSets     bool
	ParameterSetsReady        bool
	Generation                int
	SourceTimestamp           uint32
	// Discontinuity is set when this access unit's outbound timestamp did not
	// follow the previous source delta. Nil on a continuous frame.
	Discontinuity *H264TimestampDiscontinuity
	// SameTimestampSplit is set when this access unit repeated the previous
	// source timestamp and reused its outbound timestamp. Not a discontinuity.
	SameTimestampSplit *H264SameTimestampSplit
}

// H264SameTimestampSplit describes a second marker-terminated access unit on
// one source RTP timestamp. Linphone stamps frames with its 10ms ticker, so
// two encoder outputs collected in one tick share a timestamp. FirstMB tells
// the two cases apart: 0 is a new picture, >0 is the rest of a split picture,
// -1 is unknown.
type H264SameTimestampSplit struct {
	Incoming        uint32
	Outgoing        uint32
	Count           uint64
	Wall            time.Duration
	FirstMB         int
	Packets         int
	PreviousPackets int
}

// H264TimestampDiscontinuity is one outbound RTP timestamp repair. Wall is the
// real time since the previous forwarded access unit; the outbound step is
// that duration on the 90 kHz clock.
type H264TimestampDiscontinuity struct {
	Reason           string
	Incoming         uint32
	PreviousIncoming uint32
	Outgoing         uint32
	PreviousOutgoing uint32
	Wall             time.Duration
}

// H264AccessUnitNormalizer converts a reordered SIP H.264 RTP stream into
// complete, decoder-safe access units with continuous outbound RTP numbering.
type H264AccessUnitNormalizer struct {
	mu     sync.Mutex
	config H264AccessUnitNormalizerConfig
	emit   func(NormalizedH264AccessUnit)
	now    func() time.Time

	haveAU                    bool
	sourceTS                  uint32
	startedAt                 time.Time
	firstIngress, lastIngress time.Time
	packets                   []*rtp.Packet
	bytes                     int
	invalid                   bool
	overflow                  bool
	haveLastSeq               bool
	lastSeq                   uint16
	fuOpen                    bool
	fuNALType                 uint8
	// prevSeq is the last packet seen across access units; boundaryGap is set
	// when the current AU's first packet does not follow it, i.e. a packet
	// was lost at the AU boundary (possibly this AU's first slice).
	havePrevSeq bool
	prevSeq     uint16
	boundaryGap bool

	haveOutput               bool
	nextSeq                  uint16
	outputTS                 uint32
	lastSourceTS             uint32
	lastOutputAt             time.Time
	stepTimestampAfterSwitch bool
	pendingSwitchReason      string
	// replayAfterOutput is set when RewriteForReplay moved outputTS past the
	// last live access unit, so outputTS is no longer that AU's timestamp.
	replayAfterOutput bool
	lastAUPackets     int
	sameTSSplits      uint64

	cachedSPS                        []byte
	cachedPPS                        []byte
	generation                       int
	forceParameterSetPrefixRemaining int

	fault             auReason
	seen              int
	droppedIncomplete uint64
	droppedOverflow   uint64
	emitted           uint64
}

type H264AccessUnitNormalizerStats struct {
	Emitted           uint64
	DroppedIncomplete uint64
	DroppedOverflow   uint64
	PendingPackets    int
}

func NewH264AccessUnitNormalizer(config H264AccessUnitNormalizerConfig, emit func(NormalizedH264AccessUnit)) *H264AccessUnitNormalizer {
	if config.MaxPackets <= 0 {
		config.MaxPackets = defaultH264AUMaxPackets
	}
	if config.MaxBytes <= 0 {
		config.MaxBytes = defaultH264AUMaxBytes
	}
	if config.MaxAge <= 0 {
		config.MaxAge = defaultH264AUMaxAge
	}
	return &H264AccessUnitNormalizer{config: config, emit: emit, now: time.Now}
}

// SetNow replaces the clock used for discontinuity steps. Tests use it to
// place access units on a chosen timeline.
func (n *H264AccessUnitNormalizer) SetNow(now func() time.Time) {
	if now == nil {
		return
	}
	n.mu.Lock()
	n.now = now
	n.mu.Unlock()
}

// SetParameterSets seeds the normalizer with the most recent complete SIP-side
// SPS/PPS. The values are copied so callers may safely reuse their buffers.
func (n *H264AccessUnitNormalizer) SetParameterSets(sps, pps []byte) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if isSingleNALType(sps, 7) {
		n.cachedSPS = append(n.cachedSPS[:0], sps...)
	}
	if isSingleNALType(pps, 8) {
		n.cachedPPS = append(n.cachedPPS[:0], pps...)
	}
}

// Push accepts packets after sequence reordering. Emission is synchronous, but
// the callback runs without the normalizer lock held.
func (n *H264AccessUnitNormalizer) Push(packet *rtp.Packet) {
	n.PushAt(packet, time.Time{})
}

func (n *H264AccessUnitNormalizer) PushAt(packet *rtp.Packet, arrived time.Time) {
	if packet == nil || len(packet.Payload) == 0 {
		return
	}

	var result *NormalizedH264AccessUnit
	n.mu.Lock()
	n.pushLocked(packet, arrived, &result)
	n.mu.Unlock()
	if result != nil && n.emit != nil {
		n.emit(*result)
	}
}

func (n *H264AccessUnitNormalizer) pushLocked(packet *rtp.Packet, arrived time.Time, result **NormalizedH264AccessUnit) {
	now := n.now()
	if n.haveAU && (packet.Timestamp != n.sourceTS || now.Sub(n.startedAt) > n.config.MaxAge) {
		why := auIncompleteMarker
		if packet.Timestamp == n.sourceTS {
			why = auAge
		}
		n.dropCurrentLocked(why)
	}
	if !n.haveAU {
		n.startLocked(packet.Timestamp, now)
		n.firstIngress, n.lastIngress = arrived, arrived
	} else if n.firstIngress.IsZero() || arrived.IsZero() {
		n.firstIngress, n.lastIngress = time.Time{}, time.Time{}
	} else {
		if arrived.Before(n.firstIngress) {
			n.firstIngress = arrived
		}
		if arrived.After(n.lastIngress) {
			n.lastIngress = arrived
		}
	}

	if !n.haveLastSeq {
		n.boundaryGap = n.havePrevSeq && packet.SequenceNumber != n.prevSeq+1
	}
	n.seen++
	if n.haveLastSeq && packet.SequenceNumber != n.lastSeq+1 {
		if n.fault == auUnspecified {
			n.fault = auGap
		}
		n.invalid = true
	}
	n.haveLastSeq = true
	n.lastSeq = packet.SequenceNumber
	n.havePrevSeq = true
	n.prevSeq = packet.SequenceNumber

	n.bytes += packet.MarshalSize()
	if len(n.packets) >= n.config.MaxPackets || n.bytes > n.config.MaxBytes {
		n.invalid = true
		n.overflow = true
		n.packets = nil
	}
	if !n.invalid {
		cloned := packet.Clone()
		n.packets = append(n.packets, cloned)
		if !n.observePayloadLocked(cloned.Payload) {
			n.fault = auBadPayload
			if p := cloned.Payload; len(p) >= 3 && p[0]&31 == 28 && p[1]&128 == 0 && !n.fuOpen {
				n.fault = auOrphanFragment
			}
			n.invalid = true
		}
	}

	if !packet.Marker {
		return
	}
	if n.invalid || n.fuOpen || len(n.packets) == 0 || n.missingFirstSliceLocked() {
		why := auFirstSlice
		if n.fuOpen {
			why = auFragmentOpen
		}
		n.dropCurrentLocked(why)
		return
	}

	au := n.finishLocked()
	*result = &au
}

// missingFirstSliceLocked reports an AU that followed a sequence gap and does
// not start at macroblock 0: its first slice was the lost packet. Emitting it
// as complete let a partial IDR be cached, replayed, and counted as healthy.
// An unknown first_mb_in_slice (-1) is accepted.
func (n *H264AccessUnitNormalizer) missingFirstSliceLocked() bool {
	return n.boundaryGap && h264AccessUnitFirstMB(n.packets) > 0
}

func (n *H264AccessUnitNormalizer) startLocked(timestamp uint32, now time.Time) {
	n.boundaryGap = false
	n.haveAU = true
	n.sourceTS = timestamp
	n.startedAt = now
	n.packets = nil
	n.bytes = 0
	n.invalid = false
	n.overflow = false
	n.haveLastSeq = false
	n.fuOpen = false
	n.fuNALType = 0
}

func (n *H264AccessUnitNormalizer) observePayloadLocked(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	nalType := payload[0] & 0x1f
	switch nalType {
	case 1, 5, 6, 7, 8, 9, 10, 11, 12:
		return !n.fuOpen
	case 24: // STAP-A
		if n.fuOpen {
			return false
		}
		_, _, _, ok := inspectSTAPA(payload)
		return ok
	case 28: // FU-A
		if len(payload) < 3 {
			return false
		}
		start := payload[1]&0x80 != 0
		end := payload[1]&0x40 != 0
		fragmentType := payload[1] & 0x1f
		if fragmentType == 0 || fragmentType >= 24 || (start && end) {
			return false
		}
		if start {
			if n.fuOpen {
				return false
			}
			n.fuOpen = true
			n.fuNALType = fragmentType
			return true
		}
		if !n.fuOpen || n.fuNALType != fragmentType {
			return false
		}
		if end {
			n.fuOpen = false
			n.fuNALType = 0
		}
		return true
	default:
		return false
	}
}

func (n *H264AccessUnitNormalizer) finishLocked() NormalizedH264AccessUnit {
	packets := n.packets
	sourceTimestamp := n.sourceTS
	first, last := n.firstIngress, n.lastIngress
	hasSPS, hasPPS, isIDR := inspectAccessUnit(packets)
	n.cachedSPS = updateCachedNALFromPackets(n.cachedSPS, packets, 7)
	n.cachedPPS = updateCachedNALFromPackets(n.cachedPPS, packets, 8)
	parameterSetsReady := len(n.cachedSPS) > 0 && len(n.cachedPPS) > 0

	injected := false
	if isIDR {
		missingSets := !hasSPS || !hasPPS
		forcePrefix := n.forceParameterSetPrefixRemaining > 0 && parameterSetsReady && missingSets
		packets, injected = prefixParameterSets(packets, n.cachedSPS, n.cachedPPS, hasSPS, hasPPS, forcePrefix)
	}

	// Outbound RTP sequence/timestamp are assigned later by NumberAccessUnit
	// only after the switch video gate accepts the access unit.
	n.resetCurrentLocked()
	return NormalizedH264AccessUnit{
		FirstIngress: first, LastIngress: last, Packets: packets, IsIDR: isIDR, InjectedParameterSets: injected,
		ParameterSetsReady: parameterSetsReady, Generation: n.generation, SourceTimestamp: sourceTimestamp,
	}
}

// NumberAccessUnit assigns the continuous outbound RTP sequence and timestamp
// after the caller has decided to emit the access unit. Gate-rejected AUs must
// not call this, or they burn sequence numbers the decoder will NACK as loss.
func (n *H264AccessUnitNormalizer) NumberAccessUnit(au *NormalizedH264AccessUnit) {
	if au == nil || len(au.Packets) == 0 {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.now()
	prevAt := n.lastOutputAt
	ts, disc, reused := n.mapTimestampLocked(au.SourceTimestamp, au.Packets[0].SequenceNumber, now)
	if reused {
		n.sameTSSplits++
		au.SameTimestampSplit = &H264SameTimestampSplit{
			Incoming: au.SourceTimestamp, Outgoing: ts, Count: n.sameTSSplits, Wall: now.Sub(prevAt),
			FirstMB: h264AccessUnitFirstMB(au.Packets), Packets: len(au.Packets), PreviousPackets: n.lastAUPackets,
		}
	}
	n.lastAUPackets = len(au.Packets)
	n.applyOutboundRTPLocked(au.Packets, ts)
	au.Discontinuity = disc
	if au.InjectedParameterSets && n.forceParameterSetPrefixRemaining > 0 {
		n.forceParameterSetPrefixRemaining--
	}
	n.emitted++
}

// mapTimestampLocked returns the outbound timestamp for a source timestamp.
// reused is true when the source repeated the previous timestamp and the
// previous outbound timestamp was kept (ReuseSameSourceTimestamp).
func (n *H264AccessUnitNormalizer) mapTimestampLocked(source uint32, firstSeq uint16, now time.Time) (uint32, *H264TimestampDiscontinuity, bool) {
	if !n.haveOutput {
		n.haveOutput = true
		n.nextSeq = firstSeq
		n.outputTS = source
		n.lastSourceTS = source
		n.lastOutputAt = now
		n.stepTimestampAfterSwitch = false
		n.pendingSwitchReason = ""
		n.replayAfterOutput = false
		return n.outputTS, nil, false
	}

	sourceDelta := source - n.lastSourceTS
	switched := n.stepTimestampAfterSwitch
	if sourceDelta == 0 && !switched && !n.replayAfterOutput && n.config.ReuseSameSourceTimestamp {
		// Same source picture time as the AU just numbered: keep its outbound
		// timestamp. A wall-clock step here would give one source timestamp
		// two outbound ones 0-2ms apart.
		n.lastOutputAt = now
		return n.outputTS, nil, true
	}
	n.replayAfterOutput = false
	sourceBroken := int32(sourceDelta) <= 0 || sourceDelta > maxReasonableH264TimestampGap || mobileClockJump(n.config.MobileRecovery, sourceDelta, now.Sub(n.lastOutputAt))
	if !switched && !sourceBroken {
		n.outputTS += sourceDelta
		n.lastSourceTS = source
		n.lastOutputAt = now
		return n.outputTS, nil, false
	}

	prevOut := n.outputTS
	prevIn := n.lastSourceTS
	ticks, wall := wallClockH264TimestampStep(n.lastOutputAt, now)
	n.outputTS += ticks
	reason := "source-gap"
	if switched {
		reason = n.pendingSwitchReason
		if reason == "" {
			reason = "switch"
		}
		if sourceBroken {
			reason += "+source-gap"
		}
	}
	n.stepTimestampAfterSwitch = false
	n.pendingSwitchReason = ""
	n.lastSourceTS = source
	n.lastOutputAt = now
	return n.outputTS, &H264TimestampDiscontinuity{
		Reason:           reason,
		Incoming:         source,
		PreviousIncoming: prevIn,
		Outgoing:         n.outputTS,
		PreviousOutgoing: prevOut,
		Wall:             wall,
	}, false
}

// wallClockH264TimestampStep converts elapsed real time into a positive 90 kHz
// RTP step. A non-positive interval still advances one tick so the outbound
// timeline never repeats or runs backwards.
func wallClockH264TimestampStep(last, now time.Time) (uint32, time.Duration) {
	if last.IsZero() || !now.After(last) {
		return 1, 0
	}
	elapsed := now.Sub(last)
	ticks := elapsed.Nanoseconds() * h264ClockRate / int64(time.Second)
	if ticks < 1 {
		return 1, elapsed
	}
	if ticks > int64(maxH264TimestampStep) {
		return maxH264TimestampStep, elapsed
	}
	return uint32(ticks), elapsed
}

func (n *H264AccessUnitNormalizer) applyOutboundRTPLocked(packets []*rtp.Packet, ts uint32) {
	for _, packet := range packets {
		if packet == nil {
			continue
		}
		packet.SequenceNumber = n.nextSeq
		packet.Timestamp = ts
		n.nextSeq++
	}
}

func (n *H264AccessUnitNormalizer) dropCurrentLocked(why auReason) {
	if n.haveAU {
		n.noteDiscard(why)
		if n.overflow {
			n.droppedOverflow++
		} else {
			n.droppedIncomplete++
		}
	}
	n.resetCurrentLocked()
}

func (n *H264AccessUnitNormalizer) resetCurrentLocked() {
	n.fault, n.seen = auUnspecified, 0
	n.haveAU = false
	n.packets = nil
	n.bytes = 0
	n.invalid = false
	n.overflow = false
	n.haveLastSeq = false
	n.fuOpen = false
	n.fuNALType = 0
}

func (n *H264AccessUnitNormalizer) Stats() H264AccessUnitNormalizerStats {
	n.mu.Lock()
	defer n.mu.Unlock()
	return H264AccessUnitNormalizerStats{
		Emitted: n.emitted, DroppedIncomplete: n.droppedIncomplete,
		DroppedOverflow: n.droppedOverflow, PendingPackets: len(n.packets),
	}
}

// Drain intentionally drops an unfinished access unit: no marker means it is
// not safe to deliver to strict browser decoders.
func (n *H264AccessUnitNormalizer) Drain() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.dropCurrentLocked(auClose)
}

// RewriteForReplay assigns a new continuous outbound sequence and timestamp to
// a cached access unit so a decoder-facing IDR replay is not dropped as a duplicate.
func (n *H264AccessUnitNormalizer) RewriteForReplay(packets []*rtp.Packet) []*rtp.Packet {
	if len(packets) == 0 {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()

	if !n.haveOutput {
		n.outputTS, _, _ = n.mapTimestampLocked(packets[0].Timestamp, packets[0].SequenceNumber, n.now())
	} else {
		n.outputTS += defaultH264TimestampStep
		n.lastOutputAt = n.now()
	}
	n.replayAfterOutput = true

	out := make([]*rtp.Packet, 0, len(packets))
	for i, packet := range packets {
		if packet == nil {
			continue
		}
		clone := packet.Clone()
		if clone == nil {
			header := packet.Header
			clone = &rtp.Packet{Header: header, Payload: append([]byte(nil), packet.Payload...)}
		} else {
			clone.Payload = append([]byte(nil), packet.Payload...)
		}
		clone.Marker = i == len(packets)-1
		out = append(out, clone)
	}
	n.applyOutboundRTPLocked(out, n.outputTS)
	return out
}

// ResetForSwitch drops source-specific state while preserving the continuous
// outbound sequence timeline. The next forwarded access unit steps the
// outbound timestamp by wall time since the previous frame.
func (n *H264AccessUnitNormalizer) ResetForSwitch(generation int) {
	n.ResetForStreamSwitch(generation, "switch")
}

// ResetForStreamSwitch is ResetForSwitch with the reason carried on the
// discontinuity log (switch, ssrc, timestamp-jump).
func (n *H264AccessUnitNormalizer) ResetForStreamSwitch(generation int, reason string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.dropCurrentLocked(auSwitch)
	n.cachedSPS = nil
	n.cachedPPS = nil
	n.generation = generation
	n.stepTimestampAfterSwitch = true
	if reason == "" {
		reason = "switch"
	}
	n.pendingSwitchReason = reason
	n.forceParameterSetPrefixRemaining = defaultSwitchParameterSetPrefixCount
}

// h264AccessUnitFirstMB is first_mb_in_slice of the first slice in the
// access unit (single NAL, FU-A start, or inside a STAP-A), or -1.
func h264AccessUnitFirstMB(packets []*rtp.Packet) int {
	for _, packet := range packets {
		if packet == nil || len(packet.Payload) == 0 {
			continue
		}
		payload := packet.Payload
		switch payload[0] & 0x1f {
		case 1, 5, 28:
			if mb, ok := h264FirstMBInSlice(payload); ok {
				return int(mb)
			}
		case 24:
			for offset := 1; offset+2 <= len(payload); {
				size := int(payload[offset])<<8 | int(payload[offset+1])
				offset += 2
				if size == 0 || offset+size > len(payload) {
					break
				}
				if mb, ok := h264FirstMBInSlice(payload[offset : offset+size]); ok {
					return int(mb)
				}
				offset += size
			}
		}
	}
	return -1
}

func inspectAccessUnit(packets []*rtp.Packet) (hasSPS, hasPPS, isIDR bool) {
	for _, packet := range packets {
		payload := packet.Payload
		if len(payload) == 0 {
			continue
		}
		switch payload[0] & 0x1f {
		case 5:
			isIDR = true
		case 7:
			hasSPS = true
		case 8:
			hasPPS = true
		case 24:
			sps, pps, idr, _ := inspectSTAPA(payload)
			hasSPS = hasSPS || sps
			hasPPS = hasPPS || pps
			isIDR = isIDR || idr
		case 28:
			if len(payload) > 1 && payload[1]&0x80 != 0 {
				switch payload[1] & 0x1f {
				case 5:
					isIDR = true
				case 7:
					hasSPS = true
				case 8:
					hasPPS = true
				}
			}
		}
	}
	return
}

func inspectSTAPA(payload []byte) (hasSPS, hasPPS, isIDR, valid bool) {
	if len(payload) < 4 || payload[0]&0x1f != 24 {
		return false, false, false, false
	}
	for offset := 1; offset < len(payload); {
		if offset+2 > len(payload) {
			return false, false, false, false
		}
		size := int(payload[offset])<<8 | int(payload[offset+1])
		offset += 2
		if size == 0 || offset+size > len(payload) {
			return false, false, false, false
		}
		switch payload[offset] & 0x1f {
		case 5:
			isIDR = true
		case 7:
			hasSPS = true
		case 8:
			hasPPS = true
		}
		offset += size
	}
	return hasSPS, hasPPS, isIDR, true
}

func updateCachedNALFromPackets(current []byte, packets []*rtp.Packet, nalType byte) []byte {
	nal, present, cacheable := cacheableNALFromPackets(packets, nalType)
	if !present {
		return current
	}
	if !cacheable {
		return nil
	}
	return append(current[:0], nal...)
}

func cacheableNALFromPackets(packets []*rtp.Packet, nalType byte) (nal []byte, present, cacheable bool) {
	for i, packet := range packets {
		if isSingleNALType(packet.Payload, nalType) {
			nal = packet.Payload
			present = true
			cacheable = true
			continue
		}
		if len(packet.Payload) > 0 && packet.Payload[0]&0x1f == 24 {
			for offset := 1; offset+2 <= len(packet.Payload); {
				size := int(packet.Payload[offset])<<8 | int(packet.Payload[offset+1])
				offset += 2
				if size == 0 || offset+size > len(packet.Payload) {
					break
				}
				candidate := packet.Payload[offset : offset+size]
				if isSingleNALType(candidate, nalType) {
					nal = candidate
					present = true
					cacheable = true
					break
				}
				offset += size
			}
		}
		payload := packet.Payload
		if len(payload) >= 2 && payload[0]&0x1f == 28 && payload[1]&0x80 != 0 && payload[1]&0x1f == nalType {
			present = true
			reassembled := reassembleFUAParameterSet(packets[i:], nalType)
			if len(reassembled) == 0 {
				return nil, true, false
			}
			nal = reassembled
			cacheable = true
		}
	}
	return nal, present, cacheable
}

func reassembleFUAParameterSet(packets []*rtp.Packet, nalType byte) []byte {
	if len(packets) == 0 || len(packets[0].Payload) < 3 {
		return nil
	}
	first := packets[0]
	if first.Payload[0]&0x1f != 28 || first.Payload[1]&0x80 == 0 || first.Payload[1]&0x40 != 0 || first.Payload[1]&0x1f != nalType {
		return nil
	}

	nal := make([]byte, 1, maxCachedFUAParameterSetPayload)
	nal[0] = first.Payload[0]&0xe0 | nalType
	nal = append(nal, first.Payload[2:]...)
	if len(nal) > maxCachedFUAParameterSetPayload {
		return nil
	}
	lastSeq := first.SequenceNumber
	for _, packet := range packets[1:] {
		payload := packet.Payload
		if len(payload) < 3 || packet.SequenceNumber != lastSeq+1 || payload[0]&0x1f != 28 ||
			payload[0]&0xe0 != first.Payload[0]&0xe0 || payload[1]&0x80 != 0 || payload[1]&0x1f != nalType {
			return nil
		}
		if len(nal)+len(payload)-2 > maxCachedFUAParameterSetPayload {
			return nil
		}
		nal = append(nal, payload[2:]...)
		lastSeq = packet.SequenceNumber
		if payload[1]&0x40 != 0 {
			return nal
		}
	}
	return nil
}

func isSingleNALType(payload []byte, nalType byte) bool {
	return len(payload) > 1 && payload[0]&0x1f == nalType
}

func prefixParameterSets(packets []*rtp.Packet, sps, pps []byte, hasSPS, hasPPS, forcePrefix bool) ([]*rtp.Packet, bool) {
	if len(packets) == 0 {
		return packets, false
	}
	needSPS := (!hasSPS || forcePrefix) && len(sps) > 0
	needPPS := (!hasPPS || forcePrefix) && len(pps) > 0
	if !needSPS && !needPPS {
		return packets, false
	}

	template := packets[0]
	prefix := make([]*rtp.Packet, 0, 2)
	if needSPS {
		prefix = append(prefix, parameterSetPacket(template, sps))
	}
	if needPPS {
		prefix = append(prefix, parameterSetPacket(template, pps))
	}

	rest := packets
	if forcePrefix {
		stripped := stripSingleNALParameterSets(packets)
		if len(stripped) > 0 {
			rest = stripped
		}
	}
	return append(prefix, rest...), true
}

func stripSingleNALParameterSets(packets []*rtp.Packet) []*rtp.Packet {
	out := make([]*rtp.Packet, 0, len(packets))
	for _, packet := range packets {
		if packet == nil {
			continue
		}
		if isSingleNALType(packet.Payload, 7) || isSingleNALType(packet.Payload, 8) {
			continue
		}
		out = append(out, packet)
	}
	return out
}

func parameterSetPacket(template *rtp.Packet, payload []byte) *rtp.Packet {
	packet := template.Clone()
	packet.Marker = false
	packet.Payload = append([]byte(nil), payload...)
	return packet
}
