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
			if err := maintainGraph(ctx, db, p); err != nil && ctx.Err() == nil {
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
