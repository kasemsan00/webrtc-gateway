package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestFastDialNegotiation(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		srv := newAgentTestServer(t, &agentTrunkManagerStub{})
		c := newAgentWSClient()
		srv.handleWSAgentRegister(c, WSMessage{Type: "agent_register", SIPDomain: "sip.example.com", SIPUsername: "101", SIPPassword: "fixture", FastDialV1: enabled})
		msgs := readAgentWSMessages(t, c)
		if len(msgs) != 1 || msgs[0].FastDialV1 != enabled {
			t.Fatal("registration mismatch")
		}
		req := WSMessage{Type: "offer", Destination: "202", FastDialV1: true}
		if srv.fastOffer(c, req) != enabled {
			t.Fatal("unexpected negotiation")
		}
		req.SessionID = "incoming"
		if srv.fastOffer(c, req) {
			t.Fatal("incoming negotiated fast path")
		}
		req.SessionID = ""
		req.FastDialV1 = false
		if srv.fastOffer(c, req) {
			t.Fatal("legacy offer changed")
		}
		if !enabled {
			raw, _ := json.Marshal(msgs[0])
			if strings.Contains(string(raw), "fastDialV1") {
				t.Fatal("legacy reply changed")
			}
		}
	}
}

func TestDeviceScreenRecoveryNegotiation(t *testing.T) {
	for _, multi := range []bool{false, true} {
		for _, enabled := range []bool{false, true} {
			srv := newAgentDeviceTestServer(t, &agentTrunkManagerStub{})
			c := newAgentDeviceWSClient()
			srv.handleWSDeviceRegister(c, WSMessage{Type: "device_register", SIPDomain: "sip.example.com", SIPUsername: "101", SIPPassword: "fixture", MultiVideo: multi, ScreenRecoveryV1: enabled})
			msgs := readAgentWSMessages(t, c)
			want := enabled && multi
			if len(msgs) != 1 || msgs[0].ScreenRecoveryV1 != want || c.screenRecoveryV1 != want {
				t.Fatal("screen capability mismatch")
			}
			raw, _ := json.Marshal(msgs[0])
			if !want && strings.Contains(string(raw), "screenRecoveryV1") {
				t.Fatal("legacy reply changed")
			}
			if ok, _ := srv.allowAgentDeviceWSMessage(c, WSMessage{Type: "request_keyframe", SessionID: "other", Role: "screen"}); ok {
				t.Fatal("cross-session recovery")
			}
		}
	}
}

func TestDeviceFastDialNegotiation(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		srv := newAgentDeviceTestServer(t, &agentTrunkManagerStub{})
		c := newAgentDeviceWSClient()
		srv.handleWSDeviceRegister(c, WSMessage{Type: "device_register", SIPDomain: "sip.example.com", SIPUsername: "101", SIPPassword: "fixture", FastDialV1: enabled})
		msgs := readAgentWSMessages(t, c)
		if len(msgs) != 1 || msgs[0].FastDialV1 != enabled {
			t.Fatal("registration mismatch")
		}
		req := WSMessage{Type: "offer", Destination: "202", FastDialV1: true}
		if srv.fastOffer(c, req) != enabled {
			t.Fatal("unexpected negotiation")
		}
		req.SessionID = "incoming"
		if srv.fastOffer(c, req) {
			t.Fatal("incoming negotiated fast path")
		}
		req.SessionID = ""
		req.FastDialV1 = false
		if srv.fastOffer(c, req) {
			t.Fatal("legacy offer changed")
		}
		if !enabled {
			raw, _ := json.Marshal(msgs[0])
			if strings.Contains(string(raw), "fastDialV1") {
				t.Fatal("legacy reply changed")
			}
		}
	}
}

func TestFastDialTrickleAndConfirmation(t *testing.T) {
	t.Run("agent", func(t *testing.T) { checkFastDialTrickle(t, false) })
	t.Run("device", func(t *testing.T) { checkFastDialTrickle(t, true) })
}

func checkFastDialTrickle(t *testing.T, device bool) {
	var srv *Server
	var c *WSClient
	reg := WSMessage{SIPDomain: "sip.example.com", SIPUsername: "101", SIPPassword: "fixture", FastDialV1: true}
	if device {
		srv = newAgentDeviceTestServer(t, &agentTrunkManagerStub{})
		c = newAgentDeviceWSClient()
		reg.Type = "device_register"
	} else {
		srv = newAgentTestServer(t, &agentTrunkManagerStub{})
		c = newAgentWSClient()
		reg.Type = "agent_register"
	}
	c.send = make(chan []byte, 128)
	if device {
		srv.handleWSDeviceRegister(c, reg)
	} else {
		srv.handleWSAgentRegister(c, reg)
	}
	readAgentWSMessages(t, c)
	pc := newLoopbackBrowserPeerConnection(t)
	defer pc.Close()
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	srv.handleWSoffer(c, WSMessage{Type: "offer", SDP: offer.SDP, FastDialV1: true, Destination: "202"})
	defer srv.sessionMgr.DeleteSession(c.sessionID)
	read := func() WSMessage {
		var m WSMessage
		select {
		case raw := <-c.send:
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no answer or trickle candidate")
		}
		return m
	}
	answer := read()
	if answer.Type != "answer" || !answer.FastDialV1 || answer.SessionID == "" || strings.Contains(answer.SDP, "a=candidate:") {
		t.Fatalf("expected immediate SDP answer, got %s %s", answer.Type, answer.Error)
	}
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.SDP}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		t.Fatal("local gathering")
	}
	for _, line := range strings.Split(pc.LocalDescription().SDP, "\r\n") {
		if strings.HasPrefix(line, "a=candidate:") {
			raw, _ := json.Marshal(webrtc.ICECandidateInit{Candidate: line[2:]})
			srv.handleWSIce(c, WSMessage{Type: "ice", SessionID: answer.SessionID, Candidate: raw})
		}
	}
	m := read()
	if m.Type != "ice" || m.SessionID != answer.SessionID {
		t.Fatalf("expected session ice got %s", m.Type)
	}
	var ice webrtc.ICECandidateInit
	if err = json.Unmarshal(m.Candidate, &ice); err != nil {
		t.Fatal(err)
	}
	if err = pc.AddICECandidate(ice); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for pc.ConnectionState() != webrtc.PeerConnectionStateConnected && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if pc.ConnectionState() != webrtc.PeerConnectionStateConnected {
		t.Fatal(pc.ConnectionState())
	}
	sess, ok := srv.sessionMgr.GetSession(answer.SessionID)
	if !ok || sess.ConfirmDial("303") || !sess.ConfirmDial("202") || sess.ConfirmDial("202") {
		t.Fatal("dial intent must match once")
	}
}
