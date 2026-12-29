package session

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"testing"
	"testing/synctest"
	"time"
)

// Reproduce the observed PBX handoff without placing a call or relying
// on machine speed. The video reader gets the last FU before live audio.
func TestQueueFirstPictureRelay(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ready  int
		want   int
		reason string
	}{
		{"observed", 17, 17, "matched-opus"}, {"slow", 35, 35, "matched-opus"}, {"already", 0, 0, "matched-opus"},
		{"silent", -1, 48, "deadline"}, {"changed", -2, 7, "video"}, {"cancel", -3, 7, ""}, {"new-session", -4, 48, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				out, agent := flowPair(t, "queue", true)
				ctx, cancel := context.WithCancel(out.ctx)
				defer cancel()
				out.ctx, agent.ctx = ctx, ctx
				out.SetQueueAudioPacing(true)
				if !out.DetectQueuePrompt(false) {
					t.Fatal("file evidence")
				}
				at := time.Now()
				out.NoteBridgeAnswer(agent, at)
				q := out.flow()
				c := q.cue.Load()
				if c == nil {
					t.Fatal("no cue")
				}
				time.Sleep(154 * time.Millisecond)
				release := func() {
					raw := make([]byte, 90)
					raw[0] = 128
					raw[1] = 111
					raw[12] = 248
					agent.notePairedAudio(raw)
					if out.ObserveLiveOpus(raw[13:], time.Now()) {
						t.Fatal("false audio match")
					}
					if !out.ObserveLiveOpus(raw[12:], time.Now()) {
						t.Fatal("unmatched")
					}
				}
				if tc.ready == 0 {
					release()
				}
				packets := [][]byte{}
				for i, f := range fuaIDR(paddedNAL(0x65, 3000), 1000) {
					packets = append(packets, mode0SlicePacket(uint16(65534+i), 90000, i == 2, f))
				}
				r := &queueIDRReader{rtpByteReader: &sliceReader{packets: packets}, sess: agent, lastPLI: time.Now()}
				start := time.Now()
				done := make(chan struct{})
				var got [][]byte
				go func() {
					defer close(done)
					b := make([]byte, 2048)
					for {
						n, err := r.Read(b)
						if err == io.EOF {
							return
						}
						if err != nil {
							t.Error(err)
							return
						}
						got = append(got, bytes.Clone(b[:n]))
					}
				}()
				synctest.Wait()
				if !c.used.Load() {
					t.Fatal("not a completed picture")
				}
				if tc.ready != 0 {
					select {
					case <-done:
						t.Fatal("early release")
					default:
					}
				}
				switch {
				case tc.ready > 0:
					time.Sleep(time.Duration(tc.ready) * time.Millisecond)
					release()
				case tc.ready == -2:
					time.Sleep(7 * time.Millisecond)
					out.NoteQueueSource("ssrc", time.Now())
				case tc.ready == -3:
					time.Sleep(7 * time.Millisecond)
					cancel()
				case tc.ready == -4:
					agent.queueVideo.Store(nil)
				}
				<-done
				if time.Since(start) != time.Duration(tc.want)*time.Millisecond {
					t.Fatalf("wait %v", time.Since(start))
				}
				if tc.reason == "" {
					if len(got) != 0 {
						t.Fatal("stale media")
					}
					return
				}
				result := c.result.Load()
				if result == nil || result.Reason != tc.reason || result.Wait != uint32(tc.want) {
					t.Fatal(result)
				}
				if len(got) != len(packets) {
					t.Fatal("packet count", len(got))
				}
				for i, b := range packets {
					if !bytes.Equal(got[i], b) {
						t.Fatal("FU-A mismatch")
					}
				}
				if q.delivered.Load() != 0 {
					t.Fatal("audio opened the gate")
				}
				if !agent.alignFirstPicture(agent.queueVideo.Load(), time.Now()) || time.Since(start) != time.Duration(tc.want)*time.Millisecond {
					t.Fatal("re-armed")
				}
			})
		})
	}
}

func TestQueueFirstPictureRequiresEvidence(t *testing.T) {
	for _, kind := range []string{"no-prompt", "direct", "disabled", "manual", "vp8", "late", "gap"} {
		out, peer := flowPair(t, map[bool]string{true: "callee", false: "queue"}[kind == "direct"], kind != "disabled")
		if kind == "manual" {
			out.WatchCallFlow(false, true, true)
			out.NoteFlowPacket(99, time.Now().Add(-time.Second))
		}
		if kind == "vp8" {
			peer.SIPVideoCodec = VideoCodecVP8
		}
		out.NoteBridgeOffer(peer)
		if kind != "no-prompt" {
			out.DetectQueuePrompt(false)
		}
		out.NoteBridgeAnswer(peer, time.Now())
		c := out.flow().cue.Load()
		if kind == "late" {
			now := time.Now()
			if c == nil || !peer.alignFirstPicture(peer.queueVideo.Load(), now.Add(time.Second)) || c.result.Load() != nil {
				t.Fatal(kind)
			}
		} else if kind == "gap" {
			f := fuaIDR(paddedNAL(0x65, 3000), 1000)
			r := &queueIDRReader{rtpByteReader: &sliceReader{packets: [][]byte{mode0SlicePacket(1, 90000, false, f[0]), mode0SlicePacket(3, 90000, true, f[2])}}, sess: peer, lastPLI: time.Now()}
			if n, err := r.Read(make([]byte, 2048)); n != 0 || err != io.EOF || c == nil || c.used.Load() {
				t.Fatal("incomplete picture released")
			}
		} else if c != nil {
			t.Fatal(kind)
		}
	}
}

func TestQueueFirstCameraHeaders(t *testing.T) {
	for _, test := range []string{"paired", "gap", "different-source", "direct", "next-picture"} {
		s, recv, dest := uplinkHoldUDP(t)
		q := &queueTrace{}
		if test != "direct" {
			q.cue.Store(&firstPictureCue{})
		}
		s.queueVideo.Store(&queueTrace{peerView: q})
		if test == "next-picture" {
			q.firstCameraIDR.Store(1)
		}
		for i, typ := range []byte{0x67, 0x68, 0x65} {
			b := testRTP(90000, i == 2, []byte{typ, 128})
			seq := uint16(65535 + i)
			if test == "gap" && i == 1 {
				seq++
			}
			if test == "different-source" && i == 1 {
				b[8]++
			}
			binary.BigEndian.PutUint16(b[2:], seq)
			s.sendUplinkVideo(s.VideoRTPConn, dest, b, true, 90000, i+1)
			if i == 1 {
				got := readUplinkHoldPackets(t, recv, time.Millisecond*8)
				if (len(got) == 0) != (test == "paired") {
					t.Fatalf("%s early headers %d", test, len(got))
				}
			}
		}
		pkts := readUplinkHoldPackets(t, recv, time.Millisecond*90)
		want := 2
		if test == "paired" {
			want = 3
		}
		if len(pkts) != want {
			t.Fatal(test, len(pkts))
		}
		for i, b := range pkts {
			if b[12] != []byte{0x67, 0x68, 0x65}[3-want+i] || rtpHasMarker(b) != (i == want-1) {
				t.Fatal("bad header/marker")
			}
		}
	}
}
