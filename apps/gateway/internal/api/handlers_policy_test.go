package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
	"webrtc-sip-gateway/internal/policy"
	"webrtc-sip-gateway/internal/session"
	"webrtc-sip-gateway/internal/sip"
)

// Run against a disposable local PostgreSQL database. All fixtures live in a unique schema.
func TestMediaPolicyCluster(t *testing.T) {
	dsn := os.Getenv("MEDIA_TEST_DSN")
	if dsn == "" {
		t.Skip("set MEDIA_TEST_DSN to a disposable PostgreSQL instance")
	}
	t.Setenv("SIP_FORCE_AVP", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("media_test_%d", time.Now().UnixNano())
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + schema)
	defer exec("DROP SCHEMA " + schema + " CASCADE")
	sql, err := os.ReadFile("../../migrations/202612210001_sip_media_policy.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(strings.Split(string(sql), "-- +goose Down")[0])
	exec(`CREATE TABLE sip_trunks AS SELECT i::bigint id,'lab'||i username,'pbx.invalid'::text domain,5060 port,'tcp'::text transport,now() last_registered_at,NULL::timestamp last_unregistered_at,''::text last_error,true enabled FROM generate_series(1,1500) i`)
	sql, err = os.ReadFile("../../migrations/202612210002_media_route.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(strings.Split(string(sql), "-- +goose Down")[0])
	life, stop := context.WithCancel(ctx)
	defer stop()
	one := policy.Start(life, pool, "one")
	two := policy.Start(life, pool, "two")
	s := &Server{MediaPolicies: one, sessionMgr: session.NewManager(nil), sipMaker: &sip.Server{}, adminPassword: "fixture"}
	do := func(method string, in mediaChange, status int) []byte {
		t.Helper()
		payload, _ := json.Marshal(in)
		r := httptest.NewRequest(method, "/api/sip-servers", bytes.NewReader(payload))
		r.Header.Set("Authorization", "Bearer fixture")
		w := httptest.NewRecorder()
		s.handleMedia(w, r)
		if w.Code != status {
			t.Fatalf("unexpected %d %s", w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	k := policy.Endpoint("pbx.invalid", 5060, "tcp")
	in := mediaChange{Key: k, Rule: policy.Rule{Profile: "avpf"}}
	start := time.Now()
	var group mediaGroup
	if err = json.Unmarshal(do("POST", in, 200), &group); err != nil || group.Affected != 1500 || group.Registered != 1500 {
		t.Fatal(group, err)
	}
	t.Log("Preview 1500 trunks", time.Since(start))
	do("PUT", in, 409)
	in.Affected = 1500
	in.Enabled = 1500
	start = time.Now()
	do("PUT", in, 200)
	do("PUT", in, 409)
	for two.View().Rule(k).Profile != "avpf" {
		if time.Since(start) > 13*time.Second {
			t.Fatal("sync timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Log("Second cache observed AVPF", time.Since(start))
	var list struct{ Servers []mediaGroup }
	if err = json.Unmarshal(do("GET", in, 200), &list); err != nil || len(list.Servers) != 1 || list.Servers[0].Counts["AVPF"] != 1500 {
		t.Fatal(list, err)
	}
	in.Version = one.View().Rule(k).Version
	in.Rollback = in.Version
	in.Profile = "inherit"
	do("PUT", in, 200)
	deadline := time.Now().Add(13 * time.Second)
	for {
		var synced int
		if err = pool.QueryRow(ctx, "SELECT count(*) FROM sip_media_nodes WHERE revision=$1", one.View().Revision).Scan(&synced); err != nil {
			t.Fatal(err)
		}
		if synced == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("rollback heartbeat timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if one.View().Rule(k).Profile != "inherit" || two.View().Rule(k).Profile != "inherit" {
		t.Fatal("rollback failed")
	}
}
