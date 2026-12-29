package sip

import (
	"net/netip"
	"strconv"
	"strings"
)

// Only the remote offer/answer is eligible. A session name alone is easy
// to preserve through a relay, so also require a consistent origin address,
// primary media connections and, separately, both observed RTP directions.
// No DNS lookups, saved SDP, endpoint updates or new database queries.
func asteriskSDPTrackHints(lines []string) [2]netip.AddrPort {
	var none, tracks [2]netip.AddrPort
	if len(lines) > 1024 {
		return none
	}
	var origin, base netip.Addr
	var named, hasName bool
	var present, overridden [2]bool
	var media bool
	current := -1
	for _, raw := range lines {
		if len(raw) > 4096 {
			return none
		}
		line := strings.TrimSpace(raw)
		if len(line) < 2 {
			continue
		}
		switch line[:2] {
		case "o=":
			if media || origin.IsValid() {
				return none
			}
			fields := strings.Fields(line[2:])
			if len(fields) != 6 || (fields[0] != "root" && fields[0] != "asterisk") {
				return none
			}
			origin = pathSDPAddress(fields[3:])
			if !origin.IsValid() {
				return none
			}
		case "s=":
			if media || hasName {
				return none
			}
			hasName = true
			name := strings.TrimSpace(line[2:])
			named = name == "Asterisk PBX" || strings.HasPrefix(name, "Asterisk PBX ") || strings.HasPrefix(name, "Asterisk PBX/")
		case "m=":
			media = true
			current = -1
			fields := strings.Fields(line[2:])
			if len(fields) < 4 {
				return none
			}
			switch fields[0] {
			case "audio":
				current = 0
			case "video":
				current = 1
			default:
				continue
			}
			if present[current] {
				return none
			}
			present[current] = true
			port, err := strconv.ParseUint(fields[1], 10, 16)
			if err != nil {
				return none
			}
			if port == 0 {
				current = -1
				continue
			}
			if fields[2] != "RTP/AVP" && fields[2] != "RTP/AVPF" {
				return none
			}
			tracks[current] = netip.AddrPortFrom(base, uint16(port))
		case "c=":
			if media && current < 0 {
				continue
			}
			ip := pathSDPAddress(strings.Fields(line[2:]))
			if !ip.IsValid() {
				return none
			}
			if !media {
				if base.IsValid() {
					return none
				}
				base = ip
			} else {
				if overridden[current] {
					return none
				}
				overridden[current] = true
				tracks[current] = netip.AddrPortFrom(ip, tracks[current].Port())
			}
		case "a=":
			attr, _, _ := strings.Cut(line[2:], ":")
			if strings.EqualFold(attr, "rtpengine") || strings.EqualFold(attr, "nortpproxy") || strings.EqualFold(attr, "candidate") ||
				strings.EqualFold(attr, "ice-ufrag") || strings.EqualFold(attr, "inactive") {
				return none
			}
		}
	}
	if !named || !origin.IsValid() || (base.IsValid() && base != origin) {
		return none
	}
	for _, ep := range tracks {
		if ep.Port() != 0 && ep.Addr() != origin {
			return none
		}
	}
	return tracks
}

func pathSDPAddress(fields []string) netip.Addr {
	if len(fields) != 3 || fields[0] != "IN" {
		return netip.Addr{}
	}
	ip, err := netip.ParseAddr(fields[2])
	if err != nil || ip.Zone() != "" || !ip.IsGlobalUnicast() ||
		!((fields[1] == "IP4" && ip.Is4()) || (fields[1] == "IP6" && ip.Is6())) {
		return netip.Addr{}
	}
	return ip.Unmap()
}
