package api

import (
	"encoding/json"
	"testing"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

func TestVideoMetricsOwnedAgentOnly(t *testing.T) {
	srv := newAgentTestServer(t, &agentTrunkManagerStub{})
	owner := newAgentWSClient()
	other := newAgentWSClient()
	leg, err := srv.sessionMgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	srv.bindClientSession(owner, leg.ID)
	msg := WSMessage{Type: "video_metrics", SessionID: leg.ID, ClientVideo: &session.ClientVideo{Policy: "fixed5"}}
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	srv.handleWSMessage(other, data)
	if leg.VideoQualityCounters().Insights.Client != nil {
		t.Fatal("unowned report accepted")
	}
	if ok, _ := srv.allowPublicWSMessage(other, msg); ok {
		t.Fatal("public telemetry accepted")
	}
	srv.handleWSMessage(owner, data)
	v := leg.VideoQualityCounters().Insights.Client
	if v == nil || v.Video.Policy != "fixed5" {
		t.Fatal("missing owner sample")
	}
	if len(owner.send) != 0 {
		t.Fatal("unexpected reply")
	}
}

func TestAndroidAgentDeviceVideoMetrics(t *testing.T) {
	srv := newAgentDeviceTestServer(t, &agentTrunkManagerStub{})
	owner := newAgentDeviceWSClient()
	leg, err := srv.sessionMgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	srv.bindClientSession(owner, leg.ID)
	srv.handleWSMessage(owner, []byte(`{"sessionId":"`+leg.ID+`","clientVideo":{"platform":"android","policy":"fixed2","TxKeys":13,"Keys":10,"Freezes":0},"type":"video_metrics"}`))
	v := leg.VideoQualityCounters().Insights.Client
	if v == nil || v.Video.Platform != "android" || v.Video.TxKeys == nil || *v.Video.TxKeys != 13 || v.Video.Keys == nil || *v.Video.Keys != 10 {
		t.Fatal("missing Android video counters")
	}
}
