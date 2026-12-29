package session

import (
	"fmt"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

// Browser RTCP handling shared by the first PeerConnection and every
// replacement built for resume or @switch. A replacement used to run a
// cut-down copy: its PLI/FIR used a trigger the recovery logic did not know
// and its NACKs were discarded, so a resumed call lost packet retransmission
// and keyframe recovery.

// RED and Opus both use a 48 kHz RTP clock. Keep feedback for only the
// current PeerConnection, and expire it independently of video reports.
type audioFeedback struct {
	at     time.Time
	jitter time.Duration
	loss   uint8
}

func (a *audioFeedback) pressure(now time.Time) (busy, severe bool) {
	if a == nil || now.Before(a.at) || now.Sub(a.at) > 2500*time.Millisecond {
		return false, false
	}
	return a.jitter >= 6*time.Millisecond || a.loss > 0, a.jitter >= 18*time.Millisecond || a.loss >= 5
}

// Keep reading even when ABR is disabled so Pion interceptors see RTCP.
func (s *Session) drainSenderRTCP(sender *webrtc.RTPSender, pc *webrtc.PeerConnection) {
	if sender == nil {
		return
	}
	buf := make([]byte, s.RTPBufferSize)
	for {
		n, _, err := sender.Read(buf)
		if err != nil {
			return
		}
		adapt := s.listBridgeSessions != nil && s.WebRTCTWCCEnabled
		if !adapt && !s.PathEnabled() {
			continue
		}
		packets, err := rtcp.Unmarshal(buf[:n])
		if err != nil {
			continue
		}
		for _, pkt := range packets {
			rr, ok := pkt.(*rtcp.ReceiverReport)
			if !ok || len(rr.Reports) == 0 {
				continue
			}
			enc := sender.GetParameters().Encodings
			if len(enc) != 1 {
				continue
			}
			for _, r := range rr.Reports {
				if r.SSRC != uint32(enc[0].SSRC) {
					continue
				}
				s.mu.RLock()
				if s.PeerConnection == pc {
					s.notePathReports(2, rr.Reports, r.SSRC, 48000)
					s.noteReceiverAudioJitter(r.Jitter)
					if adapt {
						s.pacing.audio.Store(&audioFeedback{time.Now(), time.Duration(r.Jitter) * time.Second / 48000, r.FractionLost})
					}
				}
				s.mu.RUnlock()
			}
		}
	}
}

// readVideoSenderRTCP handles the browser's feedback about our video track:
// PLI/FIR become a keyframe request toward the SIP side and NACKs are answered
// from the retransmission cache.
func (s *Session) readVideoSenderRTCP(sender *webrtc.RTPSender) {
	if sender == nil {
		return
	}
	buf := make([]byte, s.RTPBufferSize)
	for {
		if s.GetState() == StateEnded {
			return
		}
		n, _, err := sender.Read(buf)
		if err != nil {
			return
		}
		packets, err := rtcp.Unmarshal(buf[:n])
		if err != nil {
			continue
		}
		if track := sender.Track(); track == nil || track != s.currentVideoTrack() {
			continue
		}
		for _, p := range packets {
			switch pkt := p.(type) {
			case *rtcp.PictureLossIndication:
				fmt.Printf("[%s] 📸 Received PLI from browser for video (RTPSender)\n", s.ID)
				s.SendBrowserRecoveryToAsterisk("browser-pli")
			case *rtcp.FullIntraRequest:
				fmt.Printf("[%s] 📸 Received FIR from browser for video (RTPSender)\n", s.ID)
				s.SendBrowserRecoveryToAsterisk("browser-fir")
			case *rtcp.TransportLayerNack:
				s.handleBrowserVideoNACK(pkt.Nacks)
			case *rtcp.ReceiverReport:
				if s.PathEnabled() && len(pkt.Reports) != 0 {
					if enc := sender.GetParameters().Encodings; len(enc) == 1 {
						s.notePathReports(3, pkt.Reports, uint32(enc[0].SSRC), 90000)
					}
				}
				s.NoteBrowserVideoReceiverReport(pkt)
				s.adaptAgentVideo(sender, pkt, time.Now())
			}
		}
	}
}

// handleBrowserVideoNACK resends cached packets for a browser NACK.
func (s *Session) handleBrowserVideoNACK(nacks []rtcp.NackPair) {
	if len(nacks) == 0 {
		return
	}
	now := time.Now()
	nacks = nacks[:min(len(nacks), maxNACKPairs)]
	sig := buildNACKSignature(nacks)
	if s.shouldSuppressBrowserNACK(sig, now) {
		return
	}
	sent, misses := s.repairVideo(nacks, now)
	missing := len(misses)
	if missing > 0 {
		s.forwardBrowserNACKToAsterisk(rtcp.NackPairsFromSequenceNumbers(misses))
	}
	if (sent > 0 || missing > 0) && !s.shouldSuppressNACKHandledLog(sig, sent, missing, now) {
		fmt.Printf("[%s] 🔁 NACK handled (retransmit=%d, missing=%d)\n", s.ID, sent, missing)
	}
}

// browserNACKMatchesSIPSequence reports whether browser NACK sequence numbers
// are the SIP sender's own. The H.264 AU normalizer renumbers SIP->WebRTC video
// (and inserts SPS/PPS packets), so with it enabled a browser NACK names
// packets Asterisk never sent under those numbers.
func (s *Session) browserNACKMatchesSIPSequence() bool {
	return !s.VideoAUNormalizeEnabled
}

// forwardBrowserNACKToAsterisk asks Asterisk to resend packets the cache no
// longer holds, only when the sequence numbers mean the same thing there.
func (s *Session) forwardBrowserNACKToAsterisk(nacks []rtcp.NackPair) {
	if !s.browserNACKMatchesSIPSequence() {
		return
	}
	s.SendNACKToAsterisk(nacks)
}

// readReceiverRTCP drains RTCP arriving on a receiver (sender reports and any
// feedback Pion routes there) so interceptors keep working.
func (s *Session) readReceiverRTCP(receiver *webrtc.RTPReceiver, kind string) {
	if receiver == nil {
		return
	}
	buf := make([]byte, s.RTPBufferSize)
	for {
		if s.GetState() == StateEnded {
			return
		}
		n, _, err := receiver.Read(buf)
		if err != nil {
			return
		}
		if kind != "video" {
			continue
		}
		packets, err := rtcp.Unmarshal(buf[:n])
		if err != nil {
			continue
		}
		for _, p := range packets {
			switch pkt := p.(type) {
			case *rtcp.PictureLossIndication:
				fmt.Printf("[%s] 📸 Received PLI from browser for video\n", s.ID)
				s.SendBrowserRecoveryToAsterisk("browser-pli")
			case *rtcp.FullIntraRequest:
				fmt.Printf("[%s] 📸 Received FIR from browser for video\n", s.ID)
				s.SendBrowserRecoveryToAsterisk("browser-fir")
			case *rtcp.TransportLayerNack:
				s.handleBrowserVideoNACK(pkt.Nacks)
			}
		}
	}
}
