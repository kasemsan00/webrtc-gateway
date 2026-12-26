package sip

import (
	"strings"
	"testing"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

func TestCreateSDPOfferSupportsVP8AndVP9WhileDefaultingToH264(t *testing.T) {
	srv := &Server{
		config: config.SIPConfig{
			Domain:       "sip.example.test",
			VideoUseAVPF: true,
		},
	}

	t.Run("default H264", func(t *testing.T) {
		sess := &session.Session{ID: "offer-h264"}
		sess.SetSIPAdvertiseIP("203.0.113.10")
		sdp := string(srv.createSDPOffer(20000, sess))
		if !strings.Contains(sdp, "m=video 20002 RTP/AVPF 96\n") {
			t.Fatalf("expected default H264 PT 96:\n%s", sdp)
		}
		if !strings.Contains(sdp, "a=rtpmap:96 H264/90000\n") || !strings.Contains(sdp, "profile-level-id=42E028") {
			t.Fatalf("expected H264 42E028 fmtp:\n%s", sdp)
		}
	})

	t.Run("VP8", func(t *testing.T) {
		sess := &session.Session{ID: "offer-vp8"}
		sess.SetSIPAdvertiseIP("203.0.113.10")
		sess.SetSIPVideoCodec(session.VideoCodecVP8)
		sdp := string(srv.createSDPOffer(20004, sess))
		if !strings.Contains(sdp, "m=video 20006 RTP/AVPF 100\n") {
			t.Fatalf("expected VP8 default PT 100:\n%s", sdp)
		}
		if !strings.Contains(sdp, "a=rtpmap:100 VP8/90000\n") {
			t.Fatalf("expected VP8 rtpmap:\n%s", sdp)
		}
		if strings.Contains(sdp, "H264/90000") || strings.Contains(sdp, "profile-level-id") {
			t.Fatalf("unexpected H264 lines in VP8 offer:\n%s", sdp)
		}
	})

	t.Run("VP9", func(t *testing.T) {
		sess := &session.Session{ID: "offer-vp9"}
		sess.SetSIPAdvertiseIP("203.0.113.10")
		sess.SetSIPVideoCodec(session.VideoCodecVP9)
		sdp := string(srv.createSDPOffer(20008, sess))
		if !strings.Contains(sdp, "m=video 20010 RTP/AVPF 108\n") {
			t.Fatalf("expected VP9 default PT 108:\n%s", sdp)
		}
		if !strings.Contains(sdp, "a=rtpmap:108 VP9/90000\n") || !strings.Contains(sdp, "a=fmtp:108 profile-id=0\n") {
			t.Fatalf("expected VP9 rtpmap + profile-id=0:\n%s", sdp)
		}
	})
}

func TestCreateSDPAnswerForInviteNegotiatesVP8AndVP9(t *testing.T) {
	srv := &Server{
		config: config.SIPConfig{Domain: "sip.example.test"},
	}

	inviteMulti := []byte(strings.Join([]string{
		"v=0",
		"o=asterisk 1 1 IN IP4 198.51.100.5",
		"s=Asterisk",
		"c=IN IP4 198.51.100.5",
		"t=0 0",
		"m=audio 10000 RTP/AVP 111",
		"a=rtpmap:111 opus/48000/2",
		"m=video 10002 RTP/AVPF 99 100 108",
		"a=rtpmap:99 H264/90000",
		"a=fmtp:99 profile-level-id=42e028;packetization-mode=1",
		"a=rtpmap:100 VP8/90000",
		"a=rtpmap:108 VP9/90000",
		"a=fmtp:108 profile-id=0",
		"a=rtcp-mux",
		"",
	}, "\r\n"))

	t.Run("explicit VP8 selected by WebRTC", func(t *testing.T) {
		sess := &session.Session{ID: "ans-vp8"}
		sess.SetSIPVideoCodec(session.VideoCodecVP8)
		ans := string(srv.createSDPAnswerForInvite(12000, sess, inviteMulti))
		if !strings.Contains(ans, "m=video 12002 RTP/AVPF 100\n") || !strings.Contains(ans, "a=rtpmap:100 VP8/90000\n") {
			t.Fatalf("expected VP8 PT 100 answer:\n%s", ans)
		}
		if sess.GetSIPVideoPayloadType() != 100 || sess.GetSIPVideoCodec() != session.VideoCodecVP8 {
			t.Fatalf("session state = (%s, %d), want (VP8, 100)", sess.GetSIPVideoCodec(), sess.GetSIPVideoPayloadType())
		}
	})

	t.Run("explicit VP9 selected by WebRTC", func(t *testing.T) {
		sess := &session.Session{ID: "ans-vp9"}
		sess.SetSIPVideoCodec(session.VideoCodecVP9)
		ans := string(srv.createSDPAnswerForInvite(12000, sess, inviteMulti))
		if !strings.Contains(ans, "m=video 12002 RTP/AVPF 108\n") || !strings.Contains(ans, "a=rtpmap:108 VP9/90000\n") {
			t.Fatalf("expected VP9 PT 108 answer:\n%s", ans)
		}
		if sess.GetSIPVideoPayloadType() != 108 || sess.GetSIPVideoCodec() != session.VideoCodecVP9 {
			t.Fatalf("session state = (%s, %d), want (VP9, 108)", sess.GetSIPVideoCodec(), sess.GetSIPVideoPayloadType())
		}
	})

	t.Run("VP8-only invite without explicit codec", func(t *testing.T) {
		inviteVP8Only := []byte(strings.Join([]string{
			"v=0",
			"o=asterisk 1 1 IN IP4 198.51.100.5",
			"s=Asterisk",
			"c=IN IP4 198.51.100.5",
			"t=0 0",
			"m=audio 10000 RTP/AVP 111",
			"a=rtpmap:111 opus/48000/2",
			"m=video 10002 RTP/AVPF 100",
			"a=rtpmap:100 VP8/90000",
			"a=rtcp-mux",
			"",
		}, "\r\n"))
		sess := &session.Session{ID: "ans-vp8-only"}
		ans := string(srv.createSDPAnswerForInvite(12000, sess, inviteVP8Only))
		if !strings.Contains(ans, "a=rtpmap:100 VP8/90000\n") {
			t.Fatalf("expected VP8 answer for VP8-only invite:\n%s", ans)
		}
		if sess.GetSIPVideoCodec() != session.VideoCodecVP8 || sess.GetSIPVideoPayloadType() != 100 {
			t.Fatalf("session state = (%s, %d), want (VP8, 100)", sess.GetSIPVideoCodec(), sess.GetSIPVideoPayloadType())
		}
	})
}
