package api

import (
	"bufio"
	"encoding/json"
	"github.com/gorilla/mux"
	"net"
	"net/http/httptest"
	"testing"
	"time"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

func watched(t testing.TB) (*Server, *session.Session) {
	t.Helper()
	m := session.NewManager(&config.Config{DB: config.DBConfig{Enable: true}})
	t.Cleanup(func() { m.Close() })
	c, err := m.CreateIncomingSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	c.NoteSIPIngress(true, []byte{128, 96, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 1}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1234}, time.Now())
	return &Server{sessionMgr: m}, c
}
func TestLiveWatch(t *testing.T) {
	s, c := watched(t)
	f, leave := s.liveWatch.join(c, "test", 2)
	g, exit := s.liveWatch.join(c, "test", 2)
	if f != g {
		t.Fatal("duplicate cache")
	}
	if h, _ := s.liveWatch.join(c, "other", 2); h != nil {
		t.Fatal("limit")
	}
	now := time.Unix(9999, 0)
	c.NoteQueueRead(8, time.Now())
	a := g.snapshot(c, now)
	b := f.snapshot(c, now)
	if !json.Valid(a) || &a[0] != &b[0] {
		t.Fatal("snapshot")
	}
	p := c.SamplePath(time.Now(), 5*time.Second)
	if p == nil || p.Queue[1] != 9 {
		t.Fatal("live consumed persistent stats")
	}
	leave()
	exit()
	if s.liveWatch.total != 0 || len(s.liveWatch.calls) > 0 {
		t.Fatal("watch leak")
	}
	router := mux.NewRouter()
	router.HandleFunc("/{sessionId}", s.handleLiveWatch)
	srv := httptest.NewServer(router)
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 3 * time.Second
	resp, err := client.Get(srv.URL + "/" + c.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scan := bufio.NewScanner(resp.Body)
	if !scan.Scan() || scan.Text() != "event: media" || !scan.Scan() || !json.Valid([]byte(scan.Text()[6:])) {
		t.Fatal(scan.Text())
	}
	resp.Body.Close()
	policy := session.DefaultBandwidth()
	policy.LiveSeconds = 0
	policy.Revision = 2
	s.sessionMgr.PublishBandwidth(policy)
	resp, err = client.Get(srv.URL + "/" + c.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 409 {
		t.Fatal(resp.StatusCode)
	}
}
func BenchmarkWatchSnapshot(b *testing.B) {
	_, c := watched(b)
	f := new(watchFrame)
	now := time.Now()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.snapshot(c, now)
		now = now.Add(time.Second)
	}
	b.ReportMetric(float64(len(f.data)), "bytes/frame")
}
func BenchmarkWatchShared(b *testing.B) {
	_, c := watched(b)
	f := new(watchFrame)
	now := time.Now()
	f.snapshot(c, now)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.snapshot(c, now)
	}
}
