package session

import (
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestAsteriskPathMustMatchAllObservedDirections(t *testing.T) {
	s := &Session{bandwidth: &bandwidthStore{}}
	ep := [2]netip.AddrPort{netip.MustParseAddrPort("192.0.2.10:20000"), netip.MustParseAddrPort("192.0.2.10:20002")}
	s.SetAsteriskPathHint(ep)
	now := time.Now()
	b := []byte{128, 107, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 1}
	check := func(label string, matched bool) {
		t.Helper()
		v := s.LivePath(now, time.Second)
		if v == nil || v.Route != label || v.AsteriskSDP != matched {
			t.Fatalf("want %s matched %t got %+v", label, matched, v)
		}
	}
	a := net.UDPAddrFromAddrPort(ep[0])
	v := net.UDPAddrFromAddrPort(ep[1])
	s.NoteSIPIngress(false, b, a, now)
	check("unknown", false)
	s.noteSIPWrite(false, b, a)
	check("unknown", false)
	s.NoteSIPIngress(true, b, v, now)
	s.noteSIPWrite(true, b, a)
	check("unknown", false)
	s.noteSIPWrite(true, b, v)
	check("matched", true)
	for _, mode := range []string{"direct", "relay"} {
		s.SetPathRoute(mode, "auto")
		check(mode, false)
	}
	s.SetPathRoute("", "direct PBX")
	check("direct PBX", false)
	s.SetPathRoute("", "")
	check("matched", true)
	s.SetAsteriskPathHint(ep)
	check("unknown", false)
	for i, addr := range []*net.UDPAddr{a, v} {
		s.NoteSIPIngress(i == 1, b, addr, now)
		s.noteSIPWrite(i == 1, b, addr)
	}
	check("matched", true)
	s.ResetMediaState()
	check("unknown", false)
}
