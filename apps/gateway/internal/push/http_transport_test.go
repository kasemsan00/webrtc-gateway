package push

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func assertPushTransportSettings(t *testing.T, rt http.RoundTripper) {
	t.Helper()

	tr, ok := rt.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("expected *http.Transport, got %T", rt)
	}
	if defaultTr, ok := http.DefaultTransport.(*http.Transport); ok && tr == defaultTr {
		t.Fatal("expected cloned *http.Transport, got shared http.DefaultTransport")
	}
	if tr.MaxIdleConns != 64 {
		t.Fatalf("MaxIdleConns = %d, want 64", tr.MaxIdleConns)
	}
	if tr.MaxIdleConnsPerHost != 32 {
		t.Fatalf("MaxIdleConnsPerHost = %d, want 32", tr.MaxIdleConnsPerHost)
	}
	if tr.IdleConnTimeout != 90*time.Second {
		t.Fatalf("IdleConnTimeout = %v, want 90s", tr.IdleConnTimeout)
	}
}

func TestNewPushHTTPTransportClonesWithoutMutatingDefault(t *testing.T) {
	defaultTr, ok := http.DefaultTransport.(*http.Transport)
	if !ok || defaultTr == nil {
		t.Fatalf("expected default transport to be *http.Transport, got %T", http.DefaultTransport)
	}
	origMaxIdle := defaultTr.MaxIdleConns
	origMaxIdlePerHost := defaultTr.MaxIdleConnsPerHost
	origIdleTimeout := defaultTr.IdleConnTimeout
	origForceH2 := defaultTr.ForceAttemptHTTP2

	tr1 := newPushHTTPTransport()
	tr2 := newPushHTTPTransport()

	assertPushTransportSettings(t, tr1)
	assertPushTransportSettings(t, tr2)
	if tr1 == tr2 {
		t.Fatal("expected distinct *http.Transport clones per caller")
	}
	if tr1.ForceAttemptHTTP2 != origForceH2 {
		t.Fatalf("ForceAttemptHTTP2 = %v, want %v", tr1.ForceAttemptHTTP2, origForceH2)
	}
	if defaultTr.MaxIdleConns != origMaxIdle ||
		defaultTr.MaxIdleConnsPerHost != origMaxIdlePerHost ||
		defaultTr.IdleConnTimeout != origIdleTimeout {
		t.Fatal("newPushHTTPTransport mutated http.DefaultTransport")
	}
}

func TestNewFCMSenderTransportAndTimeout(t *testing.T) {
	var tokenFetches atomic.Int32
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := tokenFetches.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			// 45s lifetime is > default 10s expiry delta, but < 60s early-expiry buffer.
			_, _ = w.Write([]byte(`{"access_token":"fcm-tok-short","token_type":"Bearer","expires_in":45}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"fcm-tok-long","token_type":"Bearer","expires_in":300}`))
	}))
	defer tokenSrv.Close()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate test RSA key: %v", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal test private key: %v", err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: pkcs8,
	})

	sa := map[string]string{
		"type":         "service_account",
		"project_id":   "test-project",
		"private_key":  string(pemKey),
		"client_email": "fcm-test@test-project.iam.gserviceaccount.com",
		"token_uri":    tokenSrv.URL + "/token",
	}
	raw, err := json.Marshal(sa)
	if err != nil {
		t.Fatalf("marshal service account: %v", err)
	}

	credPath := filepath.Join(t.TempDir(), "service-account.json")
	if err := os.WriteFile(credPath, raw, 0o600); err != nil {
		t.Fatalf("write credentials file: %v", err)
	}

	sender, err := NewFCMSender(credPath, "test-project")
	if err != nil {
		t.Fatalf("NewFCMSender failed: %v", err)
	}
	if sender.tokenSource == nil {
		t.Fatal("expected non-nil tokenSource")
	}
	if sender.httpClient == nil {
		t.Fatal("expected non-nil httpClient")
	}
	if sender.httpClient.Timeout != 10*time.Second {
		t.Fatalf("FCMSender httpClient.Timeout = %v, want 10s", sender.httpClient.Timeout)
	}
	assertPushTransportSettings(t, sender.httpClient.Transport)

	tok1, err := sender.tokenSource.Token()
	if err != nil {
		t.Fatalf("FCM first Token() failed: %v", err)
	}
	if tok1.AccessToken != "fcm-tok-short" {
		t.Fatalf("FCM first token = %q, want fcm-tok-short", tok1.AccessToken)
	}

	// Second call must refresh immediately because 45s < 60s early-expiry buffer.
	tok2, err := sender.tokenSource.Token()
	if err != nil {
		t.Fatalf("FCM second Token() failed: %v", err)
	}
	if tok2.AccessToken != "fcm-tok-long" {
		t.Fatalf("FCM second token = %q, want fcm-tok-long", tok2.AccessToken)
	}

	// Third call must reuse cached 300s token.
	tok3, err := sender.tokenSource.Token()
	if err != nil {
		t.Fatalf("FCM third Token() failed: %v", err)
	}
	if tok3.AccessToken != "fcm-tok-long" {
		t.Fatalf("FCM third token = %q, want fcm-tok-long", tok3.AccessToken)
	}
	if got := tokenFetches.Load(); got != 2 {
		t.Fatalf("FCM token endpoint calls = %d, want 2", got)
	}
}

type funcTokenSource func() (*oauth2.Token, error)

func (f funcTokenSource) Token() (*oauth2.Token, error) {
	return f()
}

func TestNewPushTokenSourceRefreshes60sEarly(t *testing.T) {
	var calls atomic.Int32
	base := funcTokenSource(func() (*oauth2.Token, error) {
		n := calls.Add(1)
		if n == 1 {
			// Expires in 45s: > default 10s expiry delta, but < 60s early-expiry buffer.
			return &oauth2.Token{
				AccessToken: "tok-expiring-soon",
				TokenType:   "Bearer",
				Expiry:      time.Now().Add(45 * time.Second),
			}, nil
		}
		return &oauth2.Token{
			AccessToken: "tok-fresh",
			TokenType:   "Bearer",
			Expiry:      time.Now().Add(5 * time.Minute),
		}, nil
	})

	ts := newPushTokenSource(base)

	tok1, err := ts.Token()
	if err != nil {
		t.Fatalf("first Token() error: %v", err)
	}
	if tok1.AccessToken != "tok-expiring-soon" {
		t.Fatalf("first token = %q, want tok-expiring-soon", tok1.AccessToken)
	}

	// Second call must refresh immediately because 45s < 60s early expiry.
	tok2, err := ts.Token()
	if err != nil {
		t.Fatalf("second Token() error: %v", err)
	}
	if tok2.AccessToken != "tok-fresh" {
		t.Fatalf("second token = %q, want tok-fresh", tok2.AccessToken)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("underlying token source calls = %d, want 2", got)
	}

	// Subsequent concurrent calls should reuse tok-fresh without extra fetches.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := ts.Token()
			if err != nil {
				t.Errorf("concurrent Token() error: %v", err)
				return
			}
			if tok.AccessToken != "tok-fresh" {
				t.Errorf("concurrent token = %q, want tok-fresh", tok.AccessToken)
			}
		}()
	}
	wg.Wait()

	if got := calls.Load(); got != 2 {
		t.Fatalf("expected cached token reuse, underlying calls = %d, want 2", got)
	}
}

func TestNewTTRSClientTransportEarlyExpiryAndContextCancel(t *testing.T) {
	var tokenFetches atomic.Int32
	var mu sync.Mutex
	var seenAuthHeaders []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			n := tokenFetches.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				// 45s lifetime triggers 60s early refresh on next request.
				_, _ = w.Write([]byte(`{"access_token":"ttrs-tok-1","token_type":"Bearer","expires_in":45}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"ttrs-tok-2","token_type":"Bearer","expires_in":300}`))
		case "/employees/v3/accounts/user-1/notifications":
			mu.Lock()
			seenAuthHeaders = append(seenAuthHeaders, r.Header.Get("Authorization"))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","data":[{"user_id":"user-1","service_id":"svc-1","token":"push-tok","mobile_device":"android_1"}]}`))
		case "/employees/v3/accounts/slow-user/notifications":
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewTTRSClient(srv.URL, srv.URL+"/token", "client_credentials", "cid", "csec", 2500)
	if client.httpClient.Timeout != 2500*time.Millisecond {
		t.Fatalf("TTRSClient httpClient.Timeout = %v, want 2.5s", client.httpClient.Timeout)
	}
	assertPushTransportSettings(t, client.httpClient.Transport)

	for i := 0; i < 3; i++ {
		entries, err := client.FetchNotifications(context.Background(), "user-1")
		if err != nil {
			t.Fatalf("FetchNotifications call %d failed: %v", i+1, err)
		}
		if len(entries) != 1 || entries[0].Token != "push-tok" {
			t.Fatalf("unexpected entries on call %d: %#v", i+1, entries)
		}
	}

	if got := tokenFetches.Load(); got != 2 {
		t.Fatalf("token endpoint calls = %d, want 2 (early refresh after 45s token, reuse 300s token)", got)
	}
	mu.Lock()
	gotAuth := append([]string(nil), seenAuthHeaders...)
	mu.Unlock()
	wantAuth := []string{"Bearer ttrs-tok-1", "Bearer ttrs-tok-2", "Bearer ttrs-tok-2"}
	if len(gotAuth) != len(wantAuth) {
		t.Fatalf("auth headers = %v, want %v", gotAuth, wantAuth)
	}
	for i := range wantAuth {
		if gotAuth[i] != wantAuth[i] {
			t.Fatalf("auth header[%d] = %q, want %q", i, gotAuth[i], wantAuth[i])
		}
	}

	// Verify context cancellation still aborts requests promptly on the cloned transport.
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := client.FetchNotifications(ctx, "slow-user")
	if err == nil {
		t.Fatal("expected error from canceled FetchNotifications context")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("FetchNotifications took %v to cancel, want < 1s", elapsed)
	}
}
