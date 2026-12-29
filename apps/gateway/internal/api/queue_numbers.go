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
	"webrtc-sip-gateway/internal/sip"
)

type queueSettings struct {
	Revision int64              `json:"revision"`
	Rules    []sip.QueueNumber  `json:"rules"`
	Controls *sip.QueueControls `json:"controls"`
}

func (s *Server) queueGateway() *sip.Server {
	gw, _ := s.sipMaker.(*sip.Server)
	if s.logStore == nil || s.logStore.GetDB() == nil {
		return nil
	}
	return gw
}

func (s *Server) readQueues(ctx context.Context, gw *sip.Server, after int64) (queueSettings, error) {
	var cfg queueSettings
	var raw []byte
	var c sip.QueueControls
	err := s.logStore.GetDB().QueryRow(ctx, `SELECT revision,rules,detection,video_timing,adaptive_audio,agent_keyframe,monitor
		FROM gateway_queue_numbers WHERE singleton AND revision > $1`, after).
		Scan(&cfg.Revision, &raw, &c.Detection, &c.VideoTiming, &c.AdaptiveAudio, &c.AgentKeyframe, &c.Monitor)
	if err != nil {
		return cfg, err
	}
	if err = json.Unmarshal(raw, &cfg.Rules); err != nil {
		return cfg, err
	}
	cfg.Controls = &c
	policy, err := sip.NewQueuePolicyWithControls(cfg.Revision, cfg.Rules, c)
	if err == nil {
		gw.PublishQueuePolicy(policy)
	}
	return cfg, err
}

func (s *Server) startQueueNumbers(ctx context.Context) {
	gw := s.queueGateway()
	if gw == nil {
		return
	}
	refresh := func() {
		q, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_, err := s.readQueues(q, gw, gw.QueueRevision())
		if err != nil && !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			log.Print("Queue numbers unavailable, retaining last policy")
		}
	}
	refresh()
	// Refresh other Gateway instances without fetching unchanged lists.
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refresh()
			}
		}
	}()
}

func (s *Server) handleQueueNumbers(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.routeAdmin(r) {
		s.respondError(w, 403, "Admin access required")
		return
	}
	gw := s.queueGateway()
	if gw == nil {
		s.respondError(w, 503, "Queue storage unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var cfg queueSettings
	var err error
	if r.Method == http.MethodPut {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
		dec.DisallowUnknownFields()
		if dec.Decode(&cfg) != nil || dec.Decode(new(any)) != io.EOF || cfg.Revision < 1 {
			s.respondError(w, 400, "Invalid queue settings")
			return
		}
		// A list-only request from an older web client must not silently turn
		// off auto-detection. The revision check below protects both fields.
		if cfg.Controls == nil {
			current, readErr := s.readQueues(ctx, gw, 0)
			if readErr != nil {
				s.respondError(w, 503, "Queue storage unavailable")
				return
			}
			cfg.Controls = current.Controls
		}
		c := *cfg.Controls
		policy, invalid := sip.NewQueuePolicyWithControls(cfg.Revision+1, cfg.Rules, c)
		if invalid != nil {
			s.respondError(w, 400, invalid.Error())
			return
		}
		raw, _ := json.Marshal(cfg.Rules)
		err = s.logStore.GetDB().QueryRow(ctx, `UPDATE gateway_queue_numbers
			SET rules=$1,revision=revision+1,detection=$3,video_timing=$4,adaptive_audio=$5,agent_keyframe=$6,monitor=$7
			WHERE singleton AND revision=$2 RETURNING revision`, raw, cfg.Revision, c.Detection, c.VideoTiming,
			c.AdaptiveAudio, c.AgentKeyframe, c.Monitor).Scan(&cfg.Revision)
		if errors.Is(err, pgx.ErrNoRows) {
			s.respondError(w, 409, "Queue numbers changed. Reload and review.")
			return
		}
		if err == nil {
			gw.PublishQueuePolicy(policy)
			log.Printf("Admin updated queue video revision=%d mode=%s saved=%d", cfg.Revision, c.Detection, len(cfg.Rules))
		}
	} else {
		cfg, err = s.readQueues(ctx, gw, 0)
	}
	if err != nil {
		s.respondError(w, 503, "Queue storage unavailable")
		return
	}
	s.respondJSON(w, 200, cfg)
}
