package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/sip"
)

type queueTestDB struct {
	logstore.LogStore
	db *pgxpool.Pool
}

func (q queueTestDB) GetDB() *pgxpool.Pool { return q.db }

func TestQueueNumbersAdminOnly(t *testing.T) {
	s := &Server{adminPassword: "local-only"}
	for _, method := range []string{"GET", "PUT"} {
		req := httptest.NewRequest(method, "/config/queue-numbers", nil)
		w := httptest.NewRecorder()
		s.handleQueueNumbers(w, req)
		if w.Code != 403 {
			t.Fatal(w.Code)
		}
		req.Header.Set("Authorization", "Bearer local-only")
		w = httptest.NewRecorder()
		s.handleQueueNumbers(w, req)
		if w.Code != 503 {
			t.Fatal(w.Code)
		}
	}
}

func TestQueueNumbersPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL instance")
	}
	ctx := context.Background()
	conf, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	conf.MaxConns = 1
	db, err := pgxpool.NewWithConfig(ctx, conf)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	raw, err := os.ReadFile("../../migrations/202612260002_queue_numbers.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	if _, err = db.Exec(ctx, strings.Replace(up, "CREATE TABLE", "CREATE TEMP TABLE", 1)); err != nil {
		t.Fatal(err)
	}
	gw := &sip.Server{}
	s := &Server{sipMaker: gw, adminPassword: "local-only", logStore: queueTestDB{db: db}}
	call := func(body string, status int) queueSettings {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPut
		}
		req := httptest.NewRequest(method, "/config/queue-numbers", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer local-only")
		w := httptest.NewRecorder()
		s.handleQueueNumbers(w, req)
		if w.Code != status {
			t.Fatalf("got %d, want %d, %s", w.Code, status, w.Body.String())
		}
		var q queueSettings
		if status == 200 && json.Unmarshal(w.Body.Bytes(), &q) != nil {
			t.Fatal("invalid response")
		}
		return q
	}
	if q := call("", 200); q.Revision != 1 || len(q.Rules) != 0 {
		t.Fatal(q)
	}
	for _, r := range []string{"null", `[{"number":"*","mode":"single"}]`, `[{"number":"001","mode":"single"},{"number":"001","mode":"continuous"}]`, `[{"number":"123","mode":"other"}]`} {
		call(`{"revision":1,"rules":`+r+"}", 400)
	}
	body := `{"revision":1,"rules":[{"number":"14131","mode":"continuous"},{"number":"001","mode":"single"}]}`
	call(body, 200)
	call(body, 409)
	if gw.QueueRevision() != 2 {
		t.Fatal("not published")
	}
	gw = &sip.Server{}
	s.sipMaker = gw
	if q := call("", 200); q.Revision != 2 || len(q.Rules) != 2 || q.Rules[1].Number != "001" || gw.QueueRevision() != 2 {
		t.Fatal(q)
	}
	call(`{"revision":2,"rules":[]}`, 200)
	if q := call("", 200); q.Revision != 3 || len(q.Rules) != 0 {
		t.Fatal(q)
	}
}
