package session

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestIsVP8Keyframe(t *testing.T) {
	tests := []struct {
		name    string
		payload []byte
		want    bool
	}{
		{
			name:    "basic keyframe S=1 PID=0 P=0",
			payload: []byte{0x10, 0x00, 0x01, 0x02},
			want:    true,
		},
		{
			name:    "basic interframe S=1 PID=0 P=1",
			payload: []byte{0x10, 0x01, 0x01, 0x02},
			want:    false,
		},
		{
			name:    "continuation packet S=0",
			payload: []byte{0x00, 0x00, 0x01},
			want:    false,
		},
		{
			name:    "non-zero partition PID=1",
			payload: []byte{0x11, 0x00, 0x01},
			want:    false,
		},
		{
			name:    "extended 7-bit PictureID keyframe",
			payload: []byte{0x90, 0x80, 0x2A, 0x10},
			want:    true,
		},
		{
			name:    "extended 15-bit PictureID + TL0PICIDX + TID/KEYIDX keyframe",
			payload: []byte{0x90, 0xF0, 0x80, 0x01, 0x55, 0x40, 0x00},
			want:    true,
		},
		{
			name:    "extended 15-bit PictureID + TL0PICIDX + TID/KEYIDX interframe",
			payload: []byte{0x90, 0xF0, 0x80, 0x01, 0x55, 0x40, 0x01},
			want:    false,
		},
		{
			name:    "truncated payload",
			payload: []byte{0x90, 0x80},
			want:    false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsVP8Keyframe(tc.payload); got != tc.want {
				t.Fatalf("IsVP8Keyframe(%x) = %v, want %v", tc.payload, got, tc.want)
			}
		})
	}
}

func TestIsVP9Keyframe(t *testing.T) {
	tests := []struct {
		name    string
		payload []byte
		want    bool
	}{
		{name: "keyframe start P=0 B=1", payload: []byte{0x08, 0x00}, want: true},
		{name: "keyframe start with I=1 V=1 P=0 B=1", payload: []byte{0x8A, 0x01}, want: true},
		{name: "keyframe continuation P=0 B=0", payload: []byte{0x00, 0x00}, want: false},
		{name: "interframe start P=1 B=1", payload: []byte{0x48, 0x00}, want: false},
		{name: "empty payload", payload: nil, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsVP9Keyframe(tc.payload); got != tc.want {
				t.Fatalf("IsVP9Keyframe(%x) = %v, want %v", tc.payload, got, tc.want)
			}
		})
	}
}

func TestPreferWebRTCVideoCodecNegotiatesVP8AndVP9WithRTX(t *testing.T) {
	cases := []struct {
		name      string
		offerer   []webrtc.RTPCodecParameters
		wantCodec string
		wantMime  string
		wantFmtp  string
	}{
		{
			name: "VP8 preferred over H264",
			offerer: []webrtc.RTPCodecParameters{
				vp8CodecParameters(96, videoRTCPFeedback(true)),
				videoRTXCodecParameters(97, 96),
				h264CodecParameters(102, h264ConstrainedBaselineProfile, 1, videoRTCPFeedback(true)),
				videoRTXCodecParameters(103, 102),
			},
			wantCodec: VideoCodecVP8,
			wantMime:  webrtc.MimeTypeVP8,
		},
		{
			name: "VP9 prefers profile-id=0 over profile-id=2",
			offerer: []webrtc.RTPCodecParameters{
				vp9CodecParameters(98, "2", videoRTCPFeedback(true)),
				videoRTXCodecParameters(99, 98),
				vp9CodecParameters(100, "0", videoRTCPFeedback(true)),
				videoRTXCodecParameters(101, 100),
				h264CodecParameters(102, h264ConstrainedBaselineProfile, 1, videoRTCPFeedback(true)),
				videoRTXCodecParameters(103, 102),
			},
			wantCodec: VideoCodecVP9,
			wantMime:  webrtc.MimeTypeVP9,
			wantFmtp:  "profile-id=0",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			offerME := &webrtc.MediaEngine{}
			for _, c := range tc.offerer {
				if err := offerME.RegisterCodec(c, webrtc.RTPCodecTypeVideo); err != nil {
					t.Fatalf("register offerer codec: %v", err)
				}
			}
			offerer, err := webrtc.NewAPI(webrtc.WithMediaEngine(offerME)).NewPeerConnection(webrtc.Configuration{})
			if err != nil {
				t.Fatalf("new offerer pc: %v", err)
			}
			defer offerer.Close()
			if _, err := offerer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo); err != nil {
				t.Fatalf("add offerer transceiver: %v", err)
			}
			offer, err := offerer.CreateOffer(nil)
			if err != nil {
				t.Fatalf("create offer: %v", err)
			}
			if err := offerer.SetLocalDescription(offer); err != nil {
				t.Fatalf("set local offer: %v", err)
			}

			answerME, err := createCustomMediaEngineWithTWCC(true)
			if err != nil {
				t.Fatalf("create gateway media engine: %v", err)
			}
			answerer, err := webrtc.NewAPI(webrtc.WithMediaEngine(answerME)).NewPeerConnection(webrtc.Configuration{})
			if err != nil {
				t.Fatalf("new answerer pc: %v", err)
			}
			defer answerer.Close()
			videoTrack := newPinnedVideoTrack(
				webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000},
				"video",
				"pion-video-test",
			)
			if _, err := answerer.AddTrack(videoTrack); err != nil {
				t.Fatalf("add answerer track: %v", err)
			}
			if err := answerer.SetRemoteDescription(offer); err != nil {
				t.Fatalf("set remote offer: %v", err)
			}

			sess := &Session{ID: "codec-" + tc.wantCodec}
			if _, err := PreferWebRTCH264PacketizationModeForSession(sess, answerer, offer.SDP, 1); err != nil {
				t.Fatalf("PreferWebRTCH264PacketizationModeForSession: %v", err)
			}
			answer, err := answerer.CreateAnswer(nil)
			if err != nil {
				t.Fatalf("create answer: %v", err)
			}

			if got := sess.GetSIPVideoCodec(); got != tc.wantCodec {
				t.Fatalf("SIPVideoCodec = %q, want %q", got, tc.wantCodec)
			}
			if !strings.EqualFold(videoTrack.Codec().MimeType, tc.wantMime) {
				t.Fatalf("PinnedVideoTrack.Codec().MimeType = %q, want %q", videoTrack.Codec().MimeType, tc.wantMime)
			}
			if !strings.Contains(answer.SDP, tc.wantCodec+"/90000") {
				t.Fatalf("answer SDP missing %s/90000:\n%s", tc.wantCodec, answer.SDP)
			}
			if !strings.Contains(answer.SDP, "rtx/90000") {
				t.Fatalf("answer SDP missing paired rtx/90000:\n%s", answer.SDP)
			}
			if tc.wantFmtp != "" && !strings.Contains(answer.SDP, tc.wantFmtp) {
				t.Fatalf("answer SDP missing %q:\n%s", tc.wantFmtp, answer.SDP)
			}
		})
	}
}

func TestPreferWebRTCVideoCodecIntersectsInboundSIPCodecs(t *testing.T) {
	offerME := &webrtc.MediaEngine{}
	for _, c := range []webrtc.RTPCodecParameters{
		vp8CodecParameters(96, videoRTCPFeedback(true)),
		videoRTXCodecParameters(97, 96),
		h264CodecParameters(102, h264ConstrainedBaselineProfile, 1, videoRTCPFeedback(true)),
		videoRTXCodecParameters(103, 102),
	} {
		if err := offerME.RegisterCodec(c, webrtc.RTPCodecTypeVideo); err != nil {
			t.Fatalf("register codec: %v", err)
		}
	}
	offerer, err := webrtc.NewAPI(webrtc.WithMediaEngine(offerME)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("new offerer: %v", err)
	}
	defer offerer.Close()
	_, _ = offerer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo)
	offer, err := offerer.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}

	// Inbound SIP peer only supports H.264 -> must fall back from client's VP8 preference to H.264.
	answerME, err := createCustomMediaEngineWithTWCC(true)
	if err != nil {
		t.Fatalf("create media engine: %v", err)
	}
	answerer, err := webrtc.NewAPI(webrtc.WithMediaEngine(answerME)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("new answerer: %v", err)
	}
	defer answerer.Close()
	_, _ = answerer.AddTrack(newPinnedVideoTrack(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "video", "s"))
	if err := answerer.SetRemoteDescription(offer); err != nil {
		t.Fatalf("set remote offer: %v", err)
	}

	sess := &Session{ID: "inbound-fallback"}
	sess.SetSIPOfferedVideoCodecs([]string{VideoCodecH264})
	if _, err := PreferWebRTCH264PacketizationModeForSession(sess, answerer, offer.SDP, 1); err != nil {
		t.Fatalf("select codec: %v", err)
	}
	if got := sess.GetSIPVideoCodec(); got != VideoCodecH264 {
		t.Fatalf("SIPVideoCodec = %q, want H264 fallback when SIP peer only offers H264", got)
	}
}

func TestForwardRTPToAsteriskVP8AndVP9HoldsUntilKeyframe(t *testing.T) {
	cases := []struct {
		name      string
		codec     string
		mime      string
		sipPT     uint8
		delta     []byte
		keyframe  []byte
		followup  []byte
	}{
		{
			name:     "VP8",
			codec:    VideoCodecVP8,
			mime:     webrtc.MimeTypeVP8,
			sipPT:    100,
			delta:    []byte{0x10, 0x01, 0xAA, 0xBB},
			keyframe: []byte{0x10, 0x00, 0xCC, 0xDD},
			followup: []byte{0x10, 0x01, 0xEE, 0xFF},
		},
		{
			name:     "VP9",
			codec:    VideoCodecVP9,
			mime:     webrtc.MimeTypeVP9,
			sipPT:    108,
			delta:    []byte{0x48, 0x01, 0xAA},
			keyframe: []byte{0x08, 0x00, 0xCC},
			followup: []byte{0x48, 0x02, 0xEE},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sipRecv, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
			if err != nil {
				t.Fatalf("listen sip udp: %v", err)
			}
			defer sipRecv.Close()

			sipSend, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
			if err != nil {
				t.Fatalf("listen send udp: %v", err)
			}
			defer sipSend.Close()

			sess := newTestUplinkSession(t, sipSend, sipRecv.LocalAddr().(*net.UDPAddr))
			sess.SetSIPVideoCodec(tc.codec)
			sess.SetSIPVideoPayloadType(tc.sipPT)

			reader := newFakeRTPReader(
				makeVideoRTPBytes(96, 1, 9000, true, tc.delta),
				makeVideoRTPBytes(96, 2, 12000, true, tc.keyframe),
				makeVideoRTPBytes(96, 3, 15000, true, tc.followup),
			)
			sess.forwardRTPToAsteriskFromWithOptions(reader, "video", audioREDDecoder{}, tc.mime)

			_ = sipRecv.SetReadDeadline(time.Now().Add(time.Second))
			var got []*rtp.Packet
			buf := make([]byte, 2048)
			for i := 0; i < 2; i++ {
				n, _, err := sipRecv.ReadFromUDP(buf)
				if err != nil {
					t.Fatalf("read forwarded packet #%d: %v", i, err)
				}
				pkt := &rtp.Packet{}
				if err := pkt.Unmarshal(append([]byte(nil), buf[:n]...)); err != nil {
					t.Fatalf("unmarshal forwarded packet #%d: %v", i, err)
				}
				got = append(got, pkt)
			}

			if len(got) != 2 {
				t.Fatalf("forwarded %d packets, want 2 (delta held, keyframe + followup forwarded)", len(got))
			}
			if got[0].PayloadType != tc.sipPT || got[1].PayloadType != tc.sipPT {
				t.Fatalf("forwarded PTs = (%d, %d), want %d", got[0].PayloadType, got[1].PayloadType, tc.sipPT)
			}
			if !IsVideoKeyframe(tc.codec, got[0].Payload) {
				t.Fatalf("first forwarded packet is not a %s keyframe: %x", tc.codec, got[0].Payload)
			}
			if IsVideoKeyframe(tc.codec, got[1].Payload) {
				t.Fatalf("second forwarded packet should be delta frame: %x", got[1].Payload)
			}
		})
	}
}

type fakeRTPReader struct {
	packets [][]byte
	idx     int
}

func newFakeRTPReader(packets ...[]byte) *fakeRTPReader {
	return &fakeRTPReader{packets: packets}
}

func (f *fakeRTPReader) Read(b []byte) (int, error) {
	if f.idx >= len(f.packets) {
		return 0, net.ErrClosed
	}
	n := copy(b, f.packets[f.idx])
	f.idx++
	return n, nil
}

func makeVideoRTPBytes(pt uint8, seq uint16, ts uint32, marker bool, payload []byte) []byte {
	pkt := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    pt,
			SequenceNumber: seq,
			Timestamp:      ts,
			SSRC:           0x12345678,
			Marker:         marker,
		},
		Payload: payload,
	}
	raw, _ := pkt.Marshal()
	return raw
}

func newTestUplinkSession(t *testing.T, sendConn *net.UDPConn, destAddr *net.UDPAddr) *Session {
	t.Helper()
	sess := &Session{
		ID:                "test-vp-uplink",
		RTPBufferSize:     2048,
		VideoRTPConn:      sendConn,
		AsteriskVideoAddr: destAddr,
		mediaForwardReady: true,
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sess.ctx, sess.cancel = ctx, cancel
	return sess
}
