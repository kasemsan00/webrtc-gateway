package session

import (
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

const maxSFUExtraStreams = 8

// SFUParticipantStream represents an additional remote participant video stream
// received from Asterisk ConfBridge SFU on SIP m=video slots after slot 2.
type SFUParticipantStream struct {
	SlotIndex       int
	StreamID        string
	Label           string
	SharerSessionID string
	Hidden          bool
	Aux             *AuxVideo
}

type sfuParticipantTrack struct {
	pc          *webrtc.PeerConnection
	track       *auxDownlinkLocalTrack
	transceiver *webrtc.RTPTransceiver
}

// SetSFUMode marks whether this session is in a multi-participant SFU call.
func (s *Session) SetSFUMode(v bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.sfuMode = v
	s.mu.Unlock()
}

// IsSFUMode reports whether this session is in an SFU call.
func (s *Session) IsSFUMode() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sfuMode
}

// OpenSFUParticipant opens an auxiliary receive-only pipeline for an extra SFU
// m=video slot (index 3+).
func (s *Session) OpenSFUParticipant(
	slotIndex int,
	streamID string,
	label string,
	rtpConn, rtcpConn *net.UDPConn,
	rtpPort, rtcpPort int,
) (*SFUParticipantStream, error) {
	if s == nil {
		return nil, errAuxVideoClosed
	}
	streamID = strings.TrimSpace(streamID)
	if slotIndex <= 0 || streamID == "" {
		return nil, fmt.Errorf("invalid SFU participant slot=%d streamId=%q", slotIndex, streamID)
	}

	aux := &AuxVideo{
		sessionID:         s.ID + "/" + streamID,
		rtpConn:           rtpConn,
		rtcpConn:          rtcpConn,
		rtpPort:           rtpPort,
		rtcpPort:          rtcpPort,
		payloadType:       auxDefaultPayloadType,
		packetizationMode: 1,
		sipDirection:      "recvonly",
	}
	aux.uplink.waitIDR = true
	aux.reorder = NewVideoReorderBuffer(s.ID+"/"+streamID, aux.writeDownlink)
	aux.reorder.SetSkipHandler(func(skipped int, fromSeq, toSeq uint16) {
		aux.RequestKeyframeFromSIP("reorder-gap")
	})

	part := &SFUParticipantStream{
		SlotIndex: slotIndex,
		StreamID:  streamID,
		Label:     strings.TrimSpace(label),
		Aux:       aux,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isClosedLocked() {
		return nil, errAuxVideoClosed
	}
	if s.sfuParticipants == nil {
		s.sfuParticipants = make(map[int]*SFUParticipantStream)
	}
	if _, exists := s.sfuParticipants[slotIndex]; exists {
		return nil, fmt.Errorf("SFU participant slot %d already open", slotIndex)
	}
	if len(s.sfuParticipants) >= maxSFUExtraStreams {
		return nil, fmt.Errorf("SFU participant stream limit reached (%d)", maxSFUExtraStreams)
	}
	s.sfuParticipants[slotIndex] = part
	s.UpdatedAt = time.Now()
	fmt.Printf("[%s] sfu_participant_opened slot=%d streamId=%s rtp_port=%d rtcp_port=%d\n",
		s.ID, slotIndex, streamID, rtpPort, rtcpPort)
	return part, nil
}

// SFUParticipant returns the open SFU participant at slotIndex, or nil.
func (s *Session) SFUParticipant(slotIndex int) *SFUParticipantStream {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sfuParticipants[slotIndex]
}

// SFUParticipantByStreamID returns the open SFU participant matching streamID.
func (s *Session) SFUParticipantByStreamID(streamID string) *SFUParticipantStream {
	if s == nil || strings.TrimSpace(streamID) == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, part := range s.sfuParticipants {
		if part != nil && part.StreamID == streamID {
			return part
		}
	}
	return nil
}

// ListSFUParticipants returns all open extra SFU participants sorted by slot.
func (s *Session) ListSFUParticipants() []*SFUParticipantStream {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	if len(s.sfuParticipants) == 0 {
		s.mu.RUnlock()
		return nil
	}
	out := make([]*SFUParticipantStream, 0, len(s.sfuParticipants))
	for _, part := range s.sfuParticipants {
		if part != nil {
			out = append(out, part)
		}
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].SlotIndex < out[j].SlotIndex
	})
	return out
}

// CloseSFUParticipant detaches and closes one extra SFU participant slot.
func (s *Session) CloseSFUParticipant(slotIndex int, reason string) (streamID, label string, closed bool) {
	if s == nil {
		return "", "", false
	}
	s.mu.Lock()
	part := s.sfuParticipants[slotIndex]
	if part != nil {
		delete(s.sfuParticipants, slotIndex)
		s.UpdatedAt = time.Now()
	}
	s.mu.Unlock()
	if part == nil {
		return "", "", false
	}
	if part.Aux != nil {
		part.Aux.close()
		fmt.Printf("[%s] sfu_participant_closed slot=%d streamId=%s reason=%s stats=%+v\n",
			s.ID, slotIndex, part.StreamID, reason, part.Aux.Stats())
	} else {
		fmt.Printf("[%s] sfu_participant_closed slot=%d streamId=%s reason=%s\n",
			s.ID, slotIndex, part.StreamID, reason)
	}
	return part.StreamID, part.Label, true
}

// CloseAllSFUParticipants closes all open extra SFU participant streams.
func (s *Session) CloseAllSFUParticipants(reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if len(s.sfuParticipants) == 0 {
		s.mu.Unlock()
		return
	}
	parts := make([]*SFUParticipantStream, 0, len(s.sfuParticipants))
	for _, part := range s.sfuParticipants {
		if part != nil {
			parts = append(parts, part)
		}
	}
	s.sfuParticipants = nil
	s.UpdatedAt = time.Now()
	s.mu.Unlock()

	for _, part := range parts {
		if part.Aux != nil {
			part.Aux.close()
		}
		fmt.Printf("[%s] sfu_participant_closed slot=%d streamId=%s reason=%s\n",
			s.ID, part.SlotIndex, part.StreamID, reason)
	}
}

// SFUScreenUplink returns the open screen-share uplink stream for an SFU call, or nil.
func (s *Session) SFUScreenUplink() *AuxVideo {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sfuScreenUplink
}

// SFUScreenOpenedAt returns when the current SFU screen-share uplink was opened.
func (s *Session) SFUScreenOpenedAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sfuScreenOpenedAt
}

// SetSFUScreenOpenedAt overrides when the current SFU screen-share uplink was
// opened (used by tests to simulate late joiners arriving after the correlation window).
func (s *Session) SetSFUScreenOpenedAt(openedAt time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.sfuScreenOpenedAt = openedAt
	s.mu.Unlock()
}

// SetSFUParticipantSharer records which sibling gateway session is sourcing an
// sfu-screen-* downlink slot on this session.
func (s *Session) SetSFUParticipantSharer(slotIndex int, sharerSessionID string) {
	if s == nil || sharerSessionID == "" {
		return
	}
	s.mu.Lock()
	if part := s.sfuParticipants[slotIndex]; part != nil {
		part.SharerSessionID = sharerSessionID
	}
	s.mu.Unlock()
}

// IsSFUParticipantHidden reports whether an SFU participant slot is currently hidden
// (for example, a paused screen-share downlink waiting to be retired on re-INVITE).
func (s *Session) IsSFUParticipantHidden(slotIndex int) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	part := s.sfuParticipants[slotIndex]
	hidden := part != nil && part.Hidden
	s.mu.RUnlock()
	return hidden
}

// PauseSFUScreenFromSharer hides an active sfu-screen-* downlink sourced by
// sharerSessionID and detaches its writer so late RTP packets are dropped cleanly.
func (s *Session) PauseSFUScreenFromSharer(sharerSessionID string) (streamID, label string, slotIndex int, paused bool) {
	if s == nil || sharerSessionID == "" {
		return "", "", -1, false
	}
	var aux *AuxVideo
	s.mu.Lock()
	for _, part := range s.sfuParticipants {
		if part != nil && strings.HasPrefix(part.StreamID, "sfu-screen-") && part.SharerSessionID == sharerSessionID && !part.Hidden {
			part.Hidden = true
			streamID = part.StreamID
			label = part.Label
			slotIndex = part.SlotIndex
			aux = part.Aux
			paused = true
			s.UpdatedAt = time.Now()
			break
		}
	}
	s.mu.Unlock()
	if paused && aux != nil {
		aux.setLocalWriter(nil)
	}
	return streamID, label, slotIndex, paused
}



// HasSFUScreenFromSharer reports whether this session already has an active
// sfu-screen-* downlink attributed to sharerSessionID.
func (s *Session) HasSFUScreenFromSharer(sharerSessionID string) bool {
	if s == nil || sharerSessionID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, part := range s.sfuParticipants {
		if part != nil && !part.Hidden && strings.HasPrefix(part.StreamID, "sfu-screen-") && part.SharerSessionID == sharerSessionID {
			return true
		}
	}
	return false
}

// SFUScreenSlotIndex returns the SIP media layout slot index assigned to the
// SFU screen uplink (or -1 if none has been assigned yet).
func (s *Session) SFUScreenSlotIndex() int {
	if s == nil {
		return -1
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.sfuScreenSlotSet {
		return -1
	}
	return s.sfuScreenSlotIndex
}

// SetSFUScreenSlotIndex remembers the SIP media layout slot index assigned to
// the SFU screen uplink so re-shares reuse the same m-line.
func (s *Session) SetSFUScreenSlotIndex(slotIndex int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if slotIndex >= 0 {
		s.sfuScreenSlotIndex = slotIndex
		s.sfuScreenSlotSet = true
	} else {
		s.sfuScreenSlotIndex = 0
		s.sfuScreenSlotSet = false
	}
	s.mu.Unlock()
}

// AuxUplinkVideo returns the AuxVideo instance that should accept an incoming
// browser auxiliary/screen uplink track: the dedicated SFU screen uplink if
// open, otherwise the session's non-primary AuxVideo.
func (s *Session) AuxUplinkVideo() *AuxVideo {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	sfuScreen := s.sfuScreenUplink
	aux := s.auxVideo
	s.mu.RUnlock()
	if sfuScreen != nil {
		return sfuScreen
	}
	if aux != nil && !aux.IsPrimaryVideo() {
		return aux
	}
	return nil
}

// OpenSFUScreenUplink opens a dedicated send-only SIP auxiliary stream for
// screen sharing during an Asterisk ConfBridge SFU call without displacing the
// primary SFU camera downlink in slot 2.
func (s *Session) OpenSFUScreenUplink(rtpConn, rtcpConn *net.UDPConn, rtpPort, rtcpPort int) (*AuxVideo, error) {
	if s == nil {
		return nil, errAuxVideoClosed
	}
	aux := &AuxVideo{
		sessionID:         s.ID + "/sfu-screen",
		rtpConn:           rtpConn,
		rtcpConn:          rtcpConn,
		rtpPort:           rtpPort,
		rtcpPort:          rtcpPort,
		payloadType:       auxDefaultPayloadType,
		packetizationMode: 1,
		sipDirection:      "sendonly",
	}
	aux.uplink.waitIDR = true

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isClosedLocked() {
		return nil, errAuxVideoClosed
	}
	if s.sfuScreenUplink != nil {
		return nil, errAuxVideoOpen
	}
	if s.auxUplinkIDRCache == nil {
		s.auxUplinkIDRCache = &auxUplinkIDRCache{}
	}
	aux.uplinkIDRCache = s.auxUplinkIDRCache
	if s.auxUplinkSSRC != 0 && s.auxUplinkWriteRTCP != nil && s.auxUplinkPC != nil && s.auxUplinkPC == s.PeerConnection {
		aux.uplinkTrackSSRC = s.auxUplinkSSRC
		aux.writeRTCP = s.auxUplinkWriteRTCP
		fmt.Printf("[%s] sfu_screen_uplink_rebound ssrc=%d\n", s.ID, s.auxUplinkSSRC)
	}
	s.sfuScreenUplink = aux
	s.sfuScreenOpenedAt = time.Now()
	s.UpdatedAt = time.Now()
	fmt.Printf("[%s] sfu_screen_uplink_opened rtp_port=%d rtcp_port=%d\n", s.ID, rtpPort, rtcpPort)
	return aux, nil
}

// CloseSFUScreenUplink detaches and closes the SFU screen-share uplink stream.
func (s *Session) CloseSFUScreenUplink(reason string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	aux := s.sfuScreenUplink
	s.sfuScreenUplink = nil
	s.sfuScreenOpenedAt = time.Time{}
	cache := s.auxUplinkIDRCache
	if aux != nil {
		s.UpdatedAt = time.Now()
	}
	s.mu.Unlock()
	if cache != nil {
		cache.reset()
	}
	if aux == nil {
		return false
	}
	aux.close()
	fmt.Printf("[%s] sfu_screen_uplink_closed reason=%s stats=%+v\n", s.ID, reason, aux.Stats())
	return true
}

// PrepareSFUParticipantDownlinkTrack ensures a send-only WebRTC video
// transceiver exists on the live PeerConnection for the given SFU streamID.
func (s *Session) PrepareSFUParticipantDownlinkTrack(streamID string) error {
	if s == nil || strings.TrimSpace(streamID) == "" {
		return fmt.Errorf("streamId is required")
	}
	s.mu.RLock()
	pc := s.PeerConnection
	existing := s.sfuDownlinks[streamID]
	s.mu.RUnlock()
	if pc == nil {
		return fmt.Errorf("peer connection not available")
	}
	if existing != nil && existing.pc == pc {
		return nil
	}

	track := newAuxDownlinkLocalTrack(streamID, fmt.Sprintf("pion-%s-%s", streamID, s.ID))
	transceiver, err := pc.AddTransceiverFromTrack(track,
		webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		return fmt.Errorf("add SFU participant video transceiver: %w", err)
	}

	s.mu.Lock()
	if s.sfuDownlinks == nil {
		s.sfuDownlinks = make(map[string]*sfuParticipantTrack)
	}
	s.sfuDownlinks[streamID] = &sfuParticipantTrack{
		pc:          pc,
		track:       track,
		transceiver: transceiver,
	}
	s.mu.Unlock()

	go s.readSFUSenderRTCP(streamID, transceiver.Sender())
	return nil
}

// HasNegotiatedSFUDownlink reports whether streamID already has a negotiated
// send-only transceiver on the live PeerConnection.
func (s *Session) HasNegotiatedSFUDownlink(streamID string) bool {
	if s == nil || strings.TrimSpace(streamID) == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	dl := s.sfuDownlinks[streamID]
	return dl != nil && dl.pc == s.PeerConnection && dl.transceiver != nil && dl.transceiver.Mid() != ""
}

// AttachSFUParticipantDownlinkTrack binds the open SIP-side participant stream
// onto its negotiated WebRTC downlink track.
func (s *Session) AttachSFUParticipantDownlinkTrack(streamID string) error {
	if s == nil || strings.TrimSpace(streamID) == "" {
		return fmt.Errorf("streamId is required")
	}
	s.mu.RLock()
	pc := s.PeerConnection
	dl := s.sfuDownlinks[streamID]
	var part *SFUParticipantStream
	for _, p := range s.sfuParticipants {
		if p != nil && p.StreamID == streamID {
			part = p
			break
		}
	}
	s.mu.RUnlock()

	if part == nil || part.Aux == nil {
		return fmt.Errorf("SFU participant stream %s is not open", streamID)
	}
	if dl == nil || dl.pc != pc {
		return fmt.Errorf("SFU participant track %s is not prepared", streamID)
	}
	if dl.transceiver == nil || dl.transceiver.Mid() == "" {
		return fmt.Errorf("client offer has no receive-only video section for %s", streamID)
	}
	part.Aux.setLocalWriter(dl.track)
	fmt.Printf("[%s] sfu_participant_downlink_attached streamId=%s mid=%s\n",
		s.ID, streamID, dl.transceiver.Mid())
	return nil
}

func (s *Session) detachSFUParticipantTracks() {
	if s == nil {
		return
	}
	s.mu.Lock()
	var auxes []*AuxVideo
	for _, part := range s.sfuParticipants {
		if part != nil && part.Aux != nil {
			auxes = append(auxes, part.Aux)
		}
	}
	s.sfuDownlinks = nil
	s.mu.Unlock()

	for _, aux := range auxes {
		aux.SetLocalTrack(nil)
	}
}

func (s *Session) readSFUSenderRTCP(streamID string, sender *webrtc.RTPSender) {
	if sender == nil {
		return
	}
	buf := make([]byte, auxBufferSize(s.RTPBufferSize))
	for {
		n, _, err := sender.Read(buf)
		if err != nil {
			return
		}
		part := s.SFUParticipantByStreamID(streamID)
		if part == nil || part.Aux == nil {
			continue
		}
		packets, err := rtcp.Unmarshal(buf[:n])
		if err != nil {
			continue
		}
		part.Aux.HandleBrowserRTCP(packets)
	}
}
