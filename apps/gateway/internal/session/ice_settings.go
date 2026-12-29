package session

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	pionice "github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/config"
)

const (
	// Pion pion/ice/v4 built-in defaults used to fill unset sibling timeouts
	// when a caller configures only a subset of WEBRTC_ICE_*_TIMEOUT_MS /
	// WEBRTC_ICE_KEEPALIVE_INTERVAL_MS.
	pionDefaultICEDisconnectedTimeout     = 5 * time.Second
	pionDefaultICELiteDisconnectedTimeout = 10 * time.Second
	pionDefaultICEFailedTimeout           = 25 * time.Second
	pionDefaultICEKeepaliveInterval       = 2 * time.Second
)

type resolvedGatewayICESettings struct {
	interfaceFilter        func(string) bool
	ipFilter               func(net.IP) bool
	rewriteRules           []webrtc.ICEAddressRewriteRule
	networkTypes           []webrtc.NetworkType
	includeLoopback        bool
	mdnsMode               pionice.MulticastDNSMode
	srflxAcceptMinWait     time.Duration
	prflxAcceptMinWait     time.Duration
	relayAcceptMinWait     time.Duration
	stunGatherTimeout      time.Duration
	dtlsSkipHelloVerify    bool
	dtlsRetransmitInterval time.Duration
	hasICETimeouts         bool
	iceDisconnectedTimeout time.Duration
	iceFailedTimeout       time.Duration
	iceKeepaliveInterval   time.Duration
	udpMux                 pionice.UDPMux
	tcpMux                 pionice.TCPMux
	ephemeralUDPPortMin    uint16
	ephemeralUDPPortMax    uint16
	iceLite                bool
	iceRenomination        bool
}

func parseWebRTCICEMDNSMode(raw string) (pionice.MulticastDNSMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", config.WebRTCICEMDNSModeDisabled:
		return pionice.MulticastDNSModeDisabled, nil
	case config.WebRTCICEMDNSModeQueryOnly:
		return pionice.MulticastDNSModeQueryOnly, nil
	case config.WebRTCICEMDNSModeQueryAndGather:
		return pionice.MulticastDNSModeQueryAndGather, nil
	default:
		return 0, fmt.Errorf("unknown ICE mDNS mode %q (want disabled|query_only|query_and_gather)", raw)
	}
}

func resolveGatewayICESettings(iceCfg config.WebRTCICEConfig, loopbackOnly bool) (resolvedGatewayICESettings, error) {
	return resolveGatewayICESettingsWithMux(iceCfg, nil, loopbackOnly)
}

func resolveGatewayICESettingsWithMux(iceCfg config.WebRTCICEConfig, mux *iceMuxSet, loopbackOnly bool) (resolvedGatewayICESettings, error) {
	var out resolvedGatewayICESettings

	if len(iceCfg.InterfaceExclude) > 0 {
		out.interfaceFilter = interfaceExcludeFilter(iceCfg.InterfaceExclude)
	}

	if len(iceCfg.IPAllowlist) > 0 {
		filter, err := ipAllowlistFilter(iceCfg.IPAllowlist)
		if err != nil {
			return out, err
		}
		out.ipFilter = filter
	}

	if len(iceCfg.NAT1To1IPs) > 0 {
		out.rewriteRules = nat1To1HostRewriteRules(iceCfg.NAT1To1IPs)
	}

	if len(iceCfg.NetworkTypes) > 0 {
		types := make([]webrtc.NetworkType, 0, len(iceCfg.NetworkTypes))
		for _, raw := range iceCfg.NetworkTypes {
			networkType, err := webrtc.NewNetworkType(raw)
			if err != nil {
				return out, err
			}
			types = append(types, networkType)
		}
		out.networkTypes = types
	}

	mdnsMode, err := parseWebRTCICEMDNSMode(iceCfg.MDNSMode)
	if err != nil {
		return out, err
	}
	out.mdnsMode = mdnsMode

	// Tier 1: fast connect & low overhead
	out.srflxAcceptMinWait = time.Duration(iceCfg.EffectiveSrflxAcceptWaitMS()) * time.Millisecond
	out.prflxAcceptMinWait = time.Duration(iceCfg.EffectivePrflxAcceptWaitMS()) * time.Millisecond
	out.relayAcceptMinWait = time.Duration(iceCfg.EffectiveRelayAcceptWaitMS()) * time.Millisecond
	out.stunGatherTimeout = time.Duration(iceCfg.EffectiveSTUNGatherTimeoutMS()) * time.Millisecond
	out.iceLite = iceCfg.ICELite
	out.dtlsSkipHelloVerify = iceCfg.EffectiveDTLSSkipHelloVerify()
	out.dtlsRetransmitInterval = time.Duration(iceCfg.EffectiveDTLSRetransmitIntervalMS()) * time.Millisecond

	if iceCfg.DisconnectedTimeoutMS > 0 || iceCfg.FailedTimeoutMS > 0 || iceCfg.KeepaliveIntervalMS > 0 {
		out.hasICETimeouts = true
		if iceCfg.DisconnectedTimeoutMS > 0 {
			out.iceDisconnectedTimeout = time.Duration(iceCfg.DisconnectedTimeoutMS) * time.Millisecond
		} else if out.iceLite {
			out.iceDisconnectedTimeout = pionDefaultICELiteDisconnectedTimeout
		} else {
			out.iceDisconnectedTimeout = pionDefaultICEDisconnectedTimeout
		}
		if iceCfg.FailedTimeoutMS > 0 {
			out.iceFailedTimeout = time.Duration(iceCfg.FailedTimeoutMS) * time.Millisecond
		} else {
			out.iceFailedTimeout = pionDefaultICEFailedTimeout
		}
		if iceCfg.KeepaliveIntervalMS > 0 {
			out.iceKeepaliveInterval = time.Duration(iceCfg.KeepaliveIntervalMS) * time.Millisecond
		} else {
			out.iceKeepaliveInterval = pionDefaultICEKeepaliveInterval
		}
	}

	// Tier 3: optional infra/scale muxes, ephemeral port range, ICE-Lite, renomination
	if mux != nil {
		out.udpMux = mux.UDPMux()
		out.tcpMux = mux.TCPMux()
	}

	if iceCfg.UDPPortMin != 0 || iceCfg.UDPPortMax != 0 {
		if iceCfg.UDPPortMin == 0 || iceCfg.UDPPortMax == 0 || iceCfg.UDPPortMin > iceCfg.UDPPortMax {
			return out, fmt.Errorf("invalid ICE ephemeral UDP port range %d-%d: require min>0 and min<=max",
				iceCfg.UDPPortMin, iceCfg.UDPPortMax)
		}
		if out.udpMux == nil {
			out.ephemeralUDPPortMin = iceCfg.UDPPortMin
			out.ephemeralUDPPortMax = iceCfg.UDPPortMax
		}
	}

	out.iceRenomination = iceCfg.ICERenomination

	if loopbackOnly {
		// Keep `go test` strictly on IPv4 loopback with mDNS disabled so
		// Windows Defender Firewall never prompts on LAN or multicast sockets.
		out.includeLoopback = true
		out.mdnsMode = pionice.MulticastDNSModeDisabled
		if out.ipFilter != nil {
			allowlist := out.ipFilter
			out.ipFilter = func(ip net.IP) bool {
				return ip.IsLoopback() && allowlist(ip)
			}
		} else {
			out.ipFilter = func(ip net.IP) bool {
				return ip.IsLoopback()
			}
		}
		if len(out.networkTypes) == 0 {
			if out.tcpMux != nil {
				out.networkTypes = []webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeTCP4}
			} else {
				out.networkTypes = []webrtc.NetworkType{webrtc.NetworkTypeUDP4}
			}
		}
	}

	return out, nil
}

// gatewaySettingEngine applies the ICE gathering limits and Tier 1/Tier 3
// WebRTC tuning knobs from config. Under `go test`, ICE gathering is restricted
// to loopback with mDNS disabled without altering production defaults.
func gatewaySettingEngine(iceCfg config.WebRTCICEConfig) (webrtc.SettingEngine, error) {
	return buildGatewaySettingEngine(iceCfg, nil, testing.Testing())
}

func gatewaySettingEngineWithMux(iceCfg config.WebRTCICEConfig, mux *iceMuxSet) (webrtc.SettingEngine, error) {
	return buildGatewaySettingEngine(iceCfg, mux, testing.Testing())
}

func buildGatewaySettingEngine(iceCfg config.WebRTCICEConfig, mux *iceMuxSet, loopbackOnly bool) (webrtc.SettingEngine, error) {
	var se webrtc.SettingEngine

	resolved, err := resolveGatewayICESettingsWithMux(iceCfg, mux, loopbackOnly)
	if err != nil {
		return se, err
	}

	configureICENet(&se)
	if resolved.interfaceFilter != nil {
		se.SetInterfaceFilter(resolved.interfaceFilter)
	}

	if resolved.ipFilter != nil {
		se.SetIPFilter(resolved.ipFilter)
	}

	if len(resolved.rewriteRules) > 0 {
		if err := se.SetICEAddressRewriteRules(resolved.rewriteRules...); err != nil {
			return se, fmt.Errorf("ICE NAT1To1 rules: %w", err)
		}
	}

	if len(resolved.networkTypes) > 0 {
		se.SetNetworkTypes(resolved.networkTypes)
	}

	if resolved.includeLoopback {
		se.SetIncludeLoopbackCandidate(true)
	}

	if resolved.mdnsMode != 0 {
		se.SetICEMulticastDNSMode(resolved.mdnsMode)
	}

	// Tier 1: ICE acceptance min waits, STUN gather timeout, DTLS handshake tuning
	se.SetSrflxAcceptanceMinWait(resolved.srflxAcceptMinWait)
	se.SetPrflxAcceptanceMinWait(resolved.prflxAcceptMinWait)
	se.SetRelayAcceptanceMinWait(resolved.relayAcceptMinWait)
	se.SetSTUNGatherTimeout(resolved.stunGatherTimeout)
	se.SetDTLSInsecureSkipHelloVerify(resolved.dtlsSkipHelloVerify)
	se.SetDTLSRetransmissionInterval(resolved.dtlsRetransmitInterval)

	if resolved.hasICETimeouts {
		se.SetICETimeouts(resolved.iceDisconnectedTimeout, resolved.iceFailedTimeout, resolved.iceKeepaliveInterval)
	}

	// Tier 3: shared ICE muxes, ephemeral UDP port range, ICE-Lite, renomination
	if resolved.udpMux != nil {
		se.SetICEUDPMux(resolved.udpMux)
	} else if resolved.ephemeralUDPPortMin > 0 && resolved.ephemeralUDPPortMax >= resolved.ephemeralUDPPortMin {
		if err := se.SetEphemeralUDPPortRange(resolved.ephemeralUDPPortMin, resolved.ephemeralUDPPortMax); err != nil {
			return se, fmt.Errorf("ICE ephemeral UDP port range: %w", err)
		}
	}

	if resolved.tcpMux != nil {
		se.SetICETCPMux(resolved.tcpMux)
	}

	if resolved.iceLite {
		se.SetLite(true)
	}

	if resolved.iceRenomination {
		if err := se.SetICERenomination(); err != nil {
			return se, fmt.Errorf("ICE renomination: %w", err)
		}
	}

	return se, nil
}

// interfaceExcludeFilter keeps an interface unless its name starts with one of
// the (case-insensitive) prefixes.
func interfaceExcludeFilter(prefixes []string) func(string) bool {
	lowered := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		if prefix = strings.ToLower(strings.TrimSpace(prefix)); prefix != "" {
			lowered = append(lowered, prefix)
		}
	}
	return func(name string) bool {
		name = strings.ToLower(name)
		for _, prefix := range lowered {
			if strings.HasPrefix(name, prefix) {
				return false
			}
		}
		return true
	}
}

// ipAllowlistFilter keeps a local address only when it falls inside one of the
// configured IPs/CIDRs.
func ipAllowlistFilter(entries []string) (func(net.IP) bool, error) {
	prefixes := make([]netip.Prefix, 0, len(entries))
	for _, entry := range entries {
		var prefix netip.Prefix
		var err error
		if strings.Contains(entry, "/") {
			prefix, err = netip.ParsePrefix(entry)
		} else {
			var addr netip.Addr
			addr, err = netip.ParseAddr(entry)
			prefix = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
		}
		if err != nil {
			return nil, fmt.Errorf("ICE IP allowlist entry %q: %w", entry, err)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return func(ip net.IP) bool {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			return false
		}
		addr = addr.Unmap()
		for _, prefix := range prefixes {
			if prefix.Contains(addr) {
				return true
			}
		}
		return false
	}, nil
}

// nat1To1HostRewriteRules mirrors Pion's legacy SetNAT1To1IPs(ips, host):
// "public/local" entries map one local IP, bare entries replace every other
// host address.
func nat1To1HostRewriteRules(entries []string) []webrtc.ICEAddressRewriteRule {
	rules := make([]webrtc.ICEAddressRewriteRule, 0, len(entries)+1)
	var catchAll []string
	for _, entry := range entries {
		external, local, hasLocal := strings.Cut(entry, "/")
		if hasLocal {
			rules = append(rules, webrtc.ICEAddressRewriteRule{
				External:        []string{external},
				Local:           local,
				AsCandidateType: webrtc.ICECandidateTypeHost,
				Mode:            webrtc.ICEAddressRewriteReplace,
			})
		}
		catchAll = append(catchAll, external)
	}
	if len(catchAll) > 0 {
		rules = append(rules, webrtc.ICEAddressRewriteRule{
			External:        catchAll,
			AsCandidateType: webrtc.ICECandidateTypeHost,
			Mode:            webrtc.ICEAddressRewriteReplace,
		})
	}
	return rules
}

// localCandidateLog collects a PeerConnection's gathered candidates and logs
// them in one line when gathering first completes. An ICE restart on the same
// PeerConnection does not log again.
type localCandidateLog struct {
	sessionID string
	label     string

	mu         sync.Mutex
	candidates []string
	logged     bool
}

func newLocalCandidateLog(sessionID, label string) *localCandidateLog {
	return &localCandidateLog{sessionID: sessionID, label: label}
}

// Observe takes every OnICECandidate callback, including the nil that ends
// gathering.
func (l *localCandidateLog) Observe(candidate *webrtc.ICECandidate) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.logged {
		return
	}
	if candidate != nil {
		l.candidates = append(l.candidates, fmt.Sprintf("%s/%s/%s:%d",
			candidate.Typ.String(), candidate.Protocol.String(), candidate.Address, candidate.Port))
		return
	}
	l.logged = true
	fmt.Printf("[%s] ice_local_candidates pc=%s count=%d candidates=%s\n",
		l.sessionID, l.label, len(l.candidates), strings.Join(l.candidates, ","))
}
