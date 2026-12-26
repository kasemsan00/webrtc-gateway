package session

import (
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/config"
)

func gatherLoopbackCandidates(t *testing.T, api *webrtc.API) []string {
	t.Helper()
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("NewPeerConnection: %v", err)
	}
	defer pc.Close()

	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatalf("AddTransceiverFromKind: %v", err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("SetLocalDescription: %v", err)
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		t.Fatal("ICE gathering timed out")
	}

	var out []string
	for _, rawLine := range strings.Split(pc.LocalDescription().SDP, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if strings.HasPrefix(line, "a=candidate:") {
			out = append(out, line)
		}
	}
	return out
}

func hasHostCandidate(candidates []string, proto, ip string, port int) bool {
	wantPort := strconv.Itoa(port)
	for _, c := range candidates {
		fields := strings.Fields(c)
		if len(fields) < 8 {
			continue
		}
		if strings.EqualFold(fields[2], proto) && fields[4] == ip && fields[5] == wantPort && fields[7] == "host" {
			return true
		}
	}
	return false
}

func TestICEMuxSetLoopbackUDPMuxLifecycle(t *testing.T) {
	mux, err := newICEMuxSetForAddr(net.IPv4(127, 0, 0, 1), true, 0, false, 0, []string{"udp4"})
	if err != nil {
		t.Fatalf("newICEMuxSetForAddr(UDP): %v", err)
	}
	defer mux.Close()

	if mux.UDPMux() == nil {
		t.Fatal("expected non-nil UDPMux")
	}
	if mux.TCPMux() != nil {
		t.Fatal("expected nil TCPMux when TCP is disabled")
	}
	udpAddr, ok := mux.UDPAddr().(*net.UDPAddr)
	if !ok || !udpAddr.IP.IsLoopback() || udpAddr.Port <= 0 {
		t.Fatalf("unexpected UDPAddr: %v", mux.UDPAddr())
	}

	// Two separate PeerConnections must both advertise the shared single UDP mux port.
	for i := 0; i < 2; i++ {
		api, err := newGatewayWebRTCAPIWithMux(true, "udp-mux-test", config.WebRTCICEConfig{
			NetworkTypes: []string{"udp4"},
		}, mux)
		if err != nil {
			t.Fatalf("PC %d newGatewayWebRTCAPIWithMux: %v", i, err)
		}
		candidates := gatherLoopbackCandidates(t, api)
		if !hasHostCandidate(candidates, "udp", "127.0.0.1", udpAddr.Port) {
			t.Fatalf("PC %d missing host UDP mux candidate on 127.0.0.1:%d; got %v", i, udpAddr.Port, candidates)
		}
	}

	if err := mux.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := mux.Close(); err != nil {
		t.Fatalf("second Close() must be idempotent, got %v", err)
	}
	if mux.UDPMux() != nil {
		t.Fatal("expected UDPMux() to return nil after Close()")
	}
}

func TestICEMuxSetLoopbackTCPMuxLifecycle(t *testing.T) {
	mux, err := newICEMuxSetForAddr(net.IPv4(127, 0, 0, 1), false, 0, true, 0, []string{"udp4", "tcp4"})
	if err != nil {
		t.Fatalf("newICEMuxSetForAddr(TCP): %v", err)
	}
	defer mux.Close()

	if mux.TCPMux() == nil {
		t.Fatal("expected non-nil TCPMux")
	}
	if mux.UDPMux() != nil {
		t.Fatal("expected nil UDPMux when UDP is disabled")
	}
	tcpAddr, ok := mux.TCPAddr().(*net.TCPAddr)
	if !ok || !tcpAddr.IP.IsLoopback() || tcpAddr.Port <= 0 {
		t.Fatalf("unexpected TCPAddr: %v", mux.TCPAddr())
	}

	api, err := newGatewayWebRTCAPIWithMux(true, "tcp-mux-test", config.WebRTCICEConfig{
		NetworkTypes: []string{"udp4", "tcp4"},
	}, mux)
	if err != nil {
		t.Fatalf("newGatewayWebRTCAPIWithMux: %v", err)
	}
	candidates := gatherLoopbackCandidates(t, api)
	if !hasHostCandidate(candidates, "tcp", "127.0.0.1", tcpAddr.Port) {
		t.Fatalf("missing passive host TCP mux candidate on 127.0.0.1:%d; got %v", tcpAddr.Port, candidates)
	}

	if err := mux.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := mux.Close(); err != nil {
		t.Fatalf("second Close() must be idempotent, got %v", err)
	}
	if mux.TCPMux() != nil {
		t.Fatal("expected TCPMux() to return nil after Close()")
	}
}

func TestICEMuxSetLoopbackUDPAndTCPCombinedAndManagerClose(t *testing.T) {
	mux, err := newICEMuxSetForAddr(net.IPv4(127, 0, 0, 1), true, 0, true, 0, []string{"udp4", "tcp4"})
	if err != nil {
		t.Fatalf("newICEMuxSetForAddr(UDP+TCP): %v", err)
	}
	udpPort := mux.UDPAddr().(*net.UDPAddr).Port
	tcpPort := mux.TCPAddr().(*net.TCPAddr).Port

	mgr := NewManager(&config.Config{
		SIP: config.SIPConfig{
			WebRTCICE: config.WebRTCICEConfig{
				NetworkTypes: []string{"udp4", "tcp4"},
			},
		},
	})
	mgr.mu.Lock()
	mgr.iceMux = mux
	mgr.mu.Unlock()

	sess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		_ = mgr.Close()
		t.Fatalf("CreateSession: %v", err)
	}
	defer mgr.DeleteSession(sess.ID)

	offer, err := sess.PeerConnection.CreateOffer(nil)
	if err != nil {
		_ = mgr.Close()
		t.Fatalf("CreateOffer: %v", err)
	}
	gathered := webrtc.GatheringCompletePromise(sess.PeerConnection)
	if err := sess.PeerConnection.SetLocalDescription(offer); err != nil {
		_ = mgr.Close()
		t.Fatalf("SetLocalDescription: %v", err)
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		_ = mgr.Close()
		t.Fatal("ICE gathering timed out")
	}

	var candidates []string
	for _, rawLine := range strings.Split(sess.PeerConnection.LocalDescription().SDP, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if strings.HasPrefix(line, "a=candidate:") {
			candidates = append(candidates, line)
		}
	}
	if !hasHostCandidate(candidates, "udp", "127.0.0.1", udpPort) {
		t.Fatalf("session missing shared UDP mux candidate on 127.0.0.1:%d; got %v", udpPort, candidates)
	}
	if !hasHostCandidate(candidates, "tcp", "127.0.0.1", tcpPort) {
		t.Fatalf("session missing shared TCP mux candidate on 127.0.0.1:%d; got %v", tcpPort, candidates)
	}

	// Manager.Close() must cleanly close both shared muxes and be idempotent.
	if err := mgr.Close(); err != nil {
		t.Fatalf("Manager.Close() error = %v", err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("second Manager.Close() error = %v", err)
	}
	if mux.UDPMux() != nil || mux.TCPMux() != nil {
		t.Fatal("expected muxes to be closed after Manager.Close()")
	}
}

func TestICEMuxSetBindErrorCleansUpFirstSocket(t *testing.T) {
	// Occupy a loopback TCP port so binding a second TCP mux on it fails cleanly.
	occupied, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenTCP: %v", err)
	}
	defer occupied.Close()
	busyPort := occupied.Addr().(*net.TCPAddr).Port

	mux, err := newICEMuxSetForAddr(net.IPv4(127, 0, 0, 1), true, 0, true, busyPort, []string{"udp4", "tcp4"})
	if err == nil {
		_ = mux.Close()
		t.Fatalf("expected bind error for occupied TCP port %d", busyPort)
	}
	if mux != nil {
		t.Fatalf("expected nil mux set on error, got %+v", mux)
	}
}
