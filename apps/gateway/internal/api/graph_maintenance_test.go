package api

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"webrtc-sip-gateway/internal/session"
)

func assertHistoryCount(t *testing.T, db *pgxpool.Pool, query string, want int) {
	t.Helper()
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM "+query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Fatalf("%s: got %d, want %d", query, n, want)
	}
}

func TestGraphMaintenanceIsolation(t *testing.T) {
	db, exec, _ := graphTestDB(t)
	p := session.DefaultBandwidth()
	p.Revision = 1
	p.PathRetentionDays = 5
	exec(`INSERT INTO call_stats(ts,data) VALUES(now()-interval '40 days','{}'),
             (now()-interval '6 days','{"rtpPath":{},"keep":1}');
    INSERT INTO call_graph(session_id,ts,counters,step,path) VALUES
       ('expired',now()-interval '91 days','{}',1,'x'),
       ('old',now()-interval '31 days','{}',1,'x'),
       ('recent',now()-interval '6 days','{}',1,'x');
    ALTER TABLE call_graph ADD CONSTRAINT reject_rollup CHECK (NOT rolled)`)
	stale := p
	stale.Revision = 2
	if err := maintainGraph(t.Context(), db, stale); err != nil {
		t.Fatal(err)
	}
	assertHistoryCount(t, db, "call_graph WHERE path IS NOT NULL", 3)
	assertHistoryCount(t, db, "call_stats", 3)
	if err := maintainGraph(t.Context(), db, p); err == nil || !strings.Contains(err.Error(), "reject_rollup") {
		t.Fatalf("expected rollup failure, got %v", err)
	}
	// The failed replacement must leave its raw input intact. All cleanup commits survive.
	assertHistoryCount(t, db, "call_graph WHERE session_id='old' AND NOT rolled AND path IS NULL", 1)
	assertHistoryCount(t, db, "call_graph WHERE session_id='expired' OR path IS NOT NULL", 0)
	assertHistoryCount(t, db, "call_stats WHERE managed_history", 1)
	assertHistoryCount(t, db, `call_stats WHERE data='{"keep":1}'`, 1)
	assertHistoryCount(t, db, "call_stats WHERE NOT managed_history", 1)
	exec("ALTER TABLE call_graph DROP CONSTRAINT reject_rollup; ALTER TABLE call_stats RENAME TO unavailable")
	if err := maintainGraph(t.Context(), db, p); err == nil || !strings.Contains(err.Error(), "diagnostics") {
		t.Fatalf("expected cleanup failure, got %v", err)
	}
	assertHistoryCount(t, db, "call_graph WHERE rolled AND samples=1 AND rtt IS NULL", 1)
}

func TestGraphCleanupBudget(t *testing.T) {
	db, exec, _ := graphTestDB(t)
	p := session.DefaultBandwidth()
	p.Revision = 1
	p.GraphFineDays = p.GraphDays
	p.PathRetentionDays = 2
	const limit = historyBatchSize * historyMaxBatches
	exec(fmt.Sprintf(`INSERT INTO call_stats(ts,data)
		SELECT now()-interval '31 days','{}' FROM generate_series(1,%d);
		INSERT INTO call_stats(ts,data)
		SELECT now()-interval '3 days','{"rtpPath":{},"keep":1}' FROM generate_series(1,6000);
		INSERT INTO call_graph(session_id,ts,step,counters,path)
		SELECT i::text,now()-interval '31 days',1,'{}','x' FROM generate_series(1,15000) i`, limit+1))
	for _, remaining := range []int{1, 0} {
		if err := maintainGraph(t.Context(), db, p); err != nil {
			t.Fatal(err)
		}
		assertHistoryCount(t, db, "call_stats WHERE managed_history AND ts<now()-interval '30 days'", remaining)
		assertHistoryCount(t, db, `call_stats WHERE data='{"keep":1}'`, 6000)
		assertHistoryCount(t, db, "call_graph WHERE NOT rolled AND path IS NULL", 15000)
	}
}

// Feed one or more 30s maintenance intervals at 500 simultaneous sessions.
// All timestamps align to complete buckets. No wall-clock wait is needed.
func seedHistoryTicks(t *testing.T, db *pgxpool.Pool, ticks int) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO call_graph(session_id,ts,step,counters,rtt,path,gaps)
        SELECT lpad(s::text,12,'0'),date_trunc('minute',now())-interval '31 days'+i*interval '1 second',
           1,ARRAY[i,2,3,4,5,6]::bigint[],i%15,repeat('x',197)::bytea,(i%15=2)::int
        FROM generate_series(0,$1::int*30-1) i CROSS JOIN generate_series(1,500) s`,
		`INSERT INTO call_graph(session_id,ts,step,counters,rolled,samples,path)
        SELECT lpad(s::text,12,'0'),date_trunc('minute',now())-interval '91 days'+i*interval '15 seconds',
           15,ARRAY[i,2,3,4,5,6]::bigint[],true,15,repeat('x',197)::bytea
        FROM generate_series(0,$1::int*2-1) i CROSS JOIN generate_series(1,500) s`,
		`INSERT INTO call_stats(session_id,ts,data)
        SELECT lpad(s::text,12,'0'),now()-interval '31 days'+i*interval '5 seconds',
           jsonb_build_object('rtpPath',jsonb_build_object('step',5000),'pulse',repeat('x',1000))
        FROM generate_series(0,$1::int*6-1) i CROSS JOIN generate_series(1,500) s`,
	} {
		if _, err := db.Exec(t.Context(), q, ticks); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGraphMaintenance500(t *testing.T) {
	db, exec, _ := graphTestDB(t)
	p := session.DefaultBandwidth()
	p.Revision = 1
	large := os.Getenv("GRAPH_SCALE_TEST") == "1"
	if large {
		exec(`INSERT INTO call_graph(session_id,ts,step,counters,rtt,path)
        SELECT left(md5((i/300)::text||':'||s::text),12),now()-i*interval '1 second',
          1,ARRAY[1,2,3,4,5,6]::bigint[],33.3,repeat('x',197)::bytea
        FROM generate_series(1,2000) i CROSS JOIN generate_series(1,500) s;
        INSERT INTO call_stats(session_id,ts,data)
        SELECT s::text,now()-i*interval '5 seconds',jsonb_build_object('rtpPath',i,'pulse',repeat('x',1000))
        FROM generate_series(1,400) i CROSS JOIN generate_series(1,500) s`)
	}
	for round, ticks := range []int{1, 2, 4} {
		if round > 0 {
			exec("DELETE FROM call_graph WHERE rolled")
		}
		seedHistoryTicks(t, db, ticks)
		if round == 0 {
			exec("ANALYZE call_graph; ANALYZE call_stats")
			if large {
				checkGraphPlans(t, db)
			}
		}
		start := time.Now()
		if err := maintainGraph(t.Context(), db, p); err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(start)
		assertHistoryCount(t, db, "call_graph WHERE NOT rolled AND ts<now()-interval '30 days'", 0)
		assertHistoryCount(t, db, "call_graph WHERE ts<now()-interval '90 days'", 0)
		assertHistoryCount(t, db, "call_stats WHERE managed_history AND ts<now()-interval '30 days'", 0)
		assertHistoryCount(t, db, `call_graph WHERE rolled AND samples=15 AND step=15 AND gaps=1
            AND rtt_min=0 AND rtt_max=14 AND rtt=7 AND counters[1]%15=14 AND octet_length(path)=197`, ticks*1000)
		assertHistoryCount(t, db, "call_graph WHERE rolled", ticks*1000)
		t.Logf("500 sessions, %ds input: rolled %d into %d, expired %d graph + %d stats, zero backlog in %v",
			ticks*30, ticks*15000, ticks*1000, ticks*1000, ticks*3000, elapsed)
	}
	if large {
		assertHistoryCount(t, db, "call_graph WHERE NOT rolled", 1000000)
		assertHistoryCount(t, db, "call_stats WHERE managed_history", 200000)
	}
}

func checkGraphPlans(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	for _, mode := range []string{"force_generic_plan", "force_custom_plan"} {
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode="+mode); err != nil {
				return err
			}
			for _, q := range []struct{ name, sql, args string }{
				{"roll", rollGraphSQL, "30,15,4000"},
				{"stats", expireDiagnosticsSQL, "30,4000"},
				{"graph", expireGraphSQL, "90,4000"},
				{"paths", expireGraphPathSQL, "2,4000"},
				{"details", expirePathSQL, "2,4000"},
			} {
				if _, err := tx.Exec(ctx, "PREPARE test_"+q.name+" AS "+q.sql); err != nil {
					return err
				}
				rows, err := tx.Query(ctx, "EXPLAIN EXECUTE test_"+q.name+"("+q.args+")")
				if err != nil {
					return err
				}
				plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
				if err != nil {
					return err
				}
				if _, err = tx.Exec(ctx, "DEALLOCATE test_"+q.name); err != nil {
					return err
				}
				for _, line := range plan {
					if strings.Contains(line, "Seq Scan on call_") {
						return fmt.Errorf("%s %s:\n%s", mode, q.name, strings.Join(plan, "\n"))
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: no sequential scans on graph or stats in all five jobs", mode)
	}
}
