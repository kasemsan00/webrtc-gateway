package sip

import (
	"testing"
	"webrtc-sip-gateway/internal/policy"
	"webrtc-sip-gateway/internal/session"
)

func TestServerProfilePrecedence(t *testing.T) {
	t.Setenv("SIP_FORCE_AVP", "")
	s := &Server{}
	for _, v := range []struct {
		rule, expected string
	}{{"avp", "AVP"}, {"inherit", "AVP"}, {"avpf", "AVPF"}} {
		if got := s.Profile(v.rule); got != v.expected {
			t.Fatal(v, got)
		}
	}
	t.Setenv("SIP_FORCE_AVP", "true")
	if s.Profile("avpf") != "AVP" {
		t.Fatal("override ignored")
	}
}
func TestMediaScopeAndPin(t *testing.T) {
	k := policy.Endpoint("PBX.invalid.", 5060, "TCP")
	if k != policy.Endpoint("pbx.invalid", 5060, "tcp") || k == policy.Endpoint("pbx.invalid", 5160, "tcp") || k == policy.Endpoint("pbx.invalid", 5060, "udp") {
		t.Fatal(k)
	}
	d := &session.Session{}
	d.PinRTP("AVPF")
	if d.PinRTP("AVP") != "AVPF" {
		t.Fatal("profile changed mid-call")
	}
}
