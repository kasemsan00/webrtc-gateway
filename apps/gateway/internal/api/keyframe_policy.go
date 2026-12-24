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
)

type keyframePolicy struct {
	Mode     string `json:"keyframeMode"`
	Revision int64  `json:"revision"`
}

func (s *Server) readKeyframes(ctx context.Context) (keyframePolicy, error) {
	var p keyframePolicy
	if s.logStore == nil || s.logStore.GetDB() == nil {
		return p, errors.New("no policy database")
	}
	err := s.logStore.GetDB().QueryRow(ctx, "SELECT mode,revision FROM gateway_keyframe_policy WHERE singleton").Scan(&p.Mode, &p.Revision)
	return p, err
}

func (s *Server) registrationPolicy() *keyframePolicy {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	p, err := s.readKeyframes(ctx)
	if err != nil {
		if s.logStore != nil && s.logStore.GetDB() != nil {
			log.Print("Keyframe policy unavailable, using fixed2")
		}
		return &keyframePolicy{Mode: "fixed2"}
	}
	return &p
}

func (s *Server) handleKeyframes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.routeAdmin(r) {
		s.respondError(w, 403, "Admin access required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var p keyframePolicy
	var err error
	if r.Method == http.MethodPut {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || p.Revision < 1 ||
			(p.Mode != "fixed2" && p.Mode != "fixed5" && p.Mode != "adaptive") {
			s.respondError(w, 400, "Invalid keyframe mode or revision")
			return
		}
		if s.logStore == nil || s.logStore.GetDB() == nil {
			s.respondError(w, 503, "Policy storage unavailable")
			return
		}
		err = s.logStore.GetDB().QueryRow(ctx, "UPDATE gateway_keyframe_policy SET mode=$1,revision=revision+1 WHERE singleton AND revision=$2 RETURNING revision", p.Mode, p.Revision).Scan(&p.Revision)
		if errors.Is(err, pgx.ErrNoRows) {
			s.respondError(w, 409, "Policy changed. Refresh and review again.")
			return
		}
		if err == nil {
			log.Printf("Admin updated keyframe policy mode=%s revision=%d", p.Mode, p.Revision)
		}
	} else {
		p, err = s.readKeyframes(ctx)
	}
	if err != nil {
		s.respondError(w, 503, "Policy storage unavailable")
		return
	}
	s.respondJSON(w, 200, p)
}
