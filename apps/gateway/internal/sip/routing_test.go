package sip

import (
	"github.com/emiago/sipgo/sip"
	"testing"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/policy"
)

func TestRouteOptIn(t *testing.T) {
	for _, m := range []sip.RequestMethod{sip.REGISTER, sip.INVITE} {
		for r, v := range map[string]string{"standard": "", "pbx": "", "": "", "k2-auto": "auto", "k2-relay": "relay", "k2-inherit": "inherit"} {
			req := sip.NewRequest(m, sip.Uri{Host: "test.invalid"})
			addRouting(req, policy.Rule{Routing: r, Version: 12}, "AVPF")
			h := req.GetHeader("X-K2-Media-Route")
			if v == "" {
				if req.GetHeader("X-K2-RTP-Profile") != nil || h != nil || req.GetHeader("X-K2-Policy-Version") != nil {
					t.Fatal(r)
				}
				continue
			}
			if req.GetHeader("X-K2-RTP-Profile").Value() != "AVPF" || h == nil || h.Value() != v || req.GetHeader("X-K2-Policy-Version").Value() != "12" {
				t.Fatal(m, r)
			}
		}
	}
}

func TestK2HeadersFollowEffectiveProfile(t *testing.T) {
	t.Setenv("SIP_FORCE_AVP", "")
	cfg := config.SIPConfig{AudioUseAVPF: true, VideoUseAVPF: false}
	for _, tc := range []struct{ rule, want string }{
		{"avp", "AVP"}, {"avpf", "AVPF"}, {"inherit", "mixed"},
	} {
		p := effectiveProfile(cfg, tc.rule)
		for _, m := range []sip.RequestMethod{sip.REGISTER, sip.INVITE} {
			req := sip.NewRequest(m, sip.Uri{Host: "test.invalid"})
			addRouting(req, policy.Rule{Routing: "k2-auto", Version: 1}, p)
			if got := req.GetHeader("X-K2-RTP-Profile"); got == nil || got.Value() != tc.want {
				t.Fatalf("%s %s: %v", m, tc.rule, got)
			}
		}
	}
	t.Setenv("SIP_FORCE_AVP", "true")
	if p := effectiveProfile(cfg, "avpf"); p != "AVP" {
		t.Fatalf("forced override: %s", p)
	}
}

func TestK2DetailBoundToRoute(t *testing.T) {
	for _, tc := range []struct{ actual, reason, detail, want string }{
		{"direct", "compatible", "loopback_rewritten", "loopback_rewritten"},
		{"relay", "sdp", "profile_mismatch", "profile_mismatch"},
		{"relay", "sdp", "rtcp_mux_missing", "rtcp_mux_missing"},
		{"relay", "sdp", "loopback_rewritten", "sdp"},
		{"direct", "compatible", "profile_mismatch", "compatible"},
		{"relay", "policy", "profile_missing", "policy"},
		{"relay", "sdp", "arbitrary", "sdp"},
		{"", "sdp", "profile_mismatch", "sdp"},
	} {
		if got := routeDetail(tc.actual, tc.reason, tc.detail); got != tc.want {
			t.Errorf("%+v: got %s", tc, got)
		}
	}
}

func TestK2PrimaryMuxOnly(t *testing.T) {
	const audio = "m=audio 10000 RTP/AVP 111\r\na=rtcp-mux\r\n"
	const video = "m=video 10002 RTP/AVP 96\r\n"
	const aux = "m=video 10004 RTP/AVP 97\r\na=rtcp-mux\r\n"
	if !primaryVideoMux(audio+video+"a=rtcp-mux\r\n"+aux) || primaryVideoMux(audio+video+aux) || primaryVideoMux(audio) {
		t.Fatal("auxiliary and audio mux attributes cannot select video RTCP transport")
	}
}

func TestK2VideoRoutingOnlyForOptedInVideo(t *testing.T) {
	for _, tc := range []struct {
		requested, actual, video string
		want                     bool
	}{
		{"auto", "direct", "RTP/AVPF", true}, {"auto", "relay", "RTP/AVP", true},
		{"direct PBX", "", "RTP/AVP", true}, {"direct PBX", "", "Rejected", false},
		{"auto", "", "RTP/AVPF", false}, {"", "direct", "RTP/AVP", false},
		{"", "", "RTP/AVP", false}, {"relay", "relay", "", false},
	} {
		d := policy.Detail{Requested: tc.requested, Actual: tc.actual, Video: tc.video}
		if k2VideoRouting(d) != tc.want {
			t.Errorf("unexpected video routing for %+v", d)
		}
	}
}
