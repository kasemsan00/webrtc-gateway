package sip

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"

	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

// normalizedVideoWriteResult reports whether an access unit was emitted and
// whether it committed @switch video gate release.
type normalizedVideoWriteResult struct {
	emitted      bool
	gateReleased bool
	generation   int
}

// writeNormalizedVideoAccessUnit is the single owner of gate evaluation,
// packet writes, and release commit/abort for one normalized access unit.
// Callers must serialize invocations so a later AU cannot overtake a reserved
// IDR while it is being written.
func writeNormalizedVideoAccessUnit(
	sess *session.Session,
	au session.NormalizedH264AccessUnit,
	now time.Time,
	write func([]byte) (int, error),
) normalizedVideoWriteResult {
	if write != nil && sess.HasPendingSIPVideoIDRWrite() {
		_, _ = sess.WritePendingSIPVideoIDR(write)
	}

	decision := sess.EvaluateSwitchVideoAccessUnit(au, now)
	if !decision.Emit {
		sess.NoteFlowGate(false, now)
		if decision.Reason == "undersized-idr" {
			sess.RequestSIPKeyframeAfterUndersizedSwitchIDR(decision.Generation, now)
		}
		return normalizedVideoWriteResult{}
	}

	abort := func(reason string) {
		if decision.Reservation != 0 {
			sess.AbortSwitchVideoGateRelease(au.Generation, decision.Reservation, reason)
		}
	}
	if len(au.Packets) == 0 {
		abort("empty-access-unit")
		return normalizedVideoWriteResult{}
	}
	if au.IsIDR && au.ParameterSetsReady {
		sess.NoteFlowGate(true, now)
	}

	sess.NumberSIPVideoAccessUnit(&au)
	logVideoTimestampDiscontinuity(sess.ID, au.Discontinuity)
	logVideoSameTimestampSplit(sess.ID, au.SameTimestampSplit)

	for _, packet := range au.Packets {
		data, err := packet.Marshal()
		if err != nil {
			fmt.Printf("[%s] h264_au_write_error stage=marshal seq=%d error=%v\n", sess.ID, packet.SequenceNumber, err)
			abort("marshal-failed")
			if au.IsIDR {
				sess.RememberSIPVideoIDR(au, false)
			}
			return normalizedVideoWriteResult{}
		}
		if n, err := write(data); err != nil || n != len(data) {
			if err == nil {
				err = io.ErrShortWrite
			}
			fmt.Printf("[%s] h264_au_write_error stage=track seq=%d error=%v\n", sess.ID, packet.SequenceNumber, err)
			abort("track-write-failed")
			if au.IsIDR {
				sess.RememberSIPVideoIDR(au, false)
			}
			return normalizedVideoWriteResult{}
		}
		sess.CacheVideoRTPPacket(packet.SequenceNumber, data)
	}
	if au.IsIDR {
		sess.RememberSIPVideoIDR(au, true)
	}
	noteDiscontinuityIDR := func() {
		if au.IsIDR && au.Discontinuity != nil {
			sess.NoteVideoDiscontinuityIDR(now)
		}
	}

	if decision.Reservation != 0 {
		if !sess.CommitSwitchVideoGateRelease(
			au.Generation,
			decision.Reservation,
			now,
		) {
			fmt.Printf("[%s] h264_au_write_error stage=gate-commit generation=%d reservation=%d\n",
				sess.ID, au.Generation, decision.Reservation)
			return normalizedVideoWriteResult{}
		}
		noteDiscontinuityIDR()
		sess.NoteFlowDelivery(time.Now())
		return normalizedVideoWriteResult{
			emitted:      true,
			gateReleased: true,
			generation:   au.Generation,
		}
	}
	noteDiscontinuityIDR()
	if au.IsIDR && au.ParameterSetsReady {
		sess.NoteFlowDelivery(time.Now())
	}
	return normalizedVideoWriteResult{emitted: true}
}

func logVideoTimestampDiscontinuity(sessionID string, d *session.H264TimestampDiscontinuity) {
	if d == nil {
		return
	}
	fmt.Printf("[%s] sip_video_ts_discontinuity reason=%s in_prev=%d in=%d out_prev=%d out=%d wall_ms=%d\n",
		sessionID, d.Reason, d.PreviousIncoming, d.Incoming, d.PreviousOutgoing, d.Outgoing, d.Wall.Milliseconds())
}

// logVideoSameTimestampSplit logs the first five reused-timestamp access
// units of a stream, then every 50th. first_mb=0 means a separate picture
// that shares the timestamp; >0 means the tail of one split picture.
func logVideoSameTimestampSplit(sessionID string, d *session.H264SameTimestampSplit) {
	if d == nil || (d.Count > 5 && d.Count%50 != 0) {
		return
	}
	fmt.Printf("[%s] sip_video_ts_discontinuity reason=same-picture-split in=%d out=%d reused=true first_mb=%d packets=%d prev_packets=%d count=%d wall_ms=%d\n",
		sessionID, d.Incoming, d.Outgoing, d.FirstMB, d.Packets, d.PreviousPackets, d.Count, d.Wall.Milliseconds())
}

const (
	rtpPortSlotStep         = 4
	periodicPLIInitialDelay = 150 * time.Millisecond
)

func rtpPortSlotCount(portMin, portMax int) int {
	if portMax < portMin+(rtpPortSlotStep-1) {
		return 0
	}
	return ((portMax - (rtpPortSlotStep - 1) - portMin) / rtpPortSlotStep) + 1
}

func rtpBindIP() net.IP {
	return rtpBindIPForMode(testing.Testing())
}

// rtpBindIPForMode returns 127.0.0.1 under `go test` so Windows Defender
// Firewall never prompts on wildcard binds, while keeping 0.0.0.0 unchanged in
// production.
func rtpBindIPForMode(testMode bool) net.IP {
	if testMode {
		return net.IPv4(127, 0, 0, 1)
	}
	return net.ParseIP("0.0.0.0")
}

// bindRTPPortQuad allocates 4 consecutive UDP ports (audioRTP, audioRTCP,
// videoRTP, videoRTCP) starting from an atomic round-robin cursor across
// [PortMin, PortMax] and wrapping around cleanly.
func (s *Server) bindRTPPortQuad() (port int, audioConn, audioRTCPConn, videoConn, videoRTCPConn *net.UDPConn, err error) {
	slotCount := rtpPortSlotCount(s.rtpConfig.PortMin, s.rtpConfig.PortMax)
	if slotCount <= 0 {
		return 0, nil, nil, nil, nil, fmt.Errorf("failed to find available RTP port in range %d-%d", s.rtpConfig.PortMin, s.rtpConfig.PortMax)
	}

	bindIP := rtpBindIP()
	seq := s.rtpPortCursor.Add(1) - 1
	startSlot := int(seq % uint64(slotCount))

	for offset := 0; offset < slotCount; offset++ {
		slot := (startSlot + offset) % slotCount
		candidatePort := s.rtpConfig.PortMin + slot*rtpPortSlotStep

		// Create audio RTP listener (port)
		aConn, err := net.ListenUDP("udp", &net.UDPAddr{
			Port: candidatePort,
			IP:   bindIP,
		})
		if err != nil {
			continue
		}

		// Create audio RTCP listener (port + 1)
		aRTCPConn, err := net.ListenUDP("udp", &net.UDPAddr{
			Port: candidatePort + 1,
			IP:   bindIP,
		})
		if err != nil {
			aConn.Close()
			continue
		}

		// Create video RTP listener (port + 2)
		vConn, err := net.ListenUDP("udp", &net.UDPAddr{
			Port: candidatePort + 2,
			IP:   bindIP,
		})
		if err != nil {
			aConn.Close()
			aRTCPConn.Close()
			continue
		}

		// Create video RTCP listener (port + 3)
		vRTCPConn, err := net.ListenUDP("udp", &net.UDPAddr{
			Port: candidatePort + 3,
			IP:   bindIP,
		})
		if err != nil {
			aConn.Close()
			aRTCPConn.Close()
			vConn.Close()
			continue
		}

		if offset > 0 {
			s.rtpPortCursor.CompareAndSwap(seq+1, seq+uint64(offset)+1)
		}
		return candidatePort, aConn, aRTCPConn, vConn, vRTCPConn, nil
	}

	return 0, nil, nil, nil, nil, fmt.Errorf("failed to find available RTP port in range %d-%d", s.rtpConfig.PortMin, s.rtpConfig.PortMax)
}

// startRTPListenerForSession starts audio and video RTP listeners for a session
func (s *Server) startRTPListenerForSession(sess *session.Session, options queueHandoffOptions) (int, error) {
	port, audioConn, audioRTCPConn, videoConn, videoRTCPConn, err := s.bindRTPPortQuad()
	if err != nil {
		return 0, err
	}

	audioRTCPPort := port + 1
	videoPort := port + 2
	videoRTCPPort := port + 3

	// Store connections in session
	sess.SetRTPConnection(audioConn, port)
	sess.SetAudioRTCPConnection(audioRTCPConn, audioRTCPPort)
	sess.SetVideoRTPConnection(videoConn, videoPort)
	sess.SetVideoRTCPConnection(videoRTCPConn, videoRTCPPort)

	// Rescue channel: some SIP peers deliver video RTP to the dedicated RTCP
	// port (RTP+1). Demux those into the same SIP→WebRTC video path.
	videoRTPRescue := make(chan videoUDPIngress, 128)

	// Start forwarding RTP to session's tracks
	go s.handleAudioRTPPacketsForSession(audioConn, sess, options)
	go s.handleVideoRTPPacketsForSession(videoConn, sess, videoRTPRescue, options)

	// Start forwarding RTCP (dedicated ports) to session handlers
	go s.handleAudioRTCPPacketsForSession(audioRTCPConn, sess)
	go s.handleVideoRTCPPacketsForSession(videoRTCPConn, sess, videoRTPRescue)

	// Start periodic PLI sender for fast video start
	go s.startPeriodicPLIForSession(sess)
	// Ask the browser for an IDR until one is forwarded, then only as a
	// long safety net. Linphone recovery is SIP INFO FIR / RTCP FIR/PLI.
	go s.startProactiveBrowserPLIForSession(sess)
	// Start keyframe watchdog to recover from stalled decoders (iOS VideoToolbox)
	go s.startKeyframeWatchdogForSession(sess)

	fmt.Printf("[%s] 📞 Audio RTP listener started on port: %d\n", sess.ID, port)
	fmt.Printf("[%s] 📞 Audio RTCP listener started on port: %d\n", sess.ID, audioRTCPPort)
	fmt.Printf("[%s] 📞 Video RTP listener started on port: %d\n", sess.ID, videoPort)
	fmt.Printf("[%s] 📞 Video RTCP listener started on port: %d\n", sess.ID, videoRTCPPort)
	sess.MarkMediaForwardReady()
	return port, nil
}

// logAudioWriteError logs the first few consecutive audio write errors, then
// one in every 500.
func logAudioWriteError(sessionID string, consecutive int, err error) {
	if consecutive <= 3 || consecutive%500 == 0 {
		fmt.Printf("[%s] Error writing to audio track (consecutive=%d): %v\n", sessionID, consecutive, err)
	}
}

// handleAudioRTPPacketsForSession reads audio RTP packets and writes them to a session's audio track
func (s *Server) handleAudioRTPPacketsForSession(conn *net.UDPConn, sess *session.Session, options queueHandoffOptions) {
	buffer := make([]byte, s.rtpConfig.BufferSize)
	packetCount := 0

	fmt.Printf("[%s] Audio RTP handler started, AudioTrack is nil: %v\n", sess.ID, !sess.HasAudioTrack())
	audioWriteErrors := 0

	// Create ICE credentials for STUN response
	iceCreds := &ICECredentials{
		LocalUfrag: sess.ICEUfrag,
		LocalPwd:   sess.ICEPwd,
	}

	// Track last DTMF event to avoid duplicate notifications
	var lastDTMFEvent uint8 = 255 // Invalid value
	var lastDTMFEnded bool = true

	var live liveOpus
	var meter *session.QueueAudioTiming
	if options.automatic || options.continuous || options.stretchVideo {
		meter = sess.NewQueueAudioTiming()
		if meter != nil {
			defer meter.EndBridge()
		}
	}

	send := func(outBuf []byte) bool {
		if live.scheduled && !live.policy.SameLeg(sess) {
			live.have = false
			return sess.GetState() != session.StateEnded
		}
		if err := sess.WriteAudioToWebRTC(outBuf); err != nil {
			// A transient error (e.g. no track while the PeerConnection is
			// replaced on resume) must not kill SIP->WebRTC audio for the
			// rest of the call. Only a finished session stops the loop.
			if sess.GetState() == session.StateEnded {
				return false
			}
			live.have = false
			audioWriteErrors++
			if meter != nil {
				meter.BridgeWriteFailed(time.Now())
			}
			logAudioWriteError(sess.ID, audioWriteErrors, err)
			return true
		}
		audioWriteErrors = 0
		sess.NoteLiveAudioWritten()
		if live.have && live.policy.Monitor && live.samples.total < 501 {
			live.written(time.Now())
		}
		if meter != nil {
			now := time.Now()
			if meter.Finished(now) {
				meter.EndBridge()
				meter = nil
			} else {
				meter.Output(now, outBuf)
			}
		}
		if sess.TryMarkRemoteAudioReady() {
			s.notifyRemoteMediaReady(sess, "audio")
		}
		return true
	}

	var prompt *promptAudio
	var prime agentPrime
	var audioTiming audioProbe
	var deadline time.Time
	if options.paceAudio && !options.automatic {
		prompt = newPromptAudio()
		prompt.timing = meter
	}
	readAudio := newPathReader(conn, sess, false)
	for {
		if prompt != nil && prompt.trialEnded {
			prompt = nil
			if !deadline.IsZero() {
				if err := conn.SetReadDeadline(time.Time{}); err != nil {
					return
				}
				deadline = time.Time{}
			}
		}
		if prompt != nil && prompt.ring != nil {
			if data := prompt.pop(time.Now()); data != nil {
				if !send(data) {
					return
				}
				continue
			}
			if next := prompt.deadline(); !next.Equal(deadline) {
				if err := conn.SetReadDeadline(next); err != nil {
					return
				}
				deadline = next
			}
		}
		// A prompt can retain its RTP offsets after its ring retires. Only
		// one clock may own the socket (prompt, primer or live cadence).
		if (prompt == nil || prompt.ring == nil) && (prime.pending != nil || !live.due.IsZero() || !deadline.IsZero()) {
			next := prime.due
			if !live.due.IsZero() {
				next = live.due
			}
			if !next.IsZero() && !time.Now().Before(next) {
				if !prime.flush(send) || !live.flush(send) {
					return
				}
				continue
			}
			if !deadline.Equal(next) {
				if err := conn.SetReadDeadline(next); err != nil {
					return
				}
				deadline = next
			}
		}
		n, remoteAddr, err := readAudio(buffer)
		if err != nil && !deadline.IsZero() && errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		if err != nil {
			if sess.GetState() == session.StateEnded {
				return
			}
			fmt.Printf("[%s] Error reading audio RTP packet: %v\n", sess.ID, err)
			return
		}

		// Handle STUN packets (ICE connectivity check)
		if HandleSTUNPacket(conn, buffer[:n], remoteAddr, iceCreds, sess.ID, "audio") {
			continue
		}

		// Muxed RTCP (the gateway offers a=rtcp-mux on audio). An SR/RR parsed
		// as RTP would go into the Opus track as a garbage packet with a wild
		// sequence and timestamp, and mark remote audio ready too early.
		if isRTCPPacketCheck(buffer[:n]) {
			report := "rr"
			if buffer[1] == 200 {
				report = "sr"
			}
			sess.NoteInboundRTCP("audio", report)
			if sess.PathEnabled() {
				if packets, err := rtcp.Unmarshal(buffer[:n]); err == nil {
					for _, pkt := range packets {
						switch r := pkt.(type) {
						case *rtcp.ReceiverReport:
							sess.NoteSIPReports(false, r.Reports)
						case *rtcp.SenderReport:
							sess.NoteSIPReports(false, r.Reports)
						}
					}
				}
			}
			continue
		}

		// Check if this is an RTP packet (minimum 12 bytes header)
		if n < 12 {
			continue
		}

		// Check RTP version (must be 2)
		version := (buffer[0] >> 6) & 0x03
		if version != 2 {
			continue
		}

		arrived := time.Now()
		sess.NoteSIPIngress(false, buffer[:n], remoteAddr, arrived)
		// Learn symmetric RTP endpoint from actual RTP source (for NAT/symmetric RTP handling)
		// This ensures RTP forwarding goes to the correct port even if it differs from SDP
		packetCount++
		if packetCount == 1 || packetCount <= 5 {
			sess.UpdateAsteriskAudioEndpointFromRTP(remoteAddr)
		}

		// Check payload type for DTMF (telephone-event, PT 101)
		payloadType := buffer[1] & 0x7F
		if payloadType == DTMFPayloadType {
			if !live.bypass(send) {
				return
			}
			// Parse DTMF event
			packet := &rtp.Packet{}
			if err := packet.Unmarshal(buffer[:n]); err == nil {
				dtmfEvent, isEnd, err := ParseDTMFFromRTP(packet)
				if err == nil && dtmfEvent != nil {
					// Only notify on new events or when event ends (to avoid duplicates)
					if dtmfEvent.Event != lastDTMFEvent || (isEnd && !lastDTMFEnded) {
						digitName := GetDigitName(dtmfEvent.Event)
						fmt.Printf("📞 [%s] DTMF received from SIP: '%s' (event=%d, end=%v, duration=%d)\n",
							sess.ID, digitName, dtmfEvent.Event, isEnd, dtmfEvent.Duration)

						if dtmfEvent.Event != lastDTMFEvent {
							s.logEvent(&logstore.Event{
								Timestamp: time.Now(),
								SessionID: sess.ID,
								Category:  "sip",
								Name:      "sip_dtmf_received",
								Data: map[string]interface{}{
									"digits":   digitName,
									"event":    dtmfEvent.Event,
									"duration": dtmfEvent.Duration,
								},
							})
						}

						// Notify WebSocket client only on first packet of new digit
						if dtmfEvent.Event != lastDTMFEvent && s.dtmfNotifier != nil {
							s.dtmfNotifier.NotifyDTMF(sess.ID, digitName)
						}

						lastDTMFEvent = dtmfEvent.Event
						lastDTMFEnded = isEnd
					}
				}
			}
			// Don't forward DTMF packets to WebRTC audio track (they're events, not audio)
			continue
		}

		// Regular audio RTP packet (packetCount already incremented above)
		if packetCount <= 3 || packetCount%1000 == 0 {
			fmt.Printf("[%s] Audio RTP packet #%d received: %d bytes from %s\n", sess.ID, packetCount, n, remoteAddr.String())
		}

		if sess.HasAudioTrack() {
			outBuf := buffer[:n]
			packet := &rtp.Packet{}
			if err := packet.Unmarshal(buffer[:n]); err != nil {
				if !prime.flush(send) || !live.bypass(send) {
					return
				}
				prime.attempted = true
				if writeErr := sess.WriteAudioToWebRTC(outBuf); writeErr != nil {
					if sess.GetState() == session.StateEnded {
						return
					}
					audioWriteErrors++
					logAudioWriteError(sess.ID, audioWriteErrors, writeErr)
					continue
				}
				if sess.TryMarkRemoteAudioReady() {
					s.notifyRemoteMediaReady(sess, "audio")
				}
				continue
			}

			outPacket := packet
			sipOpusPT := sess.GetSIPOpusPT()
			if meter != nil {
				if meter.Finished(arrived) {
					meter.EndBridge()
					meter = nil
				} else if sipOpusPT > 0 && packet.PayloadType == sipOpusPT && singleOpus20(packet.Payload) {
					meter.Input(arrived, packet.SequenceNumber, packet.Timestamp, packet.SSRC)
				}
			}
			translating := sess.IsTranslatorEnabled()
			gain := sess.IsInboundGainEnabled()
			liveEligible := !gain && !translating && sipOpusPT != 0 && packet.PayloadType == sipOpusPT && len(packet.Payload) > 1 &&
				len(outBuf) <= 1500 && singleOpus20(packet.Payload)
			if live.policy != nil && !live.policy.Current(sess) {
				if !live.bypass(send) {
					return
				}
				live = liveOpus{started: true}
			}
			if !liveEligible && !live.bypass(send) {
				return
			}
			if liveEligible && packetCount <= 50 && live.policy == nil && prompt == nil && prime.stage == nil {
				live.policy = sess.DirectOpusPolicy(arrived)
				if live.policy != nil && packetCount > 1 {
					live.started = true
				}
			}
			if translating {
				translated, translateErr := sess.ProcessInboundTranslator(packet)
				if translateErr != nil {
					if packetCount <= 5 || packetCount%1000 == 0 {
						fmt.Printf("[%s] ⚠️ Inbound translation error for packet #%d: %v (suppressing original audio)\n",
							sess.ID, packetCount, translateErr)
					}
					continue
				} else if translated != nil {
					outPacket = translated
					if marshaled, marshalErr := translated.Marshal(); marshalErr == nil {
						outBuf = marshaled
					}
					if packetCount <= 5 {
						fmt.Printf("[%s] 🎤 Inbound translated audio packet #%d: %d bytes → %d bytes\n",
							sess.ID, packetCount, len(packet.Payload), len(translated.Payload))
					}
				} else {
					if packetCount <= 5 || packetCount%1000 == 0 {
						fmt.Printf("[%s] 🎤 Inbound translation pending for packet #%d (suppressing original audio)\n",
							sess.ID, packetCount)
					}
					continue
				}
			}

			if gain {
				gained, gainErr := sess.ProcessInboundGain(outPacket)
				if gainErr != nil {
					if packetCount <= 5 || packetCount%1000 == 0 {
						fmt.Printf("[%s] ⚠️ Inbound gain error for packet #%d: %v (falling back to passthrough)\n",
							sess.ID, packetCount, gainErr)
					}
				} else if gained != nil {
					outPacket = gained
					if marshaled, marshalErr := gained.Marshal(); marshalErr == nil {
						outBuf = marshaled
					}
				}
			}

			// CRITICAL: Rewrite RTP payload type from SIP side to WebRTC side
			// SIP may use PT=107 (or other), but WebRTC expects PT=111 (registered in MediaEngine)
			negotiated := sipOpusPT > 0 && sipOpusPT == outPacket.PayloadType
			if negotiated && !translating && !gain && singleOpus20(outPacket.Payload) {
				if sess.ObserveLiveOpus(outPacket.Payload, arrived) && prompt != nil && prompt.ring != nil {
					prompt.agentOpus = true
				}
			}
			if options.automatic && options.paceAudio && prompt == nil {
				prompt = audioTiming.first(sess, outPacket, negotiated, arrived)
				if prompt == nil {
					prompt = audioTiming.observe(sess, outPacket, negotiated, arrived)
				}
				if prompt != nil {
					prompt.timing = meter
				}
			}
			if sipOpusPT > 0 && sipOpusPT != 111 {
				originalPT := outPacket.Header.PayloadType
				if originalPT != DTMFPayloadType && originalPT == sipOpusPT {
					outPacket.Header.PayloadType = 111
					if packetCount <= 3 {
						fmt.Printf("[%s] 🔄 Rewrite audio PT: %d → 111 (packet #%d)\n", sess.ID, originalPT, packetCount)
					}
					if rewrittenBuf, marshalErr := outPacket.Marshal(); marshalErr == nil {
						outBuf = rewrittenBuf
					}
				}
			}

			if prompt != nil && prompt.ring != nil {
				r := prompt.ring
				// The matched first agent packet is mapped and written immediately.
				// Seed only a confirmed one-write transition, never pending music.
				if liveEligible && !prompt.deciding && prompt.agentOpus &&
					!r.started.IsZero() && prompt.liveBoundary(outPacket, negotiated) {
					if policy := sess.QueueOpusPolicy(arrived); policy != nil {
						live.policy = policy
						live.delay(outPacket, arrived)
					}
				}
				if !prompt.forwardOpus(outBuf, outPacket, negotiated, arrived, send) {
					return
				}
				if prompt.ring == nil && !prompt.trialEnded {
					fmt.Printf("[%s] queue_handoff_audio first_ts=%d paced=%d hold=%t pending_at_switch=%d\n",
						sess.ID, r.firstTS, r.sent, r.hold, r.size)
				}
				continue
			}
			if prompt != nil {
				prompt.mapLive(outBuf, outPacket)
			}
			if liveEligible && live.policy == nil && prime.stage == nil && (prompt != nil || prime.attempted || sess.QueueAnswered()) {
				live.policy = sess.QueueOpusPolicy(arrived)
			}
			if liveEligible && live.policy != nil {
				if !live.forward(outBuf, outPacket, arrived, send) {
					return
				}
				continue
			}
			if prompt == nil && (!prime.attempted || prime.stage != nil) {
				if !prime.forward(sess, outBuf, outPacket, negotiated && !translating && !gain, arrived, send) {
					return
				}
				continue
			}
			if !send(outBuf) {
				return
			}
		} else if packetCount == 1 {
			fmt.Printf("[%s] WARNING: AudioTrack is nil, cannot forward audio RTP!\n", sess.ID)
		}
	}
}

// videoUDPIngress carries a datagram into the SIP→WebRTC video path.
type videoUDPIngress struct {
	arrived time.Time
	data    []byte
	addr    *net.UDPAddr
	via     string // "rtp" | "rtcp-rescue"
}

func cloneUDPAddr(addr *net.UDPAddr) *net.UDPAddr {
	if addr == nil {
		return nil
	}
	ip := make(net.IP, len(addr.IP))
	copy(ip, addr.IP)
	return &net.UDPAddr{IP: ip, Port: addr.Port, Zone: addr.Zone}
}

func isLikelyRTPPacket(data []byte) bool {
	if len(data) < 12 {
		return false
	}
	if (data[0]>>6)&0x03 != 2 {
		return false
	}
	return data[1] < 192 || data[1] > 223
}

// handleVideoRTPPacketsForSession reads video RTP packets and writes them to a session's video track
func (s *Server) handleVideoRTPPacketsForSession(conn *net.UDPConn, sess *session.Session, rescue <-chan videoUDPIngress, queueHandoff queueHandoffOptions) {
	buffer := make([]byte, s.rtpConfig.BufferSize)
	packetCount := 0
	rtcpCount := 0
	var lastSeq uint16
	haveLastSeq := false
	seqGapEvents := 0
	seqGapPackets := 0
	seqOutOfOrder := 0
	seqDuplicates := 0
	var lastGapRecoveryNano atomic.Int64
	var lastVideoTS uint32
	var source queueSource
	haveLastVideoTS := false
	loggedEarlyVideoSuppress := false

	const (
		startupPLIAttempts     = 4
		startupPLIInterval     = 300 * time.Millisecond
		startupKeyframeFresh   = 800 * time.Millisecond
		uplinkExtraPLIAttempts = 3
	)

	fmt.Printf("[%s] Video RTP handler started, VideoTrack is nil: %v\n", sess.ID, !sess.HasVideoTrack())

	udpPackets := newVideoQueue(128)
	if queueHandoff.automatic {
		udpPackets.prompt = &promptVideo{continuous: true, auto: &autoPrompt{sess: sess, disabled: queueHandoff.noTiming}}
	} else if !queueHandoff.noTiming && (queueHandoff.stretchVideo || queueHandoff.continuous) {
		udpPackets.prompt = &promptVideo{continuous: queueHandoff.continuous,
			timing: promptTiming{report: sess.NoteQueueClock, live: sess.QueueSourceChanged}}
	}
	udpErr := make(chan error, 1)
	go func() {
		readVideo := newPathReader(conn, sess, true)
		readBuf := make([]byte, s.rtpConfig.BufferSize)
		for {
			n, remoteAddr, err := readVideo(readBuf)
			if err != nil {
				udpErr <- err
				return
			}
			pkt := videoUDPIngress{
				data:    append([]byte(nil), readBuf[:n]...),
				addr:    cloneUDPAddr(remoteAddr),
				via:     "rtp",
				arrived: time.Now(),
			}
			sess.NoteSIPIngress(true, pkt.data, remoteAddr, pkt.arrived)
			if udpPackets.push(pkt, sess.VideoAUNormalizeEnabled && !sess.IsNonH264Video()) {
				sess.NoteVideoEviction(1)
			}
		}
	}()

	// Create ICE credentials for STUN response
	iceCreds := &ICECredentials{
		LocalUfrag: sess.ICEUfrag,
		LocalPwd:   sess.ICEPwd,
	}

	// Reorder packets first, then (by default) emit only complete H.264 access
	// units. Strict mobile decoders can remain black after receiving one broken
	// FU-A chain even though RTP bytes continue to arrive.
	var auNormalizer *session.H264AccessUnitNormalizer
	var pictures session.PictureClock
	if sess.VideoAUNormalizeEnabled {
		auNormalizer = session.NewH264AccessUnitNormalizer(session.H264AccessUnitNormalizerConfig{
			DropSession:              sess,
			MobileRecovery:           sess.MobileScreenRecovery.Load,
			ReuseSameSourceTimestamp: sess.VideoSameTSReuse,
		}, func(au session.NormalizedH264AccessUnit) {
			if !sess.HasVideoTrack() {
				if au.IsIDR {
					sess.RememberSIPVideoIDR(au, false)
				}
				return
			}
			now := time.Now()
			if au.IsIDR && !au.ParameterSetsReady {
				sess.RestoreQueueIDRParameters(&au, now)
			}
			var hold time.Duration
			if wait := pictures.Delay(sess, au, now); wait > 0 && udpPackets.depth.Load() == 0 && !sess.HasPendingSIPVideoIDRWrite() {
				if !udpPackets.waitForPicture(sess.Done(), wait) {
					return
				}
				hold = time.Since(now)
			}
			result := writeNormalizedVideoAccessUnit(sess, au, now.Add(hold), sess.WriteVideoToWebRTC)
			if !result.emitted {
				return
			}
			written := time.Now()
			sess.NoteFlowFrame(written)
			pictures.Commit(sess, au, written, hold)
			if len(au.Packets) > 0 {
				sess.NotePictureWritten(au.Packets[len(au.Packets)-1].Timestamp, au.IsIDR && au.ParameterSetsReady, now, written)
			}
			if au.IsIDR {
				sess.MarkSIPVideoIDRSize(len(au.Packets))
				isPLIResponse, responseTime, pliSent, pliResponse := sess.RecordKeyframe()
				sess.MarkSwitchVideoKeyframe(now)
				sess.MarkSwitchVideoProgress(now, false)
				fmt.Printf("[%s] h264_au_normalized direction=sip-to-browser status=complete-idr packets=%d injected_parameter_sets=%v source_timestamp=%d pli_response=%v response_time=%v pli_sent=%d pli_responses=%d\n",
					sess.ID, len(au.Packets), au.InjectedParameterSets, au.SourceTimestamp,
					isPLIResponse, responseTime, pliSent, pliResponse)
				_, _, hasCachedSets := sess.GetSIPCachedSPSPPS()
				hasParameterSets := hasCachedSets || au.InjectedParameterSets
				if sess.TryMarkRemoteVideoReady(hasParameterSets) {
					s.notifyRemoteMediaReady(sess, "video")
				}
			}
		})
		if sps, pps, ok := sess.GetSIPCachedSPSPPS(); ok {
			auNormalizer.SetParameterSets(sps, pps)
		}
		sess.BindH264AUParameterSetSeeder(auNormalizer.SetParameterSets)
		sess.BindH264AUReplayRewriter(auNormalizer.RewriteForReplay)
		sess.BindH264AUNumberer(auNormalizer.NumberAccessUnit)
		defer sess.BindH264AUParameterSetSeeder(nil)
		defer sess.BindH264AUReplayRewriter(nil)
		defer sess.BindH264AUNumberer(nil)
	}
	reorderBuf := session.NewTimedVideoReorderBuffer(sess.ID, func(data []byte, isKeyframe bool, arrived time.Time) {
		if !sess.HasVideoTrack() {
			return
		}
		nonH264 := sess.IsNonH264Video()
		if auNormalizer != nil && !nonH264 {
			packet := &rtp.Packet{}
			if err := packet.Unmarshal(data); err != nil {
				fmt.Printf("[%s] h264_au_drop reason=rtp-unmarshal error=%v\n", sess.ID, err)
				return
			}
			auNormalizer.PushAt(packet, arrived)
			return
		}
		// VP8/VP9 passthrough or explicit H.264 rollback path.
		packet := &rtp.Packet{}
		if err := packet.Unmarshal(data); err == nil {
			sess.CacheVideoRTPPacket(packet.SequenceNumber, data)
			if _, err := sess.WriteVideoToWebRTC(data); err == nil && isKeyframe && nonH264 {
				now := time.Now()
				isPLIResponse, responseTime, pliSent, pliResponse := sess.RecordKeyframe()
				sess.MarkSwitchVideoKeyframe(now)
				sess.MarkSwitchVideoProgress(now, true)
				fmt.Printf("[%s] sip_video_keyframe codec=%s direction=sip-to-browser seq=%d ts=%d pli_response=%v response_time=%v pli_sent=%d pli_responses=%d\n",
					sess.ID, sess.GetSIPVideoCodec(), packet.SequenceNumber, packet.Timestamp,
					isPLIResponse, responseTime, pliSent, pliResponse)
				if sess.TryMarkRemoteVideoReady(true) {
					s.notifyRemoteMediaReady(sess, "video")
				}
			}
		}
	})
	reorderBuf.OnRelease = sess.ObserveVideoRelease
	if sess.VideoReorderPacing > 0 {
		reorderBuf.SetPacing(sess.VideoReorderPacing)
	}
	reorderBuf.SetSkipHandler(func(skipped int, fromSeq, toSeq uint16) {
		now := time.Now()
		var lastRecovery time.Time
		if nano := lastGapRecoveryNano.Load(); nano != 0 {
			lastRecovery = time.Unix(0, nano)
		}
		if !sipVideoShouldRecoverGap(skipped, lastRecovery, now) {
			return
		}
		fmt.Printf("[%s] ⚠️ SIP→WebRTC burst loss detected: missing=%d (seq %d→%d) - requesting keyframe\n",
			sess.ID, skipped, fromSeq, uint16(toSeq+1))
		sess.SendBrowserRecoveryToAsterisk("sip-gap")
		lastGapRecoveryNano.Store(now.UnixNano())
	})
	lastSwitchGeneration := sess.GetSwitchGeneration()
	idrReplayNotify := sess.SIPVideoIDRReplayNotify()
	idrReplayTicker := time.NewTicker(250 * time.Millisecond)
	defer idrReplayTicker.Stop()
	tryWritePendingSIPVideoIDR := func() {
		if sess.GetState() == session.StateEnded || !sess.HasVideoTrack() || !sess.HasPendingSIPVideoIDRWrite() {
			return
		}
		// Serialized with the reorder buffer's own writes so a replayed IDR
		// cannot interleave with a batch the timer is releasing.
		var wrote bool
		var reason string
		reorderBuf.Serialize(func() {
			wrote, reason = sess.WritePendingSIPVideoIDR(sess.WriteVideoToWebRTC)
		})
		if wrote {
			fmt.Printf("[%s] sip_video_idr_flushed reason=%s\n", sess.ID, reason)
		}
	}
	defer func() {
		reorderBuf.Drain()
		if auNormalizer != nil {
			auNormalizer.Drain()
		}
	}()
	buildVideoSummary := func(keyframeAge time.Duration) session.VideoRecoverySummary {
		rBuf, rRel, rDrop, rTO := reorderBuf.GetStats()
		// Gaps/Missing/OOO used by @switch recovery and disorder monitors must
		// reflect post-reorder loss. Arrival-order holes that the buffer later
		// fills are still logged on the sampled stats line.
		return session.VideoRecoverySummary{
			Packets:         packetCount,
			Gaps:            int(reorderBuf.SkipEventCount()),
			Missing:         int(rTO),
			OutOfOrder:      0,
			Duplicates:      seqDuplicates,
			ReorderBuffered: rBuf,
			ReorderReleased: rRel,
			ReorderDropped:  rDrop,
			ReorderTimedOut: rTO,
			ReorderPending:  reorderBuf.Pending(),
			LastKeyframeAge: keyframeAge,
		}
	}
	updateSwitchSummary := func(keyframeAge time.Duration) session.VideoRecoverySummary {
		summary := buildVideoSummary(keyframeAge)
		sess.UpdateSwitchVideoRecoverySummary(summary)
		return summary
	}

	for {
		tryWritePendingSIPVideoIDR()
		var ingress videoUDPIngress
		select {
		case <-sess.Done():
			return
		case err := <-udpErr:
			if sess.GetState() == session.StateEnded {
				return
			}
			fmt.Printf("[%s] Error reading video RTP packet: %v\n", sess.ID, err)
			return
		case <-udpPackets.ready:
			var ok bool
			var dropped int
			ingress, ok, dropped = udpPackets.pop(sess.DropLatePacedVideo)
			if ok {
				sess.NoteQueueRead(int(udpPackets.depth.Load()), ingress.arrived)
			}
			if dropped > 0 {
				sess.NoteVideoEviction(dropped)
			}
			if !ok {
				continue
			}
		case ingress = <-rescue:
			if ingress.arrived.IsZero() {
				ingress.arrived = time.Now()
			}
			if udpPackets.push(ingress, sess.VideoAUNormalizeEnabled && !sess.IsNonH264Video()) {
				sess.NoteVideoEviction(1)
			}
			continue
		case <-idrReplayNotify:
			continue
		case <-idrReplayTicker.C:
			continue
		}

		n := copy(buffer, ingress.data)
		remoteAddr := ingress.addr

		// Handle STUN packets (ICE connectivity check)
		if HandleSTUNPacket(conn, buffer[:n], remoteAddr, iceCreds, sess.ID, "video") {
			continue
		}

		// Regular RTP packet
		packetCount++

		// Check if this is an RTCP packet
		if n >= 2 && buffer[1] >= 192 && buffer[1] <= 223 {
			if !sess.CheckVideoRTCP(buffer[:n]) {
				continue
			}
			rtcpCount++
			if rtcpCount <= 10 || rtcpCount%100 == 0 {
				fmt.Printf("[%s] 📨 Video RTCP packet #%d received: %d bytes from %s\n", sess.ID, rtcpCount, n, remoteAddr.String())
			}

			// Learn RTCP address from muxed RTCP on RTP port
			sess.UpdateAsteriskVideoRTCPFromRTCP(remoteAddr, "rtp-mux")

			// Handle RTCP and forward PLI/FIR to WebRTC browser
			s.handleRTCPFromSIP(buffer[:n], sess, rtcpCount)
			continue
		}

		if !sess.CheckVideoRTP(buffer[:n]) {
			continue
		}
		if sess.SuppressEarlyVideo() {
			if !loggedEarlyVideoSuppress {
				loggedEarlyVideoSuppress = true
				fmt.Printf("[%s] sip_video_early_media_suppressed state=%s\n", sess.ID, sess.GetState())
			}
			continue
		}
		sess.NoteSIPVideoRTP(time.Now())

		// A switch generation is authoritative even when RTPengine preserves the
		// SIP-side SSRC. Reset queued/source-specific state before classifying or
		// caching the first packet of the new generation.
		currentGeneration := sess.GetSwitchGeneration()
		if currentGeneration != lastSwitchGeneration {
			reorderBuf.Reset()
			haveLastSeq = false
			haveLastVideoTS = false
			if auNormalizer != nil {
				auNormalizer.ResetForSwitch(currentGeneration)
			}
			fmt.Printf("[%s] h264_au_source_reset reason=switch-generation previous_generation=%d generation=%d\n",
				sess.ID, lastSwitchGeneration, currentGeneration)
			lastSwitchGeneration = currentGeneration
		}

		// Learn symmetric RTP endpoint from actual RTP source (for NAT/symmetric RTP handling)
		// This ensures PLI/FIR are sent to the correct port even if it differs from SDP
		if packetCount == 1 || packetCount <= 5 {
			sess.UpdateAsteriskVideoEndpointFromRTP(remoteAddr)
		}
		sess.UpdateSIPVideoRTPSource(remoteAddr)

		// Debug: Log small RTP packets
		if n < 50 && (packetCount <= 3 || (sess.DebugVideoPackets() && packetCount <= 20)) {
			pt := buffer[1] & 0x7F
			fmt.Printf("[%s] ⚠️ Small RTP video packet #%d: %d bytes, PT=%d from %s\n",
				sess.ID, packetCount, n, pt, remoteAddr.String())
		}

		// Learn Remote SSRC from valid RTP packets
		if n >= 12 {
			// Extract SSRC directly from packet header without full parsing
			ssrc := uint32(buffer[8])<<24 | uint32(buffer[9])<<16 | uint32(buffer[10])<<8 | uint32(buffer[11])
			previousSSRC := sess.GetRemoteVideoSSRC()
			if queueHandoff.automatic && haveLastVideoTS && source.promptReset(lastVideoTS, binary.BigEndian.Uint32(buffer[4:]), ingress.arrived) {
				sess.NotePromptReset()
			}

			if previousSSRC == 0 || previousSSRC != ssrc {
				if previousSSRC != 0 {
					reorderBuf.Reset()
					sess.NoteQueueSource("ssrc", ingress.arrived)
					haveLastSeq = false
					haveLastVideoTS = false
					if auNormalizer != nil {
						auNormalizer.ResetForStreamSwitch(currentGeneration, "ssrc")
						if !sess.IsSwitchVideoGateActive() && sess.StartSwitchVideoGate(currentGeneration, time.Now(), "ssrc") && s.sessionMgr != nil {
							sess.RequestK2CameraRefresh(s.sessionMgr.ListSessions)
						}
					}
					sess.TryKickUplinkKeyframeForSwitch("implicit-switch", time.Now())
					fmt.Printf("[%s] h264_au_source_reset reason=ssrc-change previous_ssrc=%d ssrc=%d\n", sess.ID, previousSSRC, ssrc)
				}
				sess.SetRemoteVideoSSRC(ssrc)
				if previousSSRC != 0 {
					sess.NoteOpenedVideoStream(ssrc, time.Now())
				}
				fmt.Printf("[%s] Learned Remote Video SSRC: %d (previous: %d)\n", sess.ID, ssrc, previousSSRC)
				fmt.Printf("[%s] 📈 sip_video_ssrc_learned ssrc=%d previous=%d\n", sess.ID, ssrc, previousSSRC)
				sess.StartVideoRTCPFallbackWindow(4*time.Second, "ssrc-learn")
				_ = sess.FlushPendingBrowserKeyframeRequest("ssrc-learn")
				if previousSSRC == 0 {
					// Echo/9999 reflects only an uplink IDR sent after it
					// started echoing: kick the browser at learn+500ms and
					// every ~1s until the first return keyframe.
					sess.StartReturnPathUplinkKicks()
				}

				// Send FIR first, then a short guarded PLI burst.
				// Keep startup recovery conservative to avoid RTCP storms during @switch answer.
				go func() {
					// First remote SSRC learn: also kick WebRTC uplink keyframe so
					// late-joining SIP decoders (e.g. Linphone after long ring) get an IDR.
					uplinkKick := sess.KickUplinkKeyframeOnRemoteJoinIfNeeded()
					if uplinkKick {
						kickAt := time.Now()
						go func() {
							for i := 1; i < uplinkExtraPLIAttempts; i++ {
								if sess.GetState() == session.StateEnded {
									return
								}
								if sess.HasUplinkKeyframeSince(kickAt) || sess.ShouldStopStartupBrowserPLI() {
									return
								}
								time.Sleep(startupPLIInterval)
								if skip, _ := sess.SkipUplinkKeyframeRequest("startup", time.Now()); skip {
									return
								}
								sess.SendPLItoWebRTC()
							}
						}()
					}

					fmt.Printf("[%s] 🚀 Sending startup FIR + guarded PLI burst\n", sess.ID)
					sess.SendFIRToAsterisk()
					if sess.IsSwitchVideoRecoveryActive() {
						fmt.Printf("[%s] switch_recovery_ssrc_ready sending immediate SIP keyframe request\n", sess.ID)
						sess.SendPLIToAsteriskForced("switch")
					}
					time.Sleep(startupPLIInterval)
					for i := 0; i < startupPLIAttempts; i++ {
						if sess.GetState() == session.StateEnded {
							return
						}

						lastKeyframe, _ := sess.GetKeyframeTimes()
						if !lastKeyframe.IsZero() && time.Since(lastKeyframe) <= startupKeyframeFresh {
							fmt.Printf("[%s] ✅ Startup recovery settled after keyframe; stopping PLI burst\n", sess.ID)
							sess.StopStartupVideoRecoveryBurstIfActive("keyframe-settled")
							return
						}

						sess.SendPLIToAsteriskForced("ssrc-learn")
						time.Sleep(startupPLIInterval)
					}
					if sess.GetState() != session.StateEnded {
						lastKeyframe, _ := sess.GetKeyframeTimes()
						if !lastKeyframe.IsZero() && time.Since(lastKeyframe) <= startupKeyframeFresh {
							fmt.Printf("[%s] ✅ Startup recovery settled after keyframe; stopping PLI burst\n", sess.ID)
							sess.StopStartupVideoRecoveryBurstIfActive("keyframe-settled")
						}
					}
				}()
			}
		}

		// Parse RTP packet for keyframe detection
		packet := &rtp.Packet{}
		if err := packet.Unmarshal(buffer[:n]); err == nil {
			seq := packet.Header.SequenceNumber
			isKeyframe := false
			addr := remoteAddr.AddrPort()
			change := source.change(sess, packet, addr, ingress.arrived, lastSeq, lastVideoTS, haveLastVideoTS && haveLastSeq)
			if change != "" {
				sess.NoteQueueSource(change, ingress.arrived)
				// A generation reset has already cleared the clock. A sequence
				// restart on the same SSRC must also accept a backward first seq.
				haveLastSeq = false
			}
			sess.NoteFlowVideo(n, ingress.arrived, packet.Marker)

			forwardSeq := false
			if !haveLastSeq {
				lastSeq = seq
				haveLastSeq = true
				forwardSeq = true
			} else {
				delta := uint16(seq - lastSeq)
				switch {
				case delta == 0:
					seqDuplicates++
				case delta < 0x8000:
					if delta > 1 {
						// Arrival-order holes are diagnostic only. Recovery PLI/FIR
						// fires from the reorder skip handler after the buffer fails
						// to fill the gap (S5CDifyVuoul: 27-32% reorder was not loss).
						seqGapEvents++
						seqGapPackets += int(delta - 1)
					}
					lastSeq = seq
					forwardSeq = true
				default:
					if haveLastVideoTS && sipVideoTimestampFar(lastVideoTS, packet.Timestamp) {
						// Sequence went backward with a timestamp from another
						// timeline: the far end restarted its numbering on the same
						// SSRC (queue-to-agent handoff). Adopt it so the stream-switch
						// path below resets the reorder buffer, normalizer and gate.
						fmt.Printf("[%s] sip_video_seq_restart prev_seq=%d seq=%d prev_ts=%d ts=%d\n",
							sess.ID, lastSeq, seq, lastVideoTS, packet.Timestamp)
						lastSeq = seq
						forwardSeq = true
					} else {
						// Old/reordered packet (or wrap edge mis-order): keep baseline for normal progression.
						seqOutOfOrder++
					}
				}
			}

			if forwardSeq {
				if (change != "" && haveLastVideoTS) || sipVideoTimestampJumped(haveLastVideoTS, lastVideoTS, packet.Timestamp) {
					if change == "" {
						change = "timestamp-jump"
					}
					fmt.Printf("[%s] sip_video_timestamp_jump prev=%d next=%d - stream switch\n",
						sess.ID, lastVideoTS, packet.Timestamp)
					if sess.VideoTimestampJumpPLI {
						sess.SendPLIToAsteriskForced("sip-ts-jump")
					}
					// Same-SSRC queue→agent handoff. Arm the keyframe gate before
					// this packet is forwarded so the agent's first IDR, not a
					// P-frame on the early-media timeline, starts the segment.
					reorderBuf.Reset()
					if auNormalizer != nil {
						auNormalizer.ResetForStreamSwitch(currentGeneration, change)
						if !sess.IsSwitchVideoGateActive() {
							sess.StartSwitchVideoGate(currentGeneration, time.Now(), change)
						}
					}
					sess.NoteOpenedVideoStream(packet.SSRC, time.Now())
					sess.TryKickUplinkKeyframeForSwitch("implicit-switch", time.Now())
				}
				if !haveLastVideoTS {
					source.firstTS, source.steps = packet.Timestamp, 0
				} else if packet.Timestamp != lastVideoTS && source.steps < 5 {
					source.steps++
				}
				lastVideoTS = packet.Timestamp
				haveLastVideoTS = true
				source.addr, source.at = addr, ingress.arrived
			}

			if packetCount%300 == 0 {
				lastKeyframe, _ := sess.GetKeyframeTimes()
				keyframeAge := "none"
				keyframeAgeDuration := time.Duration(-1)
				if !lastKeyframe.IsZero() {
					keyframeAgeDuration = time.Since(lastKeyframe)
					keyframeAge = keyframeAgeDuration.Round(100 * time.Millisecond).String()
				}
				rBuf, rRel, rDrop, rTO := reorderBuf.GetStats()
				rPend := reorderBuf.Pending()
				sess.VideoQueue(rPend, rDrop, rTO)
				fmt.Printf("[%s] 📊 SIP→WebRTC video stats: packets=%d gaps=%d missing=%d ooo=%d dup=%d reorder(buf=%d rel=%d drop=%d to=%d pend=%d skip=%d) keyframeAge=%s\n",
					sess.ID, packetCount, seqGapEvents, seqGapPackets, seqOutOfOrder, seqDuplicates,
					rBuf, rRel, rDrop, rTO, rPend, reorderBuf.SkipEventCount(), keyframeAge)
				summary := updateSwitchSummary(keyframeAgeDuration)
				sess.ObserveSIPVideoRTPDisorder(summary, time.Now())
				if released, _ := sess.MaybeFailOpenSwitchVideoGate(time.Now(), summary); released {
					s.relayBridgedKeyframe(sess, "gate-stall")
					s.maybeSendSwitchVideoInfoFIR(sess, "gate-stall")
				}
				if stall, ok := sess.ObserveSwitchVideoGateStall(time.Now(), summary); ok {
					fmt.Printf("[%s] switch_video_gate_stalled generation=%d elapsed_ms=%d rejected_aus=%d packets=%d gaps=%d missing=%d ooo=%d reorder_timeout=%d pending=%d feedback=%s\n",
						sess.ID, stall.Generation, stall.Elapsed.Milliseconds(), stall.RejectedAUs,
						stall.Summary.Packets, stall.Summary.Gaps, stall.Summary.Missing,
						stall.Summary.OutOfOrder, stall.Summary.ReorderTimedOut,
						stall.Summary.ReorderPending, sess.GetVideoFeedbackTransport())
					s.relayBridgedKeyframe(sess, "gate-stall")
					s.maybeSendSwitchVideoInfoFIR(sess, "gate-stall")
				}
				if auNormalizer != nil {
					auStats := auNormalizer.Stats()
					fmt.Printf("[%s] h264_au_stats emitted=%d dropped_incomplete=%d dropped_overflow=%d pending_packets=%d\n",
						sess.ID, auStats.Emitted, auStats.DroppedIncomplete, auStats.DroppedOverflow, auStats.PendingPackets)
				}
			}

			// With normalization enabled (H.264) or VP8/VP9 reorder-pass, cache the
			// outbound packet in the callback so browser NACK sequence numbers align.
			egressData := buffer[:n]
			nonH264 := sess.IsNonH264Video()
			useAUNormalizer := auNormalizer != nil && !nonH264
			if !useAUNormalizer && !nonH264 {
				sess.CacheVideoRTPPacket(packet.SequenceNumber, egressData)
			}

			if len(packet.Payload) > 0 {
				if nonH264 {
					isKeyframe = session.IsVideoKeyframe(sess.GetSIPVideoCodec(), packet.Payload)
				} else {
					nalType := packet.Payload[0] & 0x1F
					switch nalType {
					case 5:
						// Preliminary IDR detection is only for transition hold. Successful
						// keyframe accounting happens after a complete normalized AU flush.
						isKeyframe = true
					case 7:
						// SPS (Sequence Parameter Set) - cache for SIP→WebRTC injection and log
						sess.CacheSIPSPS(packet.Payload)
						if packetCount <= 3 || (sess.DebugVideoPackets() && packetCount <= 20) || packetCount%1000 == 0 {
							fmt.Printf("[%s] 📦 SPS (parameter set) received in packet #%d (size: %d bytes, seq=%d)\n", sess.ID, packetCount, len(packet.Payload), packet.Header.SequenceNumber)
						}
					case 8:
						// PPS (Picture Parameter Set) - cache for SIP→WebRTC injection and log
						sess.CacheSIPPPS(packet.Payload)
						if packetCount <= 3 || (sess.DebugVideoPackets() && packetCount <= 20) || packetCount%1000 == 0 {
							fmt.Printf("[%s] 📦 PPS (parameter set) received in packet #%d (size: %d bytes, seq=%d)\n", sess.ID, packetCount, len(packet.Payload), packet.Header.SequenceNumber)
						}
					case 28:
						if len(packet.Payload) > 1 {
							fuHeader := packet.Payload[1]
							startBit := (fuHeader >> 7) & 0x01
							fuNalType := fuHeader & 0x1F
							if fuNalType == 5 && startBit == 1 {
								// Preliminary FU-A start detection is only for transition hold.
								isKeyframe = true
							}
						}
					}
				}
			}
			if isKeyframe && !useAUNormalizer && !nonH264 {
				isPLIResponse, responseTime, pliSent, pliResponse := sess.RecordKeyframe()
				sess.MarkSwitchVideoKeyframe(time.Now())
				fmt.Printf("[%s] h264_au_normalized direction=sip-to-browser status=legacy-keyframe-start packet=%d pli_response=%v response_time=%v pli_sent=%d pli_responses=%d\n",
					sess.ID, packetCount, isPLIResponse, responseTime, pliSent, pliResponse)
				_, _, hasCachedSets := sess.GetSIPCachedSPSPPS()
				if sess.TryMarkRemoteVideoReady(hasCachedSets) {
					s.notifyRemoteMediaReady(sess, "video")
				}
			}

			if !useAUNormalizer && sess.ShouldHoldSwitchVideoPacket(time.Now(), isKeyframe) {
				continue
			}
			lastKeyframe, _ := sess.GetKeyframeTimes()
			keyframeAgeDuration := time.Duration(-1)
			if !lastKeyframe.IsZero() {
				keyframeAgeDuration = time.Since(lastKeyframe)
			}
			updateSwitchSummary(keyframeAgeDuration)
			// Do not let a bare H.264 IDR/FU-A start satisfy switch recovery when
			// AU normalization is active. For VP8/VP9, the reorder callback also
			// marks the keyframe once written.
			sess.MarkSwitchVideoProgress(time.Now(), !useAUNormalizer && isKeyframe)

			// Push into sequence reorder; complete-AU validation follows at flush.
			if sess.HasVideoTrack() {
				reorderBuf.PushAt(seq, egressData, isKeyframe, ingress.arrived)
			} else if packetCount == 1 {
				fmt.Printf("[%s] WARNING: VideoTrack is nil, cannot forward video RTP!\n", sess.ID)
			}
		} else {
			// Log RTP parsing errors for debugging
			if packetCount <= 10 || packetCount%1000 == 0 {
				fmt.Printf("[%s] ⚠️ Failed to parse RTP packet #%d (%d bytes): %v\n", sess.ID, packetCount, n, err)

				// Hex dump for debugging Asterisk RTP format
				dumpBytes := 32
				if n < dumpBytes {
					dumpBytes = n
				}
				hexDump := ""
				for i := 0; i < dumpBytes; i++ {
					hexDump += fmt.Sprintf("%02x ", buffer[i])
					if (i+1)%16 == 0 {
						hexDump += "\n"
					}
				}
				fmt.Printf("[%s] 📊 First %d bytes (hex):\n%s\n", sess.ID, dumpBytes, hexDump)

				// Check RTP header bits for common issues
				if n >= 12 {
					version := (buffer[0] >> 6) & 0x03
					padding := (buffer[0] >> 5) & 0x01
					extension := (buffer[0] >> 4) & 0x01
					csrcCount := buffer[0] & 0x0F
					payloadType := buffer[1] & 0x7F
					sequence := uint16(buffer[2])<<8 | uint16(buffer[3])
					timestamp := uint32(buffer[4])<<24 | uint32(buffer[5])<<16 | uint32(buffer[6])<<8 | uint32(buffer[7])
					ssrc := uint32(buffer[8])<<24 | uint32(buffer[9])<<16 | uint32(buffer[10])<<8 | uint32(buffer[11])

					fmt.Printf("[%s] 📊 RTP Header: v=%d, p=%d, x=%d, cc=%d, pt=%d, seq=%d, ts=%d, ssrc=0x%08x\n",
						sess.ID, version, padding, extension, csrcCount, payloadType, sequence, timestamp, ssrc)
				}
			}

			if sess.HasVideoTrack() && auNormalizer == nil {
				sess.CacheVideoRTPPacket(packet.SequenceNumber, buffer[:n])
				_, _ = sess.WriteVideoToWebRTC(buffer[:n])
			}
		}
	}
}

// isRTCPPacketCheck checks if a packet is RTCP based on payload type
func isRTCPPacketCheck(data []byte) bool {
	if len(data) < 8 {
		return false
	}

	// Check RTP version (should be 2)
	version := (data[0] >> 6) & 0x03
	if version != 2 {
		return false
	}

	// RTCP payload types: 200-207
	payloadType := data[1]
	return payloadType >= 200 && payloadType <= 207
}

// handleRTCPFromSIP parses RTCP packets from SIP/Linphone and forwards PLI/FIR to WebRTC browser
func (s *Server) handleRTCPFromSIP(data []byte, sess *session.Session, rtcpCount int) {
	packets, err := rtcp.Unmarshal(data)
	if err != nil {
		if rtcpCount <= 5 {
			fmt.Printf("[%s] Error parsing RTCP from SIP: %v\n", sess.ID, err)
		}
		return
	}

	sawSIPVideoReport := false
	for _, pkt := range packets {
		switch p := pkt.(type) {
		case *rtcp.PictureLossIndication:
			sess.NoteSIPKeyframeRequest("pli")
			if allow, reason := sess.AllowSIPOriginatedBrowserKeyframe("pli"); !allow {
				fmt.Printf("[%s] sip_keyframe_request_suppressed kind=pli reason=%s\n", sess.ID, reason)
				continue
			}
			fmt.Printf("[%s] 📸 Received PLI from Linphone/SIP - Forwarding to WebRTC browser (Media SSRC=%d)\n", sess.ID, p.MediaSSRC)
			sess.SendPLItoWebRTC()

		case *rtcp.FullIntraRequest:
			sess.NoteSIPKeyframeRequest("fir")
			if allow, reason := sess.AllowSIPOriginatedBrowserKeyframe("fir"); !allow {
				fmt.Printf("[%s] sip_keyframe_request_suppressed kind=fir reason=%s\n", sess.ID, reason)
				continue
			}
			fmt.Printf("[%s] 📸 Received FIR from Linphone/SIP - Forwarding to WebRTC browser\n", sess.ID)
			sess.SendPLItoWebRTC()

		case *rtcp.ReceiverReport:
			sawSIPVideoReport = true
			sess.NoteInboundRTCP("video", "rr")
			sess.NoteSIPReports(true, p.Reports)
			sess.NoteSIPVideoReceiverReport(p)
			if rtcpCount <= 3 {
				fmt.Printf("[%s] Received RR from Linphone (SSRC=%d)\n", sess.ID, p.SSRC)
			}

		case *rtcp.SenderReport:
			sess.NotePromptSenderReport(p.SSRC, p.PacketCount, p.OctetCount, time.Now())
			sawSIPVideoReport = true
			sess.NoteInboundRTCP("video", "sr")
			sess.NoteSIPReports(true, p.Reports)
			if rtcpCount <= 3 {
				fmt.Printf("[%s] Received SR from Linphone (SSRC=%d)\n", sess.ID, p.SSRC)
			}

		case *rtcp.TransportLayerNack:
			// Not forwarded: the NACK names the gateway's rewritten uplink SSRC
			// and sequence numbers, which the browser never sent, and there is
			// no uplink retransmission cache. Loss is repaired by keyframes.
			if rtcpCount <= 5 || rtcpCount%200 == 0 {
				fmt.Printf("[%s] Received NACK from SIP for uplink video (MediaSSRC=%d, Nacks=%v) - not forwarded\n",
					sess.ID, p.MediaSSRC, p.Nacks)
			}

		default:
			if rtcpCount <= 5 {
				fmt.Printf("[%s] Received RTCP type %T from Linphone\n", sess.ID, pkt)
			}
		}
	}
	if sawSIPVideoReport {
		sess.NoteSIPFarEndVideoSeen(time.Now())
		sess.KickUplinkKeyframeOnFirstSIPRTCPIfNeeded()
	}
}

const (
	proactivePLIThrottledBackoff   = 150 * time.Millisecond
	proactivePLIThrottledLogMinGap = 2 * time.Second
)

// startProactiveBrowserPLIForSession asks the browser for an IDR until the
// first one is forwarded to SIP, then only if none has been forwarded for
// the safety-net interval and SIP has never asked, or the last SIP FIR/PLI
// is still unanswered. SIP INFO FIR and RTCP FIR/PLI handle recovery in
// between. RTP already flowing does not cancel it. After a skip the wait
// is lastIDR+safety, not a short retry.
func (s *Server) startProactiveBrowserPLIForSession(sess *session.Session) {
	s.runProactiveBrowserPLILoop(sess, proactivePLIThrottledBackoff, proactivePLIThrottledLogMinGap)
}

func (s *Server) runProactiveBrowserPLILoop(sess *session.Session, throttledBackoffInterval, throttledLogMinGap time.Duration) {
	fmt.Printf("[%s] proactive_browser_pli_start initial=%s safety=%s\n",
		sess.ID,
		sess.ProactiveBrowserPLIInitial(),
		sess.ProactiveBrowserPLISafety())
	started := time.Now()
	wake := sess.ProactivePLIWakeChan()
	done := sess.Done()
	select {
	case <-done:
		if sess.GetState() == session.StateEnded {
			fmt.Printf("[%s] proactive_browser_pli_stop reason=session-ended\n", sess.ID)
			return
		}
		// Unit-test sessions created as &session.Session{} have nil ctx, so
		// Done() is already closed even though the session has not ended.
		done = nil
	default:
	}

	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}

	var throttledBackoff time.Duration
	throttledActive := false
	var lastThrottledLog time.Time

	for {
		if sess.GetState() == session.StateEnded {
			fmt.Printf("[%s] proactive_browser_pli_stop reason=session-ended\n", sess.ID)
			return
		}
		now := time.Now()
		wait := sess.ProactiveBrowserPLIWait(now)
		if throttledBackoff > wait {
			wait = throttledBackoff
		}
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		timer.Reset(wait)
		select {
		case <-timer.C:
		case <-wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			throttledBackoff = 0
			continue
		case <-done:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			fmt.Printf("[%s] proactive_browser_pli_stop reason=session-ended\n", sess.ID)
			return
		}
		if sess.GetState() == session.StateEnded {
			fmt.Printf("[%s] proactive_browser_pli_stop reason=session-ended\n", sess.ID)
			return
		}
		now = time.Now()
		decision := sess.DecideSessionProactiveBrowserPLI(now)
		callAge := time.Since(started).Round(time.Millisecond)
		if !decision.Send {
			throttledBackoff = 0
			throttledActive = false
			fmt.Printf("[%s] proactive_browser_pli skipped reason=%s interval=%s call_age=%s\n",
				sess.ID, decision.Reason, wait, callAge)
			continue
		}
		if sess.SendProactivePLIToWebRTC() {
			throttledBackoff = 0
			throttledActive = false
			fmt.Printf("[%s] proactive_browser_pli sent reason=%s interval=%s call_age=%s\n",
				sess.ID, decision.Reason, wait, callAge)
		} else {
			throttledBackoff = throttledBackoffInterval
			if !throttledActive || now.Sub(lastThrottledLog) >= throttledLogMinGap {
				throttledActive = true
				lastThrottledLog = now
				fmt.Printf("[%s] proactive_browser_pli throttled reason=%s interval=%s call_age=%s\n",
					sess.ID, decision.Reason, wait, callAge)
			}
		}
	}
}

// startPeriodicPLIForSession requests phone keyframes until one uplink IDR
// has been forwarded to SIP. If none arrives, it stops at the safety-net
// deadline instead of continuing through the SIP switch.
func (s *Server) startPeriodicPLIForSession(sess *session.Session) {
	epoch := sess.PeriodicBrowserPLIEpoch()
	fmt.Printf("[%s] periodic_pli_start epoch=%d\n", sess.ID, epoch)

	time.Sleep(periodicPLIInitialDelay)

	pliDeadline := time.Now().Add(session.PeriodicBrowserPLISafetyNet)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	pliCount := 0
	superseded := func() bool {
		if sess.PeriodicBrowserPLIEpoch() == epoch {
			return false
		}
		fmt.Printf("[%s] periodic_pli_stop reason=superseded epoch=%d sent=%d\n", sess.ID, epoch, pliCount)
		return true
	}
	stopIfReady := func() bool {
		hasIDR := sess.HasUplinkKeyframe() || sess.UplinkIDRInFlight() || sess.HasCompleteUplinkIDR()
		stop, reason := session.DecidePeriodicBrowserPLI(hasIDR, time.Now(), pliDeadline)
		if !stop {
			return false
		}
		fmt.Printf("[%s] periodic_pli_stop reason=%s epoch=%d sent=%d\n", sess.ID, reason, epoch, pliCount)
		return true
	}

	for i := 0; i < 3; i++ {
		state := sess.GetState()
		if state == session.StateEnded || state == session.StateReconnecting {
			return
		}
		if superseded() || stopIfReady() {
			return
		}
		if skip, _ := sess.SkipUplinkKeyframeRequest("startup", time.Now()); skip {
			fmt.Printf("[%s] periodic_pli_stop reason=uplink-idr-forwarded epoch=%d sent=%d\n", sess.ID, epoch, pliCount)
			return
		}
		sess.SendPLItoWebRTC()
		pliCount++
		time.Sleep(400 * time.Millisecond)
	}

	for range ticker.C {
		state := sess.GetState()
		if state == session.StateEnded {
			fmt.Printf("[%s] periodic_pli_stop reason=session-ended epoch=%d sent=%d\n", sess.ID, epoch, pliCount)
			return
		}
		if state == session.StateReconnecting {
			fmt.Printf("[%s] periodic_pli_stop reason=reconnecting epoch=%d sent=%d\n", sess.ID, epoch, pliCount)
			return
		}
		if superseded() || stopIfReady() {
			return
		}
		if skip, _ := sess.SkipUplinkKeyframeRequest("startup", time.Now()); skip {
			fmt.Printf("[%s] periodic_pli_stop reason=uplink-idr-forwarded epoch=%d sent=%d\n", sess.ID, epoch, pliCount)
			return
		}
		pliCount++
		if pliCount <= 20 || pliCount%10 == 0 {
			fmt.Printf("[%s] 🔄 Periodic PLI #%d to browser\n", sess.ID, pliCount)
		}
		sess.SendPLItoWebRTC()
	}
}

// RestartPeriodicPLI starts another safety-net sender only when no uplink
// IDR has been forwarded yet. A bridged-peer answer that already has one
// does not restart the loop; decoder need uses KickUplinkKeyframeForSIPDecoder.
func (s *Server) RestartPeriodicPLI(sess *session.Session) {
	if sess == nil || sess.GetState() == session.StateEnded {
		return
	}
	if sess.HasUplinkKeyframe() {
		fmt.Printf("[%s] periodic_pli_restart_skipped reason=uplink-idr-forwarded\n", sess.ID)
		return
	}
	epoch := sess.BeginPeriodicBrowserPLIEpoch()
	fmt.Printf("[%s] periodic_pli_restart epoch=%d reason=no-uplink-idr\n", sess.ID, epoch)
	go s.startPeriodicPLIForSession(sess)
}

// startKeyframeWatchdogForSession requests keyframes when video stalls (SIP → WebRTC)
func (s *Server) startKeyframeWatchdogForSession(sess *session.Session) {
	if !s.config.VideoKeyframeWatchdogEnabled {
		return
	}

	baseInterval := time.Duration(s.config.VideoKeyframeWatchdogIntervalMS) * time.Millisecond
	if baseInterval < 200*time.Millisecond {
		baseInterval = 200 * time.Millisecond
	}

	baseStale := time.Duration(s.config.VideoKeyframeStaleMS) * time.Millisecond
	if baseStale < 1000*time.Millisecond {
		baseStale = 1000 * time.Millisecond
	}

	baseFirStale := time.Duration(s.config.VideoKeyframeFIRStaleMS) * time.Millisecond
	if baseFirStale < baseStale {
		baseFirStale = baseStale
	}

	for {
		interval, stale, firStale, burstActive := sess.GetVideoRecoveryPolicy(baseInterval, baseStale, baseFirStale)
		time.Sleep(interval)
		if sess.GetState() == session.StateEnded {
			return
		}
		// Re-read after sleep. Sampling before sleep used a stale burst flag
		// (Al8uLPjnbirH: skip rtp-flowing 370ms after @switch because the
		// previous tick still thought burst was over).
		interval, stale, firStale, burstActive = sess.GetVideoRecoveryPolicy(baseInterval, baseStale, baseFirStale)

		// Only start after we have a remote video SSRC (video is flowing)
		if sess.GetRemoteVideoSSRC() == 0 {
			continue
		}

		lastKeyframe, _ := sess.GetKeyframeTimes()
		lastSipPLI, lastSipFIR := sess.GetSIPRecoveryTimes()
		now := time.Now()
		browserNeeds := sess.BrowserNeedsReturnKeyframe(now)
		decision := session.DecideKeyframeWatchdog(session.KeyframeWatchdogInput{
			Now:                  now,
			LastKeyframe:         lastKeyframe,
			LastRTP:              sess.LastSIPVideoRTPAt(),
			LastSipPLI:           lastSipPLI,
			LastSipFIR:           lastSipFIR,
			Stale:                stale,
			FIRStale:             firStale,
			Interval:             interval,
			BurstActive:          burstActive,
			GateActive:           sess.IsSwitchVideoGateActive(),
			HealthyIDR:           sess.HasHealthySIPVideoIDR(),
			BrowserNeedsKeyframe: browserNeeds,
		})

		keyframeAge := now.Sub(lastKeyframe)
		if lastKeyframe.IsZero() {
			keyframeAge = stale + time.Second
		}
		if decision.Action != session.KeyframeWatchdogNone && browserNeeds {
			fmt.Printf("[%s] keyframe_watchdog_client_waiting action=%s keyframeAge=%v\n", sess.ID, decision.Action, keyframeAge)
		}

		switch decision.Action {
		case session.KeyframeWatchdogNone:
			if decision.Reason == "rtp-flowing" {
				fmt.Printf("[%s] keyframe_watchdog_skip reason=rtp-flowing keyframeAge=%v stale=%v\n",
					sess.ID, keyframeAge, stale)
			}
			continue
		case session.KeyframeWatchdogFIR:
			fmt.Printf("[%s] ⚠️ Keyframe stale for %v (>= %v) - sending FIR to SIP\n",
				sess.ID, keyframeAge, firStale)
			sess.SendFIRToAsterisk()
			s.relayBridgedKeyframe(sess, "keyframe-stale")
			s.maybeSendSwitchVideoInfoFIR(sess, "keyframe-stale")
		default:
			if burstActive {
				fmt.Printf("[%s] ⚠️ (burst) Keyframe stale for %v (>= %v) - sending PLI to SIP\n",
					sess.ID, keyframeAge, stale)
			} else {
				fmt.Printf("[%s] ⚠️ Keyframe stale for %v (>= %v) - sending PLI to SIP\n",
					sess.ID, keyframeAge, stale)
			}
			sess.SendPLIToAsterisk()
			s.relayBridgedKeyframe(sess, "keyframe-stale")
			s.maybeSendSwitchVideoInfoFIR(sess, "keyframe-stale")
		}
	}
}

// handleAudioRTCPPacketsForSession reads RTCP packets from the dedicated audio RTCP port (RTP+1)
// This supports classic non-muxed RTCP. Muxed RTCP on the RTP port is handled in handleAudioRTPPacketsForSession.
func (s *Server) handleAudioRTCPPacketsForSession(conn *net.UDPConn, sess *session.Session) {
	buffer := make([]byte, s.rtpConfig.BufferSize)
	rtcpCount := 0

	fmt.Printf("[%s] 📨 Audio RTCP handler started (dedicated port for non-muxed RTCP)\n", sess.ID)

	for {
		n, remoteAddr, err := conn.ReadFromUDP(buffer)
		if err != nil {
			if sess.GetState() == session.StateEnded {
				return
			}
			fmt.Printf("[%s] Error reading audio RTCP packet: %v\n", sess.ID, err)
			return
		}

		rtcpCount++
		if rtcpCount <= 10 || rtcpCount%100 == 0 {
			fmt.Printf("[%s] 📨 Audio RTCP packet #%d received: %d bytes from %s (dedicated port)\n", sess.ID, rtcpCount, n, remoteAddr.String())
		}

		// Parse and handle RTCP packets (reuse existing handler)
		packets, err := rtcp.Unmarshal(buffer[:n])
		if err != nil {
			if rtcpCount <= 5 {
				fmt.Printf("[%s] Error parsing audio RTCP: %v\n", sess.ID, err)
			}
			continue
		}

		// Process RTCP packets (receiver reports, sender reports, etc.)
		for _, pkt := range packets {
			switch p := pkt.(type) {
			case *rtcp.ReceiverReport:
				sess.NoteInboundRTCP("audio", "rr")
				sess.NoteSIPReports(false, p.Reports)
				if rtcpCount <= 3 {
					fmt.Printf("[%s] 📊 Received audio RR from SIP (SSRC=%d, dedicated port)\n", sess.ID, p.SSRC)
				}

			case *rtcp.SenderReport:
				sess.NoteInboundRTCP("audio", "sr")
				sess.NoteSIPReports(false, p.Reports)
				if rtcpCount <= 3 {
					fmt.Printf("[%s] 📊 Received audio SR from SIP (SSRC=%d, dedicated port)\n", sess.ID, p.SSRC)
				}

			default:
				if rtcpCount <= 5 {
					fmt.Printf("[%s] Received audio RTCP type %T (dedicated port)\n", sess.ID, pkt)
				}
			}
		}
	}
}

// handleVideoRTCPPacketsForSession reads RTCP packets from the dedicated video RTCP port (RTP+1)
// This supports classic non-muxed RTCP. Muxed RTCP on the RTP port is handled in handleVideoRTPPacketsForSession.
// Some SIP peers also deliver video RTP to this port; those datagrams are rescued into the video RTP path.
func (s *Server) handleVideoRTCPPacketsForSession(conn *net.UDPConn, sess *session.Session, rescue chan<- videoUDPIngress) {
	buffer := make([]byte, s.rtpConfig.BufferSize)
	rtcpCount := 0
	rescueCount := 0

	fmt.Printf("[%s] 📨 Video RTCP handler started (dedicated port for non-muxed RTCP)\n", sess.ID)

	for {
		n, remoteAddr, err := conn.ReadFromUDP(buffer)
		if err != nil {
			if sess.GetState() == session.StateEnded {
				return
			}
			fmt.Printf("[%s] Error reading video RTCP packet: %v\n", sess.ID, err)
			return
		}

		// RTP misdelivered to the RTCP port must not be treated as RTCP (drops keyframes).
		if isLikelyRTPPacket(buffer[:n]) {
			arrival := time.Now()
			sess.NoteSIPIngress(true, buffer[:n], remoteAddr, arrival)
			rescueCount++
			pkt := videoUDPIngress{
				data: append([]byte(nil), buffer[:n]...),
				addr: cloneUDPAddr(remoteAddr),
				via:  "rtcp-rescue", arrived: arrival,
			}
			select {
			case rescue <- pkt:
				if rescueCount <= 10 || rescueCount%100 == 0 {
					fmt.Printf("[%s] 🛟 Video RTP on RTCP port #%d: %d bytes from %s → video path\n",
						sess.ID, rescueCount, n, remoteAddr.String())
				}
			default:
				fmt.Printf("[%s] ⚠️ Dropped rescued video RTP (ingress full): %d bytes from %s\n",
					sess.ID, n, remoteAddr.String())
			}
			continue
		}

		if !sess.CheckVideoRTCP(buffer[:n]) {
			continue
		}

		rtcpCount++
		if rtcpCount <= 10 || rtcpCount%100 == 0 {
			fmt.Printf("[%s] 📨 Video RTCP packet #%d received: %d bytes from %s (dedicated port)\n", sess.ID, rtcpCount, n, remoteAddr.String())
		}

		// Learn RTCP address from dedicated RTCP port
		sess.UpdateAsteriskVideoRTCPFromRTCP(remoteAddr, "rtcp-dedicated")

		// Reuse existing RTCP handler (supports PLI/FIR/NACK forwarding to WebRTC)
		s.handleRTCPFromSIP(buffer[:n], sess, rtcpCount)
	}
}
