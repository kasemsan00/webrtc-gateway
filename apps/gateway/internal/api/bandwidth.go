package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"webrtc-sip-gateway/internal/session"
)

// Preserve all other call evidence. Bound the scan with a partial index.
const expirePathSQL = `WITH expired AS (
 SELECT id FROM call_stats WHERE data ? 'rtpPath' AND ts < now() - $1::int * interval '1 day'
 ORDER BY ts LIMIT 2000 FOR UPDATE SKIP LOCKED
)
UPDATE call_stats c SET data=c.data-'rtpPath' FROM expired e WHERE c.id=e.id`

func (s *Server) readBandwidth(ctx context.Context) (session.BandwidthPolicy, error) {
	p := session.DefaultBandwidth()
	var rev int64
	var raw []byte
	if s.logStore == nil || s.logStore.GetDB() == nil || s.sessionMgr == nil {
		return p, errors.New("policy storage unavailable")
	}
	err := s.logStore.GetDB().QueryRow(ctx, "SELECT revision, settings FROM gateway_bandwidth_policy WHERE singleton").Scan(&rev, &raw)
	if err != nil {
		return p, err
	}
	if len(raw) > 0 {
		if err = json.Unmarshal(raw, &p); err != nil {
			return p, err
		}
	}
	p.Revision = rev
	if !p.Valid() {
		return p, errors.New("invalid saved bandwidth policy")
	}
	s.sessionMgr.PublishBandwidth(p)
	return p, nil
}
func (s *Server) startBandwidth(ctx context.Context) {
	if s.logStore == nil || s.logStore.GetDB() == nil {
		return
	}
	refresh := func() error {
		q, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_, err := s.readBandwidth(q)
		return err
	}
	if err := refresh(); err != nil {
		log.Print("Bandwidth policy unavailable, keeping defaults")
	}
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		cleanup := time.NewTicker(30 * time.Second)
		defer cleanup.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-cleanup.C:
				if days := s.sessionMgr.Bandwidth().PathRetentionDays; days > 0 {
					work, cancel := context.WithTimeout(ctx, 2*time.Second)
					_, err := s.logStore.GetDB().Exec(work, expirePathSQL, days)
					cancel()
					if err != nil && ctx.Err() == nil {
						log.Print("RTP path retention batch failed")
					}
				}
			case <-ticker.C:
				_ = refresh()
			}
		}
	}()
}
func (s *Server) pathIntervalMS() int64 {
	if s.runtimeConfig == nil || !s.runtimeConfig.DB.Enable {
		return 0
	}
	return s.statsCollectionInterval().Milliseconds()
}
func (s *Server) handleBandwidthLive(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.routeAdmin(r) {
		s.respondError(w, 403, "Admin access required")
		return
	}
	if s.sessionMgr == nil {
		s.respondError(w, 503, "No manager")
		return
	}
	rows := []session.BandwidthStats{}
	for _, call := range s.sessionMgr.ListSessions() {
		if stats, ok := call.BandwidthStats(); ok {
			rows = append(rows, stats)
		}
	}
	s.respondJSON(w, 200, rows)
}
func (s *Server) handleBandwidth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.routeAdmin(r) {
		s.respondError(w, 403, "Admin access required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	p := session.DefaultBandwidth()
	var err error
	if r.Method == http.MethodPut {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || p.Revision < 1 || !p.Valid() {
			s.respondError(w, 400, "Invalid bandwidth settings or revision")
			return
		}
		if s.logStore == nil || s.logStore.GetDB() == nil || s.sessionMgr == nil {
			s.respondError(w, 503, "Policy storage unavailable")
			return
		}
		raw, _ := json.Marshal(p)
		err = s.logStore.GetDB().QueryRow(ctx, "UPDATE gateway_bandwidth_policy SET settings=$1, revision=revision+1 WHERE singleton AND revision=$2 RETURNING revision", raw, p.Revision).Scan(&p.Revision)
		if errors.Is(err, pgx.ErrNoRows) {
			s.respondError(w, 409, "Policy changed. Reload and review.")
			return
		}
		if err == nil {
			s.sessionMgr.PublishBandwidth(p)
			log.Printf("Admin updated bandwidth policy revision=%d", p.Revision)
		}
	} else {
		p, err = s.readBandwidth(ctx)
	}
	if err != nil {
		s.respondError(w, 503, "Policy storage unavailable")
		return
	}
	s.respondJSON(w, 200, map[string]any{"policy": p, "defaults": session.DefaultBandwidth(), "available": s.sessionMgr.ABRAvailable(), "statsIntervalMs": s.pathIntervalMS()})
}

// Only sender preferences are public, like the settings a browser receives
// on registration. Never include the administrative policy or session data.
func (s *Server) handleAgentVideoProfile(w http.ResponseWriter, r *http.Request) {
	if s.sessionMgr == nil {
		s.respondError(w, 503, "No manager")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	p := s.sessionMgr.Bandwidth()
	preference := "balanced"
	if p.AgentMotion {
		preference = "maintain-framerate"
	}
	s.respondJSON(w, 200, map[string]any{"videoDegradationPreference": preference, "videoFrameRate": p.AgentFPS, "videoHeight": p.AgentHeight, "minBitrateKbps": p.MinKbps, "maxBitrateKbps": p.MaxKbps})
}
