package sip

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/emiago/sipgo/sip"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

type sfuParticipantOfferEvent struct {
	sessionID string
	streamID  string
	label     string
}

type sfuParticipantStateEvent struct {
	sessionID string
	streamID  string
	label     string
	active    bool
	reason    string
}

type sfuTestNotifier struct {
	auxPeerNotifier
	sfuMu         sync.Mutex
	canReceiveSFU map[string]bool
	sfuOffered    []sfuParticipantOfferEvent
	sfuStates     []sfuParticipantStateEvent
}

func (n *sfuTestNotifier) CanReceiveSFUVideo(sessionID string) bool {
	n.sfuMu.Lock()
	defer n.sfuMu.Unlock()
	return n.canReceiveSFU[sessionID]
}

func (n *sfuTestNotifier) NotifySFUParticipantOffered(sessionID, streamID, label string) {
	n.sfuMu.Lock()
	n.sfuOffered = append(n.sfuOffered, sfuParticipantOfferEvent{sessionID: sessionID, streamID: streamID, label: label})
	n.sfuMu.Unlock()
}

func (n *sfuTestNotifier) NotifySFUParticipantState(sessionID, streamID, label string, active bool, reason string) {
	n.sfuMu.Lock()
	n.sfuStates = append(n.sfuStates, sfuParticipantStateEvent{
		sessionID: sessionID, streamID: streamID, label: label, active: active, reason: reason,
	})
	n.sfuMu.Unlock()
}

func (n *sfuTestNotifier) snapshotSFU() ([]sfuParticipantOfferEvent, []sfuParticipantStateEvent) {
	n.sfuMu.Lock()
	defer n.sfuMu.Unlock()
	return append([]sfuParticipantOfferEvent(nil), n.sfuOffered...),
		append([]sfuParticipantStateEvent(nil), n.sfuStates...)
}

func sfuMultiOfferBody(slotPorts []int, labels []string) string {
	var b strings.Builder
	b.WriteString("v=0\r\no=- 300 301 IN IP4 127.0.0.1\r\ns=Asterisk\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n")
	b.WriteString("m=audio 20000 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\na=rtcp-mux\r\na=sendrecv\r\n")
	b.WriteString("m=video 20002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42E01F;packetization-mode=1\r\na=rtcp-mux\r\na=sendrecv\r\n")
	for idx, port := range slotPorts {
		b.WriteString(fmt.Sprintf("m=video %d RTP/AVPF 99\r\na=rtpmap:99 H264/90000\r\na=fmtp:99 profile-level-id=42E01F;packetization-mode=1\r\na=rtcp-mux\r\n", port))
		if idx < len(labels) && labels[idx] != "" {
			b.WriteString("a=label:" + labels[idx] + "\r\n")
		}
		if port > 0 {
			b.WriteString("a=sendonly\r\n")
		} else {
			b.WriteString("a=inactive\r\n")
		}
	}
	return b.String()
}

func TestSFUMultiParticipantReinviteOpensExtraSlotsAndRespectsOptIn(t *testing.T) {
	t.Run("sfuVideo_enabled_opens_slots_3_and_4", func(t *testing.T) {
		srv, _, sess, _ := newSFUTestSessionAndServer(
			t, "outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-4p", true,
		)
		sfuNotif := &sfuTestNotifier{
			auxPeerNotifier: auxPeerNotifier{canReceive: map[string]bool{sess.ID: true}},
			canReceiveSFU:   map[string]bool{sess.ID: true},
		}
		srv.midCallNotifier = sfuNotif

		// 4 participants in SFU: primary camera uplink + slot 2 (primary downlink) + slot 3 (sfu-3) + slot 4 (sfu-4)
		tx := &midCallServerTxStub{}
		srv.handleINVITE(newMidCallInviteRequest("call-sfu-4p",
			sfuMultiOfferBody([]int{20006, 20008, 20010}, []string{"", "lab90001", "lab90002"})), tx)
		assertResponseCodes(t, tx, []int{100, 200})

		ansBody := string(tx.responses[1].Body())
		lines := sdpMediaLines(tx.responses[1].Body())
		if len(lines) != 5 {
			t.Fatalf("expected 5 m-lines (audio + cam + slot2 + slot3 + slot4), got %d: %q", len(lines), lines)
		}
		for idx := 2; idx < 5; idx++ {
			if !strings.HasPrefix(lines[idx], "m=video ") || strings.HasPrefix(lines[idx], "m=video 0 ") {
				t.Fatalf("expected active m=video at slot %d, got %q", idx, lines[idx])
			}
		}
		if strings.Contains(ansBody, "a=content:slides") {
			t.Fatalf("SFU participant answer must not contain a=content:slides:\n%s", ansBody)
		}
		if sess.AuxVideo() == nil || !sess.AuxVideo().IsPrimaryVideo() {
			t.Fatalf("slot 2 must be primary SFU downlink, got %+v", sess.AuxVideo())
		}

		parts := sess.ListSFUParticipants()
		if len(parts) != 2 {
			t.Fatalf("expected 2 extra SFU participant streams, got %d", len(parts))
		}
		if parts[0].SlotIndex != 3 || parts[0].StreamID != "sfu-3" || parts[0].Label != "lab90001" {
			t.Fatalf("unexpected slot 3 participant: %+v", parts[0])
		}
		if parts[1].SlotIndex != 4 || parts[1].StreamID != "sfu-4" || parts[1].Label != "lab90002" {
			t.Fatalf("unexpected slot 4 participant: %+v", parts[1])
		}

		offered, _ := sfuNotif.snapshotSFU()
		if len(offered) != 2 || offered[0].streamID != "sfu-3" || offered[1].streamID != "sfu-4" {
			t.Fatalf("unexpected SFU offer notifications: %+v", offered)
		}

		// Participant 3 (slot 3) leaves -> m=video 0 at slot 3 while slot 4 stays open.
		txLeave := &midCallServerTxStub{}
		srv.handleINVITE(newMidCallInviteRequest("call-sfu-4p",
			sfuMultiOfferBody([]int{20006, 0, 20010}, []string{"", "lab90001", "lab90002"})), txLeave)
		assertResponseCodes(t, txLeave, []int{100, 200})

		leaveLines := sdpMediaLines(txLeave.responses[1].Body())
		if !strings.HasPrefix(leaveLines[3], "m=video 0 ") {
			t.Fatalf("expected slot 3 declined after leave, got %q", leaveLines[3])
		}
		if strings.HasPrefix(leaveLines[4], "m=video 0 ") {
			t.Fatalf("expected slot 4 to remain active, got %q", leaveLines[4])
		}
		if sess.SFUParticipant(3) != nil || sess.SFUParticipant(4) == nil {
			t.Fatalf("expected slot 3 closed and slot 4 open, parts=%+v", sess.ListSFUParticipants())
		}
		_, states := sfuNotif.snapshotSFU()
		if len(states) != 1 || states[0].streamID != "sfu-3" || states[0].active || states[0].reason != "peer_closed" {
			t.Fatalf("unexpected SFU state notifications after leave: %+v", states)
		}

		// Verify buildMidCallOffer keeps slot 3 declined (port 0) and slot 4 open without a=content:slides.
		sess.SetSIPDialogState("local-tag", "remote-tag", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
		midOffer, err := srv.buildMidCallOffer(sess, false)
		if err != nil {
			t.Fatalf("buildMidCallOffer: %v", err)
		}
		midLines := sdpMediaLines(midOffer.body)
		if len(midLines) != 5 || !strings.HasPrefix(midLines[3], "m=video 0 ") || strings.HasPrefix(midLines[4], "m=video 0 ") {
			t.Fatalf("unexpected buildMidCallOffer m-lines: %q", midLines)
		}
		if strings.Contains(string(midOffer.body), "a=content:slides") {
			t.Fatalf("buildMidCallOffer in SFU must not emit a=content:slides:\n%s", string(midOffer.body))
		}
	})

	t.Run("sfuVideo_disabled_declines_slots_3_and_up", func(t *testing.T) {
		srv, _, sess, _ := newSFUTestSessionAndServer(
			t, "outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-no-optin", true,
		)
		sfuNotif := &sfuTestNotifier{
			auxPeerNotifier: auxPeerNotifier{canReceive: map[string]bool{sess.ID: true}},
			canReceiveSFU:   map[string]bool{sess.ID: false},
		}
		srv.midCallNotifier = sfuNotif

		tx := &midCallServerTxStub{}
		srv.handleINVITE(newMidCallInviteRequest("call-sfu-no-optin",
			sfuMultiOfferBody([]int{20006, 20008}, nil)), tx)
		assertResponseCodes(t, tx, []int{100, 200})

		lines := sdpMediaLines(tx.responses[1].Body())
		if len(lines) != 4 {
			t.Fatalf("expected 4 m-lines, got %d: %q", len(lines), lines)
		}
		if strings.HasPrefix(lines[2], "m=video 0 ") {
			t.Fatalf("slot 2 primary SFU downlink must stay active, got %q", lines[2])
		}
		if !strings.HasPrefix(lines[3], "m=video 0 ") {
			t.Fatalf("slot 3 must be refused (port 0) when sfuVideo is false, got %q", lines[3])
		}
		if len(sess.ListSFUParticipants()) != 0 {
			t.Fatalf("expected 0 extra SFU participants when sfuVideo=false")
		}
		offered, _ := sfuNotif.snapshotSFU()
		if len(offered) != 0 {
			t.Fatalf("expected no SFU offer notifications, got %+v", offered)
		}
	})

	// Ensure unused session import does not happen if refactored.
	var _ *session.SFUParticipantStream
}

func TestSFUScreenShareUplinkLifecycleAndInboundReinviteCoexistence(t *testing.T) {
	srv, _, sess, _ := newSFUTestSessionAndServer(
		t, "outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-screen", true,
	)
	sess.SetSIPDialogState("local-tag", "remote-tag", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 10, nil)
	sess.SetSIPAuthContext("trunk", "", 99, "203.0.113.20", "00025", "pw", 5060)

	sfuNotif := &sfuTestNotifier{
		auxPeerNotifier: auxPeerNotifier{canReceive: map[string]bool{sess.ID: true}},
		canReceiveSFU:   map[string]bool{sess.ID: true},
	}
	srv.midCallNotifier = sfuNotif

	var sentOffers [][]string
	srv.inDialogInvite = func(req *sip.Request) (*sip.Response, error) {
		lines := sdpMediaLines(req.Body())
		sentOffers = append(sentOffers, lines)
		// Echo an answer accepting every non-zero m=video line as recvonly on peer.
		var ans []string
		ans = append(ans,
			"v=0",
			"o=- 1 1 IN IP4 203.0.113.20",
			"s=Asterisk",
			"c=IN IP4 203.0.113.20",
			"t=0 0",
		)
		for i, line := range lines {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			port := fields[1]
			if i == 0 {
				ans = append(ans, "m=audio 21000 "+fields[2]+" "+strings.Join(fields[3:], " "), "a=sendrecv", "a=rtpmap:111 opus/48000/2")
				continue
			}
			if port == "0" {
				ans = append(ans, line)
				continue
			}
			dir := "sendonly"
			if sess.SFUScreenUplink() != nil && (i == 4 || i == len(lines)-1) {
				dir = "recvonly"
			}
			ans = append(ans,
				fmt.Sprintf("m=video %d %s %s", 21000+i*2, fields[2], strings.Join(fields[3:], " ")),
				"a="+dir,
				"a=rtpmap:102 H264/90000",
				"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
				"a=rtcp-mux",
			)
		}
		res := sip.NewResponseFromRequest(req, 200, "OK", []byte(strings.Join(ans, "\r\n")+"\r\n"))
		return res, nil
	}

	// 1. Asterisk opens slot 2 (primary SFU downlink) + slot 3 (sfu-3).
	tx1 := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-screen",
		sfuMultiOfferBody([]int{20006, 20008}, []string{"", "lab90001"})), tx1)
	assertResponseCodes(t, tx1, []int{100, 200})

	// 2. Local operator opens screen share -> appends slot 4 without touching slots 2 or 3.
	outcome := srv.OpenScreenStream(sess)
	if outcome.Status != screenStreamOK {
		t.Fatalf("OpenScreenStream during SFU failed: %+v", outcome)
	}
	if len(sentOffers) != 1 || len(sentOffers[0]) != 5 {
		t.Fatalf("expected 1 re-INVITE with 5 m-lines, got %+v", sentOffers)
	}
	if sess.SFUScreenSlotIndex() != 4 {
		t.Fatalf("expected SFUScreenSlotIndex=4, got %d", sess.SFUScreenSlotIndex())
	}
	if sess.SFUScreenUplink() == nil || !sess.SFUScreenUplink().PeerConfirmed() {
		t.Fatal("expected SFUScreenUplink open and PeerConfirmed=true")
	}
	if sess.AuxVideo() == nil || !sess.AuxVideo().IsPrimaryVideo() {
		t.Fatal("slot 2 primary SFU downlink must remain intact")
	}

	// 3. Another caller joins Asterisk ConfBridge at slot 5 (slot 4 has our screen recvonly/inactive on wire).
	inboundWith5Slots := strings.Join([]string{
		"v=0",
		"o=- 2 2 IN IP4 203.0.113.20",
		"s=Asterisk",
		"c=IN IP4 203.0.113.20",
		"t=0 0",
		"m=audio 20000 RTP/AVP 111",
		"a=sendrecv",
		"a=rtpmap:111 opus/48000/2",
		"m=video 20002 RTP/AVP 102",
		"a=sendrecv",
		"a=rtpmap:102 H264/90000",
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		"m=video 20006 RTP/AVP 102",
		"a=sendonly",
		"a=rtpmap:102 H264/90000",
		"m=video 20008 RTP/AVP 102",
		"a=sendonly",
		"a=label:lab90001",
		"a=rtpmap:102 H264/90000",
		"m=video 20010 RTP/AVP 102",
		"a=recvonly",
		"a=content:slides",
		"a=rtpmap:102 H264/90000",
		"m=video 20012 RTP/AVP 102",
		"a=sendonly",
		"a=label:lab90002",
		"a=rtpmap:102 H264/90000",
		"",
	}, "\r\n")
	tx2 := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-screen", inboundWith5Slots), tx2)
	assertResponseCodes(t, tx2, []int{100, 200})

	parts := sess.ListSFUParticipants()
	if len(parts) != 2 || parts[0].SlotIndex != 3 || parts[1].SlotIndex != 5 {
		t.Fatalf("expected SFU participants at slots 3 and 5 only (not screen slot 4), got %+v", parts)
	}
	ansLines := sdpMediaLines(tx2.responses[1].Body())
	if len(ansLines) != 6 || strings.HasPrefix(ansLines[4], "m=video 0 ") || strings.HasPrefix(ansLines[5], "m=video 0 ") {
		t.Fatalf("expected active answer at slots 4 and 5, got %q", ansLines)
	}

	// 4. CloseScreenStream closes slot 4 cleanly with port 0 while keeping slots 2, 3, 5 active, and re-share reuses slot 4.
	if !srv.CloseScreenStream(sess, "client-remove") {
		t.Fatal("CloseScreenStream returned false")
	}
	if sess.SFUScreenUplink() != nil {
		t.Fatal("expected SFUScreenUplink closed")
	}
	if len(sentOffers) != 2 || !strings.HasPrefix(sentOffers[1][4], "m=video 0 ") {
		t.Fatalf("expected re-INVITE with port 0 at slot 4, got %+v", sentOffers)
	}
	outcome2 := srv.OpenScreenStream(sess)
	if outcome2.Status != screenStreamOK || sess.SFUScreenSlotIndex() != 4 {
		t.Fatalf("re-share should reuse slot 4: outcome=%+v slot=%d", outcome2, sess.SFUScreenSlotIndex())
	}
}

func TestSFUScreenShareCorrelatesSiblingReceiverAsSFUScreenStream(t *testing.T) {
	srv, mgr, sharer, _ := newSFUTestSessionAndServer(
		t, "outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-sharer", true,
	)
	receiver, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("CreateSession receiver: %v", err)
	}
	t.Cleanup(func() { mgr.DeleteSession(receiver.ID) })
	initialOffer := []byte("v=0\r\no=- 200 200 IN IP4 127.0.0.1\r\ns=Asterisk\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
		"m=audio 20000 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\na=sendrecv\r\n" +
		"m=video 20002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42E01F;packetization-mode=1\r\na=sendrecv\r\n")
	receiver.SetCallInfo("outbound", "sip:lab90001@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-receiver")
	receiver.SetState(session.StateActive)
	receiver.SetRTPConnection(nil, 12010)
	ans := srv.createSDPAnswerForInvite(12010, receiver, initialOffer)
	receiver.RememberSIPAnswer(ans)
	receiver.SeedInitialSIPMediaState(string(initialOffer))
	ans, _ = srv.answerSDPForInboundOffer(receiver, ans, initialOffer, false)
	receiver.RememberLastWireSIPAnswer(ans)
	receiver.SetSIPDialogState("r-local", "r-remote", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)

	sfuNotif := &sfuTestNotifier{
		auxPeerNotifier: auxPeerNotifier{canReceive: map[string]bool{sharer.ID: true, receiver.ID: true}},
		canReceiveSFU:   map[string]bool{sharer.ID: true, receiver.ID: true},
	}
	srv.midCallNotifier = sfuNotif

	// Both enter SFU mode via slot 2 primary downlink.
	txSharer := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-sharer", sfuMultiOfferBody([]int{20006}, nil)), txSharer)
	assertResponseCodes(t, txSharer, []int{100, 200})

	txRecv1 := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-receiver", sfuMultiOfferBody([]int{20010}, nil)), txRecv1)
	assertResponseCodes(t, txRecv1, []int{100, 200})

	// Sharer opens its dedicated SFU screen uplink.
	if _, err := sharer.OpenSFUScreenUplink(nil, nil, 25000, 25001); err != nil {
		t.Fatalf("OpenSFUScreenUplink: %v", err)
	}

	// Asterisk immediately offers slot 3 (plain sendonly, no a=content:slides, no a=label) to receiver.
	txRecv2 := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-receiver", sfuMultiOfferBody([]int{20010, 20012}, nil)), txRecv2)
	assertResponseCodes(t, txRecv2, []int{100, 200})

	parts := receiver.ListSFUParticipants()
	if len(parts) != 1 || parts[0].StreamID != "sfu-screen-3" || parts[0].Label != "00025" {
		t.Fatalf("expected correlated sfu-screen-3 with label 00025, got %+v", parts)
	}

	// Immediately afterward, a 3rd caller joins -> slot 4 must NOT be misclassified as another screen from sharer.
	txRecv3 := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-receiver", sfuMultiOfferBody([]int{20010, 20012, 20014}, nil)), txRecv3)
	assertResponseCodes(t, txRecv3, []int{100, 200})

	parts = receiver.ListSFUParticipants()
	if len(parts) != 2 || parts[0].StreamID != "sfu-screen-3" || parts[1].StreamID != "sfu-4" {
		t.Fatalf("expected slot 3 as sfu-screen-3 and slot 4 as normal camera sfu-4, got %+v", parts)
	}
}
