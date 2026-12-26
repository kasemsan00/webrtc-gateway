package sip

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

type spyVideoEgressTrack struct {
	mu      sync.Mutex
	packets [][]byte
}

func (s *spyVideoEgressTrack) Bind(webrtc.TrackLocalContext) (webrtc.RTPCodecParameters, error) {
	return webrtc.RTPCodecParameters{}, nil
}
func (s *spyVideoEgressTrack) Unbind(webrtc.TrackLocalContext) error { return nil }
func (s *spyVideoEgressTrack) ID() string                            { return "video" }
func (s *spyVideoEgressTrack) RID() string                           { return "" }
func (s *spyVideoEgressTrack) StreamID() string                      { return "stream" }
func (s *spyVideoEgressTrack) Kind() webrtc.RTPCodecType             { return webrtc.RTPCodecTypeVideo }
func (s *spyVideoEgressTrack) Write(b []byte) (int, error) {
	s.mu.Lock()
	s.packets = append(s.packets, append([]byte(nil), b...))
	s.mu.Unlock()
	return len(b), nil
}
func (s *spyVideoEgressTrack) snapshot() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]byte, len(s.packets))
	copy(out, s.packets)
	return out
}

func sfuH264IDRPacket(seq uint16, ts uint32, ssrc uint32) []byte {
	pkt := make([]byte, 16)
	pkt[0] = 0x80
	pkt[1] = 0x80 | 99
	binary.BigEndian.PutUint16(pkt[2:4], seq)
	binary.BigEndian.PutUint32(pkt[4:8], ts)
	binary.BigEndian.PutUint32(pkt[8:12], ssrc)
	pkt[12] = 0x65 // IDR NAL unit
	pkt[13] = 0x88
	pkt[14] = 0x84
	pkt[15] = 0x21
	return pkt
}

func sfuOfferBody(video2Port int, direction string, extraAttr string) string {
	return fmt.Sprintf("v=0\r\no=- 200 201 IN IP4 127.0.0.1\r\ns=Asterisk\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n"+
		"m=audio 20000 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\na=rtcp-mux\r\na=sendrecv\r\n"+
		"m=video 20002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42E01F;packetization-mode=1\r\na=rtcp-mux\r\na=sendrecv\r\n"+
		"m=video %d RTP/AVPF 99\r\na=rtpmap:99 H264/90000\r\na=fmtp:99 profile-level-id=42E01F;packetization-mode=1\r\na=rtcp-mux\r\n%sa=%s\r\n",
		video2Port, extraAttr, direction)
}

func newSFUTestSessionAndServer(t *testing.T, direction, from, to, callID string, canReceiveAux bool) (*Server, *session.Manager, *session.Session, *auxPeerNotifier) {
	t.Helper()
	cfg := &config.Config{
		SIP: config.SIPConfig{Domain: "203.0.113.20", Port: 5060},
		RTP: config.RTPConfig{BufferSize: 2048},
	}
	cfg.RTP.PortMin, cfg.RTP.PortMax = findFreeContiguousUDPBlock(t, 4)
	mgr := session.NewManager(cfg)
	notifier := &auxPeerNotifier{canReceive: map[string]bool{}}
	srv := &Server{
		config:          cfg.SIP,
		rtpConfig:       cfg.RTP,
		sessionMgr:      mgr,
		publicAddress:   "203.0.113.10",
		sipPort:         5090,
		midCallNotifier: notifier,
	}

	sess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	t.Cleanup(func() { mgr.DeleteSession(sess.ID) })

	if canReceiveAux {
		notifier.canReceive[sess.ID] = true
	}

	initialOffer := []byte("v=0\r\no=- 200 200 IN IP4 127.0.0.1\r\ns=Asterisk\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
		"m=audio 20000 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\na=sendrecv\r\n" +
		"m=video 20002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42E01F;packetization-mode=1\r\na=sendrecv\r\n")
	sess.SetCallInfo(direction, from, to, callID)
	sess.SetState(session.StateActive)
	sess.SetRTPConnection(nil, 12000)
	ans := srv.createSDPAnswerForInvite(12000, sess, initialOffer)
	sess.RememberSIPAnswer(ans)
	sess.SeedInitialSIPMediaState(string(initialOffer))
	ans, _ = srv.answerSDPForInboundOffer(sess, ans, initialOffer, false)
	sess.RememberLastWireSIPAnswer(ans)
	return srv, mgr, sess, notifier
}

func TestSFUPrimaryVideoRoutesSecondMLineToPrimaryTrackAndPLI(t *testing.T) {
	for _, canReceiveAux := range []bool{false, true} {
		name := fmt.Sprintf("canReceiveAux=%v", canReceiveAux)
		t.Run(name, func(t *testing.T) {
			srv, _, sess, notifier := newSFUTestSessionAndServer(
				t, "outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-"+name, canReceiveAux,
			)
			spy := &spyVideoEgressTrack{}
			sess.VideoTrack = spy

			// Bind UDP listener playing Asterisk ConfBridge SFU's 2nd m=video socket.
			sfuConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
			if err != nil {
				t.Fatalf("listen sfu udp: %v", err)
			}
			defer sfuConn.Close()
			sfuPort := sfuConn.LocalAddr().(*net.UDPAddr).Port

			tx := &midCallServerTxStub{}
			srv.handleINVITE(newMidCallInviteRequest("call-sfu-"+name, sfuOfferBody(sfuPort, "sendonly", "")), tx)
			assertResponseCodes(t, tx, []int{100, 200})

			ansBody := string(tx.responses[1].Body())
			if lines := sdpMediaLines(tx.responses[1].Body()); len(lines) != 3 || !strings.HasPrefix(lines[2], "m=video ") || strings.HasPrefix(lines[2], "m=video 0 ") {
				t.Fatalf("expected active 2nd m=video in SFU answer, got %q", lines)
			}
			if strings.Contains(ansBody, "a=content:slides") {
				t.Fatalf("SFU primary answer must not include a=content:slides:\n%s", ansBody)
			}
			if !strings.HasSuffix(strings.TrimSpace(ansBody), "a=recvonly") {
				t.Fatalf("expected a=recvonly on 2nd m=video answer:\n%s", ansBody)
			}

			aux := sess.AuxVideo()
			if aux == nil || !aux.IsPrimaryVideo() || aux.SIPDirection() != "recvonly" {
				t.Fatalf("expected aux.IsPrimaryVideo() && recvonly, got %+v", aux)
			}
			offered, states := notifier.snapshot()
			if len(offered) != 0 || len(states) != 0 || notifier.calls != 0 {
				t.Fatalf("SFU primary video must not trigger aux screen share or primary renegotiation: offered=%v states=%v calls=%d",
					offered, states, notifier.calls)
			}

			// First RTP packet learns SSRC and immediately sends PLI #1 (remote-ssrc-learned),
			// and browser recovery sends PLI #2 once the 1s aux PLI interval elapses.
			rtcpReceived := make(chan int, 4)
			go func() {
				buf := make([]byte, 1500)
				_ = sfuConn.SetReadDeadline(time.Now().Add(3 * time.Second))
				for {
					n, _, err := sfuConn.ReadFromUDP(buf)
					if err != nil {
						return
					}
					if pkts, perr := rtcp.Unmarshal(buf[:n]); perr == nil {
						for _, p := range pkts {
							if _, ok := p.(*rtcp.PictureLossIndication); ok {
								rtcpReceived <- n
							}
						}
					}
				}
			}()

			// Push RTP packet into aux downlink and verify it arrives on primary VideoTrack.
			pkt := sfuH264IDRPacket(101, 90000, 0x11223344)
			aux.HandleSIPRTP(pkt)
			waitFor(t, "primary VideoTrack packet", func() bool {
				return len(spy.snapshot()) >= 1
			})

			// Primary track NACK cache must contain the written seq 101.
			sent, missing := sess.RetransmitVideoNACK([]rtcp.NackPair{{PacketID: 101}})
			if sent != 1 || missing != 0 {
				t.Fatalf("RetransmitVideoNACK(101) = (%d, %d), want (1, 0)", sent, missing)
			}

			// PLI #1 from remote-ssrc-learned.
			select {
			case <-rtcpReceived:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for initial PLI on SFU 2nd m=video UDP socket")
			}

			// Wait past auxKeyframeRequestMinInterval (1s), then verify SendBrowserRecoveryToAsterisk sends PLI #2.
			time.Sleep(1050 * time.Millisecond)
			action := sess.SendBrowserRecoveryToAsterisk("sfu-test")
			if action != "pli" {
				t.Fatalf("expected PLI recovery action on SFU primary downlink, got %q", action)
			}
			select {
			case <-rtcpReceived:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for browser-recovery PLI on SFU 2nd m=video UDP socket")
			}
		})
	}
}

func TestSFUPrimaryVideoGuardsFallBackToScreenShare(t *testing.T) {
	t.Run("guard_A_content_slides_present", func(t *testing.T) {
		srv, _, sess, notifier := newSFUTestSessionAndServer(
			t, "inbound", "sip:lab90001@203.0.113.20", "sip:00025@203.0.113.20", "call-guard-a", true,
		)
		tx := &midCallServerTxStub{}
		srv.handleINVITE(newMidCallInviteRequest("call-guard-a", sfuOfferBody(20006, "sendonly", "a=content:slides\r\n")), tx)
		assertResponseCodes(t, tx, []int{100, 200})

		aux := sess.AuxVideo()
		if aux == nil || aux.IsPrimaryVideo() {
			t.Fatalf("expected regular screen share (IsPrimaryVideo=false) when a=content:slides is set, got %+v", aux)
		}
		offered, _ := notifier.snapshot()
		if len(offered) != 1 || offered[0] != sess.ID {
			t.Fatalf("expected NotifyAuxVideoOffered, got %v", offered)
		}
	})

	t.Run("guard_B_primary_video_already_received_rtp", func(t *testing.T) {
		srv, _, sess, notifier := newSFUTestSessionAndServer(
			t, "inbound", "sip:lab90001@203.0.113.20", "sip:00025@203.0.113.20", "call-guard-b", true,
		)
		sess.NoteSIPVideoRTP(time.Now())
		tx := &midCallServerTxStub{}
		srv.handleINVITE(newMidCallInviteRequest("call-guard-b", sfuOfferBody(20006, "sendonly", "")), tx)
		assertResponseCodes(t, tx, []int{100, 200})

		aux := sess.AuxVideo()
		if aux == nil || aux.IsPrimaryVideo() {
			t.Fatalf("expected regular screen share when primary m=video already received RTP, got %+v", aux)
		}
		offered, _ := notifier.snapshot()
		if len(offered) != 1 || offered[0] != sess.ID {
			t.Fatalf("expected NotifyAuxVideoOffered, got %v", offered)
		}
	})

	t.Run("guard_C_bridged_peer_sharing_screen", func(t *testing.T) {
		srv, mgr, sess, notifier := newSFUTestSessionAndServer(
			t, "inbound", "sip:lab90001@203.0.113.20", "sip:00025@203.0.113.20", "call-guard-c", true,
		)
		// Create bridged outbound caller leg on the same gateway with an active screen share uplink.
		peer, err := mgr.CreateSession(config.TURNConfig{})
		if err != nil {
			t.Fatalf("create peer session: %v", err)
		}
		t.Cleanup(func() { srv.sessionMgr.DeleteSession(peer.ID) })
		peer.SetCallInfo("outbound", "sip:lab90001@203.0.113.20", "sip:14131@203.0.113.20", "call-guard-c-leg1")
		peer.SetState(session.StateActive)
		peerAux, err := srv.openAuxVideoForSession(peer)
		if err != nil {
			t.Fatalf("open peer aux: %v", err)
		}
		peerAux.SetSIPDirection("sendonly")

		tx := &midCallServerTxStub{}
		srv.handleINVITE(newMidCallInviteRequest("call-guard-c", sfuOfferBody(20006, "sendonly", "")), tx)
		assertResponseCodes(t, tx, []int{100, 200})

		aux := sess.AuxVideo()
		if aux == nil || aux.IsPrimaryVideo() {
			t.Fatalf("expected regular screen share when bridged peer has uplink aux video, got %+v", aux)
		}
		offered, _ := notifier.snapshot()
		if len(offered) != 1 || offered[0] != sess.ID {
			t.Fatalf("expected NotifyAuxVideoOffered, got %v", offered)
		}
	})
}

func TestSFUPrimaryVideoLeaveRejoinSequenceMonotonicityAndScreenShareRejection(t *testing.T) {
	srv, _, sess, notifier := newSFUTestSessionAndServer(
		t, "outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-rejoin", true,
	)
	sess.SetSIPDialogState("local-tag", "remote-tag", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
	sess.SetSIPAuthContext("trunk", "", 99, "203.0.113.20", "00025", "pw", 5060)
	spy := &spyVideoEgressTrack{}
	sess.VideoTrack = spy

	// Join #1
	tx1 := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-rejoin", sfuOfferBody(20006, "sendonly", "")), tx1)
	assertResponseCodes(t, tx1, []int{100, 200})
	aux1 := sess.AuxVideo()
	if aux1 == nil || !aux1.IsPrimaryVideo() {
		t.Fatalf("expected aux1 IsPrimaryVideo, got %+v", aux1)
	}

	// OpenScreenStream while SFU primary video is active now routes to the dedicated
	// SFU screen uplink slot without touching the active SFU primary downlink.
	outcome := srv.OpenScreenStream(sess)
	if outcome.Status == screenStreamOK {
		t.Fatalf("expected error without SIP dialog client stub, got %+v", outcome)
	}
	if sess.AuxVideo() != aux1 {
		t.Fatal("failed SFU screen open must not close active SFU primary aux")
	}

	// Participant #1 packet (SSRC A, seq 500)
	aux1.HandleSIPRTP(sfuH264IDRPacket(500, 180000, 0xAAAA0001))
	waitFor(t, "first SFU packet", func() bool { return len(spy.snapshot()) == 1 })
	seq1 := binary.BigEndian.Uint16(spy.snapshot()[0][2:4])

	// Leave (m=video 0) -> closes SFU aux without NotifyAuxVideoState
	txLeave := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-rejoin", sfuOfferBody(0, "inactive", "")), txLeave)
	assertResponseCodes(t, txLeave, []int{100, 200})
	if sess.AuxVideo() != nil {
		t.Fatal("expected AuxVideo closed on SFU leave")
	}
	offered, states := notifier.snapshot()
	if len(offered) != 0 || len(states) != 0 {
		t.Fatalf("SFU leave must not emit aux notifications: offered=%v states=%v", offered, states)
	}

	// Rejoin #2 with new port and new SSRC B (seq 9999)
	tx2 := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-rejoin", sfuOfferBody(20010, "sendonly", "")), tx2)
	assertResponseCodes(t, tx2, []int{100, 200})
	aux2 := sess.AuxVideo()
	if aux2 == nil || !aux2.IsPrimaryVideo() {
		t.Fatalf("expected reopened SFU primary aux, got %+v", aux2)
	}
	aux2.HandleSIPRTP(sfuH264IDRPacket(9999, 12345, 0xBBBB0002))
	waitFor(t, "second SFU packet", func() bool { return len(spy.snapshot()) == 2 })
	seq2 := binary.BigEndian.Uint16(spy.snapshot()[1][2:4])
	if seq2 != seq1+1 {
		t.Fatalf("expected monotonic outgoing seq across SSRC switch: seq1=%d seq2=%d", seq1, seq2)
	}
}

type remoteMediaEvent struct {
	sessionID string
	kind      string
	direction string
	state     string
}

type stubRemoteMediaNotifier struct {
	mu     sync.Mutex
	events []remoteMediaEvent
}

func (n *stubRemoteMediaNotifier) NotifyRemoteMedia(sessionID, kind, direction, state string) {
	n.mu.Lock()
	n.events = append(n.events, remoteMediaEvent{
		sessionID: sessionID,
		kind:      kind,
		direction: direction,
		state:     state,
	})
	n.mu.Unlock()
}

func (n *stubRemoteMediaNotifier) snapshot() []remoteMediaEvent {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]remoteMediaEvent, len(n.events))
	copy(out, n.events)
	return out
}

func TestSFUPrimaryVideoEmitsMediaStoppedAndReceivingAcrossLeaveRejoinAndInactive(t *testing.T) {
	srv, _, sess, _ := newSFUTestSessionAndServer(
		t, "outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-media-events", true,
	)
	mediaNotifier := &stubRemoteMediaNotifier{}
	srv.SetRemoteMediaNotifier(mediaNotifier)
	spy := &spyVideoEgressTrack{}
	sess.VideoTrack = spy

	// 1. Join #1 + first H.264 IDR -> receiving
	tx1 := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-media-events", sfuOfferBody(20006, "sendonly", "")), tx1)
	assertResponseCodes(t, tx1, []int{100, 200})
	aux1 := sess.AuxVideo()
	if aux1 == nil || !aux1.IsPrimaryVideo() {
		t.Fatalf("expected aux1 IsPrimaryVideo, got %+v", aux1)
	}
	aux1.HandleSIPRTP(sfuH264IDRPacket(10, 90000, 0xAAAA0001))
	waitFor(t, "join #1 media receiving", func() bool {
		return len(mediaNotifier.snapshot()) >= 1
	})

	// 2. a=inactive on slot 2 -> stopped, then unhold + IDR -> receiving
	txInactive := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-media-events", sfuOfferBody(20006, "inactive", "")), txInactive)
	assertResponseCodes(t, txInactive, []int{100, 200})
	waitFor(t, "inactive media stopped", func() bool {
		return len(mediaNotifier.snapshot()) >= 2
	})

	txUnhold := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-media-events", sfuOfferBody(20006, "sendonly", "")), txUnhold)
	assertResponseCodes(t, txUnhold, []int{100, 200})
	aux1.HandleSIPRTP(sfuH264IDRPacket(11, 93000, 0xAAAA0001))
	waitFor(t, "unhold media receiving", func() bool {
		return len(mediaNotifier.snapshot()) >= 3
	})

	// 3. Leave (m=video 0) -> stopped
	txLeave := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-media-events", sfuOfferBody(0, "inactive", "")), txLeave)
	assertResponseCodes(t, txLeave, []int{100, 200})
	waitFor(t, "leave media stopped", func() bool {
		return len(mediaNotifier.snapshot()) >= 4
	})

	// 4. Rejoin #2 + IDR -> receiving again
	tx2 := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-media-events", sfuOfferBody(20010, "sendonly", "")), tx2)
	assertResponseCodes(t, tx2, []int{100, 200})
	aux2 := sess.AuxVideo()
	if aux2 == nil || !aux2.IsPrimaryVideo() {
		t.Fatalf("expected aux2 IsPrimaryVideo, got %+v", aux2)
	}
	aux2.HandleSIPRTP(sfuH264IDRPacket(20, 180000, 0xBBBB0002))
	waitFor(t, "rejoin #2 media receiving", func() bool {
		return len(mediaNotifier.snapshot()) >= 5
	})

	events := mediaNotifier.snapshot()
	wantStates := []string{"receiving", "stopped", "receiving", "stopped", "receiving"}
	if len(events) != len(wantStates) {
		t.Fatalf("got %d events %+v, want %v", len(events), events, wantStates)
	}
	for i, want := range wantStates {
		ev := events[i]
		if ev.sessionID != sess.ID || ev.kind != "video" || ev.direction != "remote" || ev.state != want {
			t.Fatalf("event[%d] = %+v, want session=%s kind=video direction=remote state=%s", i, ev, sess.ID, want)
		}
	}
}
