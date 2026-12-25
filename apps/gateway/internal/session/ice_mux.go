package session

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"

	pionice "github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/config"
)

const defaultICETCPMuxReadBufferSize = 8

// iceMuxSet holds optional process-wide shared ICE UDP and TCP multiplexers
// owned by session.Manager and closed on Manager.Close().
type iceMuxSet struct {
	mu      sync.RWMutex
	udpMux  pionice.UDPMux
	tcpMux  pionice.TCPMux
	udpAddr net.Addr
	tcpAddr net.Addr
	closed  bool
}

func (m *iceMuxSet) UDPMux() pionice.UDPMux {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil
	}
	return m.udpMux
}

func (m *iceMuxSet) TCPMux() pionice.TCPMux {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil
	}
	return m.tcpMux
}

func (m *iceMuxSet) UDPAddr() net.Addr {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.udpAddr
}

func (m *iceMuxSet) TCPAddr() net.Addr {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.tcpAddr
}

// Close shuts down any active UDP/TCP ICE muxes and their underlying sockets.
// It is idempotent and releases its lock before performing socket close I/O.
func (m *iceMuxSet) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	udpMux := m.udpMux
	tcpMux := m.tcpMux
	m.udpMux = nil
	m.tcpMux = nil
	m.mu.Unlock()

	var firstErr error
	if udpMux != nil {
		if err := udpMux.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if tcpMux != nil {
		if err := tcpMux.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func iceMuxAllowsIPv6(networkTypes []string, prefix string) bool {
	if len(networkTypes) == 0 {
		return true
	}
	target := prefix + "6"
	for _, raw := range networkTypes {
		if strings.EqualFold(strings.TrimSpace(raw), target) {
			return true
		}
	}
	return false
}

func openICEUDPMux(network string, addr *net.UDPAddr) (pionice.UDPMux, net.Addr, error) {
	conn, err := net.ListenUDP(network, addr)
	if err != nil {
		return nil, nil, err
	}
	return webrtc.NewICEUDPMux(nil, conn), conn.LocalAddr(), nil
}

func openICETCPMux(network string, addr *net.TCPAddr) (pionice.TCPMux, net.Addr, error) {
	ln, err := net.ListenTCP(network, addr)
	if err != nil {
		return nil, nil, err
	}
	return webrtc.NewICETCPMux(nil, ln, defaultICETCPMuxReadBufferSize), ln.Addr(), nil
}

func resolveMuxListenSpec(bindIP net.IP, proto string, networkTypes []string) (network string, ip net.IP) {
	if bindIP != nil {
		if v4 := bindIP.To4(); v4 != nil {
			return proto + "4", v4
		}
		return proto + "6", bindIP
	}
	if iceMuxAllowsIPv6(networkTypes, proto) {
		return proto, nil
	}
	return proto + "4", net.IPv4zero
}

// newICEMuxSetForAddr binds optional UDP and/or TCP ICE muxes. Passing port=0
// with enableUDP/enableTCP true binds an ephemeral port (used on 127.0.0.1:0
// in tests). If opening the second mux fails, the first is closed cleanly.
func newICEMuxSetForAddr(bindIP net.IP, enableUDP bool, udpPort int, enableTCP bool, tcpPort int, networkTypes []string) (*iceMuxSet, error) {
	if !enableUDP && !enableTCP {
		return nil, nil
	}
	set := &iceMuxSet{}
	if enableUDP {
		network, ip := resolveMuxListenSpec(bindIP, "udp", networkTypes)
		mux, addr, err := openICEUDPMux(network, &net.UDPAddr{IP: ip, Port: udpPort})
		if err != nil {
			return nil, fmt.Errorf("bind ICE UDP mux (%s port %d): %w", network, udpPort, err)
		}
		set.udpMux = mux
		set.udpAddr = addr
	}
	if enableTCP {
		network, ip := resolveMuxListenSpec(bindIP, "tcp", networkTypes)
		mux, addr, err := openICETCPMux(network, &net.TCPAddr{IP: ip, Port: tcpPort})
		if err != nil {
			_ = set.Close()
			return nil, fmt.Errorf("bind ICE TCP mux (%s port %d): %w", network, tcpPort, err)
		}
		set.tcpMux = mux
		set.tcpAddr = addr
	}
	return set, nil
}

// initManagerICEMuxes initializes optional Tier 3 shared ICE UDP/TCP muxes for
// session.Manager. Disabled (returns nil) when both ports are 0. Failures are
// logged and fall back per-mux so gateway startup is never aborted silently.
// Under `go test`, binds strictly to 127.0.0.1 to avoid OS firewall prompts.
func initManagerICEMuxes(iceCfg config.WebRTCICEConfig) *iceMuxSet {
	if iceCfg.UDPMuxPort <= 0 && iceCfg.TCPMuxPort <= 0 {
		return nil
	}
	var bindIP net.IP
	if testing.Testing() {
		bindIP = net.IPv4(127, 0, 0, 1)
	}

	set := &iceMuxSet{}
	if iceCfg.UDPMuxPort > 0 {
		network, ip := resolveMuxListenSpec(bindIP, "udp", iceCfg.NetworkTypes)
		mux, addr, err := openICEUDPMux(network, &net.UDPAddr{IP: ip, Port: iceCfg.UDPMuxPort})
		if err != nil {
			fmt.Printf("[SessionManager] Warning: failed to bind ICE UDP mux on port %d: %v (falling back to default UDP sockets)\n",
				iceCfg.UDPMuxPort, err)
		} else {
			set.udpMux = mux
			set.udpAddr = addr
			fmt.Printf("[SessionManager] ICE UDP mux listening on %s\n", addr.String())
		}
	}
	if iceCfg.TCPMuxPort > 0 {
		network, ip := resolveMuxListenSpec(bindIP, "tcp", iceCfg.NetworkTypes)
		mux, addr, err := openICETCPMux(network, &net.TCPAddr{IP: ip, Port: iceCfg.TCPMuxPort})
		if err != nil {
			fmt.Printf("[SessionManager] Warning: failed to bind ICE TCP mux on port %d: %v (ICE-TCP mux disabled)\n",
				iceCfg.TCPMuxPort, err)
		} else {
			set.tcpMux = mux
			set.tcpAddr = addr
			fmt.Printf("[SessionManager] ICE TCP mux listening on %s\n", addr.String())
		}
	}
	if set.udpMux == nil && set.tcpMux == nil {
		return nil
	}
	return set
}
