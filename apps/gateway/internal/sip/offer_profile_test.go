package sip

import (
	"reflect"
	"strings"
	"testing"

	"github.com/emiago/sipgo/sip"
	"webrtc-sip-gateway/internal/policy"
	"webrtc-sip-gateway/internal/session"
)

func TestK2InviteProfileSurvivesChallenge(t *testing.T) {
	t.Setenv("SIP_FORCE_AVP", "")
	s := &Server{publicAddress: "192.0.2.11", sipPort: 5090}
	for _, tc := range []struct{ profile, header, audio, video string }{
		{"AVP", "AVP", "RTP/AVP", "RTP/AVP"},
		{"AVPF", "AVPF", "RTP/AVPF", "RTP/AVPF"},
		{"Audio AVPF", "mixed", "RTP/AVPF", "RTP/AVP"},
		{"Video AVPF", "mixed", "RTP/AVP", "RTP/AVPF"},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			leg := &session.Session{ID: "profile"}
			leg.PinRTP(tc.profile)
			body := s.createSDPOffer(20000, leg)
			req, err := s.createInviteRequestWithParams("9999", "lab", body, sipAuthParams{
				Domain: "192.0.2.1", Port: 5060, Username: "lab", Transport: "TCP",
			})
			if err != nil {
				t.Fatal(err)
			}
			addRouting(req, policy.Rule{Routing: "k2-auto", Version: 2}, s.dialogProfile(leg))
			retry := req.Clone()
			setRequestCSeq(retry, 2, sip.INVITE)
			if h := retry.GetHeader("X-K2-RTP-Profile"); h == nil || h.Value() != tc.header {
				t.Fatal("wrong K2 profile")
			}
			a, v := sipMediaProfiles(string(retry.Body()))
			if a != tc.audio || v != tc.video || !strings.Contains(string(retry.Body()), "opus/48000") || !strings.Contains(string(retry.Body()), "H264/90000") {
				t.Fatalf("offer %s/%s", a, v)
			}
			want := map[string]any{"reason": "Not Acceptable Here", "offeredAudioProfile": a, "offeredVideoProfile": v, "requestedMediaRoute": "auto"}
			if got := inviteFailureData(488, "Not Acceptable Here", retry); !reflect.DeepEqual(got, want) {
				t.Errorf("unexpected 488 evidence %+v", got)
			}
		})
	}
}
func TestRejectedOfferDoesNotImplyNegotiationOrExposeSDP(t *testing.T) {
	req := sip.NewRequest(sip.INVITE, sip.Uri{Host: "example.invalid"})
	req.SetBody([]byte("v=0\r\nm=audio 0 RTP/AVPF 111\r\nm=video 20002 unknown-token 99\r\na=ice-pwd:private\r\nm=video 20004 RTP/AVP 96\r\n"))
	req.AppendHeader(sip.NewHeader("X-K2-Media-Route", "untrusted"))
	want := map[string]any{"reason": "declined", "offeredAudioProfile": "Rejected", "offeredVideoProfile": "Other"}
	if got := inviteFailureData(606, "declined", req); !reflect.DeepEqual(got, want) {
		t.Errorf("unexpected offer details %+v", got)
	}
	for _, code := range []int{401, 407, 487, 500} {
		if got := inviteFailureData(code, "other", req); len(got) != 1 || got["reason"] != "other" {
			t.Errorf("misclassified %d, %+v", code, got)
		}
	}
	if len(inviteFailureData(488, "error", nil)) != 1 {
		t.Error("invented offer")
	}
	req.SetBody([]byte("m=audio 1234 RTP/AVP 111\n"))
	if got := inviteFailureData(488, "audio only", req); len(got) != 2 || got["offeredAudioProfile"] != "RTP/AVP" {
		t.Fatal(got)
	}
}
