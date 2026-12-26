package session

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// TestG52MediaLoad accepts only isolated loopback SIP echo ports from the lab.
func TestG52MediaLoad(t *testing.T) {
	spec := os.Getenv("G52_ECHO_PORTS")
	if spec == "" {
		t.Skip("requires the isolated G52 echo fixture")
	}
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) != 1 || ifaces[0].Flags&net.FlagLoopback == 0 {
		t.Fatal("loopback namespace required")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	input, err := os.ReadFile("test.264")
	check(err)
	input = bytes.ReplaceAll(input, []byte{0, 0, 0, 1}, []byte{0, 0, 1})
	var frames [][][]byte
	for _, nal := range bytes.Split(input, []byte{0, 0, 1}) {
		if len(nal) == 0 {
			continue
		}
		if nal[0]&31 == 9 {
			frames = append(frames, nil)
		}
		if len(frames) == 0 || len(nal) > 1300 {
			t.Fatal("expected sliced AVC access units")
		}
		k := len(frames) - 1
		frames[k] = append(frames[k], nal)
	}
	if len(frames) != 30 {
		t.Fatal(len(frames))
	}
	ports := strings.Split(spec, ",")
	if len(ports) > 100 {
		t.Fatal("limit")
	}
	type pair struct {
		track         *webrtc.TrackLocalStaticRTP
		frames        atomic.Int64
		returned      atomic.Int64
		received      atomic.Int64
		invalid       atomic.Int64
		writeFailures atomic.Int64
		ready         atomic.Bool
	}
	pairs := make([]pair, len(ports))
	newPC := func() *webrtc.PeerConnection {
		me, err := createCustomMediaEngine()
		check(err)
		pc := newLoopbackPeerConnectionWithMediaEngine(t, me)
		t.Cleanup(func() { pc.Close() })
		return pc
	}
	add := func(pc *webrtc.PeerConnection) *webrtc.TrackLocalStaticRTP {
		track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "video", "camera")
		check(err)
		sender, err := pc.AddTrack(track)
		check(err)
		go func() {
			for {
				if _, _, err := sender.ReadRTCP(); err != nil {
					return
				}
			}
		}()
		return track
	}
	for i, s := range ports {
		dest, err := strconv.Atoi(s)
		check(err)
		if !(dest >= 16000 && dest <= 20000 || dest >= 30000 && dest <= 34000) {
			t.Fatal("port")
		}
		addr := func(n int) *net.UDPAddr { return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: n} }
		conn, err := net.ListenUDP("udp4", addr(6002+i*4))
		check(err)
		t.Cleanup(func() { conn.Close() })
		client, gateway := newPC(), newPC()
		p := &pairs[i]
		p.track = add(client)
		sess := newTestUplinkSession(t, conn, addr(dest))
		sess.ID = fmt.Sprintf("g52-%d", i)
		sess.VideoTrack = add(gateway)
		sess.SetSIPVideoCodec(VideoCodecH264)
		sess.SetSIPVideoPayloadType(96)
		sess.SetSIPVideoPacketizationMode(1)
		t.Cleanup(sess.StopVideoEgress)
		gateway.OnTrack(func(track *webrtc.TrackRemote, rx *webrtc.RTPReceiver) {
			sess.forwardRTPToAsteriskWithReceiver(track, rx, "video")
		})
		client.OnConnectionStateChange(func(state webrtc.PeerConnectionState) { p.ready.Store(state == webrtc.PeerConnectionStateConnected) })
		client.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
			for {
				pkt, _, err := track.ReadRTP()
				if err != nil {
					return
				}
				p.received.Add(1)
				if pkt.Marker {
					p.frames.Add(1)
				}
			}
		})
		go func() {
			buf := make([]byte, 2048)
			for {
				n, err := conn.Read(buf)
				if err != nil {
					return
				}
				p.returned.Add(1)
				var header rtp.Header
				if _, parseErr := header.Unmarshal(buf[:n]); parseErr != nil || header.Version != 2 || header.PayloadType != 96 {
					if p.invalid.Add(1) == 1 {
						fmt.Printf("ignored index=%d len=%d error=%v type=%d\n", i, n, parseErr, header.PayloadType)
					}
					continue
				}
				if _, err = sess.WriteVideoToWebRTC(buf[:n]); err != nil {
					if p.writeFailures.Add(1) == 1 {
						fmt.Printf("write error index=%d len=%d error=%v\n", i, n, err)
					}
					continue
				}
			}
		}()
		offer, err := client.CreateOffer(nil)
		check(err)
		gather := webrtc.GatheringCompletePromise(client)
		check(client.SetLocalDescription(offer))
		<-gather
		check(gateway.SetRemoteDescription(*client.LocalDescription()))
		answer, err := gateway.CreateAnswer(nil)
		check(err)
		gather = webrtc.GatheringCompletePromise(gateway)
		check(gateway.SetLocalDescription(answer))
		<-gather
		check(client.SetRemoteDescription(*gateway.LocalDescription()))
	}
	deadline := time.Now().Add(8 * time.Second)
	for i := range pairs {
		for !pairs[i].ready.Load() {
			if time.Now().After(deadline) {
				t.Fatal("ICE timeout", i)
			}
			time.Sleep(time.Millisecond * 10)
		}
	}
	var wg sync.WaitGroup
	start := time.Now().Add(50 * time.Millisecond)
	for i := range pairs {
		p := &pairs[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			seq := uint16(0)
			for f := 0; f < 360; f++ {
				time.Sleep(time.Until(start.Add(time.Duration(f)*time.Second/30 + time.Duration(i%30)*time.Millisecond)))
				frame := frames[f%30]
				for j, nal := range frame {
					seq++
					pkt := &rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: seq, Timestamp: uint32(90000 + f*3000), Marker: j == len(frame)-1}, Payload: nal}
					if err := p.track.WriteRTP(pkt); err != nil {
						t.Error(err)
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	time.Sleep(500 * time.Millisecond)
	var total, min, active, packets int64
	min = 360
	for i := range pairs {
		f := pairs[i].frames.Load()
		if f != 360 || pairs[i].writeFailures.Load() > 0 {
			fmt.Printf("detail index=%d port=%s udpRx=%d writeErr=%d clientRx=%d frames=%d\n", i, ports[i], pairs[i].returned.Load(), pairs[i].writeFailures.Load(), pairs[i].received.Load(), f)
		}
		total += f
		packets += pairs[i].received.Load()
		if f < min {
			min = f
		}
		if f > 0 {
			active++
		}
	}
	fmt.Printf("G52 calls=%d active=%d markers=%d min=%d packets=%d elapsed_ms=%d\n", len(pairs), active, total, min, packets, time.Since(start).Milliseconds())
	if int(active) != len(pairs) || min < 300 {
		t.Fail()
	}
}
