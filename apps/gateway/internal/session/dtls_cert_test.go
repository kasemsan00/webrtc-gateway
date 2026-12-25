package session

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/config"
)

func sha256Fingerprint(t *testing.T, cert webrtc.Certificate) string {
	t.Helper()
	fps, err := cert.GetFingerprints()
	if err != nil {
		t.Fatalf("GetFingerprints() error = %v", err)
	}
	for _, fp := range fps {
		if strings.EqualFold(fp.Algorithm, "sha-256") && fp.Value != "" {
			return strings.ToLower(fp.Value)
		}
	}
	t.Fatalf("no sha-256 fingerprint found in %+v", fps)
	return ""
}

func sdpSHA256Fingerprint(t *testing.T, sdp string) string {
	t.Helper()
	for _, rawLine := range strings.Split(sdp, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if strings.HasPrefix(line, "a=fingerprint:sha-256 ") {
			return strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "a=fingerprint:sha-256 ")))
		}
	}
	t.Fatalf("no sha-256 fingerprint line in SDP:\n%s", sdp)
	return ""
}

func TestDTLSCertCacheCachesAndRotatesAfter12Hours(t *testing.T) {
	var nowMu sync.Mutex
	current := time.Now()
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return current
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		current = current.Add(d)
		nowMu.Unlock()
	}

	var genCalls atomic.Int32
	cache := newDTLSCertCacheWithOptions(
		defaultDTLSCertRotateInterval,
		defaultDTLSCertExpiryMargin,
		nowFn,
		func() (*webrtc.Certificate, error) {
			genCalls.Add(1)
			return generateECDSAP256Certificate()
		},
	)

	cert1, ok := cache.Get()
	if !ok {
		t.Fatal("expected first Get() to generate a certificate")
	}
	if genCalls.Load() != 1 {
		t.Fatalf("genCalls = %d, want 1", genCalls.Load())
	}
	fp1 := sha256Fingerprint(t, cert1)
	if !cert1.Expires().After(nowFn().Add(24 * time.Hour)) {
		t.Fatalf("expected generated cert to expire well after 12h rotation window, got %v", cert1.Expires())
	}

	// Just before 12h rotation: must return cached cert without regenerating.
	advance(11*time.Hour + 59*time.Minute)
	cert1Again, ok := cache.Get()
	if !ok {
		t.Fatal("expected cached Get() to succeed")
	}
	if genCalls.Load() != 1 {
		t.Fatalf("genCalls before rotation = %d, want 1", genCalls.Load())
	}
	if !cert1.Equals(cert1Again) {
		t.Fatal("expected identical cached certificate before 12h rotation")
	}

	// At 12h: must rotate to a new certificate with a fresh fingerprint.
	advance(2 * time.Minute)
	cert2, ok := cache.Get()
	if !ok {
		t.Fatal("expected rotated Get() to succeed")
	}
	if genCalls.Load() != 2 {
		t.Fatalf("genCalls after rotation = %d, want 2", genCalls.Load())
	}
	fp2 := sha256Fingerprint(t, cert2)
	if cert1.Equals(cert2) || fp1 == fp2 {
		t.Fatalf("expected rotated certificate with distinct fingerprint, both were %s", fp1)
	}
}

func TestDTLSCertCacheConcurrentAccess(t *testing.T) {
	var nowMu sync.Mutex
	current := time.Now()
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return current
	}

	var genCalls atomic.Int32
	cache := newDTLSCertCacheWithOptions(
		defaultDTLSCertRotateInterval,
		defaultDTLSCertExpiryMargin,
		nowFn,
		func() (*webrtc.Certificate, error) {
			genCalls.Add(1)
			return generateECDSAP256Certificate()
		},
	)

	const workers = 32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			if idx == workers/2 {
				nowMu.Lock()
				current = current.Add(13 * time.Hour)
				nowMu.Unlock()
			}
			cert, ok := cache.Get()
			if !ok {
				t.Errorf("worker %d: Get() returned ok=false", idx)
				return
			}
			if _, err := cert.GetFingerprints(); err != nil {
				t.Errorf("worker %d: GetFingerprints() error = %v", idx, err)
			}
		}(i)
	}
	wg.Wait()

	if calls := genCalls.Load(); calls < 1 || calls > 2 {
		t.Fatalf("expected 1 or 2 certificate generations across concurrent rotation, got %d", calls)
	}
}

func TestDTLSCertCacheFallbackAndRecovery(t *testing.T) {
	if _, ok := (*dtlsCertCache)(nil).Get(); ok {
		t.Fatal("expected nil dtlsCertCache.Get() to return false")
	}

	current := time.Now()
	nowFn := func() time.Time { return current }
	fail := true
	shortLived := false

	cache := newDTLSCertCacheWithOptions(
		12*time.Hour,
		1*time.Hour,
		nowFn,
		func() (*webrtc.Certificate, error) {
			if fail {
				return nil, errors.New("simulated entropy failure")
			}
			if shortLived {
				key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
				if err != nil {
					return nil, err
				}
				return webrtc.NewCertificate(key, x509.Certificate{
					SerialNumber: big.NewInt(1),
					Issuer:       pkix.Name{CommonName: "test"},
					Subject:      pkix.Name{CommonName: "test"},
					NotBefore:    current.Add(-time.Minute),
					NotAfter:     current.Add(14 * time.Hour),
					Version:      2,
				})
			}
			return generateECDSAP256Certificate()
		},
	)

	// Initial failure -> clean fallback (ok=false).
	if _, ok := cache.Get(); ok {
		t.Fatal("expected ok=false when initial generation fails")
	}

	// Recovery -> succeeds with a cert expiring in 14h.
	fail = false
	shortLived = true
	cert, ok := cache.Get()
	if !ok {
		t.Fatal("expected Get() to recover after generator succeeds")
	}

	// Rotation failure while cached cert is still unexpired -> keeps serving cached cert.
	fail = true
	current = current.Add(12*time.Hour + time.Minute)
	stillValid, ok := cache.Get()
	if !ok || !stillValid.Equals(cert) {
		t.Fatal("expected unexpired cached cert to be served when rotation fails")
	}

	// Once cached cert actually expires and generator still fails -> returns ok=false.
	current = current.Add(3 * time.Hour)
	if _, ok := cache.Get(); ok {
		t.Fatal("expected ok=false once cached cert expires and rotation still fails")
	}
}

func TestManagerSessionsAndReplacementShareCachedDTLSCertificate(t *testing.T) {
	mgr := NewManager(&config.Config{})
	defer mgr.Close()

	cachedCert, ok := mgr.dtlsCerts.Get()
	if !ok {
		t.Fatal("expected Manager to have a pre-generated DTLS certificate")
	}
	wantFP := sha256Fingerprint(t, cachedCert)

	sess1, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("CreateSession(1): %v", err)
	}
	defer mgr.DeleteSession(sess1.ID)

	sess2, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("CreateSession(2): %v", err)
	}
	defer mgr.DeleteSession(sess2.ID)

	offer1, err := sess1.PeerConnection.CreateOffer(nil)
	if err != nil {
		t.Fatalf("sess1 CreateOffer: %v", err)
	}
	offer2, err := sess2.PeerConnection.CreateOffer(nil)
	if err != nil {
		t.Fatalf("sess2 CreateOffer: %v", err)
	}
	if got := sdpSHA256Fingerprint(t, offer1.SDP); got != wantFP {
		t.Fatalf("sess1 fingerprint = %s, want cached %s", got, wantFP)
	}
	if got := sdpSHA256Fingerprint(t, offer2.SDP); got != wantFP {
		t.Fatalf("sess2 fingerprint = %s, want cached %s", got, wantFP)
	}

	// Replacement PeerConnection (resume/@switch) must also reuse the cached cert.
	newPC, err := sess1.createReplacementPeerConnection(config.TURNConfig{}, false, renegotiateVideoOfferDiagnostics{}, false)
	if err != nil {
		t.Fatalf("createReplacementPeerConnection: %v", err)
	}
	defer newPC.Close()

	replaceOffer, err := newPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("replacement CreateOffer: %v", err)
	}
	if got := sdpSHA256Fingerprint(t, replaceOffer.SDP); got != wantFP {
		t.Fatalf("replacement PC fingerprint = %s, want cached %s", got, wantFP)
	}

	// Clean fallback when cert cache fails: PeerConnection still creates cleanly.
	sess1.mu.Lock()
	sess1.dtlsCerts = newDTLSCertCacheWithOptions(time.Hour, time.Minute, time.Now, func() (*webrtc.Certificate, error) {
		return nil, errors.New("unavailable")
	})
	sess1.mu.Unlock()

	fallbackPC, err := sess1.createReplacementPeerConnection(config.TURNConfig{}, false, renegotiateVideoOfferDiagnostics{}, false)
	if err != nil {
		t.Fatalf("replacement PC with unavailable cert cache must fall back cleanly, got error: %v", err)
	}
	defer fallbackPC.Close()
	if _, err := fallbackPC.CreateOffer(nil); err != nil {
		t.Fatalf("fallback PC CreateOffer failed: %v", err)
	}
}
