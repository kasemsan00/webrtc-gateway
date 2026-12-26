package api

import "context"

// Only open history rows need live evidence. Never infer activity from a stored state.
func (s *Server) populateHistoryStates(ctx context.Context, items []SessionHistoryResponse) {
	if s.sessionMgr == nil {
		return
	}
	pending := make(map[string]int)
	ids := make([]string, 0, len(items))
	for i := range items {
		item := &items[i]
		if item.EndedAt != "" {
			continue
		}
		if live, ok := s.sessionMgr.GetSession(item.SessionID); ok {
			item.LiveState = string(live.GetState())
		} else if !s.gatewayConfig.SingleInstance && s.gatewayConfig.InstanceID != "" {
			pending[item.SessionID] = i
			ids = append(ids, item.SessionID)
		}
	}
	if len(ids) == 0 || s.logStore == nil {
		return
	}
	db := s.logStore.GetDB()
	if db == nil {
		return
	}
	// A lease confirms ownership only, not whether the remote party answered.
	rows, err := db.Query(ctx, `SELECT session_id FROM session_directory
 WHERE session_id = ANY($1::text[]) AND expires_at > now() AND owner_instance_id <> $2`, ids, s.gatewayConfig.InstanceID)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return
		}
		if i, ok := pending[id]; ok {
			items[i].LiveState = "remote"
		}
	}
}
