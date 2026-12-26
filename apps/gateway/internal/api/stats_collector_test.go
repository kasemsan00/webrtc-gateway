package api

import (
	"context"
	"net"
	"testing"
	"time"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

type recordingStatsStore struct {
	logstore.LogStore
	records []*logstore.StatsRecord
	health  logstore.Health
}

func (s *recordingStatsStore) RecordStats(record *logstore.StatsRecord) {
	s.records = append(s.records, record)
}
func (s *recordingStatsStore) LogStoreHealth() logstore.Health { return s.health }

func TestCollectSessionStatsRecordsReviewedCounters(t *testing.T) {
	store := &recordingStatsStore{}
	server := &Server{logStore: store}
	now := time.Now().UTC().Truncate(time.Millisecond)
	active := &session.Session{ID: "session-1", PLISent: 4, PLIResponse: 3, LastPLISent: now, LastKeyframe: now}
	active.NoteInboundRTCP("audio", "rr")
	active.NoteInboundRTCP("video", "sr")
	server.collectSessionStats(now, []*session.Session{active})
	if len(store.records) != 1 {
		t.Fatalf("records = %d, want 1", len(store.records))
	}
	record := store.records[0]
	if record.SessionID != "session-1" || record.PLISent != 4 || record.PLIResponse != 3 || record.AudioRTCPRR != 1 || record.VideoRTCPSR != 1 {
		t.Fatalf("unexpected record: %#v", record)
	}
	if record.Timestamp != now || record.LastPLISentAt == nil || record.LastKeyframeAt == nil {
		t.Fatalf("missing timestamps: %#v", record)
	}
}

func TestStatsCollectionDisabledSkipsPersistence(t *testing.T) {
	store := &recordingStatsStore{health: logstore.Health{Enabled: false}}
	server := &Server{logStore: store, runtimeConfig: &config.Config{DB: config.DBConfig{Enable: false}}}
	if server.statsCollectionEnabled() {
		t.Fatal("disabled database must disable stats collection")
	}
	if len(store.records) != 0 {
		t.Fatalf("disabled collector recorded %d samples", len(store.records))
	}
}

func TestRunStatsCollectorStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	collected := make(chan struct{}, 1)
	go runStatsCollector(ctx, time.Millisecond, func(time.Time) {
		select {
		case collected <- struct{}{}:
		default:
		}
	}, stopped)
	select {
	case <-collected:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("collector did not tick")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("collector did not stop after cancellation")
	}
}

func TestPathSampleCollector(t *testing.T) {
	cfg := &config.Config{DB: config.DBConfig{Enable: true, StatsIntervalMS: 5000}}
	m := session.NewManager(cfg)
	defer m.Close()
	a, err := m.CreateIncomingSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	store := &recordingStatsStore{}
	server := &Server{logStore: store, runtimeConfig: cfg, sessionMgr: m}
	now := time.Now()
	policy := session.DefaultBandwidth()
	policy.PathEvery = 2
	policy.Revision = 1
	m.PublishBandwidth(policy)
	a.NoteSIPIngress(false, []byte{128, 111, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 1}, &net.UDPAddr{IP: net.IPv4(10, 0, 0, 4), Port: 9998}, now)
	for i, want := range []bool{true, false, true, false} {
		if i == 3 {
			policy.PathEvery = 0
			policy.Revision++
			m.PublishBandwidth(policy)
		}
		server.collectSessionStats(now.Add(time.Duration(i)*5*time.Second), []*session.Session{a})
		data := store.records[i].Data
		path, ok := data["rtpPath"].(*session.PathSnapshot)
		if ok != want || data["pulse"] == nil || (ok && (path.StepMS != 10000 || path.RX[0][0] != 13)) {
			t.Fatalf("tick %d %+v", i, path)
		}
	}
}
