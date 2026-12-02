package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/session"
)

func newTestWebRTCAPI(t *testing.T) *webrtc.API {
	t.Helper()
	me := &webrtc.MediaEngine{}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2},
		PayloadType:        111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatalf("register opus: %v", err)
	}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		},
		PayloadType: 96,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		t.Fatalf("register h264: %v", err)
	}
	return webrtc.NewAPI(webrtc.WithMediaEngine(me))
}

func setupGatewayAndClientPCForSFU(t *testing.T, sess *session.Session) *webrtc.PeerConnection {
	t.Helper()
	api := newTestWebRTCAPI(t)
	gwPC, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("gateway NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { gwPC.Close() })

	audioTrack, _ := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "pion")
	videoTrack, _ := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "video", "pion")
	if _, err := gwPC.AddTrack(audioTrack); err != nil {
		t.Fatalf("add audio track: %v", err)
	}
	if _, err := gwPC.AddTrack(videoTrack); err != nil {
		t.Fatalf("add video track: %v", err)
	}
	sess.PeerConnection = gwPC
	sess.AudioTrack = audioTrack
	sess.VideoTrack = videoTrack
	sess.SetSIPVideoPacketizationMode(1)

	clientPC, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("client NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { clientPC.Close() })

	if _, err := clientPC.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv}); err != nil {
		t.Fatalf("add audio: %v", err)
	}
	if _, err := clientPC.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv}); err != nil {
		t.Fatalf("add video: %v", err)
	}
	initialOffer, err := clientPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer initial: %v", err)
	}
	if err := clientPC.SetLocalDescription(initialOffer); err != nil {
		t.Fatalf("client SetLocalDescription initial: %v", err)
	}
	initialAnswerSDP, err := sess.AnswerClientOfferInPlace(initialOffer.SDP)
	if err != nil {
		t.Fatalf("AnswerClientOfferInPlace initial: %v", err)
	}
	if err := clientPC.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: initialAnswerSDP}); err != nil {
		t.Fatalf("client SetRemoteDescription initial: %v", err)
	}
	return clientPC
}

func clientOfferAddingRecvOnlyVideo(t *testing.T, clientPC *webrtc.PeerConnection) string {
	t.Helper()
	if _, err := clientPC.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatalf("add extra recvonly video: %v", err)
	}
	offer, err := clientPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	if err := clientPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("client SetLocalDescription: %v", err)
	}
	return offer.SDP
}

func TestCanReceiveSFUVideoRequiresMultiAndSFUOptIn(t *testing.T) {
	rig := newStreamTestRig(t)
	if rig.srv.CanReceiveSFUVideo(rig.sess.ID) {
		t.Fatal("default test rig without sfuVideo must not opt in to SFU extra streams")
	}

	rig.client.sfuVideo = true
	if !rig.srv.CanReceiveSFUVideo(rig.sess.ID) {
		t.Fatal("client with multiVideo+sfuVideo must opt in to SFU extra streams")
	}

	rig.client.multiVideo = false
	if rig.srv.CanReceiveSFUVideo(rig.sess.ID) {
		t.Fatal("multiVideo=false must disallow SFU extra streams")
	}

	rig.client.multiVideo = true
	rig.client.publicOnly = true
	if rig.srv.CanReceiveSFUVideo(rig.sess.ID) {
		t.Fatal("publicOnly client must not opt in to SFU extra streams")
	}
}

func TestWSClientStateAndRegisterSetSFUVideo(t *testing.T) {
	rig := newStreamTestRig(t)
	rig.client.multiVideo = false
	rig.client.sfuVideo = false

	// sfuVideo without multiVideo does not enable sfuVideo.
	rig.srv.handleWSClientState(rig.client, WSMessage{Type: "client_state", SFUVideo: true})
	if rig.client.sfuVideo {
		t.Fatal("sfuVideo must remain false when multiVideo is false")
	}

	rig.srv.handleWSClientState(rig.client, WSMessage{Type: "client_state", MultiVideo: true, SFUVideo: true})
	if !rig.client.multiVideo || !rig.client.sfuVideo {
		t.Fatalf("expected multiVideo=true sfuVideo=true, got multi=%v sfu=%v", rig.client.multiVideo, rig.client.sfuVideo)
	}
}

func TestSFUParticipantOfferedSequentialRenegotiationAndRejoinReuse(t *testing.T) {
	rig := newStreamTestRig(t)
	rig.client.multiVideo = true
	rig.client.sfuVideo = true
	clientPC := setupGatewayAndClientPCForSFU(t, rig.sess)

	if _, err := rig.sess.OpenSFUParticipant(3, "sfu-3", "lab90001", nil, nil, 12010, 12011); err != nil {
		t.Fatalf("OpenSFUParticipant slot 3: %v", err)
	}
	if _, err := rig.sess.OpenSFUParticipant(4, "sfu-4", "lab90002", nil, nil, 12014, 12015); err != nil {
		t.Fatalf("OpenSFUParticipant slot 4: %v", err)
	}

	rig.srv.NotifySFUParticipantOffered(rig.sess.ID, "sfu-3", "lab90001")
	rig.srv.NotifySFUParticipantOffered(rig.sess.ID, "sfu-4", "lab90002")

	// First renegotiation request arrives (either sfu-3 or sfu-4 first, queued sequentially).
	reneg1 := readWSTestMessage(t, rig.client)
	if reneg1.Type != "renegotiate" || reneg1.Reason != "stream_added" || reneg1.Role != "participant" ||
		!reneg1.RequiresAnswer || (reneg1.StreamID != "sfu-3" && reneg1.StreamID != "sfu-4") {
		t.Fatalf("unexpected first SFU renegotiate: %+v", reneg1)
	}

	offer1 := clientOfferAddingRecvOnlyVideo(t, clientPC)
	rig.srv.handleWSMessage(rig.client, []byte(`{"type":"renegotiate_answer","sessionId":"`+rig.sess.ID+
		`","renegotiationId":"`+reneg1.RenegotiationID+`","status":"ok","sdp":`+jsonQuote(offer1)+`}`))

	res1 := readWSTestMessage(t, rig.client)
	if res1.Type != "renegotiate_result" || res1.Status != "ok" || res1.RenegotiationID != reneg1.RenegotiationID {
		t.Fatalf("unexpected first SFU renegotiate_result: %+v", res1)
	}
	if err := clientPC.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: res1.SDP}); err != nil {
		t.Fatalf("client SetRemoteDescription res1: %v", err)
	}
	state1 := readWSTestMessage(t, rig.client)
	if state1.Type != "stream_state" || state1.Role != "participant" || state1.StreamID != reneg1.StreamID ||
		state1.Active == nil || !*state1.Active {
		t.Fatalf("unexpected first SFU stream_state: %+v", state1)
	}

	// Second participant wakes up and negotiates sequentially!
	reneg2 := readWSTestMessage(t, rig.client)
	if reneg2.Type != "renegotiate" || reneg2.Reason != "stream_added" || reneg2.Role != "participant" ||
		reneg2.StreamID == reneg1.StreamID {
		t.Fatalf("unexpected second SFU renegotiate: %+v", reneg2)
	}
	offer2 := clientOfferAddingRecvOnlyVideo(t, clientPC)
	rig.srv.handleWSMessage(rig.client, []byte(`{"type":"renegotiate_answer","sessionId":"`+rig.sess.ID+
		`","renegotiationId":"`+reneg2.RenegotiationID+`","status":"ok","sdp":`+jsonQuote(offer2)+`}`))

	res2 := readWSTestMessage(t, rig.client)
	if res2.Type != "renegotiate_result" || res2.Status != "ok" || res2.RenegotiationID != reneg2.RenegotiationID {
		t.Fatalf("unexpected second SFU renegotiate_result: %+v", res2)
	}
	if err := clientPC.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: res2.SDP}); err != nil {
		t.Fatalf("client SetRemoteDescription res2: %v", err)
	}
	state2 := readWSTestMessage(t, rig.client)
	if state2.Type != "stream_state" || state2.Role != "participant" || state2.StreamID != reneg2.StreamID ||
		state2.Active == nil || !*state2.Active {
		t.Fatalf("unexpected second SFU stream_state: %+v", state2)
	}

	// Leave & rejoin on sfu-3 reuses the existing transceiver without a second WebRTC renegotiation.
	if !rig.sess.HasNegotiatedSFUDownlink("sfu-3") {
		t.Fatal("expected sfu-3 to have negotiated WebRTC downlink")
	}
	if _, _, closed := rig.sess.CloseSFUParticipant(3, "peer-closed"); !closed {
		t.Fatal("expected CloseSFUParticipant(3) to close")
	}
	if _, err := rig.sess.OpenSFUParticipant(3, "sfu-3", "lab90003", nil, nil, 12018, 12019); err != nil {
		t.Fatalf("reopen slot 3: %v", err)
	}
	rig.srv.NotifySFUParticipantOffered(rig.sess.ID, "sfu-3", "lab90003")

	rejoinState := readWSTestMessage(t, rig.client)
	if rejoinState.Type != "stream_state" || rejoinState.Role != "participant" ||
		rejoinState.StreamID != "sfu-3" || rejoinState.Label != "lab90003" ||
		rejoinState.Active == nil || !*rejoinState.Active {
		t.Fatalf("expected immediate stream_state on rejoin reuse, got %+v", rejoinState)
	}
	time.Sleep(20 * time.Millisecond)
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
