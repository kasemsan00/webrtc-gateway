package api

import (
	"context"
	"testing"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

func TestHistoryLiveStates(t *testing.T) {
	mgr := session.NewManager(&config.Config{})
	srv := &Server{sessionMgr: mgr}
	leg, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	for _, state := range []session.SessionState{session.StateRinging, session.StateActive, session.StateReconnecting} {
		leg.SetState(state)
		items := []SessionHistoryResponse{{SessionID: leg.ID, FinalState: "new"}, {SessionID: leg.ID, EndedAt: "2026-12-25T00:00:00Z", FinalState: "ended"}, {SessionID: "missing", FinalState: "active"}}
		srv.populateHistoryStates(context.Background(), items)
		if items[0].LiveState != string(state) || items[0].FinalState != "new" || items[1].LiveState != "" || items[2].LiveState != "" {
			t.Fatalf("unexpected history states: %+v", items)
		}
	}
}
