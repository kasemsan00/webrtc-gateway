package logstore

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"webrtc-sip-gateway/internal/config"
)

func TestApplyPoolConfigDefaults(t *testing.T) {
	const baseDSN = "postgres://gateway:secret@127.0.0.1:5432/gateway?sslmode=disable"

	cases := []struct {
		name               string
		dsn                string
		configuredMaxConns int
		wantMaxConns       int32
		wantMinConns       int32
		wantMinIdleConns   int32
	}{
		{
			name:               "default max conns when unset",
			dsn:                baseDSN,
			configuredMaxConns: 0,
			wantMaxConns:       int32(config.DefaultDBMaxConns),
			wantMinConns:       defaultPoolMinConns,
			wantMinIdleConns:   defaultPoolMinIdleConns,
		},
		{
			name:               "negative configured max conns falls back to default",
			dsn:                baseDSN,
			configuredMaxConns: -10,
			wantMaxConns:       int32(config.DefaultDBMaxConns),
			wantMinConns:       defaultPoolMinConns,
			wantMinIdleConns:   defaultPoolMinIdleConns,
		},
		{
			name:               "below minimum clamps to MinDBMaxConns",
			dsn:                baseDSN,
			configuredMaxConns: 1,
			wantMaxConns:       int32(config.MinDBMaxConns),
			wantMinConns:       defaultPoolMinConns,
			wantMinIdleConns:   defaultPoolMinIdleConns,
		},
		{
			name:               "explicit in-range max conns preserved",
			dsn:                baseDSN,
			configuredMaxConns: 32,
			wantMaxConns:       32,
			wantMinConns:       defaultPoolMinConns,
			wantMinIdleConns:   defaultPoolMinIdleConns,
		},
		{
			name:               "above maximum clamps to MaxDBMaxConns",
			dsn:                baseDSN,
			configuredMaxConns: 500,
			wantMaxConns:       int32(config.MaxDBMaxConns),
			wantMinConns:       defaultPoolMinConns,
			wantMinIdleConns:   defaultPoolMinIdleConns,
		},
		{
			name:               "overrides DSN pool query parameters safely",
			dsn:                baseDSN + "&pool_max_conns=1&pool_min_conns=50&pool_min_idle_conns=50&pool_ping_timeout=0s&pool_max_conn_lifetime_jitter=0s",
			configuredMaxConns: 10,
			wantMaxConns:       10,
			wantMinConns:       defaultPoolMinConns,
			wantMinIdleConns:   defaultPoolMinIdleConns,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			poolCfg, err := pgxpool.ParseConfig(tc.dsn)
			if err != nil {
				t.Fatalf("pgxpool.ParseConfig failed: %v", err)
			}

			applyPoolConfigDefaults(poolCfg, tc.configuredMaxConns)

			if poolCfg.MaxConns != tc.wantMaxConns {
				t.Fatalf("MaxConns = %d, want %d", poolCfg.MaxConns, tc.wantMaxConns)
			}
			if poolCfg.MinConns != tc.wantMinConns {
				t.Fatalf("MinConns = %d, want %d", poolCfg.MinConns, tc.wantMinConns)
			}
			if poolCfg.MinIdleConns != tc.wantMinIdleConns {
				t.Fatalf("MinIdleConns = %d, want %d", poolCfg.MinIdleConns, tc.wantMinIdleConns)
			}
			if poolCfg.MinConns > poolCfg.MaxConns {
				t.Fatalf("MinConns (%d) exceeds MaxConns (%d)", poolCfg.MinConns, poolCfg.MaxConns)
			}
			if poolCfg.MinIdleConns > poolCfg.MaxConns {
				t.Fatalf("MinIdleConns (%d) exceeds MaxConns (%d)", poolCfg.MinIdleConns, poolCfg.MaxConns)
			}
			if poolCfg.MaxConnLifetime != time.Hour {
				t.Fatalf("MaxConnLifetime = %v, want 1h", poolCfg.MaxConnLifetime)
			}
			if poolCfg.MaxConnLifetimeJitter != 5*time.Minute {
				t.Fatalf("MaxConnLifetimeJitter = %v, want 5m", poolCfg.MaxConnLifetimeJitter)
			}
			if poolCfg.MaxConnIdleTime != 30*time.Minute {
				t.Fatalf("MaxConnIdleTime = %v, want 30m", poolCfg.MaxConnIdleTime)
			}
			if poolCfg.PingTimeout != 2*time.Second {
				t.Fatalf("PingTimeout = %v, want 2s", poolCfg.PingTimeout)
			}
		})
	}
}

func TestApplyPoolConfigDefaultsNilSafe(t *testing.T) {
	applyPoolConfigDefaults(nil, 25)
}

func TestClampPoolMinConns(t *testing.T) {
	cases := []struct {
		desired  int32
		maxConns int32
		want     int32
	}{
		{desired: 2, maxConns: 4, want: 2},
		{desired: 2, maxConns: 2, want: 2},
		{desired: 2, maxConns: 1, want: 1},
		{desired: 5, maxConns: 2, want: 2},
		{desired: 2, maxConns: 0, want: 0},
		{desired: 2, maxConns: -3, want: 0},
		{desired: 0, maxConns: 4, want: 0},
		{desired: -1, maxConns: 4, want: 0},
	}

	for _, tc := range cases {
		if got := clampPoolMinConns(tc.desired, tc.maxConns); got != tc.want {
			t.Fatalf("clampPoolMinConns(%d, %d) = %d, want %d", tc.desired, tc.maxConns, got, tc.want)
		}
	}
}
