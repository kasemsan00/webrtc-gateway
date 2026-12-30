package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"webrtc-sip-gateway/internal/session"
)

// At 500 sessions a 30s tick adds 15,000 graph points and 3,000 diagnostics.
// Leave room to drain missed ticks, but stop even under a continuous backlog.
// Five independent deadlines fit within the 30s interval.
const (
	historyBatchSize  = 4000
	historyMaxBatches = 8
	historyJobTimeout = 5 * time.Second
)

// Select physical rows and consume their addresses within the same statement.
// This avoids joining a batch back to the entire table in a generic plan.
const expireDiagnosticsSQL = `DELETE FROM call_stats WHERE ctid = ANY(ARRAY(
 SELECT ctid FROM call_stats WHERE managed_history AND ts < now()-$1::int*interval '1 day'
 ORDER BY ts LIMIT $2 FOR UPDATE SKIP LOCKED))`

const expireGraphSQL = `DELETE FROM call_graph WHERE ctid = ANY(ARRAY(
 SELECT ctid FROM call_graph WHERE ts < now()-$1::int*interval '1 day'
 ORDER BY ts LIMIT $2 FOR UPDATE SKIP LOCKED))`

const expireGraphPathSQL = `UPDATE call_graph SET path=NULL WHERE ctid = ANY(ARRAY(
 SELECT ctid FROM call_graph WHERE path IS NOT NULL AND ts < now()-$1::int*interval '1 day'
 ORDER BY ts LIMIT $2 FOR UPDATE SKIP LOCKED))`

const expirePathSQL = `UPDATE call_stats SET data=data-'rtpPath' WHERE ctid = ANY(ARRAY(
 SELECT ctid FROM call_stats WHERE data ? 'rtpPath' AND ts < now()-$1::int*interval '1 day'
 ORDER BY ts LIMIT $2 FOR UPDATE SKIP LOCKED))`

// Find a range on the raw timestamp index, extending the last bucket to its
// end. Never split a bucket, even if that takes us over the batch target.
// DELETE RETURNING supplies all the rows to the aggregate without a second
// join to call_graph. Both changes commit together, including singleton buckets.
const rollGraphSQL = `WITH bounds AS MATERIALIZED (
 SELECT min(ts) AS lo, date_bin($2::int * interval '1 second', max(ts), 'epoch') +
        $2::int * interval '1 second' AS hi
 FROM (
   SELECT ts FROM call_graph WHERE NOT rolled
   AND ts < date_bin($2::int * interval '1 second', now()-$1::int*interval '1 day', 'epoch')
   ORDER BY ts LIMIT $3
 ) oldest
), removed AS (
 DELETE FROM call_graph WHERE NOT rolled
 AND ts >= (SELECT lo FROM bounds) AND ts < (SELECT hi FROM bounds)
 RETURNING session_id,ts,counters,path,rtt,gaps,
           date_bin($2::int * interval '1 second',ts,'epoch') AS bucket
)
INSERT INTO call_graph(session_id,ts,step,counters,path,rolled,rtt,rtt_min,rtt_max,gaps,samples)
SELECT DISTINCT ON (session_id,bucket) session_id,ts,$2::int,counters,path,true,
 avg(rtt) OVER w,min(rtt) OVER w,max(rtt) OVER w,sum(gaps) OVER w,count(*) OVER w
FROM removed
WINDOW w AS (PARTITION BY session_id,bucket ORDER BY ts DESC
 ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING)
ORDER BY session_id,bucket,ts DESC`

type historyJob struct {
	name, sql string
	days      int
}

func maintainGraph(ctx context.Context, db *pgxpool.Pool, p session.BandwidthPolicy) error {
	jobs := []historyJob{
		{"diagnostics", expireDiagnosticsSQL, p.DiagnosticsDays},
		{"graph", expireGraphSQL, p.GraphDays},
		{"diagnostic paths", expirePathSQL, p.PathRetentionDays},
		{"graph paths", expireGraphPathSQL, p.PathRetentionDays},
	}
	if p.GraphFineDays < p.GraphDays {
		jobs = append(jobs, historyJob{"rollup", rollGraphSQL, p.GraphFineDays})
	}
	var failures []error
	for _, job := range jobs {
		if job.days <= 0 {
			continue
		}
		if ctx.Err() != nil {
			return errors.Join(ctx.Err(), errors.Join(failures...))
		}
		work, cancel := context.WithTimeout(ctx, historyJobTimeout)
		err := job.run(work, db, p)
		cancel()
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", job.name, err))
		}
	}
	return errors.Join(failures...)
}

func (job historyJob) run(ctx context.Context, db *pgxpool.Pool, p session.BandwidthPolicy) error {
	for range historyMaxBatches {
		more := false
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			// Recheck ownership and the retention policy on every commit boundary.
			var ok bool
			if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(2819173501)").Scan(&ok); err != nil || !ok {
				return err
			}
			if err := tx.QueryRow(ctx, "SELECT revision=$1 FROM gateway_bandwidth_policy WHERE singleton FOR SHARE", p.Revision).Scan(&ok); err != nil || !ok {
				return err
			}
			if job.sql == rollGraphSQL {
				tag, err := tx.Exec(ctx, job.sql, job.days, p.GraphRollupSeconds, historyBatchSize)
				// INSERT counts groups, not input samples. Probe until empty.
				more = tag.RowsAffected() > 0
				return err
			}
			tag, err := tx.Exec(ctx, job.sql, job.days, historyBatchSize)
			more = tag.RowsAffected() == historyBatchSize
			return err
		})
		if err != nil || !more {
			return err
		}
	}
	return nil
}
