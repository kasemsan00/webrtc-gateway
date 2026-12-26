package config

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// DefaultWebRTCICEInterfaceExclude lists interface-name prefixes that are
// skipped when gathering host candidates. They are container, VM, and overlay
// bridges whose addresses a remote client can never reach; advertising them
// only adds dead candidate pairs that the browser checks before the real one.
var DefaultWebRTCICEInterfaceExclude = []string{
	"docker", "br-", "veth", "virbr", "vnet", "vmnet", "vboxnet", "lxcbr", "lxdbr",
	"podman", "cni", "flannel", "cali", "cilium", "weave", "kube-",
}

// DefaultWebRTCICENetworkTypes keeps host and srflx gathering on IPv4 UDP.
// TURN relay candidates are UDP relay endpoints whatever the client-to-TURN
// transport is, so turn:?transport=tcp and turns: keep working. When an
// ICE-TCP mux is configured and WEBRTC_ICE_NETWORK_TYPES is unset, tcp4 is
// appended automatically.
var DefaultWebRTCICENetworkTypes = []string{"udp4"}

const (
	DefaultWebRTCICESrflxAcceptWaitMS     = 150
	DefaultWebRTCICEPrflxAcceptWaitMS     = 200
	DefaultWebRTCICERelayAcceptWaitMS     = 400
	DefaultWebRTCDTLSRetransmitIntervalMS = 400
	DefaultWebRTCICESTUNGatherTimeoutMS   = 2000

	WebRTCICEMDNSModeDisabled       = "disabled"
	WebRTCICEMDNSModeQueryOnly      = "query_only"
	WebRTCICEMDNSModeQueryAndGather = "query_and_gather"
	DefaultWebRTCICEMDNSMode        = WebRTCICEMDNSModeDisabled
)

var validWebRTCICENetworkTypes = map[string]bool{"udp4": true, "udp6": true, "tcp4": true, "tcp6": true}

// WebRTCICEConfig configures ICE candidate gathering, acceptance waits, DTLS
// handshake tuning, and optional scale/transport muxes for every gateway
// PeerConnection. Empty filter slices mean "no restriction" (Pion's own
// behaviour); Tier 1 tuning knobs carry safe low-latency defaults and Tier 3
// mux/port-range/lite/renomination knobs default to off.
type WebRTCICEConfig struct {
	InterfaceExclude []string // Interface-name prefixes skipped for host candidates (WEBRTC_ICE_INTERFACE_EXCLUDE)
	IPAllowlist      []string // Local IPs/CIDRs kept for host candidates, normalized to CIDR (WEBRTC_ICE_IP_ALLOWLIST)
	NAT1To1IPs       []string // Public IPs advertised in place of host IPs: "public" or "public/local" (WEBRTC_ICE_NAT1TO1_IPS)
	NetworkTypes     []string // udp4|udp6|tcp4|tcp6; empty means all (WEBRTC_ICE_NETWORK_TYPES)

	// Tier 1: fast connect & low overhead
	SrflxAcceptWaitMS        *int   // Min wait before nominating srflx candidate in ms; 0=immediate, nil/negative=default 150 (WEBRTC_ICE_SRFLX_ACCEPT_WAIT_MS)
	PrflxAcceptWaitMS        *int   // Min wait before nominating prflx candidate in ms; 0=immediate, nil/negative=default 200 (WEBRTC_ICE_PRFLX_ACCEPT_WAIT_MS)
	RelayAcceptWaitMS        *int   // Min wait before nominating relay candidate in ms; 0=immediate, nil/negative=default 400 (WEBRTC_ICE_RELAY_ACCEPT_WAIT_MS)
	DTLSSkipHelloVerify      *bool  // Skip DTLS HelloVerifyRequest when not ICE-Lite; default true, forced false if ICELite=true (WEBRTC_DTLS_SKIP_HELLO_VERIFY)
	DTLSRetransmitIntervalMS int    // DTLS flight retransmission interval in ms; <=0 uses default 400 (WEBRTC_DTLS_RETRANSMIT_INTERVAL_MS)
	MDNSMode                 string // disabled|query_only|query_and_gather; default disabled (WEBRTC_ICE_MDNS_MODE)
	STUNGatherTimeoutMS      int    // STUN binding timeout while gathering srflx in ms; <=0 uses default 2000 (WEBRTC_ICE_STUN_GATHER_TIMEOUT_MS)
	DisconnectedTimeoutMS    int    // Optional ICE disconnected timeout in ms; <=0 keeps Pion default (WEBRTC_ICE_DISCONNECTED_TIMEOUT_MS)
	FailedTimeoutMS          int    // Optional ICE failed timeout in ms; <=0 keeps Pion default (WEBRTC_ICE_FAILED_TIMEOUT_MS)
	KeepaliveIntervalMS      int    // Optional ICE keepalive interval in ms; <=0 keeps Pion default (WEBRTC_ICE_KEEPALIVE_INTERVAL_MS)

	// Tier 3: infra/scale opt-in (disabled by default)
	UDPMuxPort      int    // Single-port ICE UDP mux listen port; 0=disabled (WEBRTC_ICE_UDP_MUX_PORT)
	TCPMuxPort      int    // Passive ICE TCP mux listen port; 0=disabled (WEBRTC_ICE_TCP_MUX_PORT)
	UDPPortMin      uint16 // Ephemeral ICE UDP port range min; 0=Pion default (WEBRTC_ICE_UDP_PORT_MIN)
	UDPPortMax      uint16 // Ephemeral ICE UDP port range max; 0=Pion default (WEBRTC_ICE_UDP_PORT_MAX)
	ICELite         bool   // Enable ICE-Lite mode (forces DTLSSkipHelloVerify=false) (WEBRTC_ICE_LITE)
	ICERenomination bool   // Enable automatic ICE renomination (WEBRTC_ICE_RENOMINATION)
}

// EffectiveSrflxAcceptWaitMS returns the configured srflx acceptance min wait
// in milliseconds, falling back to DefaultWebRTCICESrflxAcceptWaitMS when unset
// or negative. Zero is preserved for immediate acceptance.
func (c WebRTCICEConfig) EffectiveSrflxAcceptWaitMS() int {
	if c.SrflxAcceptWaitMS == nil || *c.SrflxAcceptWaitMS < 0 {
		return DefaultWebRTCICESrflxAcceptWaitMS
	}
	return *c.SrflxAcceptWaitMS
}

// EffectivePrflxAcceptWaitMS returns the configured prflx acceptance min wait
// in milliseconds, falling back to DefaultWebRTCICEPrflxAcceptWaitMS when unset
// or negative. Zero is preserved for immediate acceptance.
func (c WebRTCICEConfig) EffectivePrflxAcceptWaitMS() int {
	if c.PrflxAcceptWaitMS == nil || *c.PrflxAcceptWaitMS < 0 {
		return DefaultWebRTCICEPrflxAcceptWaitMS
	}
	return *c.PrflxAcceptWaitMS
}

// EffectiveRelayAcceptWaitMS returns the configured relay acceptance min wait
// in milliseconds, falling back to DefaultWebRTCICERelayAcceptWaitMS when unset
// or negative. Zero is preserved for immediate acceptance.
func (c WebRTCICEConfig) EffectiveRelayAcceptWaitMS() int {
	if c.RelayAcceptWaitMS == nil || *c.RelayAcceptWaitMS < 0 {
		return DefaultWebRTCICERelayAcceptWaitMS
	}
	return *c.RelayAcceptWaitMS
}

// EffectiveDTLSSkipHelloVerify returns whether DTLS HelloVerifyRequest is
// skipped. It is always forced false when ICE-Lite is enabled.
func (c WebRTCICEConfig) EffectiveDTLSSkipHelloVerify() bool {
	if c.ICELite {
		return false
	}
	if c.DTLSSkipHelloVerify == nil {
		return true
	}
	return *c.DTLSSkipHelloVerify
}

// EffectiveDTLSRetransmitIntervalMS returns the DTLS retransmission interval in
// milliseconds, falling back to DefaultWebRTCDTLSRetransmitIntervalMS when <= 0.
func (c WebRTCICEConfig) EffectiveDTLSRetransmitIntervalMS() int {
	if c.DTLSRetransmitIntervalMS <= 0 {
		return DefaultWebRTCDTLSRetransmitIntervalMS
	}
	return c.DTLSRetransmitIntervalMS
}

// EffectiveMDNSMode returns the normalized mDNS mode string, defaulting to
// WebRTCICEMDNSModeDisabled when empty.
func (c WebRTCICEConfig) EffectiveMDNSMode() string {
	mode := strings.ToLower(strings.TrimSpace(c.MDNSMode))
	if mode == "" {
		return DefaultWebRTCICEMDNSMode
	}
	return mode
}

// EffectiveSTUNGatherTimeoutMS returns the STUN gathering timeout in
// milliseconds, falling back to DefaultWebRTCICESTUNGatherTimeoutMS when <= 0.
func (c WebRTCICEConfig) EffectiveSTUNGatherTimeoutMS() int {
	if c.STUNGatherTimeoutMS <= 0 {
		return DefaultWebRTCICESTUNGatherTimeoutMS
	}
	return c.STUNGatherTimeoutMS
}

// Summary is the one-line form used by Display and session logs.
func (c WebRTCICEConfig) Summary() string {
	list := func(values []string) string {
		if len(values) == 0 {
			return "-"
		}
		return strings.Join(values, ",")
	}
	networks := list(c.NetworkTypes)
	if len(c.NetworkTypes) == 0 {
		networks = "all"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "iface_exclude=%s ip_allow=%s nat1to1=%s networks=%s mdns=%s accept_ms=%d/%d/%d stun_ms=%d dtls_skip_verify=%v dtls_rtx_ms=%d",
		list(c.InterfaceExclude),
		list(c.IPAllowlist),
		list(c.NAT1To1IPs),
		networks,
		c.EffectiveMDNSMode(),
		c.EffectiveSrflxAcceptWaitMS(),
		c.EffectivePrflxAcceptWaitMS(),
		c.EffectiveRelayAcceptWaitMS(),
		c.EffectiveSTUNGatherTimeoutMS(),
		c.EffectiveDTLSSkipHelloVerify(),
		c.EffectiveDTLSRetransmitIntervalMS(),
	)
	if c.DisconnectedTimeoutMS > 0 || c.FailedTimeoutMS > 0 || c.KeepaliveIntervalMS > 0 {
		fmt.Fprintf(&b, " ice_timeouts_ms=%d/%d/%d",
			c.DisconnectedTimeoutMS, c.FailedTimeoutMS, c.KeepaliveIntervalMS)
	}
	if c.UDPMuxPort > 0 {
		fmt.Fprintf(&b, " udp_mux=%d", c.UDPMuxPort)
	}
	if c.TCPMuxPort > 0 {
		fmt.Fprintf(&b, " tcp_mux=%d", c.TCPMuxPort)
	}
	if c.UDPPortMin > 0 && c.UDPPortMax >= c.UDPPortMin {
		fmt.Fprintf(&b, " udp_ports=%d-%d", c.UDPPortMin, c.UDPPortMax)
	}
	if c.ICELite {
		b.WriteString(" lite=true")
	}
	if c.ICERenomination {
		b.WriteString(" renomination=true")
	}
	return b.String()
}

func webrtcICEConfigFromEnv() WebRTCICEConfig {
	iceLite := webrtcEnvBool("WEBRTC_ICE_LITE", false)
	udpMuxPort := webrtcEnvOptionalPort("WEBRTC_ICE_UDP_MUX_PORT")
	tcpMuxPort := webrtcEnvOptionalPort("WEBRTC_ICE_TCP_MUX_PORT")
	udpPortMin, udpPortMax := webrtcICEUDPPortRangeFromEnv()
	if udpMuxPort > 0 && udpPortMin > 0 && udpPortMax >= udpPortMin {
		fmt.Printf("Warning: WEBRTC_ICE_UDP_MUX_PORT=%d is set; WEBRTC_ICE_UDP_PORT_MIN/MAX (%d-%d) will not be applied\n",
			udpMuxPort, udpPortMin, udpPortMax)
	}

	return WebRTCICEConfig{
		InterfaceExclude:         webrtcICEInterfaceExcludeFromEnv(),
		IPAllowlist:              webrtcICEIPAllowlistFromEnv(),
		NAT1To1IPs:               webrtcICENAT1To1IPsFromEnv(),
		NetworkTypes:             webrtcICENetworkTypesFromEnvForTCPMux(tcpMuxPort > 0),
		SrflxAcceptWaitMS:        webrtcEnvNonNegativeIntPtr("WEBRTC_ICE_SRFLX_ACCEPT_WAIT_MS", DefaultWebRTCICESrflxAcceptWaitMS),
		PrflxAcceptWaitMS:        webrtcEnvNonNegativeIntPtr("WEBRTC_ICE_PRFLX_ACCEPT_WAIT_MS", DefaultWebRTCICEPrflxAcceptWaitMS),
		RelayAcceptWaitMS:        webrtcEnvNonNegativeIntPtr("WEBRTC_ICE_RELAY_ACCEPT_WAIT_MS", DefaultWebRTCICERelayAcceptWaitMS),
		DTLSSkipHelloVerify:      webrtcDTLSSkipHelloVerifyFromEnv(iceLite),
		DTLSRetransmitIntervalMS: webrtcEnvPositiveInt("WEBRTC_DTLS_RETRANSMIT_INTERVAL_MS", DefaultWebRTCDTLSRetransmitIntervalMS),
		MDNSMode:                 webrtcICEMDNSModeFromEnv(),
		STUNGatherTimeoutMS:      webrtcEnvPositiveInt("WEBRTC_ICE_STUN_GATHER_TIMEOUT_MS", DefaultWebRTCICESTUNGatherTimeoutMS),
		DisconnectedTimeoutMS:    webrtcEnvOptionalPositiveInt("WEBRTC_ICE_DISCONNECTED_TIMEOUT_MS"),
		FailedTimeoutMS:          webrtcEnvOptionalPositiveInt("WEBRTC_ICE_FAILED_TIMEOUT_MS"),
		KeepaliveIntervalMS:      webrtcEnvOptionalPositiveInt("WEBRTC_ICE_KEEPALIVE_INTERVAL_MS"),
		UDPMuxPort:               udpMuxPort,
		TCPMuxPort:               tcpMuxPort,
		UDPPortMin:               udpPortMin,
		UDPPortMax:               udpPortMax,
		ICELite:                  iceLite,
		ICERenomination:          webrtcEnvBool("WEBRTC_ICE_RENOMINATION", false),
	}
}

func webrtcEnvNonNegativeIntPtr(key string, defaultVal int) *int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		v := defaultVal
		return &v
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		fmt.Printf("Warning: invalid %s=%q (must be >= 0), using default: %d\n", key, raw, defaultVal)
		d := defaultVal
		return &d
	}
	return &v
}

func webrtcEnvPositiveInt(key string, defaultVal int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return defaultVal
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		fmt.Printf("Warning: invalid %s=%q (must be > 0), using default: %d\n", key, raw, defaultVal)
		return defaultVal
	}
	return v
}

func webrtcEnvOptionalPositiveInt(key string) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return 0
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		fmt.Printf("Warning: invalid %s=%q (must be >= 0), using Pion default\n", key, raw)
		return 0
	}
	return v
}

func webrtcEnvOptionalPort(key string) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return 0
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 || v > 65535 {
		fmt.Printf("Warning: invalid %s=%q (must be 0 or 1..65535), disabling\n", key, raw)
		return 0
	}
	return v
}

func webrtcEnvBool(key string, defaultVal bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if raw == "" {
		return defaultVal
	}
	switch raw {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	default:
		fmt.Printf("Warning: invalid %s=%q, using %v\n", key, raw, defaultVal)
		return defaultVal
	}
}

func webrtcDTLSSkipHelloVerifyFromEnv(iceLite bool) *bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("WEBRTC_DTLS_SKIP_HELLO_VERIFY")))
	var skip bool
	if raw == "" {
		skip = !iceLite
	} else {
		switch raw {
		case "true", "1", "yes", "on":
			skip = true
		case "false", "0", "no", "off":
			skip = false
		default:
			fmt.Printf("Warning: invalid WEBRTC_DTLS_SKIP_HELLO_VERIFY=%q, using %v\n", raw, !iceLite)
			skip = !iceLite
		}
	}
	if iceLite && skip {
		fmt.Println("Warning: WEBRTC_DTLS_SKIP_HELLO_VERIFY=true is not allowed with WEBRTC_ICE_LITE=true; forcing false")
		skip = false
	}
	return &skip
}

func webrtcICEMDNSModeFromEnv() string {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("WEBRTC_ICE_MDNS_MODE")))
	if raw == "" {
		return DefaultWebRTCICEMDNSMode
	}
	switch raw {
	case WebRTCICEMDNSModeDisabled, WebRTCICEMDNSModeQueryOnly, WebRTCICEMDNSModeQueryAndGather:
		return raw
	default:
		fmt.Printf("Warning: invalid WEBRTC_ICE_MDNS_MODE=%q (%s|%s|%s), using %q\n",
			raw, WebRTCICEMDNSModeDisabled, WebRTCICEMDNSModeQueryOnly, WebRTCICEMDNSModeQueryAndGather, DefaultWebRTCICEMDNSMode)
		return DefaultWebRTCICEMDNSMode
	}
}

func webrtcICEUDPPortRangeFromEnv() (uint16, uint16) {
	rawMin := strings.TrimSpace(os.Getenv("WEBRTC_ICE_UDP_PORT_MIN"))
	rawMax := strings.TrimSpace(os.Getenv("WEBRTC_ICE_UDP_PORT_MAX"))
	if rawMin == "" && rawMax == "" {
		return 0, 0
	}
	minVal, errMin := strconv.Atoi(rawMin)
	maxVal, errMax := strconv.Atoi(rawMax)
	if errMin == nil && errMax == nil && minVal == 0 && maxVal == 0 {
		return 0, 0
	}
	if errMin != nil || errMax != nil || minVal <= 0 || maxVal <= 0 || minVal > maxVal || maxVal > 65535 {
		fmt.Printf("Warning: invalid WEBRTC_ICE_UDP_PORT_MIN=%q / WEBRTC_ICE_UDP_PORT_MAX=%q (require 1 <= min <= max <= 65535), using Pion default\n",
			rawMin, rawMax)
		return 0, 0
	}
	return uint16(minVal), uint16(maxVal)
}

// splitEnvList splits a comma/space separated value. ok is false when the
// variable is unset or blank so callers can apply their default.
func splitEnvList(key string) (values []string, ok bool) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil, false
	}
	for _, field := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if field = strings.TrimSpace(field); field != "" {
			values = append(values, field)
		}
	}
	return values, true
}

func isDisableValue(values []string) bool {
	if len(values) != 1 {
		return false
	}
	switch strings.ToLower(values[0]) {
	case "none", "off", "false", "0":
		return true
	}
	return false
}

func webrtcICEInterfaceExcludeFromEnv() []string {
	values, ok := splitEnvList("WEBRTC_ICE_INTERFACE_EXCLUDE")
	if !ok {
		return append([]string(nil), DefaultWebRTCICEInterfaceExclude...)
	}
	if isDisableValue(values) {
		return nil
	}
	for i := range values {
		values[i] = strings.ToLower(values[i])
	}
	return values
}

// parseIPOrPrefix accepts a bare IP or a CIDR and returns the masked prefix.
func parseIPOrPrefix(value string) (netip.Prefix, error) {
	if strings.Contains(value, "/") {
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			return netip.Prefix{}, err
		}
		return prefix.Masked(), nil
	}
	addr, err := netip.ParseAddr(value)
	if err != nil {
		return netip.Prefix{}, err
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

func webrtcICEIPAllowlistFromEnv() []string {
	values, ok := splitEnvList("WEBRTC_ICE_IP_ALLOWLIST")
	if !ok || isDisableValue(values) {
		return nil
	}
	var out []string
	for _, value := range values {
		prefix, err := parseIPOrPrefix(value)
		if err != nil {
			fmt.Printf("Warning: invalid WEBRTC_ICE_IP_ALLOWLIST entry %q ignored: %v\n", value, err)
			continue
		}
		out = append(out, prefix.String())
	}
	if len(out) == 0 {
		fmt.Println("Warning: WEBRTC_ICE_IP_ALLOWLIST has no valid entries, ICE IP filtering disabled")
	}
	return out
}

func webrtcICENAT1To1IPsFromEnv() []string {
	values, ok := splitEnvList("WEBRTC_ICE_NAT1TO1_IPS")
	if !ok || isDisableValue(values) {
		return nil
	}
	var out []string
	for _, value := range values {
		external, local, hasLocal := strings.Cut(value, "/")
		externalAddr, err := netip.ParseAddr(external)
		if err != nil {
			fmt.Printf("Warning: invalid WEBRTC_ICE_NAT1TO1_IPS entry %q ignored: %v\n", value, err)
			continue
		}
		entry := externalAddr.Unmap().String()
		if hasLocal {
			localAddr, err := netip.ParseAddr(local)
			if err != nil {
				fmt.Printf("Warning: invalid WEBRTC_ICE_NAT1TO1_IPS entry %q ignored: %v\n", value, err)
				continue
			}
			entry += "/" + localAddr.Unmap().String()
		}
		out = append(out, entry)
	}
	return out
}

func webrtcICENetworkTypesFromEnv() []string {
	return webrtcICENetworkTypesFromEnvForTCPMux(false)
}

func webrtcICENetworkTypesFromEnvForTCPMux(tcpMuxEnabled bool) []string {
	defaultTypes := func() []string {
		out := append([]string(nil), DefaultWebRTCICENetworkTypes...)
		if tcpMuxEnabled {
			out = append(out, "tcp4")
		}
		return out
	}

	values, ok := splitEnvList("WEBRTC_ICE_NETWORK_TYPES")
	if !ok {
		return defaultTypes()
	}
	if len(values) == 1 && strings.EqualFold(values[0], "all") {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.ToLower(value)
		if !validWebRTCICENetworkTypes[value] {
			fmt.Printf("Warning: invalid WEBRTC_ICE_NETWORK_TYPES entry %q ignored (udp4|udp6|tcp4|tcp6|all)\n", value)
			continue
		}
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	if len(out) == 0 {
		fallback := defaultTypes()
		fmt.Printf("Warning: WEBRTC_ICE_NETWORK_TYPES has no valid entries, using %s\n", strings.Join(fallback, ","))
		return fallback
	}
	// Relay candidates are published only when a UDP type is configured.
	hasUDP := false
	hasTCP := false
	for _, value := range out {
		if strings.HasPrefix(value, "udp") {
			hasUDP = true
		}
		if strings.HasPrefix(value, "tcp") {
			hasTCP = true
		}
	}
	if !hasUDP {
		fmt.Println("Warning: WEBRTC_ICE_NETWORK_TYPES has no udp4/udp6, so TURN relay candidates will not be gathered")
	}
	if tcpMuxEnabled && !hasTCP {
		fmt.Println("Warning: WEBRTC_ICE_TCP_MUX_PORT is set, but WEBRTC_ICE_NETWORK_TYPES has no tcp4/tcp6; passive ICE-TCP candidates will not be gathered")
	}
	return out
}
