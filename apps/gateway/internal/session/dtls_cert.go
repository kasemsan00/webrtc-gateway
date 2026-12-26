package session

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"fmt"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
)

const (
	defaultDTLSCertRotateInterval = 12 * time.Hour
	defaultDTLSCertExpiryMargin   = 1 * time.Hour
)

// dtlsCertCache pre-generates and caches an ECDSA P-256 WebRTC DTLS
// certificate across PeerConnections, rotating it periodically well before
// Pion's ~30-day certificate expiry.
type dtlsCertCache struct {
	mu             sync.RWMutex
	cert           webrtc.Certificate
	hasCert        bool
	createdAt      time.Time
	rotateInterval time.Duration
	expiryMargin   time.Duration
	now            func() time.Time
	generate       func() (*webrtc.Certificate, error)
}

func generateECDSAP256Certificate() (*webrtc.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ECDSA P-256 key: %w", err)
	}
	cert, err := webrtc.GenerateCertificate(key)
	if err != nil {
		return nil, fmt.Errorf("generate WebRTC DTLS certificate: %w", err)
	}
	return cert, nil
}

func newDTLSCertCache() *dtlsCertCache {
	c := newDTLSCertCacheWithOptions(defaultDTLSCertRotateInterval, defaultDTLSCertExpiryMargin, time.Now, generateECDSAP256Certificate)
	// Pre-generate at Manager startup so the first call pays no keygen latency.
	// Failures are non-fatal: Get() retries and callers fall back to Pion's
	// per-PeerConnection certificate generation.
	if _, ok := c.Get(); !ok {
		fmt.Println("[SessionManager] Warning: failed to pre-generate DTLS certificate; will retry on call setup")
	}
	return c
}

func newDTLSCertCacheWithOptions(
	rotateInterval time.Duration,
	expiryMargin time.Duration,
	nowFn func() time.Time,
	genFn func() (*webrtc.Certificate, error),
) *dtlsCertCache {
	if rotateInterval <= 0 {
		rotateInterval = defaultDTLSCertRotateInterval
	}
	if expiryMargin < 0 {
		expiryMargin = 0
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	if genFn == nil {
		genFn = generateECDSAP256Certificate
	}
	return &dtlsCertCache{
		rotateInterval: rotateInterval,
		expiryMargin:   expiryMargin,
		now:            nowFn,
		generate:       genFn,
	}
}

func (c *dtlsCertCache) isFreshLocked(now time.Time) bool {
	if !c.hasCert {
		return false
	}
	if now.Sub(c.createdAt) >= c.rotateInterval {
		return false
	}
	expires := c.cert.Expires()
	if !expires.IsZero() {
		if c.expiryMargin > 0 {
			if !now.Add(c.expiryMargin).Before(expires) {
				return false
			}
		} else if !now.Before(expires) {
			return false
		}
	}
	return true
}

func (c *dtlsCertCache) isUnexpiredLocked(now time.Time) bool {
	if !c.hasCert {
		return false
	}
	expires := c.cert.Expires()
	return expires.IsZero() || now.Before(expires)
}

// Get returns the current cached DTLS certificate, generating or rotating it
// when needed. Returns (zero, false) only if no unexpired certificate is
// available, allowing callers to fall back cleanly to Pion's default.
func (c *dtlsCertCache) Get() (webrtc.Certificate, bool) {
	if c == nil {
		return webrtc.Certificate{}, false
	}
	now := c.now()

	c.mu.RLock()
	if c.isFreshLocked(now) {
		cert := c.cert
		c.mu.RUnlock()
		return cert, true
	}
	c.mu.RUnlock()

	c.mu.Lock()
	defer c.mu.Unlock()

	now = c.now()
	if c.isFreshLocked(now) {
		return c.cert, true
	}

	cert, err := c.generate()
	if err != nil || cert == nil {
		if err != nil {
			fmt.Printf("[SessionManager] Warning: DTLS certificate generation failed: %v\n", err)
		}
		if c.isUnexpiredLocked(now) {
			return c.cert, true
		}
		return webrtc.Certificate{}, false
	}

	c.cert = *cert
	c.hasCert = true
	c.createdAt = now
	return c.cert, true
}
