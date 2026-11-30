package sip

import (
	"net"
	"net/netip"
	"strings"
)

// sipRouteSourceIPFunc returns the local IPv4 source address selected by the
// OS routing table to reach peer. Overridden in unit tests.
var sipRouteSourceIPFunc = detectOutboundIPv4ForPeer

// resolveAdvertiseIP selects the IP address to place in SIP Via, Contact,
// Call-ID, and SDP origin/connection lines when talking to peerHostOrAddr.
//
// When autoLocalIP is enabled and peerHostOrAddr resolves to a private,
// loopback, link-local, or CGNAT (RFC 6598) address, it queries the OS routing
// table for the matching local IPv4 source address (without transmitting any
// packet). For public peers or when autoLocalIP is disabled, it returns
// defaultAddr unchanged.
func resolveAdvertiseIP(defaultAddr string, autoLocalIP bool, peerHostOrAddr string) string {
	if !autoLocalIP {
		return defaultAddr
	}
	peerAddr, ok := resolvePeerAddr(peerHostOrAddr)
	if !ok || !isLocalSIPPeerAddr(peerAddr) {
		return defaultAddr
	}
	if localIP, ok := sipRouteSourceIPFunc(peerAddr); ok && localIP != "" {
		return localIP
	}
	return defaultAddr
}

// isLocalSIPPeerAddr reports whether addr belongs to loopback, RFC 1918
// private space, link-local unicast, or RFC 6598 shared address space.
func isLocalSIPPeerAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() {
		return true
	}
	if addr.Is4() {
		b := addr.As4()
		if b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
			return true
		}
	}
	return false
}

func extractPeerHost(peerHostOrAddr string) string {
	raw := strings.TrimSpace(peerHostOrAddr)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(raw), "sip:") {
		raw = raw[4:]
	} else if strings.HasPrefix(strings.ToLower(raw), "sips:") {
		raw = raw[5:]
	}
	if idx := strings.IndexByte(raw, ';'); idx >= 0 {
		raw = raw[:idx]
	}
	if idx := strings.LastIndexByte(raw, '@'); idx >= 0 {
		raw = raw[idx+1:]
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		return strings.Trim(strings.TrimSpace(host), "[]")
	}
	return strings.Trim(raw, "[]")
}

func resolvePeerAddr(peerHostOrAddr string) (netip.Addr, bool) {
	host := extractPeerHost(peerHostOrAddr)
	if host == "" {
		return netip.Addr{}, false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap(), true
	}
	ips, err := cachedLookupIP(host)
	if err != nil || len(ips) == 0 {
		return netip.Addr{}, false
	}
	for _, ip := range ips {
		if ip4 := ip.To4(); ip4 != nil {
			if addr, ok := netip.AddrFromSlice(ip4); ok {
				return addr, true
			}
		}
	}
	if addr, ok := netip.AddrFromSlice(ips[0]); ok {
		return addr.Unmap(), true
	}
	return netip.Addr{}, false
}

// detectOutboundIPv4ForPeer asks the OS routing table which local IPv4 address
// it would use to reach peer. UDP Dial does not transmit any packet on the wire.
func detectOutboundIPv4ForPeer(peer netip.Addr) (string, bool) {
	if !peer.IsValid() {
		return "", false
	}
	peer = peer.Unmap()
	if peer.IsLoopback() {
		return "127.0.0.1", true
	}
	if !peer.Is4() {
		return "", false
	}
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: peer.AsSlice(), Port: 5060})
	if err != nil {
		return "", false
	}
	defer conn.Close()
	localAddr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || localAddr == nil || localAddr.IP == nil {
		return "", false
	}
	ip4 := localAddr.IP.To4()
	if ip4 == nil || ip4.IsUnspecified() {
		return "", false
	}
	return ip4.String(), true
}
