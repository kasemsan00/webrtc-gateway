//go:build routelab

package api

// Explicit opt-in only. Run against the throwaway loopback DB created by the
// lab script. Real DTLS/SRTP and RTP writes, synthetic payloads, no SIP trunk.
import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/jackc/pgx/v5"
	"github.com/pion/webrtc/v4"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/policy"
	"webrtc-sip-gateway/internal/session"
)

type routeLabCall struct {
	s            *session.Session
	client       *webrtc.PeerConnection
	audio, video atomic.Uint64
	peer         [2]net.UDPAddr
}

func (call *routeLabCall) open() error {
	// Both endpoints use loopback only, with no external candidate servers.
	var engine webrtc.SettingEngine
	engine.SetIncludeLoopbackCandidate(true)
	engine.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	engine.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	var me webrtc.MediaEngine
	codecs := []webrtc.RTPCodecParameters{
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, PayloadType: 111},
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"}, PayloadType: 102},
	}
	for i, c := range codecs {
		if err := me.RegisterCodec(c, []webrtc.RTPCodecType{webrtc.RTPCodecTypeAudio, webrtc.RTPCodecTypeVideo}[i]); err != nil {
			return err
		}
	}
	factory := webrtc.NewAPI(webrtc.WithSettingEngine(engine), webrtc.WithMediaEngine(&me))
	pc, err := factory.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	call.s.PeerConnection = pc
	client, err := factory.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	call.client = client
	client.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		n := &call.audio
		if track.Kind() == webrtc.RTPCodecTypeVideo {
			n = &call.video
		}
		buf := make([]byte, 1600)
		for {
			if _, _, err := track.Read(buf); err != nil {
				return
			}
			n.Add(1)
		}
	})
	for i, c := range codecs {
		track, e := webrtc.NewTrackLocalStaticRTP(c.RTPCodecCapability, strconv.Itoa(i), "lab")
		if e != nil {
			return e
		}
		if i == 0 {
			call.s.AudioTrack = track
		} else {
			call.s.VideoTrack = track
		}
		sender, e := pc.AddTrack(track)
		if e != nil {
			return e
		}
		go func() {
			buf := make([]byte, 1500)
			for {
				if _, _, e := sender.Read(buf); e != nil {
					return
				}
			}
		}()
	}
	for i, src := range []*webrtc.PeerConnection{pc, client} {
		var d webrtc.SessionDescription
		if i == 0 {
			d, err = pc.CreateOffer(nil)
		} else {
			d, err = client.CreateAnswer(nil)
		}
		if err != nil {
			return err
		}
		gathered := webrtc.GatheringCompletePromise(src)
		if err = src.SetLocalDescription(d); err != nil {
			return err
		}
		select {
		case <-gathered:
		case <-time.After(5 * time.Second):
			return fmt.Errorf("ICE gathering timeout")
		}
		if err = []*webrtc.PeerConnection{client, pc}[i].SetRemoteDescription(*src.LocalDescription()); err != nil {
			return err
		}
	}
	return nil
}

func (call *routeLabCall) stream(ctx context.Context, sent, failed *atomic.Int64) {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	audio := make([]byte, 92)
	video := make([]byte, 840)
	audio[0], audio[1], audio[11], audio[12] = 128, 111, 1, 0xf8
	video[0], video[1], video[11], video[12] = 128, 230, 2, 0x41
	var seq uint32
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			seq++
			binary.BigEndian.PutUint16(audio[2:], uint16(seq))
			binary.BigEndian.PutUint32(audio[4:], seq*960)
			call.s.NoteSIPIngress(false, audio, &call.peer[0], now)
			if call.s.WriteAudioToWebRTC(audio) != nil {
				failed.Add(1)
			}
			sent.Add(1)
			if seq%2 == 0 {
				binary.BigEndian.PutUint16(video[2:], uint16(seq/2))
				binary.BigEndian.PutUint32(video[4:], seq/2*3600)
				call.s.NoteSIPIngress(true, video, &call.peer[1], now)
				if _, err := call.s.WriteVideoToWebRTC(video); err != nil {
					failed.Add(1)
				}
				sent.Add(1)
			}
		}
	}
}

func TestRouteLab(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dsn := os.Getenv("ROUTE_LAB_DSN")
	u, err := url.Parse(dsn)
	if err != nil || u.Hostname() != "127.0.0.1" {
		t.Fatal("requires an isolated local DB")
	}
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("lab database unavailable")
	}
	defer db.Close(ctx)
	var ok bool
	if db.QueryRow(ctx, "SELECT enabled FROM route_lab_only").Scan(&ok) != nil || !ok {
		t.Fatal("not the disposable lab database")
	}
	n, _ := strconv.Atoi(os.Getenv("ROUTE_LAB_CALLS"))
	if n < 1 || n > 500 {
		t.Fatal("use 1..500 calls")
	}
	cfg := &config.Config{DB: config.DBConfig{Enable: true, DSN: dsn, MaxConns: 12, StatsIntervalMS: 5000, BatchSize: 100, BatchIntervalMS: 1000, RetentionPayloadsDays: 730, RetentionEventsDays: 730}}
	store, err := logstore.New(cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer store.Stop()
	m := session.NewManager(cfg)
	defer m.Close()
	server := &Server{sessionMgr: m, logStore: store, runtimeConfig: cfg, adminPassword: "local-only", MediaPolicies: &policy.Cache{DB: store.GetDB()}}
	router := mux.NewRouter()
	router.HandleFunc("/sessions", server.handleListSessions)
	router.HandleFunc("/history", server.handleListSessionHistory)
	router.HandleFunc("/detail/{sessionId}", server.handleGetSessionOverview)
	router.HandleFunc("/live/{sessionId}", server.handleLiveWatch)
	hs := httptest.NewServer(router)
	defer hs.Close()
	defer cancel() // cancel live readers before httptest shutdown
	calls := make([]*routeLabCall, n)
	defer func() {
		for _, call := range calls {
			if call != nil {
				if call.client != nil {
					call.client.Close()
				}
				m.DeleteSession(call.s.ID)
			}
		}
	}()
	ids := make([]string, n)
	want := make(map[string]string, n)
	jobs := make(chan struct{}, 12)
	var setup sync.WaitGroup
	for i := range calls {
		s, e := m.CreateIncomingSession(config.TURNConfig{})
		if e != nil {
			t.Fatal(e)
		}
		ids[i] = s.ID
		s.SetCallInfo("outbound", "lab", "test", s.ID)
		calls[i] = &routeLabCall{s: s}
		port := 11000 + i*2
		if i%2 == 0 {
			port += 5000
			s.SetPathRoute("relay", "auto")
			want[s.ID] = "relay"
		} else {
			s.SetPathRoute("direct", "auto")
			want[s.ID] = "direct"
		}
		for k := range 2 {
			calls[i].peer[k] = net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: port + k}
		}
		jobs <- struct{}{}
		setup.Go(func() {
			defer func() { <-jobs }()
			if e := calls[i].open(); e != nil {
				t.Error(e)
			}
		})
	}
	setup.Wait()
	if t.Failed() {
		return
	}
	exec := func(query string) {
		if _, err := db.Exec(ctx, query, ids); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO call_sessions(session_id,direction,final_state) SELECT x,'outbound','active' FROM unnest($1::text[]) x")
	exec("INSERT INTO sip_call_profiles(session_id,configured,audio,video,requested,actual) SELECT id,'AVP','AVP','AVP','auto',case when i%2=1 then 'relay' else 'direct' end FROM unnest($1::text[]) with ordinality AS x(id,i)")
	exec("INSERT INTO call_payloads(session_id,kind,body_text) SELECT id,'sip_sdp_answer',format(E'v=0\\nc=IN IP4 192.0.2.1\\nm=audio %s RTP/AVP 111\\nm=video %s RTP/AVP 102',port,port+1) FROM (SELECT id,(case when i%2=1 then 16000 else 11000 end)+2*(i-1) port FROM unnest($1::text[]) with ordinality AS x(id,i)) a")
	deadline := time.Now().Add(25 * time.Second)
	for _, c := range calls {
		for c.client.ConnectionState() != webrtc.PeerConnectionStateConnected {
			if time.Now().After(deadline) {
				t.Fatalf("PC %s not ready", c.client.ConnectionState())
			}
			time.Sleep(10 * time.Millisecond)
		}
		c.s.SetState(session.StateActive)
	}
	var sent, failed atomic.Int64
	var media sync.WaitGroup
	run, stop := context.WithCancel(ctx)
	defer stop()
	for _, call := range calls {
		media.Go(func() { call.stream(run, &sent, &failed) })
	}
	server.startStatsCollector(run)
	time.Sleep(time.Second)
	client := &http.Client{Timeout: 30 * time.Second}
	get := func(path string) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(run, "GET", hs.URL+path, nil)
		req.Header.Set("Authorization", "Bearer local-only")
		return client.Do(req)
	}
	var viewers sync.WaitGroup
	var liveBytes atomic.Int64
	for i := 0; i < min(n, 3); i++ {
		viewers.Go(func() {
			r, e := get("/live/" + ids[i])
			if e != nil {
				t.Error(e)
				return
			}
			defer r.Body.Close()
			if r.StatusCode != 200 {
				t.Error("live response", r.StatusCode)
				return
			}
			size, _ := io.Copy(io.Discard, r.Body)
			liveBytes.Add(size)
		})
	}
	var pages sync.WaitGroup
	var timesMu sync.Mutex
	times := make(map[string][]int64)
	start := time.Now()
	fmt.Println("ROUTELAB START", n)
	for view := range 3 {
		pages.Go(func() {
			for round := range 6 {
				route, total := "unknown", 3
				if os.Getenv("ROUTE_LAB_MIXED") == "1" {
					switch round % 3 {
					case 1:
						route, total = "direct", 606+n/2
					case 2:
						route, total = "relay", (n+1)/2
					}
				}
				next := start.Add(time.Duration(round+1) * 2 * time.Second)
				for _, p := range []string{"/sessions", "/history?pageSize=25&mediaRoute=" + route, "/detail/" + ids[view%n]} {
					before := time.Now()
					r, e := get(p)
					if e != nil {
						t.Error(e)
						return
					}
					data, e := io.ReadAll(r.Body)
					r.Body.Close()
					if e != nil || r.StatusCode != 200 {
						t.Errorf("failure %s %d %.130s", p, r.StatusCode, data)
						return
					}
					key := "history"
					if p == "/sessions" {
						key = "active"
						var list []struct {
							ID    string
							Media *struct{ Evidence struct{ Route string } }
						}
						if json.Unmarshal(data, &list) != nil || len(list) != n {
							t.Error("missing sessions")
							return
						}
						for _, a := range list {
							if a.Media == nil || a.Media.Evidence.Route != want[a.ID] {
								t.Error("incorrect live route")
								return
							}
						}
					} else if p[:7] == "/detail" {
						key = "detail"
						var detail struct {
							SessionID string
							Media     struct{ Evidence struct{ Route string } }
						}
						if json.Unmarshal(data, &detail) != nil || detail.SessionID != ids[view%n] || detail.Media.Evidence.Route != want[detail.SessionID] {
							t.Error("incorrect details")
							return
						}
					} else {
						key = "history-" + route
						var h struct {
							Total int
							Items []struct {
								Media struct{ Evidence struct{ Route string } }
							}
						}
						if json.Unmarshal(data, &h) != nil || h.Total != total || len(h.Items) != min(25, total) {
							t.Errorf("wrong history count for %s: %d, expected %d", route, h.Total, total)
							return
						}
						for _, it := range h.Items {
							if it.Media.Evidence.Route != route {
								t.Error("row does not match filter")
								return
							}
						}
					}
					timesMu.Lock()
					times[key] = append(times[key], time.Since(before).Microseconds())
					timesMu.Unlock()
				}
				if remaining := time.Until(next); remaining > 0 {
					time.Sleep(remaining)
				}
			}
		})
	}
	pages.Wait()
	stop()
	media.Wait()
	viewers.Wait()
	time.Sleep(250 * time.Millisecond)
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	var rx uint64
	var both int
	for _, c := range calls {
		if c.audio.Load() > 0 && c.video.Load() > 0 {
			both++
		}
		rx += c.audio.Load() + c.video.Load()
	}
	health := store.(logstore.HealthReporter).LogStoreHealth()
	fmt.Printf("ROUTELAB END calls=%d both=%d sent=%d rx=%d write_errors=%d stats=%d dropped=%d live_bytes=%d GoHeapMiB=%.1f duration=%.1f\n", n, both, sent.Load(), rx, failed.Load(), health.Stats.Accepted, health.Stats.Dropped, liveBytes.Load(), float64(stats.HeapAlloc)/1048576, time.Since(start).Seconds())
	for name, values := range times {
		slices.Sort(values)
		fmt.Printf("ROUTELAB %s samples=%d p50_ms=%.2f p95_ms=%.2f\n", name, len(values), float64(values[len(values)/2])/1000, float64(values[(len(values)*95-1)/100])/1000)
	}
	if both != n || rx != uint64(sent.Load()) || failed.Load() > 0 || health.Stats.Dropped > 0 || liveBytes.Load() == 0 {
		t.Error("media or admin failure")
	}
}
