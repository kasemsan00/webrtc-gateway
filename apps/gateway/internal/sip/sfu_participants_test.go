package sip

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/pion/rtcp"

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

func TestSFUReInvite200OKContactPreservesTransportTCPAndUser(t *testing.T) {
	srv, _, sess, _ := newSFUTestSessionAndServer(
		t, "outbound", "sip:lab90001@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-contact-tcp", true,
	)
	sess.SetSIPAuthContext("trunk", "", 262, "203.0.113.20", "lab90001", "pw", 5060)

	req := newMidCallInviteRequest("call-sfu-contact-tcp", sfuMultiOfferBody([]int{20006}, nil))
	req.SetTransport("TCP")
	tx := &midCallServerTxStub{}
	srv.handleINVITE(req, tx)
	assertResponseCodes(t, tx, []int{100, 200})

	contact := tx.responses[1].Contact()
	if contact == nil {
		t.Fatal("expected Contact header on 200 OK")
	}
	if contact.Address.User != "lab90001" {
		t.Fatalf("Contact user = %q, want lab90001", contact.Address.User)
	}
	if got := contact.Address.UriParams.GetOr("transport", ""); got != "tcp" {
		t.Fatalf("Contact transport = %q, want tcp (contact=%s)", got, contact.String())
	}
}

func TestSFUStaleScreenSlotAllowsPeerScreenShareAndSiblingPauseResume(t *testing.T) {
	srv, mgr, sharer, _ := newSFUTestSessionAndServer(
		t, "outbound", "sip:lab90001@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-stale-a", true,
	)
	srv.rtpConfig.PortMin, srv.rtpConfig.PortMax = findFreeContiguousUDPBlock(t, 12)
	sharer.SetSIPDialogState("s-local", "s-remote", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
	sharer.SetSIPAuthContext("trunk", "", 262, "203.0.113.20", "lab90001", "pw", 5060)

	receiver, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("CreateSession receiver: %v", err)
	}
	t.Cleanup(func() { mgr.DeleteSession(receiver.ID) })
	initialOffer := []byte("v=0\r\no=- 200 200 IN IP4 127.0.0.1\r\ns=Asterisk\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
		"m=audio 20000 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\na=sendrecv\r\n" +
		"m=video 20002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42E01F;packetization-mode=1\r\na=sendrecv\r\n")
	receiver.SetCallInfo("outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-stale-b")
	receiver.SetState(session.StateActive)
	receiver.SetRTPConnection(nil, 12010)
	ans := srv.createSDPAnswerForInvite(12010, receiver, initialOffer)
	receiver.RememberSIPAnswer(ans)
	receiver.SeedInitialSIPMediaState(string(initialOffer))
	ans, _ = srv.answerSDPForInboundOffer(receiver, ans, initialOffer, false)
	receiver.RememberLastWireSIPAnswer(ans)
	receiver.SetSIPDialogState("r-local", "r-remote", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
	receiver.SetSIPAuthContext("trunk", "", 42, "203.0.113.20", "00025", "pw", 5060)

	sfuNotif := &sfuTestNotifier{
		auxPeerNotifier: auxPeerNotifier{canReceive: map[string]bool{sharer.ID: true, receiver.ID: true}},
		canReceiveSFU:   map[string]bool{sharer.ID: true, receiver.ID: true},
	}
	srv.midCallNotifier = sfuNotif

	srv.inDialogInvite = func(req *sip.Request) (*sip.Response, error) {
		offerLines := sdpMediaLines(req.Body())
		ans := []string{
			"v=0",
			"o=- 1 1 IN IP4 203.0.113.20",
			"s=Asterisk",
			"c=IN IP4 203.0.113.20",
			"t=0 0",
		}
		for i, line := range offerLines {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			if i == 0 {
				ans = append(ans, "m=audio 21000 "+fields[2]+" "+strings.Join(fields[3:], " "), "a=sendrecv", "a=rtpmap:111 opus/48000/2")
				continue
			}
			if fields[1] == "0" {
				ans = append(ans, line)
				continue
			}
			dir := "sendonly"
			if i >= 3 {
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
		return sip.NewResponseFromRequest(req, 200, "OK", []byte(strings.Join(ans, "\r\n")+"\r\n")), nil
	}

	// Both sessions enter SFU room 8888 (slot 2 primary).
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-stale-a", sfuMultiOfferBody([]int{20006}, nil)), &midCallServerTxStub{})
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-stale-b", sfuMultiOfferBody([]int{20010}, nil)), &midCallServerTxStub{})

	// 1. lab90001 (sharer) shares screen on slot 3 -> 00025 (receiver) opens sfu-screen-3.
	if out := srv.OpenScreenStream(sharer); out.Status != screenStreamOK || sharer.SFUScreenSlotIndex() != 3 {
		t.Fatalf("sharer OpenScreenStream failed: out=%+v slot=%d", out, sharer.SFUScreenSlotIndex())
	}
	txRecv := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-stale-b", sfuMultiOfferBody([]int{20010, 20012}, nil)), txRecv)
	assertResponseCodes(t, txRecv, []int{100, 200})
	if parts := receiver.ListSFUParticipants(); len(parts) != 1 || parts[0].StreamID != "sfu-screen-3" {
		t.Fatalf("expected sfu-screen-3 on receiver, got %+v", parts)
	}

	// 2. lab90001 stops sharing -> sibling 00025 immediately receives active=false, reason="peer_closed".
	if !srv.CloseScreenStream(sharer, "client-remove") {
		t.Fatal("CloseScreenStream failed")
	}
	_, statesAfterStop := sfuNotif.snapshotSFU()
	if len(statesAfterStop) != 1 || statesAfterStop[0].sessionID != receiver.ID ||
		statesAfterStop[0].streamID != "sfu-screen-3" || statesAfterStop[0].active || statesAfterStop[0].reason != "peer_closed" {
		t.Fatalf("expected sibling sfu-screen-3 paused on stop share, got %+v", statesAfterStop)
	}

	// 3. lab90001 re-shares -> sibling 00025 receives a re-INVITE carrying dead slot 3
	// plus new slot 4; gateway must reject dead slot 3 with port 0 (without emitting a
	// duplicate peer_closed event) and correlate new slot 4 as sfu-screen-4.
	if out := srv.OpenScreenStream(sharer); out.Status != screenStreamOK {
		t.Fatalf("sharer re-share failed: %+v", out)
	}
	_, statesBeforeReinvite := sfuNotif.snapshotSFU()
	if len(statesBeforeReinvite) != 1 {
		t.Fatalf("expected no immediate resume event before re-INVITE, got %+v", statesBeforeReinvite)
	}
	txRecvReshare := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-stale-b", sfuMultiOfferBody([]int{20010, 20012, 20016}, nil)), txRecvReshare)
	assertResponseCodes(t, txRecvReshare, []int{100, 200})

	reshareAnsLines := sdpMediaLines(txRecvReshare.responses[1].Body())
	if len(reshareAnsLines) != 5 || !strings.HasPrefix(reshareAnsLines[3], "m=video 0 ") || strings.HasPrefix(reshareAnsLines[4], "m=video 0 ") {
		t.Fatalf("expected dead slot 3 rejected (port 0) and slot 4 active in answer, got %q", reshareAnsLines)
	}
	recvParts := receiver.ListSFUParticipants()
	if len(recvParts) != 1 || recvParts[0].StreamID != "sfu-screen-4" || recvParts[0].Label != "lab90001" {
		t.Fatalf("expected receiver to correlate slot 4 as sfu-screen-4 with label lab90001, got %+v", recvParts)
	}
	_, statesAfterReinvite := sfuNotif.snapshotSFU()
	if len(statesAfterReinvite) != 1 {
		t.Fatalf("expected closing hidden dead slot 3 not to emit duplicate peer_closed state, got %+v", statesAfterReinvite)
	}

	if !srv.CloseScreenStream(sharer, "client-remove") {
		t.Fatal("CloseScreenStream after re-share failed")
	}
	_, statesAfterReshareStop := sfuNotif.snapshotSFU()
	if len(statesAfterReshareStop) != 2 || statesAfterReshareStop[1].sessionID != receiver.ID ||
		statesAfterReshareStop[1].streamID != "sfu-screen-4" || statesAfterReshareStop[1].active || statesAfterReshareStop[1].reason != "peer_closed" {
		t.Fatalf("expected sibling sfu-screen-4 paused on second stop share, got %+v", statesAfterReshareStop)
	}

	// 4. Now 00025 (receiver) shares screen -> lab90001 has stale sfuScreenSlot=3, sfuScreen==nil;
	// Asterisk sends slot 3 a=sendonly to lab90001 -> must accept on slot 3 and clear stale sfuScreenSlot!
	if out := srv.OpenScreenStream(receiver); out.Status != screenStreamOK {
		t.Fatalf("receiver OpenScreenStream failed: %+v", out)
	}
	txSharerRecv := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-stale-a", sfuMultiOfferBody([]int{20006, 20014}, nil)), txSharerRecv)
	assertResponseCodes(t, txSharerRecv, []int{100, 200})

	sharerParts := sharer.ListSFUParticipants()
	if len(sharerParts) != 1 || sharerParts[0].StreamID != "sfu-screen-3" || sharerParts[0].Label != "00025" {
		t.Fatalf("expected lab90001 to open sfu-screen-3 after stale slot cleared, got %+v", sharerParts)
	}
	if sharer.SFUScreenSlotIndex() != -1 {
		t.Fatalf("expected stale SFUScreenSlotIndex cleared to -1, got %d", sharer.SFUScreenSlotIndex())
	}
	ansLines := sdpMediaLines(txSharerRecv.responses[1].Body())
	if len(ansLines) != 4 || strings.HasPrefix(ansLines[3], "m=video 0 ") {
		t.Fatalf("expected active slot 3 in answer to lab90001, got %q", ansLines)
	}
}

func TestSFUSimultaneousScreenShareAppendsFreshSlotAfterDeclinedDownlink(t *testing.T) {
	srv, mgr, lab90001, _ := newSFUTestSessionAndServer(
		t, "outbound", "sip:lab90001@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-sim-a", true,
	)
	srv.rtpConfig.PortMin, srv.rtpConfig.PortMax = findFreeContiguousUDPBlock(t, 12)
	lab90001.SetSIPDialogState("l-local", "l-remote", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
	lab90001.SetSIPAuthContext("trunk", "", 262, "203.0.113.20", "lab90001", "pw", 5060)

	p00025, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("CreateSession 00025: %v", err)
	}
	t.Cleanup(func() { mgr.DeleteSession(p00025.ID) })
	initialOffer := []byte("v=0\r\no=- 200 200 IN IP4 127.0.0.1\r\ns=Asterisk\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
		"m=audio 20000 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\na=sendrecv\r\n" +
		"m=video 20002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42E01F;packetization-mode=1\r\na=sendrecv\r\n")
	p00025.SetCallInfo("outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-sim-b")
	p00025.SetState(session.StateActive)
	p00025.SetRTPConnection(nil, 12010)
	ans := srv.createSDPAnswerForInvite(12010, p00025, initialOffer)
	p00025.RememberSIPAnswer(ans)
	p00025.SeedInitialSIPMediaState(string(initialOffer))
	ans, _ = srv.answerSDPForInboundOffer(p00025, ans, initialOffer, false)
	p00025.RememberLastWireSIPAnswer(ans)
	p00025.SetSIPDialogState("r-local", "r-remote", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
	p00025.SetSIPAuthContext("trunk", "", 42, "203.0.113.20", "00025", "pw", 5060)

	sfuNotif := &sfuTestNotifier{
		auxPeerNotifier: auxPeerNotifier{canReceive: map[string]bool{lab90001.ID: true, p00025.ID: true}},
		canReceiveSFU:   map[string]bool{lab90001.ID: true, p00025.ID: true},
	}
	srv.midCallNotifier = sfuNotif

	var labOffers [][]string
	srv.inDialogInvite = func(req *sip.Request) (*sip.Response, error) {
		offerLines := sdpMediaLines(req.Body())
		if cid := req.CallID(); cid != nil && strings.Contains(cid.Value(), "sim-a") {
			labOffers = append(labOffers, offerLines)
		}
		sections := describeSDPMediaSections(req.Body())
		ansLines := []string{
			"v=0",
			"o=- 1 1 IN IP4 203.0.113.20",
			"s=Asterisk",
			"c=IN IP4 203.0.113.20",
			"t=0 0",
		}
		for i, line := range offerLines {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			if i == 0 {
				ansLines = append(ansLines, "m=audio 21000 "+fields[2]+" "+strings.Join(fields[3:], " "), "a=sendrecv", "a=rtpmap:111 opus/48000/2")
				continue
			}
			if fields[1] == "0" {
				ansLines = append(ansLines, line)
				continue
			}
			dir := "sendonly"
			if i >= 3 && i < len(sections) && sections[i].direction == "sendonly" {
				dir = "recvonly"
			}
			ansLines = append(ansLines,
				fmt.Sprintf("m=video %d %s %s", 21000+i*2, fields[2], strings.Join(fields[3:], " ")),
				"a="+dir,
				"a=rtpmap:102 H264/90000",
				"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
				"a=rtcp-mux",
			)
		}
		return sip.NewResponseFromRequest(req, 200, "OK", []byte(strings.Join(ansLines, "\r\n")+"\r\n")), nil
	}

	// Both enter SFU mode.
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-sim-a", sfuMultiOfferBody([]int{20006}, nil)), &midCallServerTxStub{})
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-sim-b", sfuMultiOfferBody([]int{20010}, nil)), &midCallServerTxStub{})

	// 1. 00025 shares -> stops -> shares again; lab90001 retires dead slot 3 (m=video 0) and receives 00025 on slot 4.
	if out := srv.OpenScreenStream(p00025); out.Status != screenStreamOK {
		t.Fatalf("00025 first share failed: %+v", out)
	}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-sim-a", sfuMultiOfferBody([]int{20006, 20008}, nil)), &midCallServerTxStub{})
	if !srv.CloseScreenStream(p00025, "client-remove") {
		t.Fatal("00025 CloseScreenStream failed")
	}
	if out := srv.OpenScreenStream(p00025); out.Status != screenStreamOK {
		t.Fatalf("00025 second share failed: %+v", out)
	}
	txLabSecond := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-sim-a", sfuMultiOfferBody([]int{20006, 20008, 20012}, nil)), txLabSecond)
	assertResponseCodes(t, txLabSecond, []int{100, 200})
	if parts := lab90001.ListSFUParticipants(); len(parts) != 1 || parts[0].SlotIndex != 4 || parts[0].StreamID != "sfu-screen-4" {
		t.Fatalf("expected lab90001 to have sfu-screen-4 after retiring slot 3, got %+v", parts)
	}

	// 2. While 00025 is still sharing, lab90001 starts simultaneous screen share:
	// must append fresh slot 5 instead of scavenging declined slot 3!
	if out := srv.OpenScreenStream(lab90001); out.Status != screenStreamOK {
		t.Fatalf("lab90001 simultaneous OpenScreenStream failed: %+v", out)
	}
	if lab90001.SFUScreenSlotIndex() != 5 {
		t.Fatalf("expected lab90001 SFUScreenSlotIndex=5 (fresh slot), got %d", lab90001.SFUScreenSlotIndex())
	}
	if len(labOffers) == 0 {
		t.Fatal("expected lab90001 to send mid-call offer")
	}
	lastLabOffer := labOffers[len(labOffers)-1]
	if len(lastLabOffer) != 6 || !strings.HasPrefix(lastLabOffer[3], "m=video 0 ") ||
		strings.HasPrefix(lastLabOffer[4], "m=video 0 ") || strings.HasPrefix(lastLabOffer[5], "m=video 0 ") {
		t.Fatalf("expected declined slot 3 at port 0, active slot 4, and new uplink slot 5, got %q", lastLabOffer)
	}
	if parts := lab90001.ListSFUParticipants(); len(parts) != 1 || parts[0].SlotIndex != 4 || parts[0].StreamID != "sfu-screen-4" || parts[0].Label != "00025" {
		t.Fatalf("expected 00025 downlink sfu-screen-4 preserved while lab90001 shares, got %+v", parts)
	}

	// 3. Asterisk fans out lab90001's screen to 00025 on slot 4 while 00025 keeps its own screen uplink on slot 3.
	offerTo00025 := strings.Join([]string{
		"v=0",
		"o=- 301 302 IN IP4 127.0.0.1",
		"s=Asterisk",
		"c=IN IP4 127.0.0.1",
		"t=0 0",
		"m=audio 20000 RTP/AVP 111",
		"a=rtpmap:111 opus/48000/2",
		"a=rtcp-mux",
		"a=sendrecv",
		"m=video 20002 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		"a=fmtp:96 profile-level-id=42E01F;packetization-mode=1",
		"a=rtcp-mux",
		"a=sendrecv",
		"m=video 20010 RTP/AVPF 99",
		"a=rtpmap:99 H264/90000",
		"a=fmtp:99 profile-level-id=42E01F;packetization-mode=1",
		"a=rtcp-mux",
		"a=sendonly",
		"m=video 20014 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		"a=fmtp:96 profile-level-id=42E01F;packetization-mode=1",
		"a=rtcp-mux",
		"a=recvonly",
		"a=content:slides",
		"m=video 20016 RTP/AVPF 99",
		"a=rtpmap:99 H264/90000",
		"a=fmtp:99 profile-level-id=42E01F;packetization-mode=1",
		"a=rtcp-mux",
		"a=sendonly",
		"",
	}, "\r\n")
	tx00025Fanout := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-sim-b", offerTo00025), tx00025Fanout)
	assertResponseCodes(t, tx00025Fanout, []int{100, 200})

	if p00025.SFUScreenUplink() == nil {
		t.Fatal("expected 00025 own screen uplink preserved during simultaneous share")
	}
	if parts := p00025.ListSFUParticipants(); len(parts) != 1 || parts[0].StreamID != "sfu-screen-4" || parts[0].Label != "lab90001" {
		t.Fatalf("expected 00025 to receive lab90001 on sfu-screen-4, got %+v", parts)
	}

	// 4. Stopping lab90001 pauses only lab90001's downlink on 00025; 00025 keeps sharing and lab90001 still receives 00025.
	if !srv.CloseScreenStream(lab90001, "client-remove") {
		t.Fatal("lab90001 CloseScreenStream failed")
	}
	if p00025.SFUScreenUplink() == nil {
		t.Fatal("00025 uplink must stay open when lab90001 stops sharing")
	}
	_, states := sfuNotif.snapshotSFU()
	lastState := states[len(states)-1]
	if lastState.sessionID != p00025.ID || lastState.streamID != "sfu-screen-4" || lastState.active || lastState.reason != "peer_closed" {
		t.Fatalf("expected sfu-screen-4 paused on 00025, got %+v", lastState)
	}
	if parts := lab90001.ListSFUParticipants(); len(parts) != 1 || parts[0].Hidden {
		t.Fatalf("expected 00025 sfu-screen-4 to remain active and visible on lab90001, got %+v", parts)
	}
}

func TestSFUScreenDownlinkKeyframeRelayTriggersSharerPLI(t *testing.T) {
	srv, mgr, sharer, _ := newSFUTestSessionAndServer(
		t, "outbound", "sip:lab90001@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-relay-a", true,
	)
	sharer.SetSIPDialogState("s-local", "s-remote", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
	sharer.SetSIPAuthContext("trunk", "", 262, "203.0.113.20", "lab90001", "pw", 5060)

	receiver, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("CreateSession receiver: %v", err)
	}
	t.Cleanup(func() { mgr.DeleteSession(receiver.ID) })
	initialOffer := []byte("v=0\r\no=- 200 200 IN IP4 127.0.0.1\r\ns=Asterisk\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
		"m=audio 20000 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\na=sendrecv\r\n" +
		"m=video 20002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42E01F;packetization-mode=1\r\na=sendrecv\r\n")
	receiver.SetCallInfo("outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-relay-b")
	receiver.SetState(session.StateActive)
	receiver.SetRTPConnection(nil, 12010)
	ans := srv.createSDPAnswerForInvite(12010, receiver, initialOffer)
	receiver.RememberSIPAnswer(ans)
	receiver.SeedInitialSIPMediaState(string(initialOffer))
	ans, _ = srv.answerSDPForInboundOffer(receiver, ans, initialOffer, false)
	receiver.RememberLastWireSIPAnswer(ans)
	receiver.SetSIPDialogState("r-local", "r-remote", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
	receiver.SetSIPAuthContext("trunk", "", 42, "203.0.113.20", "00025", "pw", 5060)

	sfuNotif := &sfuTestNotifier{
		auxPeerNotifier: auxPeerNotifier{canReceive: map[string]bool{sharer.ID: true, receiver.ID: true}},
		canReceiveSFU:   map[string]bool{sharer.ID: true, receiver.ID: true},
	}
	srv.midCallNotifier = sfuNotif

	srv.inDialogInvite = func(req *sip.Request) (*sip.Response, error) {
		offerLines := sdpMediaLines(req.Body())
		ansLines := []string{
			"v=0",
			"o=- 1 1 IN IP4 203.0.113.20",
			"s=Asterisk",
			"c=IN IP4 203.0.113.20",
			"t=0 0",
		}
		for i, line := range offerLines {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			if i == 0 {
				ansLines = append(ansLines, "m=audio 21000 "+fields[2]+" "+strings.Join(fields[3:], " "), "a=sendrecv", "a=rtpmap:111 opus/48000/2")
				continue
			}
			dir := "sendonly"
			if i >= 3 {
				dir = "recvonly"
			}
			ansLines = append(ansLines,
				fmt.Sprintf("m=video %d %s %s", 21000+i*2, fields[2], strings.Join(fields[3:], " ")),
				"a="+dir,
				"a=rtpmap:102 H264/90000",
				"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
				"a=rtcp-mux",
			)
		}
		return sip.NewResponseFromRequest(req, 200, "OK", []byte(strings.Join(ansLines, "\r\n")+"\r\n")), nil
	}

	srv.handleINVITE(newMidCallInviteRequest("call-sfu-relay-a", sfuMultiOfferBody([]int{20006}, nil)), &midCallServerTxStub{})
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-relay-b", sfuMultiOfferBody([]int{20010}, nil)), &midCallServerTxStub{})

	if out := srv.OpenScreenStream(sharer); out.Status != screenStreamOK {
		t.Fatalf("sharer OpenScreenStream failed: %+v", out)
	}
	var pliCount int
	var pliSSRC uint32
	sharer.SFUScreenUplink().BindUplinkTrack(0x55667788, func(pkts []rtcp.Packet) error {
		for _, pkt := range pkts {
			if p, ok := pkt.(*rtcp.PictureLossIndication); ok {
				pliCount++
				pliSSRC = p.MediaSSRC
			}
		}
		return nil
	})

	txRecv := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-relay-b", sfuMultiOfferBody([]int{20010, 20012}, nil)), txRecv)
	assertResponseCodes(t, txRecv, []int{100, 200})

	parts := receiver.ListSFUParticipants()
	if len(parts) != 1 || parts[0].Aux == nil {
		t.Fatalf("expected correlated sfu-screen participant on receiver, got %+v", parts)
	}
	parts[0].Aux.RequestKeyframeFromSIP("track-attached")

	if pliCount == 0 || pliSSRC != 0x55667788 {
		t.Fatalf("expected keyframe relay to send PLI to sharer ssrc=0x55667788, count=%d ssrc=0x%x", pliCount, pliSSRC)
	}
	if stats := sharer.SFUScreenUplink().Stats(); stats.BrowserPLISent == 0 {
		t.Fatalf("expected BrowserPLISent incremented on sharer uplink, got %+v", stats)
	}
}

func TestSFUScreenKeyframeRelayBypassesRecentUplinkThrottle(t *testing.T) {
	srv, mgr, sharer, _ := newSFUTestSessionAndServer(
		t, "outbound", "sip:lab90001@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-relay-throttle-a", true,
	)
	sharer.SetSIPDialogState("s-local", "s-remote", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
	sharer.SetSIPAuthContext("trunk", "", 262, "203.0.113.20", "lab90001", "pw", 5060)

	receiver, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("CreateSession receiver: %v", err)
	}
	t.Cleanup(func() { mgr.DeleteSession(receiver.ID) })
	initialOffer := []byte("v=0\r\no=- 200 200 IN IP4 127.0.0.1\r\ns=Asterisk\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
		"m=audio 20000 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\na=sendrecv\r\n" +
		"m=video 20002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42E01F;packetization-mode=1\r\na=sendrecv\r\n")
	receiver.SetCallInfo("outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-relay-throttle-b")
	receiver.SetState(session.StateActive)
	receiver.SetRTPConnection(nil, 12010)
	ans := srv.createSDPAnswerForInvite(12010, receiver, initialOffer)
	receiver.RememberSIPAnswer(ans)
	receiver.SeedInitialSIPMediaState(string(initialOffer))
	ans, _ = srv.answerSDPForInboundOffer(receiver, ans, initialOffer, false)
	receiver.RememberLastWireSIPAnswer(ans)
	receiver.SetSIPDialogState("r-local", "r-remote", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
	receiver.SetSIPAuthContext("trunk", "", 42, "203.0.113.20", "00025", "pw", 5060)

	sfuNotif := &sfuTestNotifier{
		auxPeerNotifier: auxPeerNotifier{canReceive: map[string]bool{sharer.ID: true, receiver.ID: true}},
		canReceiveSFU:   map[string]bool{sharer.ID: true, receiver.ID: true},
	}
	srv.midCallNotifier = sfuNotif

	srv.inDialogInvite = func(req *sip.Request) (*sip.Response, error) {
		offerLines := sdpMediaLines(req.Body())
		ansLines := []string{
			"v=0",
			"o=- 1 1 IN IP4 203.0.113.20",
			"s=Asterisk",
			"c=IN IP4 203.0.113.20",
			"t=0 0",
		}
		for i, line := range offerLines {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			if i == 0 {
				ansLines = append(ansLines, "m=audio 21000 "+fields[2]+" "+strings.Join(fields[3:], " "), "a=sendrecv", "a=rtpmap:111 opus/48000/2")
				continue
			}
			dir := "sendonly"
			if i >= 3 {
				dir = "recvonly"
			}
			ansLines = append(ansLines,
				fmt.Sprintf("m=video %d %s %s", 21000+i*2, fields[2], strings.Join(fields[3:], " ")),
				"a="+dir,
				"a=rtpmap:102 H264/90000",
				"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
				"a=rtcp-mux",
			)
		}
		return sip.NewResponseFromRequest(req, 200, "OK", []byte(strings.Join(ansLines, "\r\n")+"\r\n")), nil
	}

	srv.handleINVITE(newMidCallInviteRequest("call-sfu-relay-throttle-a", sfuMultiOfferBody([]int{20006}, nil)), &midCallServerTxStub{})
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-relay-throttle-b", sfuMultiOfferBody([]int{20010}, nil)), &midCallServerTxStub{})

	if out := srv.OpenScreenStream(sharer); out.Status != screenStreamOK {
		t.Fatalf("sharer OpenScreenStream failed: %+v", out)
	}
	var pliCount int
	sharer.SFUScreenUplink().BindUplinkTrack(0x55667788, func(pkts []rtcp.Packet) error {
		for _, pkt := range pkts {
			if _, ok := pkt.(*rtcp.PictureLossIndication); ok {
				pliCount++
			}
		}
		return nil
	})
	if !sharer.SFUScreenUplink().RequestKeyframeFromBrowser("uplink-track-routed") {
		t.Fatal("expected initial uplink PLI to succeed")
	}
	if pliCount != 1 {
		t.Fatalf("pliCount = %d after uplink-track-routed, want 1", pliCount)
	}

	txRecv := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-relay-throttle-b", sfuMultiOfferBody([]int{20010, 20012}, nil)), txRecv)
	assertResponseCodes(t, txRecv, []int{100, 200})

	parts := receiver.ListSFUParticipants()
	if len(parts) != 1 || parts[0].Aux == nil {
		t.Fatalf("expected correlated sfu-screen participant on receiver, got %+v", parts)
	}
	parts[0].Aux.RequestKeyframeFromSIP("track-attached")

	if pliCount != 2 {
		t.Fatalf("pliCount = %d after relay (<1s throttle bypass), want 2", pliCount)
	}
	if stats := sharer.SFUScreenUplink().Stats(); stats.BrowserPLISent != 2 {
		t.Fatalf("BrowserPLISent = %d, want 2", stats.BrowserPLISent)
	}
}

func TestSFULateJoinerCorrelatesActiveScreenAfterWindow(t *testing.T) {
	srv, mgr, sharer, _ := newSFUTestSessionAndServer(
		t, "outbound", "sip:00025@203.0.113.20", "sip:8888@203.0.113.20", "call-sfu-late-sharer", true,
	)
	srv.rtpConfig.PortMin, srv.rtpConfig.PortMax = findFreeContiguousUDPBlock(t, 12)
	sharer.SetSIPDialogState("s-local", "s-remote", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
	sharer.SetSIPAuthContext("trunk", "", 42, "203.0.113.20", "00025", "pw", 5060)

	sfuNotif := &sfuTestNotifier{
		auxPeerNotifier: auxPeerNotifier{canReceive: map[string]bool{sharer.ID: true}},
		canReceiveSFU:   map[string]bool{sharer.ID: true},
	}
	srv.midCallNotifier = sfuNotif
	srv.inDialogInvite = func(req *sip.Request) (*sip.Response, error) {
		offerLines := sdpMediaLines(req.Body())
		ansLines := []string{
			"v=0",
			"o=- 1 1 IN IP4 203.0.113.20",
			"s=Asterisk",
			"c=IN IP4 203.0.113.20",
			"t=0 0",
		}
		for i, line := range offerLines {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			if i == 0 {
				ansLines = append(ansLines, "m=audio 21000 "+fields[2]+" "+strings.Join(fields[3:], " "), "a=sendrecv", "a=rtpmap:111 opus/48000/2")
				continue
			}
			dir := "sendonly"
			if i >= 3 {
				dir = "recvonly"
			}
			ansLines = append(ansLines,
				fmt.Sprintf("m=video %d %s %s", 21000+i*2, fields[2], strings.Join(fields[3:], " ")),
				"a="+dir,
				"a=rtpmap:102 H264/90000",
				"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
				"a=rtcp-mux",
			)
		}
		return sip.NewResponseFromRequest(req, 200, "OK", []byte(strings.Join(ansLines, "\r\n")+"\r\n")), nil
	}

	// 1. PC (00025) enters room 8888 and starts sharing screen, then >10s elapses.
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-late-sharer", sfuMultiOfferBody([]int{20006}, nil)), &midCallServerTxStub{})
	if out := srv.OpenScreenStream(sharer); out.Status != screenStreamOK {
		t.Fatalf("sharer OpenScreenStream failed: %+v", out)
	}
	sharer.SetSFUScreenOpenedAt(time.Now().Add(-60 * time.Second))

	createJoiner := func(user, callID string) *session.Session {
		sess, err := mgr.CreateSession(config.TURNConfig{})
		if err != nil {
			t.Fatalf("CreateSession %s: %v", user, err)
		}
		t.Cleanup(func() { mgr.DeleteSession(sess.ID) })
		initialOffer := []byte("v=0\r\no=- 200 200 IN IP4 127.0.0.1\r\ns=Asterisk\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
			"m=audio 20000 RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\na=sendrecv\r\n" +
			"m=video 20002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42E01F;packetization-mode=1\r\na=sendrecv\r\n")
		sess.SetCallInfo("outbound", "sip:"+user+"@203.0.113.20", "sip:8888@203.0.113.20", callID)
		sess.SetState(session.StateActive)
		sess.SetRTPConnection(nil, 12010)
		ans := srv.createSDPAnswerForInvite(12010, sess, initialOffer)
		sess.RememberSIPAnswer(ans)
		sess.SeedInitialSIPMediaState(string(initialOffer))
		ans, _ = srv.answerSDPForInboundOffer(sess, ans, initialOffer, false)
		sess.RememberLastWireSIPAnswer(ans)
		sess.SetSIPDialogState(user+"-l", user+"-r", "<sip:8888@203.0.113.20>", "203.0.113.20", 5060, 1, nil)
		sess.SetSIPAuthContext("trunk", "", 100, "203.0.113.20", user, "pw", 5060)
		sfuNotif.canReceive[sess.ID] = true
		sfuNotif.canReceiveSFU[sess.ID] = true
		return sess
	}

	// 2. Mobile (lab90001) rejoins room 8888 fresh 60s after PC started sharing:
	// Asterisk sends slot 2 (PC camera) + slot 3 (PC active screen) in one re-INVITE.
	rejoiner := createJoiner("lab90001", "call-sfu-late-rejoiner")
	txRejoin := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-late-rejoiner", sfuMultiOfferBody([]int{20010, 20012}, nil)), txRejoin)
	assertResponseCodes(t, txRejoin, []int{100, 200})

	parts := rejoiner.ListSFUParticipants()
	if len(parts) != 1 || parts[0].StreamID != "sfu-screen-3" || parts[0].Label != "00025" {
		t.Fatalf("expected late rejoiner slot 3 correlated as sfu-screen-3 (00025), got %+v", parts)
	}

	// 3. A 3rd participant (lab90002) joins when BOTH 00025 (cam + screen) and lab90001 (cam) are in room:
	// Asterisk sends slot 2 (cam 1) + slot 3 (cam 2) + slot 4 (00025 screen).
	// Slot 3 must remain a normal camera (sfu-3) and slot 4 must correlate as sfu-screen-4 (00025).
	third := createJoiner("lab90002", "call-sfu-late-third")
	txThird := &midCallServerTxStub{}
	srv.handleINVITE(newMidCallInviteRequest("call-sfu-late-third", sfuMultiOfferBody([]int{20020, 20022, 20024}, nil)), txThird)
	assertResponseCodes(t, txThird, []int{100, 200})

	thirdParts := third.ListSFUParticipants()
	if len(thirdParts) != 2 || thirdParts[0].StreamID != "sfu-3" || thirdParts[1].StreamID != "sfu-screen-4" || thirdParts[1].Label != "00025" {
		t.Fatalf("expected 3rd joiner slot 3=sfu-3 and slot 4=sfu-screen-4 (00025), got %+v", thirdParts)
	}
	if _, err := rejoiner.OpenSFUScreenUplink(nil, nil, 0, 0); err != nil {
		t.Fatal(err)
	}
	viewer := createJoiner("viewer", "call-sfu-two-sharers")
	for _, tt := range []struct{ label, wantID string }{
		{"", ""}, {"lab90001", rejoiner.ID}, {"00025", sharer.ID},
	} {
		id, _, screen := srv.matchActiveSFUScreenSharer(viewer, tt.label)
		if !screen || id != tt.wantID {
			t.Fatalf("label %q: got owner %q, screen %v; want %q", tt.label, id, screen, tt.wantID)
		}
	}

}
