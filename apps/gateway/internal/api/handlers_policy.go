package api

import (
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"net/http"
	"sort"
	"time"
	"webrtc-sip-gateway/internal/policy"
	"webrtc-sip-gateway/internal/sip"
)

type mediaGroup struct {
	policy.Key
	policy.Rule
	Enabled, Registered, Active, Affected int
	Counts                                map[string]int
}
type mediaChange struct {
	policy.Key
	policy.Rule
	Affected, Enabled int
	Rollback          int64
}
type mediaEvent struct {
	policy.Key
	Revision                                         int64
	Previous, Profile, Actor, PreviousRoute, Routing string
	Affected                                         int
	Changed                                          time.Time
}
type mediaNode struct {
	Node     string
	Revision int64
	Seen     time.Time
}

func (s *Server) mediaTrunk(t *sip.Trunk, n int, d []string) TrunkResponse {
	r := trunkResponseFrom(t, n, d)
	if gw, ok := s.sipMaker.(*sip.Server); ok {
		rule := s.MediaPolicies.View().Rule(policy.Endpoint(r.Domain, r.Port, r.Transport))
		r.RTPProfile = gw.Profile(rule.Profile) + " · " + rule.Profile
	}
	return r
}
func (s *Server) mediaAccess(w http.ResponseWriter, r *http.Request) bool {
	t, ok := extractBearerToken(r.Header.Get("Authorization"))
	if !ok || !bearerMatchesAdminPassword(t, s.adminPassword) {
		s.respondError(w, 403, "Admin access required")
		return false
	}
	if s.MediaPolicies == nil {
		s.respondError(w, 503, "Trunk database unavailable")
		return false
	}
	return true
}
func (s *Server) handleCallProfile(w http.ResponseWriter, r *http.Request) {
	if !s.mediaAccess(w, r) {
		return
	}
	var d policy.Detail
	d.ID = r.URL.Query().Get("sessionId")
	err := s.MediaPolicies.DB.QueryRow(r.Context(), "SELECT configured,audio,video,requested,actual,reason FROM sip_call_profiles WHERE session_id=$1", d.ID).Scan(&d.Configured, &d.Audio, &d.Video, &d.Requested, &d.Actual, &d.Reason)
	if err != nil && err != pgx.ErrNoRows {
		s.respondError(w, 503, "History unavailable")
		return
	}
	s.respondJSON(w, 200, d)
}
func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	if !s.mediaAccess(w, r) {
		return
	}
	gw, ok := s.sipMaker.(*sip.Server)
	if !ok {
		s.respondError(w, 503, "SIP unavailable")
		return
	}
	ctx := r.Context()
	cache := s.MediaPolicies
	fail := func() { s.respondError(w, 503, "Policy storage unavailable") }
	stale := func() { s.respondError(w, 409, "Server or impact changed. Refresh and review again.") }
	tx, e := cache.DB.Begin(ctx)
	if e != nil {
		fail()
		return
	}
	defer tx.Rollback(ctx)
	var in mediaChange
	write := r.Method == "PUT"
	if r.Method != "GET" {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || in.Profile != "avpf" && in.Profile != "avp" && in.Profile != "inherit" {
			s.respondError(w, 400, "Invalid profile")
			return
		}
		in.Key = policy.Endpoint(in.Domain, in.Port, in.Transport)
		if write {
			if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(612210001)"); e != nil {
				fail()
				return
			}
		}
		switch in.Routing {
		case "", "standard", "pbx":
		case "k2-inherit", "k2-auto", "k2-relay":
			if in.Transport != "tcp" {
				s.respondError(w, 400, "K2 requires TCP")
				return
			}
		default:
			s.respondError(w, 400, "Invalid routing")
			return
		}
		if in.Rollback != 0 {
			var prev, route string
			if in.Rollback != in.Version || tx.QueryRow(ctx, "SELECT previous,previous_route FROM sip_media_audit WHERE revision=$1 AND domain=$2 AND port=$3 AND transport=$4", in.Rollback, in.Domain, in.Port, in.Transport).Scan(&prev, &route) != nil || prev != in.Profile || (in.Routing != "" && route != in.Routing) {
				stale()
				return
			}
			in.Routing = route
		}
	}
	rows, e := tx.Query(ctx, "SELECT domain,port,transport,profile,version,routing FROM sip_server_media_policies")
	if e != nil {
		fail()
		return
	}
	rules, e := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
		Domain             string
		Port               int
		Transport, Profile string
		Version            int64
		Routing            string
	}])
	if e != nil {
		fail()
		return
	}
	groups := map[policy.Key]*mediaGroup{}
	group := func(k policy.Key) *mediaGroup {
		if groups[k] == nil {
			groups[k] = &mediaGroup{Key: k, Rule: policy.Rule{Profile: "inherit", Routing: "standard"}, Counts: map[string]int{}}
		}
		return groups[k]
	}
	for _, v := range rules {
		group(policy.Endpoint(v.Domain, v.Port, v.Transport)).Rule = policy.Rule{Profile: v.Profile, Version: v.Version, Routing: v.Routing}
	}
	active := s.collectActiveCallsByTrunk()
	rows, e = tx.Query(ctx, `SELECT id,domain,port,transport,last_registered_at IS NOT NULL AND (last_unregistered_at IS NULL OR last_registered_at>=last_unregistered_at) AND COALESCE(last_error,'')='' FROM sip_trunks WHERE enabled`)
	if e != nil {
		fail()
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var host, tr string
		var port int
		var reg bool
		if rows.Scan(&id, &host, &port, &tr, &reg) != nil {
			fail()
			return
		}
		a := group(policy.Endpoint(host, port, tr))
		a.Enabled++
		if reg {
			a.Registered++
		}
		a.Active += active[id].Count
		cur := gw.Profile(a.Profile)
		a.Counts[cur]++
		if a.Key == in.Key && ((in.Routing != "" && in.Routing != a.Routing) || cur != gw.Profile(in.Profile)) {
			a.Affected++
		}
	}
	if rows.Err() != nil {
		fail()
		return
	}
	if r.Method == "GET" {
		list := make([]*mediaGroup, 0, len(groups))
		for _, a := range groups {
			list = append(list, a)
		}
		sort.Slice(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if a.Domain != b.Domain {
				return a.Domain < b.Domain
			}
			if a.Port != b.Port {
				return a.Port < b.Port
			}
			return a.Transport < b.Transport
		})
		rows, e = tx.Query(ctx, "SELECT domain,port,transport,revision,previous,profile,actor,affected,changed_at,previous_route,routing FROM sip_media_audit ORDER BY revision DESC LIMIT 100")
		if e != nil {
			fail()
			return
		}
		history, e := pgx.CollectRows(rows, func(row pgx.CollectableRow) (mediaEvent, error) {
			var v mediaEvent
			err := row.Scan(&v.Domain, &v.Port, &v.Transport, &v.Revision, &v.Previous, &v.Profile, &v.Actor, &v.Affected, &v.Changed, &v.PreviousRoute, &v.Routing)
			return v, err
		})
		if e != nil {
			fail()
			return
		}
		rows, e = tx.Query(ctx, "SELECT node,revision,seen FROM sip_media_nodes WHERE seen>now()-interval '2 minutes'")
		if e != nil {
			fail()
			return
		}
		nodes, e := pgx.CollectRows(rows, pgx.RowToStructByPos[mediaNode])
		if e != nil {
			fail()
			return
		}
		s.respondJSON(w, 200, map[string]any{"servers": list, "history": history, "nodes": nodes, "forced": sip.ForcedAVP(), "revision": cache.View().Revision})
		return
	}
	a := groups[in.Key]
	if a != nil && in.Routing == "" {
		in.Routing = a.Routing
	}
	if a == nil || a.Version != in.Version || (a.Profile == in.Profile && a.Routing == in.Routing) || write && (in.Affected != a.Affected || in.Enabled != a.Enabled) {
		stale()
		return
	}
	if !write {
		s.respondJSON(w, 200, a)
		return
	}
	var rev int64
	e = tx.QueryRow(ctx, `INSERT INTO sip_media_audit(domain,port,transport,previous,profile,actor,affected,previous_route,routing) VALUES($1,$2,$3,$4,$5,'admin',$6,$7,$8) RETURNING revision`, a.Domain, a.Port, a.Transport, a.Profile, in.Profile, a.Affected, a.Routing, in.Routing).Scan(&rev)
	if e != nil {
		fail()
		return
	}
	_, e = tx.Exec(ctx, `INSERT INTO sip_server_media_policies(domain,port,transport,profile,version,routing) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(domain,port,transport) DO UPDATE SET profile=excluded.profile,version=excluded.version,routing=excluded.routing`, a.Domain, a.Port, a.Transport, in.Profile, rev, in.Routing)
	if e != nil {
		fail()
		return
	}
	if _, e = tx.Exec(ctx, "SELECT pg_notify('sip_media_changed','')"); e != nil || tx.Commit(ctx) != nil {
		fail()
		return
	}
	synced := cache.Refresh(ctx) == nil
	s.respondJSON(w, 200, map[string]any{"revision": rev, "synced": synced})
}
