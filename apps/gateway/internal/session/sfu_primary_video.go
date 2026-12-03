package session

import (
	"encoding/binary"
	"sync"
	"time"

	"github.com/pion/rtp"
)

// primaryVideoAuxSink adapts an AuxVideo downlink (such as Asterisk ConfBridge
// SFU's second m=video stream) to write into the session's primary WebRTC
// VideoTrack with monotonic sequence numbers and timestamps across SSRCs.
type primaryVideoAuxSink struct {
	sess *Session

	normMu      sync.Mutex
	hasEgress   bool
	lastInSSRC  uint32
	lastInSeq   uint16
	lastInTS    uint32
	outSeq      uint16
	outTS       uint32
	lastWriteAt  time.Time
	nowFn        func() time.Time
	onVideoReady func()
}

func (t *primaryVideoAuxSink) NormalizeDownlink(data []byte) ([]byte, uint16, uint16) {
	if len(data) < 12 {
		return data, 0, 0
	}
	inSeq := binary.BigEndian.Uint16(data[2:4])
	inTS := binary.BigEndian.Uint32(data[4:8])
	inSSRC := binary.BigEndian.Uint32(data[8:12])
	now := time.Now()
	if t.nowFn != nil {
		now = t.nowFn()
	}

	t.normMu.Lock()
	if !t.hasEgress {
		t.hasEgress = true
		t.lastInSSRC = inSSRC
		t.lastInSeq = inSeq
		t.lastInTS = inTS
		t.outSeq = inSeq
		t.outTS = inTS
		t.lastWriteAt = now
	} else if inSSRC == t.lastInSSRC {
		seqDelta := uint16(inSeq - t.lastInSeq)
		if seqDelta >= 1 && seqDelta <= 64 {
			t.outSeq += seqDelta
		} else {
			t.outSeq++
		}
		if inTS != t.lastInTS {
			tsDelta := inTS - t.lastInTS
			if tsDelta < 0x80000000 && tsDelta <= 90000*60 {
				t.outTS += tsDelta
			} else {
				t.outTS += elapsedVideoTicks(now.Sub(t.lastWriteAt))
			}
		}
		t.lastInSeq = inSeq
		t.lastInTS = inTS
		t.lastWriteAt = now
	} else {
		// New SIP SSRC (e.g. participant switched in ConfBridge SFU).
		t.outSeq++
		t.outTS += elapsedVideoTicks(now.Sub(t.lastWriteAt))
		t.lastInSSRC = inSSRC
		t.lastInSeq = inSeq
		t.lastInTS = inTS
		t.lastWriteAt = now
	}
	outSeq := t.outSeq
	outTS := t.outTS
	t.normMu.Unlock()

	out := make([]byte, len(data))
	copy(out, data)
	binary.BigEndian.PutUint16(out[2:4], outSeq)
	binary.BigEndian.PutUint32(out[4:8], outTS)
	return out, outSeq, uint16(outSeq - inSeq)
}

func (t *primaryVideoAuxSink) Write(data []byte) (int, error) {
	if len(data) < 12 || t == nil || t.sess == nil {
		return 0, errVideoEgressStopped
	}
	t.sess.CacheVideoRTPPacket(binary.BigEndian.Uint16(data[2:4]), data)
	n, err := t.sess.WriteVideoToWebRTC(data)
	if err == nil {
		var hdr rtp.Header
		if hlen, herr := hdr.Unmarshal(data); herr == nil && hlen < len(data) && isH264KeyframeStart(data[hlen:]) {
			t.sess.RecordKeyframe()
			if t.sess.TryMarkRemoteVideoReady(true) {
				t.normMu.Lock()
				cb := t.onVideoReady
				t.normMu.Unlock()
				if cb != nil {
					cb()
				}
			}
		}
	}
	return n, err
}

// PrimaryVideoAuxSink returns the session-scoped primary video sink used by SFU
// secondary m=video downlinks, creating it lazily on first use.
func (s *Session) PrimaryVideoAuxSink() *primaryVideoAuxSink {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sfuPrimarySink == nil {
		s.sfuPrimarySink = &primaryVideoAuxSink{
			sess:  s,
			nowFn: time.Now,
		}
	}
	return s.sfuPrimarySink
}

// AttachPrimaryVideoAuxDownlink routes an AuxVideo downlink into the session's
// primary WebRTC VideoTrack instead of a separate screen-share track.
func (s *Session) AttachPrimaryVideoAuxDownlink(aux *AuxVideo) {
	s.AttachPrimaryVideoAuxDownlinkWithReady(aux, nil)
}

// AttachPrimaryVideoAuxDownlinkWithReady routes an AuxVideo downlink into the
// session's primary WebRTC VideoTrack and invokes onVideoReady when the first
// H.264 IDR frame transitions the session's ready latch.
func (s *Session) AttachPrimaryVideoAuxDownlinkWithReady(aux *AuxVideo, onVideoReady func()) {
	if s == nil || aux == nil {
		return
	}
	sink := s.PrimaryVideoAuxSink()
	sink.normMu.Lock()
	sink.onVideoReady = onVideoReady
	sink.normMu.Unlock()
	aux.SetPrimaryVideo(true)
	aux.setLocalWriter(sink)
}
