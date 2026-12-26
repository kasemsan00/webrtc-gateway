package sip

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	sipgoSip "github.com/emiago/sipgo/sip"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

type stubUnhandledRespSessionMgr struct {
	seenCallID chan string
}

func (m *stubUnhandledRespSessionMgr) GetSessionBySIPCallID(callID string) (*session.Session, bool) {
	select {
	case m.seenCallID <- callID:
	default:
	}
	return nil, false
}

func (m *stubUnhandledRespSessionMgr) GetSessionByFromUsername(string) (*session.Session, bool) {
	return nil, false
}

func (m *stubUnhandledRespSessionMgr) ListSessions() []*session.Session { return nil }
func (m *stubUnhandledRespSessionMgr) DeleteSession(string)             {}

func TestNewServerTerminatesPendingTCPTransactionOnConnClose(t *testing.T) {
	srv, err := NewServer(config.SIPConfig{
		LocalIP:   "127.0.0.1",
		ListenTCP: true,
	}, config.RTPConfig{}, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	defer srv.GetUserAgent().Close()

	// Loopback-only listener avoids wildcard binds / Windows Firewall prompts.
	lis, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback tcp: %v", err)
	}
	defer lis.Close()

	peerDone := make(chan error, 1)
	go func() {
		conn, acceptErr := lis.Accept()
		if acceptErr != nil {
			peerDone <- acceptErr
			return
		}
		// Read the SIP request headers then immediately drop TCP without replying.
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		reader := bufio.NewReader(conn)
		for {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				_ = conn.Close()
				peerDone <- readErr
				return
			}
			if line == "\r\n" {
				break
			}
		}
		_ = conn.Close()
		peerDone <- nil
	}()

	sipClient, err := sipgo.NewClient(
		srv.GetUserAgent(),
		sipgo.WithClientHostname("127.0.0.1"),
		sipgo.WithClientConnectionAddr("127.0.0.1:0"),
	)
	if err != nil {
		t.Fatalf("sipgo.NewClient failed: %v", err)
	}
	defer sipClient.Close()

	tcpAddr := lis.Addr().(*net.TCPAddr)
	req := sipgoSip.NewRequest(sipgoSip.OPTIONS, sipgoSip.Uri{
		Host: tcpAddr.IP.String(),
		Port: tcpAddr.Port,
	})
	req.SetTransport("TCP")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	started := time.Now()
	tx, err := sipClient.TransactionRequest(ctx, req)
	if err != nil {
		t.Fatalf("TransactionRequest failed: %v", err)
	}
	defer tx.Terminate()

	select {
	case <-tx.Done():
		elapsed := time.Since(started)
		if elapsed > 2*time.Second {
			t.Fatalf("TCP transaction took %v to terminate after peer close (expected immediate termination, not Timer F)", elapsed)
		}
		if !errors.Is(tx.Err(), sipgoSip.ErrTransactionTransport) {
			t.Fatalf("tx.Err() = %v, want ErrTransactionTransport", tx.Err())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending TCP transaction remained stuck after peer closed connection (WithTransactionLayerTerminateOnConnClose not active)")
	}

	select {
	case peerErr := <-peerDone:
		if peerErr != nil {
			t.Fatalf("fake SIP peer failed reading request: %v", peerErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fake SIP peer goroutine")
	}
}

func TestNewServerPreservesUnhandledResponseHandler(t *testing.T) {
	srv, err := NewServer(config.SIPConfig{
		LocalIP:   "127.0.0.1",
		ListenUDP: true,
	}, config.RTPConfig{}, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	defer srv.GetUserAgent().Close()

	if srv.GetUserAgent().TransactionLayer() == nil {
		t.Fatal("expected non-nil TransactionLayer")
	}
	if srv.GetUserAgent().TransportLayer() == nil {
		t.Fatal("expected non-nil TransportLayer")
	}

	seenCallID := make(chan string, 1)
	srv.SetSessionManager(&stubUnhandledRespSessionMgr{seenCallID: seenCallID})

	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen loopback udp: %v", err)
	}

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.GetUserAgent().TransportLayer().ServeUDP(udpConn)
	}()
	defer func() {
		_ = udpConn.Close()
		<-serveDone
	}()

	sender, err := net.DialUDP("udp4", nil, udpConn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("dial loopback udp: %v", err)
	}
	defer sender.Close()

	const wantCallID = "unhandled-invite-200-check"
	rawResp := strings.Join([]string{
		"SIP/2.0 200 OK",
		fmt.Sprintf("Via: SIP/2.0/UDP %s;branch=z9hG4bK-unmatched-check", udpConn.LocalAddr().String()),
		"From: <sip:alice@127.0.0.1>;tag=from-1",
		"To: <sip:bob@127.0.0.1>;tag=to-1",
		"Call-ID: " + wantCallID,
		"CSeq: 1 INVITE",
		"Content-Length: 0",
		"",
		"",
	}, "\r\n")

	if _, err := sender.Write([]byte(rawResp)); err != nil {
		t.Fatalf("send unmatched 200 OK: %v", err)
	}

	select {
	case gotCallID := <-seenCallID:
		if gotCallID != wantCallID {
			t.Fatalf("unhandled response handler saw Call-ID %q, want %q", gotCallID, wantCallID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WithTransactionLayerUnhandledResponseHandler callback")
	}
}

func TestNewServerUDPTransactionUnaffected(t *testing.T) {
	srv, err := NewServer(config.SIPConfig{
		LocalIP:   "127.0.0.1",
		ListenUDP: true,
	}, config.RTPConfig{}, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	defer srv.GetUserAgent().Close()

	peerConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen loopback udp peer: %v", err)
	}
	defer peerConn.Close()

	peerDone := make(chan error, 1)
	go func() {
		buf := make([]byte, 4096)
		_ = peerConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, raddr, readErr := peerConn.ReadFromUDP(buf)
		if readErr != nil {
			peerDone <- readErr
			return
		}
		parser := sipgoSip.NewParser()
		msg, parseErr := parser.ParseSIP(buf[:n])
		if parseErr != nil {
			peerDone <- parseErr
			return
		}
		req, ok := msg.(*sipgoSip.Request)
		if !ok {
			peerDone <- fmt.Errorf("expected SIP request, got %T", msg)
			return
		}
		res := sipgoSip.NewResponseFromRequest(req, sipgoSip.StatusOK, "OK", nil)
		_, writeErr := peerConn.WriteToUDP([]byte(res.String()), raddr)
		peerDone <- writeErr
	}()

	sipClient, err := sipgo.NewClient(
		srv.GetUserAgent(),
		sipgo.WithClientHostname("127.0.0.1"),
		sipgo.WithClientConnectionAddr("127.0.0.1:0"),
	)
	if err != nil {
		t.Fatalf("sipgo.NewClient failed: %v", err)
	}
	defer sipClient.Close()

	peerAddr := peerConn.LocalAddr().(*net.UDPAddr)
	req := sipgoSip.NewRequest(sipgoSip.OPTIONS, sipgoSip.Uri{
		Host: peerAddr.IP.String(),
		Port: peerAddr.Port,
	})
	req.SetTransport("UDP")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	res, err := sipClient.Do(ctx, req)
	if err != nil {
		t.Fatalf("UDP OPTIONS request failed: %v", err)
	}
	if res.StatusCode != sipgoSip.StatusOK {
		t.Fatalf("UDP OPTIONS status = %d, want 200", res.StatusCode)
	}

	select {
	case peerErr := <-peerDone:
		if peerErr != nil {
			t.Fatalf("UDP peer error: %v", peerErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for UDP peer goroutine")
	}
}
