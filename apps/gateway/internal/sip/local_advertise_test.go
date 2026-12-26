package sip

import (
	"net/netip"
	"strings"
	"testing"
	"time"

	gosip "github.com/emiago/sipgo/sip"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

func withMockSIPRouteSourceIP(t *testing.T, fn func(netip.Addr) (string, bool)) {
	t.Helper()
	prev := sipRouteSourceIPFunc
	sipRouteSourceIPFunc = fn
	t.Cleanup(func() {
		sipRouteSourceIPFunc = prev
	})
}

func TestIsLocalSIPPeerAddr(t *testing.T) {
	tests := []struct {
		ip   string
		want bool
	}{
		{"127.0.0.1", true},
		{"10.1.1.122", true},
		{"172.16.0.10", true},
		{"172.31.255.254", true},
		{"192.168.1.50", true},
		{"100.64.0.1", true},
		{"100.127.255.254", true},
		{"169.254.1.10", true},
		{"203.151.21.121", false},
		{"203.150.245.39", false},
		{"8.8.8.8", false},
		{"172.32.0.1", false},
		{"100.128.0.1", false},
	}

	for _, tc := range tests {
		addr := netip.MustParseAddr(tc.ip)
		if got := isLocalSIPPeerAddr(addr); got != tc.want {
			t.Errorf("isLocalSIPPeerAddr(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

func TestResolveAdvertiseIP(t *testing.T) {
	withMockSIPRouteSourceIP(t, func(peer netip.Addr) (string, bool) {
		switch peer.String() {
		case "10.1.1.122":
			return "10.1.1.121", true
		case "127.0.0.1":
			return "127.0.0.1", true
		default:
			return "", false
		}
	})

	if got := resolveAdvertiseIP("203.151.21.121", false, "10.1.1.122:5060"); got != "203.151.21.121" {
		t.Fatalf("autoLocalIP=false must keep default IP, got %q", got)
	}
	if got := resolveAdvertiseIP("203.151.21.121", true, "10.1.1.122:5060"); got != "10.1.1.121" {
		t.Fatalf("LAN peer must resolve to OS-routed local IP, got %q", got)
	}
	if got := resolveAdvertiseIP("203.151.21.121", true, "127.0.0.1:5160"); got != "127.0.0.1" {
		t.Fatalf("loopback peer must resolve to 127.0.0.1, got %q", got)
	}
	if got := resolveAdvertiseIP("203.151.21.121", true, "203.150.245.39:5060"); got != "203.151.21.121" {
		t.Fatalf("public peer must keep public IP, got %q", got)
	}
	if got := resolveAdvertiseIP("203.151.21.121", true, "192.168.99.5:5060"); got != "203.151.21.121" {
		t.Fatalf("route lookup failure must fall back to default IP, got %q", got)
	}
}

func TestPublicAccountRegistryAutoLocalIPRegisterHeaders(t *testing.T) {
	withMockSIPRouteSourceIP(t, func(peer netip.Addr) (string, bool) {
		if peer.String() == "10.1.1.122" {
			return "10.1.1.121", true
		}
		return "", false
	})

	reg := NewPublicAccountRegistry(config.SIPPublicConfig{RegisterExpiresSeconds: 60}, nil, "203.151.21.121", 5090)
	reg.SetAutoLocalIP(true)

	lanReq, err := reg.createRegisterRequest(&PublicAccount{
		Domain:   "10.1.1.122",
		Username: "00025",
		Port:     5160,
	})
	if err != nil {
		t.Fatalf("createRegisterRequest LAN: %v", err)
	}
	if via := lanReq.Via(); via == nil || via.Host != "10.1.1.121" {
		t.Fatalf("LAN REGISTER Via.Host = %v, want 10.1.1.121", via)
	}
	if contact := lanReq.Contact(); contact == nil || contact.Address.Host != "10.1.1.121" {
		t.Fatalf("LAN REGISTER Contact.Host = %v, want 10.1.1.121", contact)
	}
	if callID := lanReq.CallID(); callID == nil || !strings.HasSuffix(callID.Value(), "@10.1.1.121") {
		t.Fatalf("LAN REGISTER Call-ID = %v, want suffix @10.1.1.121", callID)
	}

	pubReq, err := reg.createRegisterRequest(&PublicAccount{
		Domain:   "203.150.245.39",
		Username: "00025",
		Port:     5060,
	})
	if err != nil {
		t.Fatalf("createRegisterRequest Public: %v", err)
	}
	if via := pubReq.Via(); via == nil || via.Host != "203.151.21.121" {
		t.Fatalf("Public REGISTER Via.Host = %v, want 203.151.21.121", via)
	}
	if contact := pubReq.Contact(); contact == nil || contact.Address.Host != "203.151.21.121" {
		t.Fatalf("Public REGISTER Contact.Host = %v, want 203.151.21.121", contact)
	}
}

func TestServerAutoLocalIPInviteSDPAndBYE(t *testing.T) {
	withMockSIPRouteSourceIP(t, func(peer netip.Addr) (string, bool) {
		if peer.String() == "10.1.1.122" {
			return "10.1.1.121", true
		}
		return "", false
	})

	srv := &Server{
		config:        config.SIPConfig{AutoLocalIP: true},
		publicAddress: "203.151.21.121",
		sipPort:       5090,
	}

	lanSess := &session.Session{ID: "lan-call"}
	lanSess.SetSIPAdvertiseIP(srv.advertiseIPForPeer("10.1.1.122"))
	lanSDP := string(srv.createSDPOffer(20000, lanSess))
	if !strings.Contains(lanSDP, "c=IN IP4 10.1.1.121") || !strings.Contains(lanSDP, "IN IP4 10.1.1.121") {
		t.Fatalf("expected LAN SDP to advertise 10.1.1.121, got:\n%s", lanSDP)
	}

	lanInvite, err := srv.createInviteRequestWithParams("9999", "00025", []byte(lanSDP), sipAuthParams{
		Domain:    "10.1.1.122",
		Port:      5160,
		Username:  "00025",
		Transport: "TCP",
	})
	if err != nil {
		t.Fatalf("createInviteRequestWithParams LAN: %v", err)
	}
	if via := lanInvite.Via(); via == nil || via.Host != "10.1.1.121" {
		t.Fatalf("LAN INVITE Via.Host = %v, want 10.1.1.121", via)
	}
	if contact := lanInvite.Contact(); contact == nil || contact.Address.Host != "10.1.1.121" {
		t.Fatalf("LAN INVITE Contact.Host = %v, want 10.1.1.121", contact)
	}

	lanSess.SetCallInfo("outbound", "00025", "9999", "call-lan-1")
	lanSess.SetSIPDialogState("from-tag", "to-tag", "<sip:9999@10.1.1.122:5160>", "10.1.1.122", 5160, 1, nil)
	lanBYE, err := srv.createBYERequest(lanSess)
	if err != nil {
		t.Fatalf("createBYERequest LAN: %v", err)
	}
	if via := lanBYE.Via(); via == nil || via.Host != "10.1.1.121" {
		t.Fatalf("LAN BYE Via.Host = %v, want 10.1.1.121", via)
	}
	if contact := lanBYE.Contact(); contact == nil || contact.Address.Host != "10.1.1.121" {
		t.Fatalf("LAN BYE Contact.Host = %v, want 10.1.1.121", contact)
	}

	pubSess := &session.Session{ID: "pub-call"}
	pubSess.SetSIPAdvertiseIP(srv.advertiseIPForPeer("203.150.245.39"))
	pubSDP := string(srv.createSDPOffer(20004, pubSess))
	if !strings.Contains(pubSDP, "c=IN IP4 203.151.21.121") {
		t.Fatalf("expected Public SDP to advertise 203.151.21.121, got:\n%s", pubSDP)
	}

	pubInvite, err := srv.createInviteRequestWithParams("9999", "00025", []byte(pubSDP), sipAuthParams{
		Domain:    "203.150.245.39",
		Port:      5060,
		Username:  "00025",
		Transport: "TCP",
	})
	if err != nil {
		t.Fatalf("createInviteRequestWithParams Public: %v", err)
	}
	if via := pubInvite.Via(); via == nil || via.Host != "203.151.21.121" {
		t.Fatalf("Public INVITE Via.Host = %v, want 203.151.21.121", via)
	}
	if contact := pubInvite.Contact(); contact == nil || contact.Address.Host != "203.151.21.121" {
		t.Fatalf("Public INVITE Contact.Host = %v, want 203.151.21.121", contact)
	}
}

func TestTrunkManagerMatchInviteRecognizesAutoLocalContact(t *testing.T) {
	withMockSIPRouteSourceIP(t, func(peer netip.Addr) (string, bool) {
		if peer.String() == "10.1.1.122" {
			return "10.1.1.121", true
		}
		return "", false
	})

	now := time.Now()
	tm := &TrunkManager{
		publicIP:    "203.151.21.121",
		autoLocalIP: true,
		localPort:   5090,
		trunks: map[int64]*Trunk{
			10: {ID: 10, Name: "lan-pbx", Domain: "10.1.1.122", Port: 5160, Username: "00025", Transport: "tcp", Enabled: true},
			20: {ID: 20, Name: "pub-pbx", Domain: "203.150.245.39", Port: 5060, Username: "00025", Transport: "tcp", Enabled: true},
		},
		ownedLeases: map[int64]bool{10: true, 20: true},
		registrarIdentities: map[int64]*registrarIdentity{
			10: {
				Hostname:  "10.1.1.122",
				Port:      5160,
				Transport: "tcp",
				ExpiresAt: now.Add(time.Minute),
				Endpoints: []registrarEndpoint{
					{Host: "10.1.1.122", Port: 5160, Transport: "tcp"},
				},
			},
			20: {
				Hostname:  "203.150.245.39",
				Port:      5060,
				Transport: "tcp",
				ExpiresAt: now.Add(time.Minute),
				Endpoints: []registrarEndpoint{
					{Host: "203.150.245.39", Port: 5060, Transport: "tcp"},
				},
			},
		},
	}

	req := gosip.NewRequest(gosip.INVITE, gosip.Uri{User: "00025", Host: "10.1.1.121", Port: 5090})
	req.AppendHeader(&gosip.ToHeader{Address: gosip.Uri{User: "00025", Host: "10.1.1.121", Port: 5090}})
	req.AppendHeader(gosip.NewHeader("Via", "SIP/2.0/TCP 10.1.1.122:5160;branch=z9hG4bK-lan"))
	req.SetSource("10.1.1.122:5160")
	req.SetTransport("TCP")

	match := tm.MatchTrunkFromInviteDetailed(req)
	if !match.LocalRequestURI {
		t.Fatalf("expected LocalRequestURI=true for auto-local contact 10.1.1.121:5090, got %+v", match)
	}
	if match.Trunk == nil || match.Trunk.ID != 10 {
		t.Fatalf("expected LAN trunk 10, got %+v", match)
	}
}
