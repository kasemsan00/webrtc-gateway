package api

import (
	"encoding/json"
	"net/http"
	"webrtc-sip-gateway/internal/policy"
)

func (s *Server) routeAdmin(r *http.Request) bool {
	token, ok := extractBearerToken(r.Header.Get("Authorization"))
	return ok && bearerMatchesAdminPassword(token, s.adminPassword)
}

// Enrich one page with a single read. Sessions remain usable without profile history.
func (s *Server) sessionProfiles(r *http.Request, ids []string) map[string]*sessionMedia {
	return s.readSessionProfiles(r, ids, false)
}

func (s *Server) readSessionProfiles(r *http.Request, ids []string, brief bool) map[string]*sessionMedia {
	if len(ids) == 0 || s.MediaPolicies == nil || s.MediaPolicies.DB == nil || !s.routeAdmin(r) {
		return nil
	}
	const fields = "SELECT session_id,coalesce(configured,''),coalesce(audio,''),coalesce(video,''),coalesce(requested,''),coalesce(actual,''),coalesce(reason,''),evidence "
	query := fields + "FROM k2_route_details WHERE session_id=ANY($1::text[])"
	if brief {
		query = fields + "FROM k2_route_listing LEFT JOIN sip_call_profiles USING(session_id) WHERE session_id=ANY($1::text[])"
	}
	rows, err := s.MediaPolicies.DB.Query(r.Context(), query, ids)
	if err != nil {
		return nil
	}
	defer rows.Close()
	result := make(map[string]*sessionMedia, len(ids))
	for rows.Next() {
		d := new(sessionMedia)
		if rows.Scan(&d.ID, &d.Configured, &d.Audio, &d.Video, &d.Requested, &d.Actual, &d.Reason, &d.Evidence) != nil {
			return nil
		}
		result[d.ID] = d
	}
	if rows.Err() != nil {
		return nil
	}
	return result
}

type sessionMedia struct {
	policy.Detail
	kind     string
	Evidence json.RawMessage `json:"evidence,omitempty"`
}
