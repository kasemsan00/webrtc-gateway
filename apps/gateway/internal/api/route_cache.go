package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"
)

// One small batch at a time. Never run from the SIP/RTP loops or wait for a
// summary before serving history. SKIP LOCKED also supports several gateways.
func (s *Server) startRouteSummaries(ctx context.Context) {
	if s.MediaPolicies == nil || s.MediaPolicies.DB == nil {
		return
	}
	db := s.MediaPolicies.DB
	go func() {
		const limit = 128
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			wait := 10 * time.Second
			if pool := db.Stat(); pool.IdleConns() > 0 || pool.TotalConns() < pool.MaxConns() {
				q, cancel := context.WithTimeout(ctx, 2*time.Second)
				var n int
				err := db.QueryRow(q, "SELECT k2_refresh_route_summaries($1)", limit).Scan(&n)
				cancel()
				if err != nil && ctx.Err() == nil {
					log.Printf("Media summary refresh unavailable (%T), will retry", err)
					wait = time.Minute
				} else if n == limit {
					wait = 250 * time.Millisecond
				}
			}
			timer.Reset(wait)
		}
	}()
}

// Share an immutable snapshot between concurrent admin pages on this node.
// Session IDs are generated once per call. Refresh on membership change.
// No authorization data, HTTP objects, or RTP addresses are used as keys.
type activeRouteCache struct {
	sync.Mutex
	rows       map[string]*sessionMedia
	expires    time.Time
	loading    chan struct{}
	generation uint64
}

func (c *activeRouteCache) invalidate() {
	c.Lock()
	c.rows = nil
	c.generation++
	c.Unlock()
}

func sameActiveSet(rows map[string]*sessionMedia, ids []string) bool {
	if len(rows) != len(ids) {
		return false
	}
	for _, id := range ids {
		if rows[id] == nil {
			return false
		}
	}
	return true
}

func (s *Server) activeSessionProfiles(r *http.Request, ids []string) map[string]*sessionMedia {
	if s.MediaPolicies == nil || !s.routeAdmin(r) {
		return nil
	}
	c := &s.activeRoutes
	if len(ids) == 0 {
		c.invalidate()
		return nil
	}
	for {
		c.Lock()
		if time.Now().Before(c.expires) && sameActiveSet(c.rows, ids) {
			rows := c.rows
			c.Unlock()
			return rows
		}
		if ready := c.loading; ready != nil {
			c.Unlock()
			select {
			case <-r.Context().Done():
				return nil
			case <-ready:
				continue
			}
		}
		c.loading = make(chan struct{})
		gen := c.generation
		c.Unlock()
		rows := s.readSessionProfiles(r, ids, true)
		for _, v := range rows {
			var brief struct{ Route string }
			if json.Unmarshal(v.Evidence, &brief) == nil {
				v.kind = brief.Route
			}
		}
		c.Lock()
		if gen == c.generation && rows != nil {
			c.rows = rows
			c.expires = time.Now().Add(3 * time.Second)
		}
		close(c.loading)
		c.loading = nil
		c.Unlock()
		return rows
	}
}
