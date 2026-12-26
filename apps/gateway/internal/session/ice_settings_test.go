package session

import (
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	pionice "github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/config"
)

func TestInterfaceExcludeFilterDropsVirtualBridges(t *testing.T) {
	keep := interfaceExcludeFilter(config.DefaultWebRTCICEInterfaceExclude)
	for _, name := range []string{"docker0", "br-3f9a2c1d", "veth12ab", "virbr0", "vethX", "cni0", "flannel.1", "cali1234"} {
		if keep(name) {
			t.Fatalf("expected %q to be excluded", name)
		}
	}
	for _, name := range []string{"eth0", "ens3", "enp0s31f6", "wlan0", "bond0", "br0", "Ethernet"} {
		if !keep(name) {
			t.Fatalf("expected %q to be kept", name)
		}
	}
}

func TestIPAllowlistFilter(t *testing.T) {
	keep, err := ipAllowlistFilter([]string{"203.150.245.39/32", "10.0.0.0/8", "198.51.100.7"})
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]bool{
		"203.150.245.39": true,
		"203.150.245.40": false,
		"10.20.30.40":    true,
		"172.17.0.1":     false,
		"192.168.16.1":   false,
		"198.51.100.7":   true,
	}
	for ip, want := range cases {
		if got := keep(net.ParseIP(ip)); got != want {
			t.Fatalf("keep(%s) = %v, want %v", ip, got, want)
		}
	}
	if _, err := ipAllowlistFilter([]string{"not-an-ip"}); err == nil {
		t.Fatal("expected an error for an invalid allowlist entry")
	}
}

func TestNAT1To1HostRewriteRules(t *testing.T) {
	rules := nat1To1HostRewriteRules([]string{"203.0.113.10", "198.51.100.1/10.0.0.5"})
	if len(rules) != 2 {
		t.Fatalf("rules = %+v, want a mapped rule plus a catch-all", rules)
	}
	if rules[0].Local != "10.0.0.5" || rules[0].External[0] != "198.51.100.1" {
		t.Fatalf("mapped rule = %+v", rules[0])
	}
	catchAll := rules[1]
	if catchAll.Local != "" || strings.Join(catchAll.External, ",") != "203.0.113.10,198.51.100.1" {
		t.Fatalf("catch-all rule = %+v", catchAll)
	}
	for _, rule := range rules {
		if rule.AsCandidateType != webrtc.ICECandidateTypeHost || rule.Mode != webrtc.ICEAddressRewriteReplace {
			t.Fatalf("rule %+v is not a host replace rule", rule)
		}
	}
}

func TestGatewaySettingEngineRejectsUnknownNetworkType(t *testing.T) {
	if _, err := gatewaySettingEngine(config.WebRTCICEConfig{NetworkTypes: []string{"sctp"}}); err == nil {
		t.Fatal("expected an error for an unknown network type")
	}
}

func TestResolveGatewayICESettings_TestModeVsProduction(t *testing.T) {
	t.Run("test mode forces loopback udp4 and disables mDNS", func(t *testing.T) {
		got, err := resolveGatewayICESettings(config.WebRTCICEConfig{}, true)
		if err != nil {
			t.Fatalf("resolveGatewayICESettings(test): %v", err)
		}
		if !got.includeLoopback {
			t.Fatal("expected includeLoopback=true in test mode")
		}
		if got.mdnsMode != pionice.MulticastDNSModeDisabled {
			t.Fatalf("mdnsMode = %v, want MulticastDNSModeDisabled", got.mdnsMode)
		}
		if got.ipFilter == nil {
			t.Fatal("expected non-nil ipFilter in test mode")
		}
		if !got.ipFilter(net.ParseIP("127.0.0.1")) {
			t.Fatal("expected test ipFilter to keep 127.0.0.1")
		}
		if got.ipFilter(net.ParseIP("192.168.1.10")) || got.ipFilter(net.ParseIP("203.0.113.10")) {
			t.Fatal("expected test ipFilter to reject non-loopback IPs")
		}
		if len(got.networkTypes) != 1 || got.networkTypes[0] != webrtc.NetworkTypeUDP4 {
			t.Fatalf("networkTypes = %v, want [udp4]", got.networkTypes)
		}
	})

	t.Run("test mode intersects explicit IP allowlist with loopback and validates input", func(t *testing.T) {
		got, err := resolveGatewayICESettings(config.WebRTCICEConfig{
			IPAllowlist: []string{"127.0.0.1/32", "10.0.0.0/8"},
		}, true)
		if err != nil {
			t.Fatalf("resolveGatewayICESettings(test+allowlist): %v", err)
		}
		if !got.ipFilter(net.ParseIP("127.0.0.1")) {
			t.Fatal("expected intersected filter to keep 127.0.0.1")
		}
		if got.ipFilter(net.ParseIP("10.0.0.5")) {
			t.Fatal("expected intersected filter to reject non-loopback 10.0.0.5 in test mode")
		}
		if _, err := resolveGatewayICESettings(config.WebRTCICEConfig{IPAllowlist: []string{"not-an-ip"}}, true); err == nil {
			t.Fatal("expected invalid allowlist entry to return error in test mode")
		}
	})

	t.Run("production mode preserves normal non-loopback defaults and disables mDNS by default", func(t *testing.T) {
		empty, err := resolveGatewayICESettings(config.WebRTCICEConfig{}, false)
		if err != nil {
			t.Fatalf("resolveGatewayICESettings(prod empty): %v", err)
		}
		if empty.includeLoopback {
			t.Fatal("expected includeLoopback=false in production mode")
		}
		if empty.mdnsMode != pionice.MulticastDNSModeDisabled {
			t.Fatalf("expected production mdnsMode to default to MulticastDNSModeDisabled, got %v", empty.mdnsMode)
		}
		if empty.ipFilter != nil || empty.interfaceFilter != nil || len(empty.networkTypes) != 0 {
			t.Fatalf("expected empty production config to leave filters/networks unset, got %+v", empty)
		}

		prod, err := resolveGatewayICESettings(config.WebRTCICEConfig{
			InterfaceExclude: config.DefaultWebRTCICEInterfaceExclude,
			IPAllowlist:      []string{"203.150.245.39/32"},
			NetworkTypes:     []string{"udp4"},
			MDNSMode:         config.WebRTCICEMDNSModeQueryOnly,
		}, false)
		if err != nil {
			t.Fatalf("resolveGatewayICESettings(prod configured): %v", err)
		}
		if prod.includeLoopback {
			t.Fatalf("unexpected test-only override in production mode: includeLoopback=%v", prod.includeLoopback)
		}
		if prod.mdnsMode != pionice.MulticastDNSModeQueryOnly {
			t.Fatalf("production mdnsMode = %v, want MulticastDNSModeQueryOnly", prod.mdnsMode)
		}
		if !prod.ipFilter(net.ParseIP("203.150.245.39")) || prod.ipFilter(net.ParseIP("127.0.0.1")) {
			t.Fatal("production ipFilter did not match configured allowlist")
		}
		if prod.interfaceFilter("docker0") || !prod.interfaceFilter("eth0") {
			t.Fatal("production interfaceFilter did not match configured exclusions")
		}
		if len(prod.networkTypes) != 1 || prod.networkTypes[0] != webrtc.NetworkTypeUDP4 {
			t.Fatalf("production networkTypes = %v, want [udp4]", prod.networkTypes)
		}
	})
}

func TestResolveGatewayICESettings_Tier1AndTier3(t *testing.T) {
	intPtr := func(v int) *int { return &v }
	boolPtr := func(v bool) *bool { return &v }

	t.Run("Tier 1 defaults and explicit zero immediate acceptance", func(t *testing.T) {
		def, err := resolveGatewayICESettings(config.WebRTCICEConfig{}, false)
		if err != nil {
			t.Fatalf("resolveGatewayICESettings(default): %v", err)
		}
		if def.srflxAcceptMinWait != 150*time.Millisecond || def.prflxAcceptMinWait != 200*time.Millisecond || def.relayAcceptMinWait != 400*time.Millisecond {
			t.Fatalf("accept min waits = %v/%v/%v, want 150ms/200ms/400ms",
				def.srflxAcceptMinWait, def.prflxAcceptMinWait, def.relayAcceptMinWait)
		}
		if !def.dtlsSkipHelloVerify {
			t.Fatal("expected dtlsSkipHelloVerify=true by default")
		}
		if def.dtlsRetransmitInterval != 400*time.Millisecond {
			t.Fatalf("dtlsRetransmitInterval = %v, want 400ms", def.dtlsRetransmitInterval)
		}
		if def.stunGatherTimeout != 2000*time.Millisecond {
			t.Fatalf("stunGatherTimeout = %v, want 2000ms", def.stunGatherTimeout)
		}
		if def.mdnsMode != pionice.MulticastDNSModeDisabled {
			t.Fatalf("mdnsMode = %v, want MulticastDNSModeDisabled", def.mdnsMode)
		}
		if def.hasICETimeouts {
			t.Fatal("expected hasICETimeouts=false when all timeout knobs are unset")
		}

		imm, err := resolveGatewayICESettings(config.WebRTCICEConfig{
			SrflxAcceptWaitMS:        intPtr(0),
			PrflxAcceptWaitMS:        intPtr(0),
			RelayAcceptWaitMS:        intPtr(0),
			DTLSSkipHelloVerify:      boolPtr(false),
			DTLSRetransmitIntervalMS: 250,
			STUNGatherTimeoutMS:      1500,
			MDNSMode:                 config.WebRTCICEMDNSModeQueryAndGather,
		}, false)
		if err != nil {
			t.Fatalf("resolveGatewayICESettings(custom): %v", err)
		}
		if imm.srflxAcceptMinWait != 0 || imm.prflxAcceptMinWait != 0 || imm.relayAcceptMinWait != 0 {
			t.Fatalf("explicit 0 accept waits = %v/%v/%v, want 0/0/0",
				imm.srflxAcceptMinWait, imm.prflxAcceptMinWait, imm.relayAcceptMinWait)
		}
		if imm.dtlsSkipHelloVerify {
			t.Fatal("expected dtlsSkipHelloVerify=false")
		}
		if imm.dtlsRetransmitInterval != 250*time.Millisecond || imm.stunGatherTimeout != 1500*time.Millisecond {
			t.Fatalf("retransmit=%v stun=%v, want 250ms/1500ms", imm.dtlsRetransmitInterval, imm.stunGatherTimeout)
		}
		if imm.mdnsMode != pionice.MulticastDNSModeQueryAndGather {
			t.Fatalf("mdnsMode = %v, want QueryAndGather", imm.mdnsMode)
		}

		// loopbackOnly MUST still force mDNS disabled even if config asked for query_and_gather.
		loopback, err := resolveGatewayICESettings(config.WebRTCICEConfig{
			MDNSMode: config.WebRTCICEMDNSModeQueryAndGather,
		}, true)
		if err != nil {
			t.Fatalf("resolveGatewayICESettings(loopback+mdns): %v", err)
		}
		if loopback.mdnsMode != pionice.MulticastDNSModeDisabled {
			t.Fatalf("loopbackOnly must force mDNS disabled, got %v", loopback.mdnsMode)
		}

		// Invalid mDNS mode returns an error.
		if _, err := resolveGatewayICESettings(config.WebRTCICEConfig{MDNSMode: "bogus"}, false); err == nil {
			t.Fatal("expected error for unknown mDNS mode")
		}
	})

	t.Run("optional SetICETimeouts fills unset siblings with Pion defaults", func(t *testing.T) {
		partial, err := resolveGatewayICESettings(config.WebRTCICEConfig{
			DisconnectedTimeoutMS: 3000,
		}, false)
		if err != nil {
			t.Fatalf("resolveGatewayICESettings(partial timeouts): %v", err)
		}
		if !partial.hasICETimeouts {
			t.Fatal("expected hasICETimeouts=true")
		}
		if partial.iceDisconnectedTimeout != 3*time.Second || partial.iceFailedTimeout != 25*time.Second || partial.iceKeepaliveInterval != 2*time.Second {
			t.Fatalf("timeouts = %v/%v/%v, want 3s/25s/2s",
				partial.iceDisconnectedTimeout, partial.iceFailedTimeout, partial.iceKeepaliveInterval)
		}

		litePartial, err := resolveGatewayICESettings(config.WebRTCICEConfig{
			ICELite:         true,
			FailedTimeoutMS: 12000,
		}, false)
		if err != nil {
			t.Fatalf("resolveGatewayICESettings(lite partial timeouts): %v", err)
		}
		if litePartial.iceDisconnectedTimeout != 10*time.Second || litePartial.iceFailedTimeout != 12*time.Second || litePartial.iceKeepaliveInterval != 2*time.Second {
			t.Fatalf("lite timeouts = %v/%v/%v, want 10s/12s/2s",
				litePartial.iceDisconnectedTimeout, litePartial.iceFailedTimeout, litePartial.iceKeepaliveInterval)
		}
	})

	t.Run("Tier 3 ICE-Lite forces SkipHelloVerify false and validates ephemeral port range", func(t *testing.T) {
		lite, err := resolveGatewayICESettings(config.WebRTCICEConfig{
			ICELite:             true,
			DTLSSkipHelloVerify: boolPtr(true),
			ICERenomination:     true,
			UDPPortMin:          40000,
			UDPPortMax:          40100,
		}, false)
		if err != nil {
			t.Fatalf("resolveGatewayICESettings(tier3): %v", err)
		}
		if !lite.iceLite || !lite.iceRenomination {
			t.Fatalf("expected iceLite=true iceRenomination=true, got %v/%v", lite.iceLite, lite.iceRenomination)
		}
		if lite.dtlsSkipHelloVerify {
			t.Fatal("ICE-Lite MUST force dtlsSkipHelloVerify=false")
		}
		if lite.ephemeralUDPPortMin != 40000 || lite.ephemeralUDPPortMax != 40100 {
			t.Fatalf("ephemeral range = %d-%d, want 40000-40100", lite.ephemeralUDPPortMin, lite.ephemeralUDPPortMax)
		}

		// When ICEUDPMux is set, EphemeralUDPPortRange must NOT be applied.
		mux, err := newICEMuxSetForAddr(net.IPv4(127, 0, 0, 1), true, 0, false, 0, []string{"udp4"})
		if err != nil {
			t.Fatalf("newICEMuxSetForAddr: %v", err)
		}
		defer mux.Close()
		withMux, err := resolveGatewayICESettingsWithMux(config.WebRTCICEConfig{
			UDPPortMin: 40000,
			UDPPortMax: 40100,
		}, mux, true)
		if err != nil {
			t.Fatalf("resolveGatewayICESettingsWithMux: %v", err)
		}
		if withMux.udpMux == nil {
			t.Fatal("expected udpMux to be wired")
		}
		if withMux.ephemeralUDPPortMin != 0 || withMux.ephemeralUDPPortMax != 0 {
			t.Fatalf("expected ephemeral port range skipped when udpMux is set, got %d-%d",
				withMux.ephemeralUDPPortMin, withMux.ephemeralUDPPortMax)
		}

		// Invalid partial or inverted port ranges must error.
		for _, bad := range []config.WebRTCICEConfig{
			{UDPPortMin: 40100, UDPPortMax: 40000},
			{UDPPortMin: 40000, UDPPortMax: 0},
			{UDPPortMin: 0, UDPPortMax: 40100},
		} {
			if _, err := resolveGatewayICESettings(bad, false); err == nil {
				t.Fatalf("expected error for invalid UDP port range %d-%d", bad.UDPPortMin, bad.UDPPortMax)
			}
		}
	})
}

func TestGatewaySettingEngine_ICELiteEphemeralPortsAndRenomination(t *testing.T) {
	t.Run("ICE-Lite advertises a=ice-lite in SDP", func(t *testing.T) {
		api, err := newGatewayWebRTCAPI(true, "lite-test", config.WebRTCICEConfig{
			ICELite: true,
		})
		if err != nil {
			t.Fatalf("newGatewayWebRTCAPI(lite): %v", err)
		}
		pc, err := api.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatalf("NewPeerConnection: %v", err)
		}
		defer pc.Close()
		if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio); err != nil {
			t.Fatal(err)
		}
		offer, err := pc.CreateOffer(nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(offer.SDP, "a=ice-lite") {
			t.Fatalf("expected a=ice-lite in SDP:\n%s", offer.SDP)
		}
	})

	t.Run("ephemeral UDP port range constrains gathered host candidate port", func(t *testing.T) {
		const portMin, portMax = 49152, 55000
		api, err := newGatewayWebRTCAPI(true, "port-range-test", config.WebRTCICEConfig{
			UDPPortMin: portMin,
			UDPPortMax: portMax,
		})
		if err != nil {
			t.Fatalf("newGatewayWebRTCAPI(port-range): %v", err)
		}
		candidates := gatherLoopbackCandidates(t, api)
		if len(candidates) == 0 {
			t.Fatal("expected at least one loopback UDP candidate")
		}
		for _, c := range candidates {
			fields := strings.Fields(c)
			if len(fields) < 8 || !strings.EqualFold(fields[2], "udp") {
				continue
			}
			port, err := strconv.Atoi(fields[5])
			if err != nil {
				t.Fatalf("invalid port in %q: %v", c, err)
			}
			if port < portMin || port > portMax {
				t.Fatalf("gathered UDP port %d outside configured range %d-%d (%q)", port, portMin, portMax, c)
			}
		}
	})

	t.Run("loopback PeerConnections connect with Tier 1 defaults and ICE renomination", func(t *testing.T) {
		iceCfg := config.WebRTCICEConfig{
			DisconnectedTimeoutMS: 4000,
			FailedTimeoutMS:       10000,
			KeepaliveIntervalMS:   1000,
			ICERenomination:       true,
		}
		offerAPI, err := newGatewayWebRTCAPI(true, "offer", iceCfg)
		if err != nil {
			t.Fatalf("offer API: %v", err)
		}
		answerAPI, err := newGatewayWebRTCAPI(true, "answer", iceCfg)
		if err != nil {
			t.Fatalf("answer API: %v", err)
		}
		offerPC, err := offerAPI.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatal(err)
		}
		defer offerPC.Close()
		answerPC, err := answerAPI.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatal(err)
		}
		defer answerPC.Close()

		connected := make(chan struct{}, 1)
		answerPC.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
			if state == webrtc.PeerConnectionStateConnected {
				select {
				case connected <- struct{}{}:
				default:
				}
			}
		})

		if _, err := offerPC.CreateDataChannel("probe", nil); err != nil {
			t.Fatal(err)
		}
		offer, err := offerPC.CreateOffer(nil)
		if err != nil {
			t.Fatal(err)
		}
		offerDone := webrtc.GatheringCompletePromise(offerPC)
		if err := offerPC.SetLocalDescription(offer); err != nil {
			t.Fatal(err)
		}
		<-offerDone

		if err := answerPC.SetRemoteDescription(*offerPC.LocalDescription()); err != nil {
			t.Fatal(err)
		}
		answer, err := answerPC.CreateAnswer(nil)
		if err != nil {
			t.Fatal(err)
		}
		answerDone := webrtc.GatheringCompletePromise(answerPC)
		if err := answerPC.SetLocalDescription(answer); err != nil {
			t.Fatal(err)
		}
		<-answerDone

		if err := offerPC.SetRemoteDescription(*answerPC.LocalDescription()); err != nil {
			t.Fatal(err)
		}

		select {
		case <-connected:
		case <-time.After(10 * time.Second):
			t.Fatalf("PeerConnections did not reach Connected state (offer=%s answer=%s)",
				offerPC.ConnectionState(), answerPC.ConnectionState())
		}
	})
}

func TestGatewayAPIInTestModeGathersOnlyLoopbackUDP4(t *testing.T) {
	api, err := newGatewayWebRTCAPI(true, "", config.WebRTCICEConfig{})
	if err != nil {
		t.Fatal(err)
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		t.Fatal("ICE gathering did not complete")
	}

	var candidates []string
	for _, line := range strings.Split(pc.LocalDescription().SDP, "\n") {
		if strings.HasPrefix(line, "a=candidate:") {
			candidates = append(candidates, strings.TrimSpace(line))
		}
	}
	if len(candidates) == 0 {
		t.Fatal("expected at least one loopback host candidate in test mode")
	}
	for _, candidate := range candidates {
		fields := strings.Fields(candidate)
		if len(fields) < 8 {
			t.Fatalf("malformed candidate %q", candidate)
		}
		if !strings.EqualFold(fields[2], "udp") {
			t.Fatalf("non-UDP candidate gathered in test mode: %q", candidate)
		}
		if strings.HasSuffix(strings.ToLower(fields[4]), ".local") {
			t.Fatalf("mDNS candidate gathered in test mode: %q", candidate)
		}
		ip := net.ParseIP(fields[4])
		if ip == nil || ip.To4() == nil || !ip.IsLoopback() {
			t.Fatalf("non-IPv4-loopback candidate gathered in test mode: %q", candidate)
		}
	}
}

// TestGatewayAPIAdvertisesOnlyNAT1To1HostCandidates gathers on the real
// interfaces of the test machine: every host candidate must carry the
// configured public IP and only UDP/IPv4 is gathered.
func TestGatewayAPIAdvertisesOnlyNAT1To1HostCandidates(t *testing.T) {
	ice := config.WebRTCICEConfig{
		InterfaceExclude: config.DefaultWebRTCICEInterfaceExclude,
		NAT1To1IPs:       []string{"203.0.113.10"},
		NetworkTypes:     []string{"udp4"},
	}
	api, err := newGatewayWebRTCAPI(true, "", ice)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-time.After(10 * time.Second):
		t.Fatal("ICE gathering did not complete")
	}

	var candidates []string
	for _, line := range strings.Split(pc.LocalDescription().SDP, "\n") {
		if strings.HasPrefix(line, "a=candidate:") {
			candidates = append(candidates, strings.TrimSpace(line))
		}
	}
	if len(candidates) == 0 {
		t.Skip("no usable IPv4 interface on this machine")
	}
	for _, candidate := range candidates {
		fields := strings.Fields(candidate)
		if len(fields) < 8 {
			t.Fatalf("malformed candidate %q", candidate)
		}
		if !strings.EqualFold(fields[2], "udp") {
			t.Fatalf("non-UDP candidate gathered: %q", candidate)
		}
		if fields[7] == "host" && fields[4] != "203.0.113.10" {
			t.Fatalf("host candidate not rewritten to NAT1To1 IP: %q", candidate)
		}
	}
}

func TestLocalCandidateLogLogsOncePerPeerConnection(t *testing.T) {
	log := newLocalCandidateLog("s1", "initial")
	log.Observe(&webrtc.ICECandidate{Typ: webrtc.ICECandidateTypeHost, Protocol: webrtc.ICEProtocolUDP, Address: "203.150.245.39", Port: 50000})
	log.Observe(nil)
	if !log.logged || len(log.candidates) != 1 {
		t.Fatalf("logged=%v candidates=%v", log.logged, log.candidates)
	}
	// An ICE restart gathers again; it must not append or log a second time.
	log.Observe(&webrtc.ICECandidate{Typ: webrtc.ICECandidateTypeRelay, Protocol: webrtc.ICEProtocolUDP, Address: "203.150.245.38", Port: 3478})
	log.Observe(nil)
	if len(log.candidates) != 1 {
		t.Fatalf("candidates after restart = %v", log.candidates)
	}
	if got := log.candidates[0]; got != "host/udp/203.150.245.39:50000" {
		t.Fatalf("candidate = %q", got)
	}
}
