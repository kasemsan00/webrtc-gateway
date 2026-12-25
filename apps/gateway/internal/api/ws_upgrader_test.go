package api

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"webrtc-sip-gateway/internal/config"
)

func TestNewServerWebSocketUpgraderConfig(t *testing.T) {
	srv := NewServer(
		config.APIConfig{},
		config.TURNConfig{},
		config.GatewayConfig{},
		config.TranslatorConfig{},
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	if srv.upgrader.ReadBufferSize != 4096 {
		t.Fatalf("upgrader.ReadBufferSize = %d, want 4096", srv.upgrader.ReadBufferSize)
	}
	if srv.upgrader.WriteBufferSize != 4096 {
		t.Fatalf("upgrader.WriteBufferSize = %d, want 4096", srv.upgrader.WriteBufferSize)
	}
	if srv.upgrader.HandshakeTimeout != 10*time.Second {
		t.Fatalf("upgrader.HandshakeTimeout = %v, want 10s", srv.upgrader.HandshakeTimeout)
	}
	if srv.upgrader.WriteBufferPool == nil {
		t.Fatal("expected upgrader.WriteBufferPool to be configured")
	}
	pool, ok := srv.upgrader.WriteBufferPool.(*sync.Pool)
	if !ok || pool == nil {
		t.Fatalf("expected upgrader.WriteBufferPool to be non-nil *sync.Pool, got %T", srv.upgrader.WriteBufferPool)
	}
	if srv.upgrader.CheckOrigin == nil {
		t.Fatal("expected upgrader.CheckOrigin to be set")
	}

	crossOriginReq := httptest.NewRequest(http.MethodGet, "http://gateway.example.com/ws", nil)
	crossOriginReq.Header.Set("Origin", "https://client.example.org")
	if !srv.upgrader.CheckOrigin(crossOriginReq) {
		t.Fatal("expected CheckOrigin to allow cross-origin request")
	}

	noOriginReq := httptest.NewRequest(http.MethodGet, "http://gateway.example.com/ws-agent", nil)
	if !srv.upgrader.CheckOrigin(noOriginReq) {
		t.Fatal("expected CheckOrigin to allow request without Origin header")
	}

	other := NewServer(
		config.APIConfig{},
		config.TURNConfig{},
		config.GatewayConfig{},
		config.TranslatorConfig{},
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	otherPool, ok := other.upgrader.WriteBufferPool.(*sync.Pool)
	if !ok || otherPool == nil {
		t.Fatalf("expected second server WriteBufferPool to be *sync.Pool, got %T", other.upgrader.WriteBufferPool)
	}
	if otherPool == pool {
		t.Fatal("expected each Server instance to own an independent WriteBufferPool")
	}
}

func TestNewServerWebSocketUpgraderLargeSDPAndConcurrentPoolReuse(t *testing.T) {
	srv := NewServer(
		config.APIConfig{},
		config.TURNConfig{},
		config.GatewayConfig{},
		config.TranslatorConfig{},
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := srv.upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		for {
			mt, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(mt, msg); err != nil {
				return
			}
		}
	}))
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http")
	// Simulate a multi-track WebRTC SDP payload (> 4 KB write buffer).
	largeSDP := bytes.Repeat([]byte("a=candidate:1 1 UDP 2122252543 192.0.2.1 50000 typ host\r\n"), 160)

	const (
		numClients  = 8
		msgsPerConn = 4
	)
	var wg sync.WaitGroup
	errCh := make(chan error, numClients)

	for i := 0; i < numClients; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
			if err != nil {
				errCh <- err
				return
			}
			defer conn.Close()

			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))

			for j := 0; j < msgsPerConn; j++ {
				if err := conn.WriteMessage(websocket.TextMessage, largeSDP); err != nil {
					errCh <- err
					return
				}
				mt, got, err := conn.ReadMessage()
				if err != nil {
					errCh <- err
					return
				}
				if mt != websocket.TextMessage || !bytes.Equal(got, largeSDP) {
					errCh <- fmt.Errorf("unexpected echo: type=%d len=%d want len=%d", mt, len(got), len(largeSDP))
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent WS exchange failed: %v", err)
		}
	}
}
