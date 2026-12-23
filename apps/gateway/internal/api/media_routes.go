package api

import (
	"net/http"
	"webrtc-sip-gateway/internal/policy"
)

func (s *Server) routeAdmin(r *http.Request) bool {
	token, ok := extractBearerToken(r.Header.Get("Authorization"))
	return ok && bearerMatchesAdminPassword(token, s.adminPassword)
}

// Enrich one page with a single read. Sessions remain usable without profile history.
func (s *Server) sessionProfiles(r *http.Request, ids []string) map[string]*policy.Detail {
	if len(ids) == 0 || s.MediaPolicies == nil || !s.routeAdmin(r) {
		return nil
	}
	rows, err := s.MediaPolicies.DB.Query(r.Context(), "SELECT session_id,configured,audio,video,requested,actual,reason FROM sip_call_profiles WHERE session_id=ANY($1::text[])", ids)
	if err != nil {
		return nil
	}
	defer rows.Close()
	result := make(map[string]*policy.Detail, len(ids))
	for rows.Next() {
		d := new(policy.Detail)
		if rows.Scan(&d.ID, &d.Configured, &d.Audio, &d.Video, &d.Requested, &d.Actual, &d.Reason) != nil {
			return nil
		}
		result[d.ID] = d
	}
	if rows.Err() != nil {
		return nil
	}
	return result
}

type sessionMedia = policy.Detail
