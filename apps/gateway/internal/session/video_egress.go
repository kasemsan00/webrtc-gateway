package session

import (
	"errors"
	"fmt"
	"time"

	"github.com/pion/webrtc/v4"
)

var errVideoEgressStopped = errors.New("video egress stopped")

// WriteVideoToWebRTC writes one RTP packet onto the WebRTC video track.
// Hangup/BYE must call StopVideoEgress before PeerConnection.Close(); writing
// to TrackLocalStaticRTP concurrently with Close can deadlock pion and block
// the next outbound call.
func (s *Session) WriteVideoToWebRTC(data []byte) (int, error) {
	if !s.paceVideo(len(data)) {
		return 0, errVideoEgressStopped
	}
	s.videoEgressMu.Lock()
	defer s.videoEgressMu.Unlock()
	if s.videoEgressClosed {
		return 0, errVideoEgressStopped
	}
	// VideoTrack is swapped under s.mu (resume, @switch, make-before-break).
	// Lock order is videoEgressMu, then s.mu.
	track := s.currentVideoTrack()
	if track == nil {
		return 0, errVideoEgressStopped
	}
	n, err := track.Write(data)
	if err == nil && n > 0 {
		if s.insights.firstWrite.Load() == 0 {
			s.insights.firstWrite.CompareAndSwap(0, time.Now().UnixMilli())
		}
		s.noteVideoInRawRTP(data)
	} else if err != nil {
		s.liveMedia.webWriteErrors.Add(1)
	}
	return n, err
}

// WriteVideoRetransmitToWebRTC resends a cached RTP packet in response to a
// browser NACK. Tracks implementing VideoRetransmitTrack emit an RFC 4588 RTX
// packet on rtxSSRC when video/rtx was negotiated; otherwise it falls back to
// writing on the primary video SSRC.
func (s *Session) WriteVideoRetransmitToWebRTC(data []byte) (int, error) {
	s.videoEgressMu.Lock()
	defer s.videoEgressMu.Unlock()
	if s.videoEgressClosed {
		return 0, errVideoEgressStopped
	}
	track := s.currentVideoTrack()
	if track == nil {
		return 0, errVideoEgressStopped
	}
	if rtxTrack, ok := track.(VideoRetransmitTrack); ok {
		return rtxTrack.WriteRetransmit(data)
	}
	return track.Write(data)
}

func (s *Session) currentVideoTrack() VideoEgressTrack {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.VideoTrack
}

// HasVideoTrack reports whether a WebRTC video track is attached.
func (s *Session) HasVideoTrack() bool {
	return s.currentVideoTrack() != nil
}

// StopVideoEgress waits for any in-flight WebRTC video write, then rejects
// further writes. Call this immediately before PeerConnection.Close().
func (s *Session) StopVideoEgress() {
	s.videoEgressMu.Lock()
	s.videoEgressClosed = true
	s.videoEgressMu.Unlock()
}

// DetachPeerConnection stops video egress and takes the PeerConnection so the
// caller can close it without racing later cleanup.
func (s *Session) DetachPeerConnection() *webrtc.PeerConnection {
	if s == nil {
		return nil
	}
	s.StopVideoEgress()
	// The auxiliary track belongs to the same PeerConnection.
	s.detachAuxVideoTrack()
	// No audio write may be in flight on these tracks when the caller
	// closes the PeerConnection (same pion Write/Close overlap as video).
	s.audioEgressMu.Lock()
	s.mu.Lock()
	pc := s.PeerConnection
	legacy := s.legacyPeerConnection
	s.PeerConnection = nil
	s.AudioTrack = nil
	s.VideoTrack = nil
	s.legacyPeerConnection = nil
	s.legacyAudioTrack = nil
	s.legacyVideoTrack = nil
	s.closed = true
	s.mu.Unlock()
	s.audioEgressMu.Unlock()
	if legacy != nil && legacy != pc {
		ClosePeerConnectionAsync(legacy, s.ID)
	}
	return pc
}

// ClosePeerConnectionAsync closes a detached PeerConnection off the signaling
// goroutine. pion Close can block for seconds if a track write raced it.
func ClosePeerConnectionAsync(pc *webrtc.PeerConnection, sessionID string) {
	if pc == nil {
		return
	}
	go func() {
		if err := pc.Close(); err != nil {
			fmt.Printf("[%s] PeerConnection.Close() error: %v\n", sessionID, err)
			return
		}
		fmt.Printf("[%s] ✅ PeerConnection closed\n", sessionID)
	}()
}
