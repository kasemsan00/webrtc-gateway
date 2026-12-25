package config

import (
	"reflect"
	"strings"
	"testing"
)

func clearWebRTCICEEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"WEBRTC_ICE_INTERFACE_EXCLUDE",
		"WEBRTC_ICE_IP_ALLOWLIST",
		"WEBRTC_ICE_NAT1TO1_IPS",
		"WEBRTC_ICE_NETWORK_TYPES",
		"WEBRTC_ICE_SRFLX_ACCEPT_WAIT_MS",
		"WEBRTC_ICE_PRFLX_ACCEPT_WAIT_MS",
		"WEBRTC_ICE_RELAY_ACCEPT_WAIT_MS",
		"WEBRTC_DTLS_SKIP_HELLO_VERIFY",
		"WEBRTC_DTLS_RETRANSMIT_INTERVAL_MS",
		"WEBRTC_ICE_MDNS_MODE",
		"WEBRTC_ICE_STUN_GATHER_TIMEOUT_MS",
		"WEBRTC_ICE_DISCONNECTED_TIMEOUT_MS",
		"WEBRTC_ICE_FAILED_TIMEOUT_MS",
		"WEBRTC_ICE_KEEPALIVE_INTERVAL_MS",
		"WEBRTC_ICE_UDP_MUX_PORT",
		"WEBRTC_ICE_TCP_MUX_PORT",
		"WEBRTC_ICE_UDP_PORT_MIN",
		"WEBRTC_ICE_UDP_PORT_MAX",
		"WEBRTC_ICE_LITE",
		"WEBRTC_ICE_RENOMINATION",
	} {
		t.Setenv(key, "")
	}
}

func TestWebRTCICEConfigDefaults(t *testing.T) {
	clearWebRTCICEEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	ice := cfg.SIP.WebRTCICE
	if !reflect.DeepEqual(ice.InterfaceExclude, DefaultWebRTCICEInterfaceExclude) {
		t.Fatalf("InterfaceExclude = %v, want defaults", ice.InterfaceExclude)
	}
	if ice.IPAllowlist != nil || ice.NAT1To1IPs != nil {
		t.Fatalf("expected no IP allowlist or NAT1To1 by default, got %v / %v", ice.IPAllowlist, ice.NAT1To1IPs)
	}
	if !reflect.DeepEqual(ice.NetworkTypes, []string{"udp4"}) {
		t.Fatalf("NetworkTypes = %v, want [udp4]", ice.NetworkTypes)
	}

	// Tier 1 defaults
	if got := ice.EffectiveSrflxAcceptWaitMS(); got != DefaultWebRTCICESrflxAcceptWaitMS {
		t.Fatalf("SrflxAcceptWaitMS = %d, want %d", got, DefaultWebRTCICESrflxAcceptWaitMS)
	}
	if got := ice.EffectivePrflxAcceptWaitMS(); got != DefaultWebRTCICEPrflxAcceptWaitMS {
		t.Fatalf("PrflxAcceptWaitMS = %d, want %d", got, DefaultWebRTCICEPrflxAcceptWaitMS)
	}
	if got := ice.EffectiveRelayAcceptWaitMS(); got != DefaultWebRTCICERelayAcceptWaitMS {
		t.Fatalf("RelayAcceptWaitMS = %d, want %d", got, DefaultWebRTCICERelayAcceptWaitMS)
	}
	if !ice.EffectiveDTLSSkipHelloVerify() {
		t.Fatal("expected DTLSSkipHelloVerify=true by default when ICE-Lite is disabled")
	}
	if got := ice.EffectiveDTLSRetransmitIntervalMS(); got != DefaultWebRTCDTLSRetransmitIntervalMS {
		t.Fatalf("DTLSRetransmitIntervalMS = %d, want %d", got, DefaultWebRTCDTLSRetransmitIntervalMS)
	}
	if got := ice.EffectiveMDNSMode(); got != WebRTCICEMDNSModeDisabled {
		t.Fatalf("MDNSMode = %q, want %q", got, WebRTCICEMDNSModeDisabled)
	}
	if got := ice.EffectiveSTUNGatherTimeoutMS(); got != DefaultWebRTCICESTUNGatherTimeoutMS {
		t.Fatalf("STUNGatherTimeoutMS = %d, want %d", got, DefaultWebRTCICESTUNGatherTimeoutMS)
	}
	if ice.DisconnectedTimeoutMS != 0 || ice.FailedTimeoutMS != 0 || ice.KeepaliveIntervalMS != 0 {
		t.Fatalf("expected optional ICE timeouts unset (0), got %d/%d/%d",
			ice.DisconnectedTimeoutMS, ice.FailedTimeoutMS, ice.KeepaliveIntervalMS)
	}

	// Tier 3 defaults (all disabled)
	if ice.UDPMuxPort != 0 || ice.TCPMuxPort != 0 || ice.UDPPortMin != 0 || ice.UDPPortMax != 0 || ice.ICELite || ice.ICERenomination {
		t.Fatalf("expected Tier 3 options disabled by default, got %+v", ice)
	}
}

func TestWebRTCICEConfigOverrides(t *testing.T) {
	clearWebRTCICEEnv(t)
	t.Setenv("WEBRTC_ICE_INTERFACE_EXCLUDE", "Docker, tailscale")
	t.Setenv("WEBRTC_ICE_IP_ALLOWLIST", "203.150.245.39, 10.0.0.0/8 ,bogus,10.1.2.3/16")
	t.Setenv("WEBRTC_ICE_NAT1TO1_IPS", "203.0.113.10,198.51.100.1/10.0.0.5,nope")
	t.Setenv("WEBRTC_ICE_NETWORK_TYPES", "udp4,TCP4,udp4,sctp")

	ice := webrtcICEConfigFromEnv()
	if want := []string{"docker", "tailscale"}; !reflect.DeepEqual(ice.InterfaceExclude, want) {
		t.Fatalf("InterfaceExclude = %v, want %v", ice.InterfaceExclude, want)
	}
	if want := []string{"203.150.245.39/32", "10.0.0.0/8", "10.1.0.0/16"}; !reflect.DeepEqual(ice.IPAllowlist, want) {
		t.Fatalf("IPAllowlist = %v, want %v", ice.IPAllowlist, want)
	}
	if want := []string{"203.0.113.10", "198.51.100.1/10.0.0.5"}; !reflect.DeepEqual(ice.NAT1To1IPs, want) {
		t.Fatalf("NAT1To1IPs = %v, want %v", ice.NAT1To1IPs, want)
	}
	if want := []string{"udp4", "tcp4"}; !reflect.DeepEqual(ice.NetworkTypes, want) {
		t.Fatalf("NetworkTypes = %v, want %v", ice.NetworkTypes, want)
	}
}

func TestWebRTCICEConfigDisableValues(t *testing.T) {
	clearWebRTCICEEnv(t)
	t.Setenv("WEBRTC_ICE_INTERFACE_EXCLUDE", "none")
	t.Setenv("WEBRTC_ICE_NETWORK_TYPES", "all")

	ice := webrtcICEConfigFromEnv()
	if ice.InterfaceExclude != nil {
		t.Fatalf("InterfaceExclude = %v, want nil for none", ice.InterfaceExclude)
	}
	if ice.NetworkTypes != nil {
		t.Fatalf("NetworkTypes = %v, want nil (Pion default) for all", ice.NetworkTypes)
	}
	wantSummary := "iface_exclude=- ip_allow=- nat1to1=- networks=all mdns=disabled accept_ms=150/200/400 stun_ms=2000 dtls_skip_verify=true dtls_rtx_ms=400"
	if got := ice.Summary(); got != wantSummary {
		t.Fatalf("Summary() = %q, want %q", got, wantSummary)
	}
}

func TestWebRTCICENetworkTypesAllInvalidFallsBackToDefault(t *testing.T) {
	clearWebRTCICEEnv(t)
	t.Setenv("WEBRTC_ICE_NETWORK_TYPES", "sctp")

	if got := webrtcICENetworkTypesFromEnv(); !reflect.DeepEqual(got, DefaultWebRTCICENetworkTypes) {
		t.Fatalf("NetworkTypes = %v, want default %v", got, DefaultWebRTCICENetworkTypes)
	}
}

func TestWebRTCICEConfigTier1Parsing(t *testing.T) {
	t.Run("explicit zero accept waits and custom Tier 1 tuning", func(t *testing.T) {
		clearWebRTCICEEnv(t)
		t.Setenv("WEBRTC_ICE_SRFLX_ACCEPT_WAIT_MS", "0")
		t.Setenv("WEBRTC_ICE_PRFLX_ACCEPT_WAIT_MS", "0")
		t.Setenv("WEBRTC_ICE_RELAY_ACCEPT_WAIT_MS", "0")
		t.Setenv("WEBRTC_DTLS_SKIP_HELLO_VERIFY", "false")
		t.Setenv("WEBRTC_DTLS_RETRANSMIT_INTERVAL_MS", "250")
		t.Setenv("WEBRTC_ICE_MDNS_MODE", "Query_Only")
		t.Setenv("WEBRTC_ICE_STUN_GATHER_TIMEOUT_MS", "1200")
		t.Setenv("WEBRTC_ICE_DISCONNECTED_TIMEOUT_MS", "3000")
		t.Setenv("WEBRTC_ICE_FAILED_TIMEOUT_MS", "15000")
		t.Setenv("WEBRTC_ICE_KEEPALIVE_INTERVAL_MS", "1000")

		ice := webrtcICEConfigFromEnv()
		if ice.EffectiveSrflxAcceptWaitMS() != 0 || ice.EffectivePrflxAcceptWaitMS() != 0 || ice.EffectiveRelayAcceptWaitMS() != 0 {
			t.Fatalf("expected 0ms immediate acceptance, got %d/%d/%d",
				ice.EffectiveSrflxAcceptWaitMS(), ice.EffectivePrflxAcceptWaitMS(), ice.EffectiveRelayAcceptWaitMS())
		}
		if ice.EffectiveDTLSSkipHelloVerify() {
			t.Fatal("expected DTLSSkipHelloVerify=false")
		}
		if ice.EffectiveDTLSRetransmitIntervalMS() != 250 {
			t.Fatalf("DTLSRetransmitIntervalMS = %d, want 250", ice.EffectiveDTLSRetransmitIntervalMS())
		}
		if ice.EffectiveMDNSMode() != WebRTCICEMDNSModeQueryOnly {
			t.Fatalf("MDNSMode = %q, want %q", ice.EffectiveMDNSMode(), WebRTCICEMDNSModeQueryOnly)
		}
		if ice.EffectiveSTUNGatherTimeoutMS() != 1200 {
			t.Fatalf("STUNGatherTimeoutMS = %d, want 1200", ice.EffectiveSTUNGatherTimeoutMS())
		}
		if ice.DisconnectedTimeoutMS != 3000 || ice.FailedTimeoutMS != 15000 || ice.KeepaliveIntervalMS != 1000 {
			t.Fatalf("ICE timeouts = %d/%d/%d, want 3000/15000/1000",
				ice.DisconnectedTimeoutMS, ice.FailedTimeoutMS, ice.KeepaliveIntervalMS)
		}
		if !strings.Contains(ice.Summary(), "ice_timeouts_ms=3000/15000/1000") {
			t.Fatalf("Summary() missing ice_timeouts_ms: %q", ice.Summary())
		}
	})

	t.Run("negative and invalid Tier 1 values fall back to safe defaults", func(t *testing.T) {
		clearWebRTCICEEnv(t)
		t.Setenv("WEBRTC_ICE_SRFLX_ACCEPT_WAIT_MS", "-10")
		t.Setenv("WEBRTC_ICE_PRFLX_ACCEPT_WAIT_MS", "nope")
		t.Setenv("WEBRTC_ICE_RELAY_ACCEPT_WAIT_MS", "-1")
		t.Setenv("WEBRTC_DTLS_SKIP_HELLO_VERIFY", "maybe")
		t.Setenv("WEBRTC_DTLS_RETRANSMIT_INTERVAL_MS", "0")
		t.Setenv("WEBRTC_ICE_MDNS_MODE", "broadcast")
		t.Setenv("WEBRTC_ICE_STUN_GATHER_TIMEOUT_MS", "-5")
		t.Setenv("WEBRTC_ICE_DISCONNECTED_TIMEOUT_MS", "-1")
		t.Setenv("WEBRTC_ICE_FAILED_TIMEOUT_MS", "abc")
		t.Setenv("WEBRTC_ICE_KEEPALIVE_INTERVAL_MS", "-50")

		ice := webrtcICEConfigFromEnv()
		if ice.EffectiveSrflxAcceptWaitMS() != 150 || ice.EffectivePrflxAcceptWaitMS() != 200 || ice.EffectiveRelayAcceptWaitMS() != 400 {
			t.Fatalf("accept waits = %d/%d/%d, want 150/200/400",
				ice.EffectiveSrflxAcceptWaitMS(), ice.EffectivePrflxAcceptWaitMS(), ice.EffectiveRelayAcceptWaitMS())
		}
		if !ice.EffectiveDTLSSkipHelloVerify() {
			t.Fatal("expected invalid DTLSSkipHelloVerify to default true")
		}
		if ice.EffectiveDTLSRetransmitIntervalMS() != 400 {
			t.Fatalf("DTLSRetransmitIntervalMS = %d, want 400", ice.EffectiveDTLSRetransmitIntervalMS())
		}
		if ice.EffectiveMDNSMode() != WebRTCICEMDNSModeDisabled {
			t.Fatalf("MDNSMode = %q, want %q", ice.EffectiveMDNSMode(), WebRTCICEMDNSModeDisabled)
		}
		if ice.EffectiveSTUNGatherTimeoutMS() != 2000 {
			t.Fatalf("STUNGatherTimeoutMS = %d, want 2000", ice.EffectiveSTUNGatherTimeoutMS())
		}
		if ice.DisconnectedTimeoutMS != 0 || ice.FailedTimeoutMS != 0 || ice.KeepaliveIntervalMS != 0 {
			t.Fatalf("expected invalid ICE timeouts to reset to 0, got %d/%d/%d",
				ice.DisconnectedTimeoutMS, ice.FailedTimeoutMS, ice.KeepaliveIntervalMS)
		}
	})
}

func TestWebRTCICEConfigTier3ParsingAndInvariants(t *testing.T) {
	t.Run("ICE-Lite forces DTLSSkipHelloVerify false even when explicitly true", func(t *testing.T) {
		clearWebRTCICEEnv(t)
		t.Setenv("WEBRTC_ICE_LITE", "true")
		t.Setenv("WEBRTC_DTLS_SKIP_HELLO_VERIFY", "true")

		ice := webrtcICEConfigFromEnv()
		if !ice.ICELite {
			t.Fatal("expected ICELite=true")
		}
		if ice.EffectiveDTLSSkipHelloVerify() {
			t.Fatal("ICE-Lite MUST force DTLSSkipHelloVerify=false")
		}
		if ice.DTLSSkipHelloVerify == nil || *ice.DTLSSkipHelloVerify {
			t.Fatalf("stored DTLSSkipHelloVerify = %v, want false", ice.DTLSSkipHelloVerify)
		}
	})

	t.Run("ICE-Lite defaults DTLSSkipHelloVerify to false when unset", func(t *testing.T) {
		clearWebRTCICEEnv(t)
		t.Setenv("WEBRTC_ICE_LITE", "true")

		ice := webrtcICEConfigFromEnv()
		if ice.EffectiveDTLSSkipHelloVerify() {
			t.Fatal("expected DTLSSkipHelloVerify=false with ICE-Lite")
		}
	})

	t.Run("mux ports, port range, renomination, and summary", func(t *testing.T) {
		clearWebRTCICEEnv(t)
		t.Setenv("WEBRTC_ICE_UDP_MUX_PORT", "8443")
		t.Setenv("WEBRTC_ICE_TCP_MUX_PORT", "8444")
		t.Setenv("WEBRTC_ICE_UDP_PORT_MIN", "40000")
		t.Setenv("WEBRTC_ICE_UDP_PORT_MAX", "40100")
		t.Setenv("WEBRTC_ICE_LITE", "true")
		t.Setenv("WEBRTC_ICE_RENOMINATION", "true")

		ice := webrtcICEConfigFromEnv()
		if ice.UDPMuxPort != 8443 || ice.TCPMuxPort != 8444 {
			t.Fatalf("mux ports = %d/%d, want 8443/8444", ice.UDPMuxPort, ice.TCPMuxPort)
		}
		if !reflect.DeepEqual(ice.NetworkTypes, []string{"udp4", "tcp4"}) {
			t.Fatalf("NetworkTypes with TCP mux enabled and unset env = %v, want [udp4 tcp4]", ice.NetworkTypes)
		}
		if ice.UDPPortMin != 40000 || ice.UDPPortMax != 40100 {
			t.Fatalf("UDP port range = %d-%d, want 40000-40100", ice.UDPPortMin, ice.UDPPortMax)
		}
		if !ice.ICELite || !ice.ICERenomination {
			t.Fatalf("expected ICELite=true ICERenomination=true, got %v/%v", ice.ICELite, ice.ICERenomination)
		}
		summary := ice.Summary()
		for _, fragment := range []string{"udp_mux=8443", "tcp_mux=8444", "udp_ports=40000-40100", "lite=true", "renomination=true", "dtls_skip_verify=false"} {
			if !strings.Contains(summary, fragment) {
				t.Fatalf("Summary() = %q, missing %q", summary, fragment)
			}
		}
	})

	t.Run("invalid mux ports and UDP port ranges disable cleanly", func(t *testing.T) {
		cases := []struct {
			name   string
			minEnv string
			maxEnv string
			wantLo uint16
			wantHi uint16
		}{
			{name: "single port valid", minEnv: "41000", maxEnv: "41000", wantLo: 41000, wantHi: 41000},
			{name: "both zero disabled", minEnv: "0", maxEnv: "0", wantLo: 0, wantHi: 0},
			{name: "inverted range", minEnv: "41000", maxEnv: "40000", wantLo: 0, wantHi: 0},
			{name: "only min set", minEnv: "40000", maxEnv: "", wantLo: 0, wantHi: 0},
			{name: "only max set", minEnv: "", maxEnv: "40100", wantLo: 0, wantHi: 0},
			{name: "zero min non-zero max", minEnv: "0", maxEnv: "40100", wantLo: 0, wantHi: 0},
			{name: "above 65535", minEnv: "40000", maxEnv: "70000", wantLo: 0, wantHi: 0},
			{name: "non-numeric", minEnv: "abc", maxEnv: "40100", wantLo: 0, wantHi: 0},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				clearWebRTCICEEnv(t)
				t.Setenv("WEBRTC_ICE_UDP_PORT_MIN", tc.minEnv)
				t.Setenv("WEBRTC_ICE_UDP_PORT_MAX", tc.maxEnv)
				ice := webrtcICEConfigFromEnv()
				if ice.UDPPortMin != tc.wantLo || ice.UDPPortMax != tc.wantHi {
					t.Fatalf("UDPPortRange = %d-%d, want %d-%d", ice.UDPPortMin, ice.UDPPortMax, tc.wantLo, tc.wantHi)
				}
			})
		}

		clearWebRTCICEEnv(t)
		t.Setenv("WEBRTC_ICE_UDP_MUX_PORT", "70000")
		t.Setenv("WEBRTC_ICE_TCP_MUX_PORT", "-5")
		ice := webrtcICEConfigFromEnv()
		if ice.UDPMuxPort != 0 || ice.TCPMuxPort != 0 {
			t.Fatalf("expected invalid mux ports to disable (0), got %d/%d", ice.UDPMuxPort, ice.TCPMuxPort)
		}
	})

	t.Run("zero struct effective helpers enforce safe defaults and ICE-Lite invariant", func(t *testing.T) {
		var zero WebRTCICEConfig
		if zero.EffectiveSrflxAcceptWaitMS() != 150 || zero.EffectivePrflxAcceptWaitMS() != 200 || zero.EffectiveRelayAcceptWaitMS() != 400 {
			t.Fatal("zero struct accept waits did not return defaults")
		}
		if !zero.EffectiveDTLSSkipHelloVerify() {
			t.Fatal("zero struct should default DTLSSkipHelloVerify to true")
		}
		if zero.EffectiveDTLSRetransmitIntervalMS() != 400 || zero.EffectiveSTUNGatherTimeoutMS() != 2000 || zero.EffectiveMDNSMode() != WebRTCICEMDNSModeDisabled {
			t.Fatal("zero struct Tier 1 effective helpers did not return defaults")
		}

		yes := true
		liteWithSkip := WebRTCICEConfig{ICELite: true, DTLSSkipHelloVerify: &yes}
		if liteWithSkip.EffectiveDTLSSkipHelloVerify() {
			t.Fatal("EffectiveDTLSSkipHelloVerify must force false when ICELite is true")
		}
	})
}
