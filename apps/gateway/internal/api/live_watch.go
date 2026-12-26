package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"webrtc-sip-gateway/internal/session"
)

// One immutable frame per watched call and second. Readers skip old frames
// naturally, with no per-client backlog or writes from the RTP path.
type watchRegistry struct {
	sync.Mutex
	calls map[*session.Session]*watchFrame
	users map[string]int
	total int
}
type watchFrame struct {
	sync.Mutex
	refs int
	sec  int64
	data []byte
}

func (a *watchRegistry) join(call *session.Session, user string, limit int) (*watchFrame, func()) {
	a.Lock()
	defer a.Unlock()
	if a.total >= limit || a.users[user] >= 5 {
		return nil, nil
	}
	if a.calls == nil {
		a.calls = make(map[*session.Session]*watchFrame)
		a.users = make(map[string]int)
	}
	f := a.calls[call]
	if f == nil {
		f = &watchFrame{}
		a.calls[call] = f
	}
	f.refs++
	a.total++
	a.users[user]++
	return f, func() {
		a.Lock()
		defer a.Unlock()
		f.refs--
		if f.refs == 0 {
			delete(a.calls, call)
		}
		a.total--
		a.users[user]--
		if a.users[user] == 0 {
			delete(a.users, user)
		}
	}
}
func (f *watchFrame) snapshot(c *session.Session, now time.Time) []byte {
	f.Lock()
	defer f.Unlock()
	if f.data != nil && f.sec == now.Unix() {
		return f.data
	}
	v := c.Observability()
	data := map[string]any{"time": now.UnixMilli(), "p": c.MediaPulse(now, false), "path": c.LivePath(now, time.Second), "pli": v.PLISent, "rr": v.AudioRTCPRR + v.VideoRTCPRR, "state": c.GetState()}
	data["recovery"] = c.LiveRecovery(v)
	if b, ok := c.BandwidthStats(); ok {
		data["abr"] = b
	}
	frame, err := json.Marshal(data)
	if err != nil {
		return nil
	}
	f.sec, f.data = now.Unix(), frame
	return frame
}
func (s *Server) handleLiveWatch(w http.ResponseWriter, r *http.Request) {
	if s.sessionMgr == nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	id := mux.Vars(r)["sessionId"]
	c, ok := s.sessionMgr.GetSession(id)
	if !ok {
		http.Error(w, "Not owned here", 404)
		return
	}
	policy := s.sessionMgr.Bandwidth()
	if policy.LiveSeconds == 0 {
		http.Error(w, "Disabled", 409)
		return
	}
	user := r.RemoteAddr
	claims, authed := AuthClaimsFromContext(r.Context())
	if authed {
		user = string(claims.Realm) + "/" + claims.Subject
	}
	f, leave := s.liveWatch.join(c, user, policy.LiveLimit)
	if f == nil {
		http.Error(w, "Viewer limit", 429)
		return
	}
	defer leave()
	requested, _ := strconv.Atoi(r.URL.Query().Get("interval"))
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	ctrl := http.NewResponseController(w)
	for {
		if authed && claims.ExpiresAt != nil && !time.Now().Before(*claims.ExpiresAt) {
			return
		}
		minimum := s.sessionMgr.Bandwidth().LiveSeconds
		if minimum == 0 {
			return
		}
		step := max(minimum, min(10, requested))
		curr, exists := s.sessionMgr.GetSession(id)
		if !exists || curr != c || c.GetState() == session.StateEnded {
			return
		}
		data := f.snapshot(c, time.Now())
		_ = ctrl.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if data == nil || s.writeSSE(w, "media", data) != nil {
			return
		}
		_ = ctrl.SetWriteDeadline(time.Time{})
		select {
		case <-r.Context().Done():
			return
		case <-c.Done():
			return
		case <-time.After(time.Duration(step) * time.Second):
		}
	}
}

// Bounded event summaries and optional history repair. Raw SIP bodies stay
// behind the existing payload tab. A short overlap tolerates delayed inserts.
func (s *Server) handleWatchChanges(w http.ResponseWriter, r *http.Request) {
	if s.logStore == nil || s.logStore.GetDB() == nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	db := s.logStore.GetDB()
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	id := mux.Vars(r)["sessionId"]
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	from := time.UnixMilli(since)
	if since <= 0 {
		from = time.Unix(0, 0)
	}
	var events, stats json.RawMessage
	err := db.QueryRow(ctx, `SELECT coalesce(json_agg(e),'[]') FROM (
 SELECT id,ts as timestamp,category,name,sip_method as "sipMethod",sip_status_code as "sipStatusCode",state,
 data->>'level' as level, CASE WHEN category='client' THEN
 coalesce(data->>'audioConcealmentPct', data->>'audioConcealmentPercent',data->>'concealmentPct') END AS "concealmentPct"  FROM call_events WHERE session_id=$1 AND ts>=$2 ORDER BY ts DESC,id DESC LIMIT 100
 ) e`, id, from).Scan(&events)
	if err == nil && r.URL.Query().Get("history") == "1" {
		err = db.QueryRow(ctx, `SELECT coalesce(json_agg(e),'[]') FROM (
 SELECT ts as timestamp,pli_sent AS "pliSent",last_pli_sent_at AS "lastPliSentAt",
 last_keyframe_at AS "lastKeyframeAt",data FROM call_stats WHERE session_id=$1 AND ts>=$2 ORDER BY ts DESC LIMIT 360
 ) e`, id, from).Scan(&stats)
	}
	if err != nil {
		http.Error(w, "Update unavailable", 503)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.respondJSON(w, 200, map[string]any{"events": events, "stats": stats, "now": time.Now().UnixMilli()})
}
