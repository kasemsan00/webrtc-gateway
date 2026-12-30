package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/jackc/pgx/v5/pgxpool"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

func TestGraphPolicy(t *testing.T) {
	p := session.DefaultBandwidth()
	if !p.Valid() || p.GraphSeconds != 1 || p.GraphFineDays != 30 || p.GraphRollupSeconds != 15 || p.GraphDays != 90 || p.DiagnosticsDays != 30 {
		t.Fatal(p)
	}
	p.GraphDays = 29
	if p.Valid() {
		t.Fatal("invalid retention accepted")
	}
	p.GraphDays = 90
	p.GraphRollupSeconds = 2
	p.GraphSeconds = 3
	if p.Valid() {
		t.Fatal("invalid resolution accepted")
	}
}

func graphTestDB(t *testing.T) (*pgxpool.Pool, func(string), string) {
	t.Helper()
	dsn := os.Getenv("MEDIA_TEST_DSN")
	if dsn == "" {
		t.Skip("set MEDIA_TEST_DSN to a disposable PostgreSQL instance")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("graph_test_%d", time.Now().UnixNano())
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + schema)
	t.Cleanup(func() { exec("DROP SCHEMA " + schema + " CASCADE") })
	exec(`CREATE TABLE call_stats (id bigserial primary key,ts timestamptz,session_id text,data jsonb);
	CREATE INDEX stats_session ON call_stats(session_id,ts DESC);
	CREATE INDEX stats_path ON call_stats(ts) WHERE data ? 'rtpPath';
	INSERT INTO call_stats(ts) VALUES(now()-interval '40 days')`)
	sql, err := os.ReadFile("../../migrations/202612290001_graph_history.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, _ := strings.Cut(string(sql), "-- +goose Down")
	exec(up)
	exec("CREATE TABLE gateway_bandwidth_policy (singleton boolean,revision bigint,settings jsonb); INSERT INTO gateway_bandwidth_policy VALUES(true,1,'{\"liveSeconds\":2}')")
	return db, exec, down
}

func TestGraphHistory(t *testing.T) {
	ctx := context.Background()
	db, exec, down := graphTestDB(t)
	cfgGateway := &config.Config{DB: config.DBConfig{Enable: true, StatsIntervalMS: 5000}}
	manager := session.NewManager(cfgGateway)
	defer manager.Close()
	server := &Server{adminPassword: "fixture", sessionMgr: manager, runtimeConfig: cfgGateway, logStore: queueTestDB{db: db}}
	saved, err := server.readBandwidth(ctx)
	if err != nil || saved.GraphSeconds != 1 || saved.LiveSeconds != 2 {
		t.Fatal("legacy settings", saved, err)
	}
	saved.GraphDays = 30
	payload, _ := json.Marshal(saved)
	req := httptest.NewRequest("PUT", "/", strings.NewReader(string(payload)))
	req.Header.Set("Authorization", "Bearer fixture")
	resp := httptest.NewRecorder()
	server.handleBandwidth(resp, req)
	if resp.Code != 200 || server.sessionMgr.Bandwidth().GraphDays != 30 {
		t.Fatal(resp.Code, resp.Body)
	}

	exec("INSERT INTO call_stats(ts) VALUES(now()-interval '40 days'),(now())")
	now := time.Now().UTC().Truncate(time.Minute)
	old := now.Add(-31 * 24 * time.Hour)
	var enc pathEncoder
	path, err := enc.pack(&session.PathSnapshot{StepMS: 1000, TX: [2]uint64{10, 20}})
	if err != nil {
		t.Fatal(err)
	}
	var batch [][]any
	for i := 0; i < 30; i++ {
		rtt := 30.0
		if i == 5 {
			rtt = 850
		}
		batch = append(batch, []any{"a", old.Add(time.Duration(i) * time.Second), 1, []int64{int64(i), 2, 3, 4, 5, 6}, &rtt, path, 1})
	}
	for i := 0; i < 1003; i++ {
		batch = append(batch, []any{"b", now.Add(-time.Duration(i) * time.Second), 1, []int64{1, 2, 3, 4, 5, 6}, nil, nil, 0})
	}
	batch = append(batch, []any{"a", now.Add(-91 * 24 * time.Hour), 1, []int64{0, 0, 0, 0, 0, 0}, nil, nil, 0})
	if err := writeGraph(ctx, db, batch); err != nil {
		t.Fatal(err)
	}
	p := session.DefaultBandwidth()
	p.Revision = 2
	for i := 0; i < 2; i++ {
		if err := maintainGraph(ctx, db, p); err != nil {
			t.Fatal(err)
		}
	}
	read := func(id string, before time.Time) []graphPoint {
		t.Helper()
		v, err := graphPage(ctx, db, id, before)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := read("a", time.Now())
	if len(v) != 2 || v[1].Samples != 15 || v[1].Gaps != 15 || v[1].Bytes[0] != 14 || v[1].Path.StepMS != 15000 || *v[1].Min != 30 || *v[1].Max != 850 || *v[1].RTT < 84 || *v[1].RTT > 85 {
		t.Fatal(v)
	}
	recent := read("b", time.Now())
	if len(recent) != 1001 || len(read("b", time.UnixMilli(recent[999].Time))) != 3 {
		t.Fatal("pagination")
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM call_stats").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	p.PathRetentionDays = 2
	if err := maintainGraph(ctx, db, p); err != nil {
		t.Fatal(err)
	}
	if read("a", time.Now())[0].Path != nil {
		t.Fatal("path not expired")
	}
	p.GraphDays = 30
	if err := maintainGraph(ctx, db, p); err != nil {
		t.Fatal(err)
	}
	if len(read("a", time.Now())) != 0 || len(read("b", time.Now())) != 1001 {
		t.Fatal("30 day expiration")
	}
	// Approximate on-disk cost of synthetic 5-minute sessions, including indexes.
	jitter := 4.25
	sample := session.PathSnapshot{StepMS: 1000, Route: "relay", Peer: [2]string{"192.0.2.1:20345", "192.0.2.1:20347"}, Destination: [2]string{"192.0.2.2:20345", "192.0.2.2:20347"}, TX: [2]uint64{202022, 12343455}}
	for i := range sample.RX {
		sample.RX[i] = [7]uint64{uint64(12400576 + i*32103), uint64(32144 + i*33), 2, 3, 0, 0, 0}
		sample.Jitter[i] = &jitter
		sample.Reports[i] = &[2]float64{0.01, 4.5}
	}
	packed, err := enc.pack(&sample)
	if err != nil {
		t.Fatal(err)
	}
	exec("TRUNCATE call_graph")
	if _, err = db.Exec(ctx, `INSERT INTO call_graph(session_id,ts,step,counters,rtt,path)
 SELECT md5(s::text)::uuid::text,now()-i*interval '1 second',1,ARRAY[1200,43000,54000,300,200,100]::bigint[],33.3,$1 FROM generate_series(1,100) s CROSS JOIN generate_series(1,300) i`, packed); err != nil {
		t.Fatal(err)
	}
	var storage int64
	if err = db.QueryRow(ctx, "SELECT pg_total_relation_size('call_graph')").Scan(&storage); err != nil {
		t.Fatal(err)
	}
	t.Logf("Synthetic graph size including indexes: %.1f bytes/point (%d compressed path bytes)", float64(storage)/30000, len(packed))
	exec("TRUNCATE call_graph")
	call, err := manager.CreateIncomingSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	call.NoteSIPIngress(false, []byte{128, 111, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 1}, &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 9998}, time.Now())
	run, stop := context.WithCancel(ctx)
	defer stop()
	server.startGraphHistory(run)
	deadline := time.Now().Add(5 * time.Second)
	for len(read(call.ID, time.Now())) < 2 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	stop()
	r := mux.SetURLVars(httptest.NewRequest("GET", "/", nil), map[string]string{"sessionId": call.ID})
	out := httptest.NewRecorder()
	server.handleSessionGraph(out, r)
	var result struct{ Items []graphPoint }
	if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil || len(result.Items) < 2 {
		t.Fatal("sampler", err, out.Body)
	}
	latest := result.Items[0]
	dt := latest.Time - result.Items[1].Time
	if latest.Path == nil || latest.Path.RX[0][0] != 13 || dt < 950 || dt > 1050 {
		t.Fatal("sampling interval", dt, latest)
	}
	exec(down)
}
