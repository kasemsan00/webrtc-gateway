package sip

import (
	"net/netip"
	"strings"
	"testing"
)

func TestLegacyAsteriskTrackHints(t *testing.T) {
	const offer = "v=0\r\no=root 12 13 IN IP4 192.0.2.11\r\ns=Asterisk PBX 15\r\nc=IN IP4 192.0.2.11\r\nt=0 0\r\nm=audio 20000 RTP/AVP 107\r\nm=video 20002 RTP/AVPF 100\r\n"
	hints := func(body string) [2]netip.AddrPort { return asteriskSDPTrackHints(strings.Split(body, "\n")) }
	want := [2]netip.AddrPort{netip.MustParseAddrPort("192.0.2.11:20000"), netip.MustParseAddrPort("192.0.2.11:20002")}
	if v := hints(offer); v != want {
		t.Fatal(v)
	}
	if v := hints(strings.ReplaceAll(strings.ReplaceAll(offer, "IP4 192.0.2.11", "IP6 2001:db8::1"), "root ", "asterisk ")); v[1].String() != "[2001:db8::1]:20002" {
		t.Fatal(v)
	}
	if v := hints(strings.Replace(offer, "20002", "0", 1)); v[0] != want[0] || v[1].IsValid() {
		t.Fatal(v)
	}
	for _, bad := range []string{
		strings.Replace(offer, "root", "proxy", 1), strings.Replace(offer, "192.0.2.11", "203.0.113.5", 1),
		strings.Replace(offer, "Asterisk PBX", "Asterisk PBXTest", 1), strings.ReplaceAll(offer, "192.0.2.11", "0.0.0.0"),
		strings.Replace(offer, "20000", "65536", 1), offer + "c=IN IP4 203.0.113.8\r\n", offer + "a=rtpengine:1\r\n",
		offer + "a=inactive\r\n", offer + "m=audio 30000 RTP/AVP 8\r\n", offer + "a=candidate:1 1 UDP 1234\r\n",
		strings.Replace(offer, "RTP/AVP ", "RTP/SAVPF ", 1), offer + "a=nortpproxy:yes\r\n",
	} {
		if v := hints(bad); v != [2]netip.AddrPort{} {
			t.Errorf("unexpected inferred address %v", v)
		}
	}
}
