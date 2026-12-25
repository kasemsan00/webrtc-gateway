package translator

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/test/bufconn"

	"webrtc-sip-gateway/internal/translator/pb"
)

type fakeSpeechTranslatorServer interface{}

type testTranslatorServer struct{}

func registerTestTranslatorServer(srv *grpc.Server) {
	srv.RegisterService(&grpc.ServiceDesc{
		ServiceName: "SpeechTranslator",
		HandlerType: (*fakeSpeechTranslatorServer)(nil),
		Streams: []grpc.StreamDesc{
			{
				StreamName:    "Translate",
				ServerStreams: true,
				ClientStreams: true,
				Handler: func(_ any, stream grpc.ServerStream) error {
					var req pb.TranslationRequest
					if err := stream.RecvMsg(&req); err != nil {
						if errors.Is(err, io.EOF) {
							return nil
						}
						return err
					}
					if len(req.GetAudioData()) == 0 {
						return nil
					}
					return stream.SendMsg(&pb.TranslationResult{
						RecognizedText: "hello",
						TranslatedText: "sawasdee",
						AudioData:      req.GetAudioData(),
						TTSVoiceUsed:   req.GetTTSVoiceName(),
					})
				},
			},
		},
	}, &testTranslatorServer{})
}

func startLoopbackTranslatorServer(t *testing.T) (string, func()) {
	t.Helper()

	lis, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback tcp: %v", err)
	}
	srv := grpc.NewServer()
	registerTestTranslatorServer(srv)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(lis)
	}()

	cleanup := func() {
		srv.Stop()
		_ = lis.Close()
		<-done
	}
	return lis.Addr().String(), cleanup
}

func startSilentLoopbackListener(t *testing.T) (string, func()) {
	t.Helper()

	lis, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen silent loopback tcp: %v", err)
	}

	var (
		mu    sync.Mutex
		conns []net.Conn
		done  = make(chan struct{})
	)
	go func() {
		defer close(done)
		for {
			conn, err := lis.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}()

	cleanup := func() {
		_ = lis.Close()
		<-done
		mu.Lock()
		for _, conn := range conns {
			_ = conn.Close()
		}
		mu.Unlock()
	}
	return lis.Addr().String(), cleanup
}

func TestTranslatorKeepaliveParamsAndDialOptions(t *testing.T) {
	if defaultConnectTimeout != 5*time.Second {
		t.Fatalf("defaultConnectTimeout = %v, want 5s", defaultConnectTimeout)
	}

	kp := translatorKeepaliveParams()
	if kp.Time != 30*time.Second {
		t.Fatalf("keepalive Time = %v, want 30s", kp.Time)
	}
	if kp.Timeout != 10*time.Second {
		t.Fatalf("keepalive Timeout = %v, want 10s", kp.Timeout)
	}
	if !kp.PermitWithoutStream {
		t.Fatal("keepalive PermitWithoutStream = false, want true")
	}

	opts := translatorDialOptions()
	if len(opts) < 2 {
		t.Fatalf("translatorDialOptions() len = %d, want >= 2 (credentials + keepalive)", len(opts))
	}

	conn, err := grpc.NewClient("127.0.0.1:5000", opts...)
	if err != nil {
		t.Fatalf("grpc.NewClient with translatorDialOptions failed: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close client conn: %v", err)
	}
}

func TestClientConnectTCP(t *testing.T) {
	addr, stopServer := startLoopbackTranslatorServer(t)
	defer stopServer()

	client := NewClient(Config{
		Addr:       addr,
		SourceLang: "en-US",
		TargetLang: "th",
		TTSVoice:   "th-TH-PremwadeeNeural",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := client.Connect(ctx); err != nil {
		t.Fatalf("Connect(%s) failed: %v", addr, err)
	}
	if err := client.CheckHealth(ctx); err != nil {
		t.Fatalf("CheckHealth failed: %v", err)
	}

	res, err := client.Send(ctx, []byte{1, 2, 3, 4})
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if res.GetTranslatedText() != "sawasdee" {
		t.Fatalf("TranslatedText = %q, want %q", res.GetTranslatedText(), "sawasdee")
	}

	if err := client.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close should be idempotent, got: %v", err)
	}
	if err := client.Connect(ctx); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("Connect after Close = %v, want closed error", err)
	}
	if err := client.CheckHealth(ctx); err == nil {
		t.Fatal("CheckHealth after Close = nil, want not connected error")
	}
	if _, err := client.TranslateStream(ctx); err == nil {
		t.Fatal("TranslateStream after Close = nil, want not connected error")
	}
}

func TestClientConnectBufconn(t *testing.T) {
	lis := bufconn.Listen(1024 * 1024)
	srv := grpc.NewServer()
	registerTestTranslatorServer(srv)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(lis)
	}()
	defer func() {
		srv.Stop()
		_ = lis.Close()
		<-done
	}()

	client := NewClient(Config{
		Addr:       "passthrough:///bufnet",
		SourceLang: "en-US",
		TargetLang: "th",
	})
	client.dialOpts = []grpc.DialOption{
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := client.Connect(ctx); err != nil {
		t.Fatalf("Connect over bufconn failed: %v", err)
	}
	if err := client.CheckHealth(ctx); err != nil {
		t.Fatalf("CheckHealth over bufconn failed: %v", err)
	}
}

func TestClientConnectUnreachableFastFail(t *testing.T) {
	silentAddr, stopSilent := startSilentLoopbackListener(t)
	defer stopSilent()

	t.Run("respects caller context deadline", func(t *testing.T) {
		client := NewClient(Config{Addr: silentAddr})
		defer client.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()

		started := time.Now()
		err := client.Connect(ctx)
		elapsed := time.Since(started)

		if err == nil {
			t.Fatal("expected error connecting to silent server, got nil")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Connect error = %v, want context.DeadlineExceeded", err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("Connect took %v, expected fast fail near 150ms", elapsed)
		}

		client.mu.RLock()
		conn, rpcClient := client.conn, client.client
		client.mu.RUnlock()
		if conn != nil || rpcClient != nil {
			t.Fatalf("expected nil conn/client after failed Connect, got conn=%v client=%v", conn, rpcClient)
		}
	})

	t.Run("enforces internal connect timeout cap", func(t *testing.T) {
		client := NewClient(Config{Addr: silentAddr})
		client.connectTimeout = 150 * time.Millisecond
		defer client.Close()

		// Simulates main.go passing a 10s parent context while Connect enforces its 5s cap.
		parentCtx, parentCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer parentCancel()

		started := time.Now()
		err := client.Connect(parentCtx)
		elapsed := time.Since(started)

		if err == nil {
			t.Fatal("expected timeout error from Connect, got nil")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Connect error = %v, want context.DeadlineExceeded", err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("Connect took %v, expected cap near 150ms", elapsed)
		}
	})

	t.Run("empty address fails immediately", func(t *testing.T) {
		client := NewClient(Config{Addr: "   "})
		defer client.Close()

		if err := client.Connect(context.Background()); err == nil {
			t.Fatal("expected error for empty address, got nil")
		}
	})

	t.Run("pre-canceled context fails immediately", func(t *testing.T) {
		client := NewClient(Config{Addr: silentAddr})
		defer client.Close()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := client.Connect(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Connect error = %v, want context.Canceled", err)
		}
	})
}

func TestClientReconnectClosesPreviousConn(t *testing.T) {
	addr, stopServer := startLoopbackTranslatorServer(t)
	defer stopServer()

	client := NewClient(Config{Addr: addr})
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := client.Connect(ctx); err != nil {
		t.Fatalf("first Connect failed: %v", err)
	}
	client.mu.RLock()
	firstConn := client.conn
	client.mu.RUnlock()
	if firstConn == nil {
		t.Fatal("expected non-nil first conn")
	}

	if err := client.Connect(ctx); err != nil {
		t.Fatalf("second Connect failed: %v", err)
	}
	client.mu.RLock()
	secondConn := client.conn
	client.mu.RUnlock()

	if secondConn == nil || secondConn == firstConn {
		t.Fatalf("expected replaced conn on reconnect, first=%p second=%p", firstConn, secondConn)
	}
	if state := firstConn.GetState(); state != connectivity.Shutdown {
		t.Fatalf("previous conn state = %s, want Shutdown (no leaked conn)", state)
	}
	if state := secondConn.GetState(); state != connectivity.Ready {
		t.Fatalf("new conn state = %s, want Ready", state)
	}
}

func TestClientCloseUnblocksInFlightConnect(t *testing.T) {
	silentAddr, stopSilent := startSilentLoopbackListener(t)
	defer stopSilent()

	client := NewClient(Config{Addr: silentAddr})

	errCh := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		errCh <- client.Connect(ctx)
	}()

	time.Sleep(50 * time.Millisecond)
	started := time.Now()
	if err := client.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	select {
	case err := <-errCh:
		if err == nil || !strings.Contains(err.Error(), "closed") {
			t.Fatalf("Connect after concurrent Close = %v, want closed error", err)
		}
		if elapsed := time.Since(started); elapsed > 2*time.Second {
			t.Fatalf("Close took %v to unblock Connect, expected immediate cancel", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight Connect to unblock after Close")
	}

	client.mu.RLock()
	conn, rpcClient := client.conn, client.client
	client.mu.RUnlock()
	if conn != nil || rpcClient != nil {
		t.Fatalf("expected nil conn/client after Close, got conn=%v client=%v", conn, rpcClient)
	}
}
