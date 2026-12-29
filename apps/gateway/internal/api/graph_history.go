package api

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gorilla/mux"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"webrtc-sip-gateway/internal/session"
)

// Graph sampling is independent of the diagnostic sampler. LivePath and
// MediaPulse(false) never advance baselines or clear interval peaks.
func (s *Server) startGraphHistory(ctx context.Context) {
	if s.sessionMgr == nil || !s.statsCollectionEnabled() || s.logStore.GetDB() == nil {
		return
	}
	db := s.logStore.GetDB()
	go func() {
		var last time.Time
		var encoder pathEncoder
		runStatsCollector(ctx, time.Second, func(now time.Time) {
			policy := s.sessionMgr.Bandwidth()
			step := time.Duration(policy.GraphSeconds) * time.Second
			if policy.Revision == 0 || step == 0 || now.Sub(last) < step-50*time.Millisecond {
				return
			}
			last = now
			var rows [][]any
			for _, c := range s.sessionMgr.ListSessions() {
				if c.GetState() == session.StateEnded {
					continue
				}
				pulse := c.MediaPulse(now, false)
				path := c.LivePath(now, step)
				packed, err := encoder.pack(path)
				if err != nil {
					log.Print("Graph path encoding failed")
					continue
				}
				gaps := 0
				if pulse.AudioGap || pulse.VideoGap {
					gaps = 1
				}
				counters := make([]int64, 0, 6)
				for _, n := range pulse.Bytes {
					counters = append(counters, int64(n))
				}
				for _, n := range pulse.Frames {
					counters = append(counters, int64(n))
				}
				rows = append(rows, []any{c.ID, now.UTC(), policy.GraphSeconds, counters, pulse.RTT, packed, gaps})
			}
			if len(rows) == 0 {
				return
			}
			work, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
			defer cancel()
			if err := writeGraph(work, db, rows); err != nil && ctx.Err() == nil {
				log.Printf("Graph write failed for %d samples: %v", len(rows), err)
			}
		}, nil)
	}()
	go func() {
		runStatsCollector(ctx, 30*time.Second, func(_ time.Time) {
			p := s.sessionMgr.Bandwidth()
			if p.Revision == 0 {
				return
			}
			work, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if err := maintainGraph(work, db, p); err != nil && ctx.Err() == nil {
				log.Printf("Graph maintenance failed: %v", err)
			}
		}, nil)
	}()
}

func writeGraph(ctx context.Context, db *pgxpool.Pool, rows [][]any) error {
	_, err := db.CopyFrom(ctx, pgx.Identifier{"call_graph"}, []string{"session_id", "ts", "step", "counters", "rtt", "path", "gaps"}, pgx.CopyFromRows(rows))
	return err
}

// One reusable compressor per sampler. Queue-video diagnostics remain in
// call_stats. The graph stores only the RTP chart counters and gauges.
type pathEncoder struct {
	buf bytes.Buffer
	z   *zlib.Writer
}

func (e *pathEncoder) pack(v *session.PathSnapshot) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	compact := *v
	compact.QueueVideo = nil
	e.buf.Reset()
	if e.z == nil {
		e.z = zlib.NewWriter(&e.buf)
	} else {
		e.z.Reset(&e.buf)
	}
	if err := json.NewEncoder(e.z).Encode(compact); err != nil {
		return nil, err
	}
	if err := e.z.Close(); err != nil {
		return nil, err
	}
	return bytes.Clone(e.buf.Bytes()), nil
}
func unpackPath(data []byte, step int) (*session.PathSnapshot, error) {
	if len(data) == 0 {
		return nil, nil
	}
	z, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	b, err := io.ReadAll(io.LimitReader(z, 16384))
	if err != nil {
		return nil, err
	}
	var path session.PathSnapshot
	if err = json.Unmarshal(b, &path); err != nil {
		return nil, err
	}
	path.StepMS = int64(step) * 1000
	return &path, nil
}

// Process complete time buckets only. Use the final cumulative counters so
// byte/packet deltas include the whole interval. Preserve RTT peaks and gaps.
const rollGraphSQL = `WITH boundary AS (
 SELECT least(floor(extract(epoch FROM max(ts))/$2::int)+1,
 floor(extract(epoch FROM now()-$1::int*interval '1 day')/$2::int))*$2::int AS cutoff
 FROM (SELECT ts FROM call_graph WHERE NOT rolled AND ts<now()-$1::int*interval '1 day' ORDER BY ts LIMIT 2000) oldest
), input AS MATERIALIZED (
 SELECT session_id,ts,rtt,gaps,floor(extract(epoch from ts)/$2::int) AS bucket
 FROM call_graph WHERE NOT rolled AND ts<to_timestamp((SELECT cutoff::double precision FROM boundary))
), groups AS (
 SELECT session_id,bucket,max(ts) AS last_ts,avg(rtt) AS mean,min(rtt) AS low,max(rtt) AS high,
 sum(gaps) AS gaps,count(*) AS n FROM input GROUP BY session_id,bucket
), collapsed AS (
 UPDATE call_graph g SET step=$2::int,rolled=true,rtt=a.mean,rtt_min=a.low,rtt_max=a.high,
 gaps=a.gaps,samples=a.n FROM groups a WHERE g.session_id=a.session_id AND g.ts=a.last_ts
)
DELETE FROM call_graph g USING input i,groups a
 WHERE i.session_id=a.session_id AND i.bucket=a.bucket AND i.ts<a.last_ts
 AND g.session_id=i.session_id AND g.ts=i.ts`

func maintainGraph(ctx context.Context, db *pgxpool.Pool, p session.BandwidthPolicy) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(2819173501)").Scan(&ok); err != nil || !ok {
			return err
		}
		// A second gateway may still be polling an older retention policy.
		if err := tx.QueryRow(ctx, "SELECT revision=$1 FROM gateway_bandwidth_policy WHERE singleton FOR SHARE", p.Revision).Scan(&ok); err != nil || !ok {
			return err
		}
		for _, q := range []struct {
			sql  string
			days int
		}{
			{`DELETE FROM call_stats WHERE id IN (SELECT id FROM call_stats WHERE managed_history AND ts<now()-$1::int*interval '1 day' ORDER BY ts LIMIT 2000)`, p.DiagnosticsDays},
			{`DELETE FROM call_graph WHERE ctid IN (SELECT ctid FROM call_graph WHERE ts<now()-$1::int*interval '1 day' ORDER BY ts LIMIT 2000)`, p.GraphDays},
			{`UPDATE call_graph SET path=NULL WHERE ctid IN (SELECT ctid FROM call_graph WHERE path IS NOT NULL AND ts<now()-$1::int*interval '1 day' ORDER BY ts LIMIT 2000)`, p.PathRetentionDays},
		} {
			if q.days > 0 {
				if _, err := tx.Exec(ctx, q.sql, q.days); err != nil {
					return err
				}
			}
		}
		if p.GraphFineDays == p.GraphDays {
			return nil
		}
		_, err := tx.Exec(ctx, rollGraphSQL, p.GraphFineDays, p.GraphRollupSeconds)
		return err
	})
}

type graphPoint struct {
	Time    int64                 `json:"time"`
	Step    int                   `json:"step"`
	Bytes   []int64               `json:"bytes"`
	Frames  []int64               `json:"frames"`
	RTT     *float64              `json:"rtt,omitempty"`
	Path    *session.PathSnapshot `json:"path,omitempty"`
	Samples int                   `json:"samples"`
	Gaps    int                   `json:"gaps"`
	Min     *float64              `json:"min,omitempty"`
	Max     *float64              `json:"max,omitempty"`
}

func graphPage(ctx context.Context, db *pgxpool.Pool, id string, before time.Time) ([]graphPoint, error) {
	rows, err := db.Query(ctx, `SELECT ts,step,counters,rtt,path,samples,gaps,rtt_min,rtt_max FROM call_graph
 WHERE session_id=$1 AND ts<$2 ORDER BY ts DESC LIMIT 1001`, id, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	points := []graphPoint{}
	for rows.Next() {
		var t time.Time
		var counters []int64
		var data []byte
		var v graphPoint
		if err = rows.Scan(&t, &v.Step, &counters, &v.RTT, &data, &v.Samples, &v.Gaps, &v.Min, &v.Max); err != nil {
			return nil, err
		}
		if len(counters) != 6 {
			return nil, errors.New("invalid graph counters")
		}
		v.Time = t.UnixMilli()
		v.Bytes, v.Frames = counters[:4], counters[4:]
		if v.Path, err = unpackPath(data, v.Step); err != nil {
			return nil, err
		}
		points = append(points, v)
	}
	return points, rows.Err()
}

func (s *Server) handleSessionGraph(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.logStore == nil || s.logStore.GetDB() == nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	before := time.Now().Add(time.Minute)
	if raw := r.URL.Query().Get("before"); raw != "" {
		ms, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || ms <= 0 || ms > before.UnixMilli() {
			http.Error(w, "Invalid cursor", 400)
			return
		}
		before = time.UnixMilli(ms)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	points, err := graphPage(ctx, s.logStore.GetDB(), mux.Vars(r)["sessionId"], before)
	if err != nil {
		http.Error(w, "Graph history unavailable", 503)
		return
	}
	more := len(points) > 1000
	if more {
		points = points[:1000]
	}
	s.respondJSON(w, 200, map[string]any{"items": points, "more": more})
}
