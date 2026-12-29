package sip

import (
	"github.com/pion/rtp"
	"net"
	"testing"
	"time"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

// Only synthetic NALs and numeric timing from the observation. No SIP UA,
// registration, dial, accounts, credentials, captured media, or external traffic.
func TestUnlistedRTPHandoff(t *testing.T) {
	cases := []struct {
		name     string
		next     uint32
		source   uint32
		gate     bool
		explicit bool
		newIDR   bool
	}{
		{"continuous-direct", 102000, 72, false, false, false},
		{"observed-timestamp-jump", 5412600, 72, true, false, false},
		{"ssrc-change", 102000, 73, true, false, false},
		{"new-ssrc-opens-on-idr", 102000, 73, true, false, true},
		{"unsignalled-direct-four-second-step", 459000, 72, false, false, false},
		{"continuous-new-idr", 102000, 72, false, false, true},
		{"same-ssrc-jump-to-idr", 5412600, 72, true, false, true},
		{"clock-just-over-10s", 999001, 72, true, false, false},
		{"clock-exactly-10s", 999000, 72, true, false, false},
		{"same-ssrc-four-second-step", 459000, 72, true, false, false},
		{"continuous-explicit-switch", 102000, 72, true, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := &Server{rtpConfig: config.RTPConfig{BufferSize: 2048}}
			p, err := NewQueuePolicyWithControls(1, []QueueNumber{}, QueueControls{Detection: "automatic", VideoTiming: true, Monitor: true})
			if err != nil {
				t.Fatal(err)
			}
			srv.PublishQueuePolicy(p)
			// This label is never used by a SIP dialer.
			opts := srv.queueHandoffFor("unlisted-local-fixture")
			if !opts.automatic {
				t.Fatal("unexpected queue mode")
			}
			track := &spyVideoEgressTrack{}
			sess, err := session.NewIncomingSession("local-"+tc.name, &config.Config{SIP: config.SIPConfig{VideoAUNormalizeEnabled: true}, RTP: srv.rtpConfig}, config.TURNConfig{})
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			sess.VideoTrack = track
			sess.SetCallInfo("outbound", "fixture", "unlisted-local-fixture", "no-call")
			sess.SetState(session.StateActive)
			sess.WatchCallFlow(true, true, false)
			if tc.gate && !tc.explicit {
				sess.NoteSIPQueued()
			}
			conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() { defer close(done); srv.handleVideoRTPPacketsForSession(conn, sess, nil, opts) }()
			defer func() {
				sess.SetState(session.StateEnded)
				conn.Close()
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Error("receiver did not stop")
				}
			}()
			sender, err := net.DialUDP("udp4", nil, conn.LocalAddr().(*net.UDPAddr))
			if err != nil {
				t.Fatal(err)
			}
			defer sender.Close()
			seq := uint16(71)
			send := func(ts, ssrc uint32, marker bool, ptr ...byte) {
				t.Helper()
				seq++
				pk := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 96, SSRC: ssrc, Timestamp: ts, SequenceNumber: seq, Marker: marker}, Payload: ptr}
				b, e := pk.Marshal()
				if e != nil {
					t.Fatal(e)
				}
				if _, e = sender.Write(b); e != nil {
					t.Fatal(e)
				}
			}
			idr := func(ts, src uint32) {
				send(ts, src, false, 0x67, 0x42, 0xe0, 0x1f, 0x95, 0xa8)
				send(ts, src, false, 0x68, 0xce, 0x3c, 0x80)
				send(ts, src, true, 0x65, 0x88, 0x84, 0x21)
			}
			count := func(ty byte) int {
				n := 0
				for _, b := range track.snapshot() {
					var p rtp.Packet
					if p.Unmarshal(b) == nil && len(p.Payload) > 0 && (p.Payload[0]&31 == ty || ty == 5 && len(p.Payload) > 1 && p.Payload[0]&31 == 28 && p.Payload[1] == 0x85) {
						n++
					}
				}
				return n
			}
			until := func(note string, ready func() bool) {
				t.Helper()
				end := time.Now().Add(950 * time.Millisecond)
				for time.Now().Before(end) {
					if ready() {
						return
					}
					time.Sleep(2 * time.Millisecond)
				}
				t.Fatalf("no %s, gate=%v idr=%d delta=%d", note, sess.IsSwitchVideoGateActive(), count(5), count(1))
			}
			idr(96000, 72)
			send(99000, 72, true, 0x41, 0x90, 0x10)
			until("initial media", func() bool { return count(5) == 1 && count(1) == 1 })
			if sess.IsSwitchVideoGateActive() {
				t.Fatal("early gate")
			}
			if tc.explicit {
				_, activation := sess.PrepareAndActivateSwitchVideoTarget("fixture", "receiver", time.Now(), time.Minute, true)
				sess.QueueSignal()
				if !activation.Active {
					t.Fatalf("cannot arm explicit notice: %v", activation.Outcome)
				}
			}
			if !tc.newIDR {
				send(tc.next, tc.source, true, 0x41, 0x9a, 0x55)
				if tc.gate {
					until("switch hold", sess.IsSwitchVideoGateActive)
					if count(1) != 1 {
						t.Fatal("intervening P frame escaped")
					}
				} else {
					until("unchanged forwarding", func() bool { return count(1) == 2 })
					if sess.IsSwitchVideoGateActive() {
						t.Fatal("continuous media stalled")
					}
				}
			}
			nextIDR := tc.next + 3000
			if tc.name == "observed-timestamp-jump" {
				// 27 inter pictures before a five-packet IDR. Interpolate only the missing
				// intermediate timestamps. Do not use any real encoded media.
				for i := 1; i < 27; i++ {
					send(tc.next+uint32(i)*(5493780-tc.next)/27, tc.source, true, 0x41, 0x9a, 0x55)
				}
				nextIDR = 5493780
				send(nextIDR, tc.source, false, 0x67, 0x42, 0xe0, 0x1f, 0x95, 0xa8)
				send(nextIDR, tc.source, false, 0x68, 0xce, 0x3c, 0x80)
				send(nextIDR, tc.source, false, 0x7c, 0x85, 0x11)
				send(nextIDR, tc.source, false, 0x7c, 0x05, 0x22)
				send(nextIDR, tc.source, true, 0x7c, 0x45, 0x33)
			} else {
				idr(nextIDR, tc.source)
			}
			until("second IDR", func() bool { return count(5) == 2 && !sess.IsSwitchVideoGateActive() })
			send(nextIDR+3000, tc.source, true, 0x41, 0x9a, 0x78)
			want := 2
			if !tc.gate && !tc.newIDR {
				want = 3
			}
			until("live P frame", func() bool { return count(1) == want })
			if tc.gate && !sess.QueueSourceChanged() {
				t.Fatal("graph split missed accepted handoff")
			}
			if !tc.gate && sess.QueueSourceChanged() {
				t.Fatal("spurious handoff")
			}
			t.Logf("offline receiver queueRules=0 holdExpected=%v outputIDRs=%d outputDeltaFrames=%d", tc.gate, count(5), count(1))
		})
	}
}
