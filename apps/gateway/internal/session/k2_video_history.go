package session

import (
	"fmt"

	"github.com/pion/rtp"
)

// A browser may retransmit a packet for probing even when the original was
// received. Pion restores the original RTP identity for RTX. Giving that copy
// a fresh SIP sequence number would make a late, old timestamp look like a
// new camera source to the peer. Keep a bounded history per WebRTC reader,
// before H264 reassembly and SIP sequence assignment. Never cache payloads.
type videoPacketID struct {
	ssrc      uint32
	timestamp uint32
	seq       uint16
	pt        uint8
	present   bool
}
type k2VideoHistory struct {
	recent   *[128]videoPacketID
	reported bool
}

func (s *Session) EnableK2VideoRecovery() {
	s.k2VideoRecovery.Store(true)
}

func (h *k2VideoHistory) duplicate(s *Session, packet *rtp.Packet, stream string) bool {
	if !s.k2VideoRecovery.Load() || len(packet.Payload) == 0 {
		return false
	}
	id := videoPacketID{ssrc: packet.SSRC, timestamp: packet.Timestamp, seq: packet.SequenceNumber, pt: packet.PayloadType, present: true}
	if !h.seen(id) {
		return false
	}
	if !h.reported {
		fmt.Printf("[%s] k2_duplicate_video_ignored stream=%s\n", s.ID, stream)
		h.reported = true
	}
	return true
}

func (h *k2VideoHistory) seen(id videoPacketID) bool {
	if h.recent == nil {
		h.recent = new([128]videoPacketID)
	}
	slot := &h.recent[int(id.seq)%len(h.recent)]
	if *slot == id {
		return true
	}
	*slot = id
	return false
}
