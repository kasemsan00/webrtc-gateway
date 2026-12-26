package session

import (
	"bytes"
	"encoding/binary"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestCustomMediaEngineAdvertisesOpusFECAudioREDVideoRTXAndOmitsPCMU(t *testing.T) {
	sdp := offerSDP(t, true)

	for _, want := range []string{
		"a=rtpmap:111 opus/48000/2",
		"a=fmtp:111 minptime=10;useinbandfec=1",
		"a=rtpmap:63 red/48000/2",
		"a=fmtp:63 111/111",
		"a=rtpmap:96 H264/90000",
		"profile-level-id=42e028",
		"a=rtpmap:100 rtx/90000",
		"a=fmtp:100 apt=96",
		"a=ssrc-group:FID ",
	} {
		if !strings.Contains(sdp, want) {
			t.Fatalf("gateway offer SDP missing %q\nSDP:\n%s", want, sdp)
		}
	}

	if strings.Contains(strings.ToUpper(sdp), "PCMU") {
		t.Fatalf("gateway WebRTC MediaEngine must not advertise PCMU:\n%s", sdp)
	}

	// Verify a PCMU-only audio offer is not accepted with PCMU.
	pcmuME := &webrtc.MediaEngine{}
	if err := pcmuME.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000},
		PayloadType:        0,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	offerer := newLoopbackPeerConnectionWithMediaEngine(t, pcmuME)
	defer offerer.Close()
	if _, err := offerer.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	offer, err := offerer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	answerME, err := createCustomMediaEngine()
	if err != nil {
		t.Fatal(err)
	}
	answerer := newLoopbackPeerConnectionWithMediaEngine(t, answerME)
	defer answerer.Close()
	if err := answerer.SetRemoteDescription(offer); err != nil {
		t.Fatal(err)
	}
	answer, err := answerer.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToUpper(answer.SDP), "PCMU") {
		t.Fatalf("gateway answer must not accept PCMU:\n%s", answer.SDP)
	}
}

func TestAudioREDPackAndUnpackRoundTrip(t *testing.T) {
	f1 := []byte{0xAA, 0x01, 0x02, 0x03}
	f2 := []byte{0xBB, 0x04, 0x05}
	f3 := []byte{0xCC, 0x06, 0x07, 0x08, 0x09}

	history := []redOpusFrame{
		{timestamp: 960, payload: f1},
		{timestamp: 1920, payload: f2},
	}

	packed := packAudioRED(111, 2880, f3, history, 2)
	blocks, err := unpackAudioRED(2880, packed)
	if err != nil {
		t.Fatalf("unpackAudioRED failed: %v", err)
	}
	if len(blocks) != 3 {
		t.Fatalf("got %d RED blocks, want 3", len(blocks))
	}
	wantTS := []uint32{960, 1920, 2880}
	wantPayloads := [][]byte{f1, f2, f3}
	for i := range blocks {
		if blocks[i].payloadType != 111 {
			t.Fatalf("block %d PT=%d, want 111", i, blocks[i].payloadType)
		}
		if blocks[i].timestamp != wantTS[i] {
			t.Fatalf("block %d ts=%d, want %d", i, blocks[i].timestamp, wantTS[i])
		}
		if !bytes.Equal(blocks[i].payload, wantPayloads[i]) {
			t.Fatalf("block %d payload=%x, want %x", i, blocks[i].payload, wantPayloads[i])
		}
	}

	// Frames older than the 14-bit timestamp offset limit (16383 ticks) are omitted.
	stale := []redOpusFrame{{timestamp: 1000, payload: f1}}
	packedStale := packAudioRED(111, 1000+maxAudioREDTSOffset+1, f3, stale, 1)
	staleBlocks, err := unpackAudioRED(1000+maxAudioREDTSOffset+1, packedStale)
	if err != nil {
		t.Fatalf("unpackAudioRED stale failed: %v", err)
	}
	if len(staleBlocks) != 1 || !bytes.Equal(staleBlocks[0].payload, f3) {
		t.Fatalf("expected only primary block when history exceeds 14-bit offset, got %+v", staleBlocks)
	}

	// Malformed / truncated RED payloads fail cleanly without panicking.
	for _, bad := range [][]byte{
		nil,
		{},
		{0x80 | 111, 0x00},             // truncated 4-byte redundant header
		{0x80 | 111, 0x00, 0x00, 0x04}, // missing primary header
		{0x80 | 111, 0x00, 0x00, 0x10, 111, 0x01, 0x02}, // redundant length exceeds body
	} {
		if _, err := unpackAudioRED(2880, bad); err == nil {
			t.Fatalf("expected error for malformed RED payload %x", bad)
		}
	}
}

func TestAudioREDDecoderRecoversLostUplinkFrames(t *testing.T) {
	dec := newAudioREDDecoder(63, 109)

	p1Payload := []byte{0x11, 0x12}
	p2Payload := []byte{0x21, 0x22, 0x23}
	p3Payload := []byte{0x31, 0x32, 0x33, 0x34}

	// Packet 1 arrives normally (ts=960).
	pkt1 := &rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: 63, SequenceNumber: 1, Timestamp: 960},
		Payload: packAudioRED(109, 960, p1Payload, nil, 1),
	}
	out1 := dec.Expand("test-red", pkt1)
	if len(out1) != 1 || out1[0].Timestamp != 960 || out1[0].PayloadType != 111 || !bytes.Equal(out1[0].Payload, p1Payload) {
		t.Fatalf("packet 1 unexpected output: %+v", out1)
	}

	// Packet 2 (ts=1920) is lost on the network.
	// Packet 3 (ts=2880) arrives carrying redundant ts=1920 + primary ts=2880.
	pkt3 := &rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: 63, SequenceNumber: 3, Timestamp: 2880},
		Payload: packAudioRED(109, 2880, p3Payload, []redOpusFrame{{timestamp: 1920, payload: p2Payload}}, 1),
	}
	out3 := dec.Expand("test-red", pkt3)
	if len(out3) != 2 {
		t.Fatalf("expected 2 packets (recovered ts=1920 + primary ts=2880), got %d", len(out3))
	}
	if out3[0].Timestamp != 1920 || out3[0].PayloadType != 111 || !bytes.Equal(out3[0].Payload, p2Payload) {
		t.Fatalf("recovered frame mismatch: ts=%d pt=%d payload=%x", out3[0].Timestamp, out3[0].PayloadType, out3[0].Payload)
	}
	if out3[1].Timestamp != 2880 || out3[1].PayloadType != 111 || !bytes.Equal(out3[1].Payload, p3Payload) {
		t.Fatalf("primary frame mismatch: ts=%d pt=%d payload=%x", out3[1].Timestamp, out3[1].PayloadType, out3[1].Payload)
	}

	// Packet 4 (ts=3840) arrives with no loss (redundant ts=2880 already delivered): must emit only primary ts=3840.
	p4Payload := []byte{0x41, 0x42}
	pkt4 := &rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: 63, SequenceNumber: 4, Timestamp: 3840},
		Payload: packAudioRED(109, 3840, p4Payload, []redOpusFrame{{timestamp: 2880, payload: p3Payload}}, 1),
	}
	out4 := dec.Expand("test-red", pkt4)
	if len(out4) != 1 || out4[0].Timestamp != 3840 || !bytes.Equal(out4[0].Payload, p4Payload) {
		t.Fatalf("expected only primary frame when no loss, got %+v", out4)
	}
}

func TestRedAudioTrackLoopbackNegotiatesREDAndFallsBackToOpus(t *testing.T) {
	t.Run("prefers_audio_red_when_offered", func(t *testing.T) {
		offerME := &webrtc.MediaEngine{}
		if err := offerME.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:    webrtc.MimeTypeOpus,
				ClockRate:   48000,
				Channels:    2,
				SDPFmtpLine: opusSDPFmtpLine,
			},
			PayloadType: 111,
		}, webrtc.RTPCodecTypeAudio); err != nil {
			t.Fatal(err)
		}
		if err := offerME.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:    mimeTypeAudioRED,
				ClockRate:   48000,
				Channels:    2,
				SDPFmtpLine: "111/111",
			},
			PayloadType: 63,
		}, webrtc.RTPCodecTypeAudio); err != nil {
			t.Fatal(err)
		}

		offerer := newLoopbackPeerConnectionWithMediaEngine(t, offerME)
		defer offerer.Close()
		if _, err := offerer.AddTransceiverFromKind(
			webrtc.RTPCodecTypeAudio,
			webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
		); err != nil {
			t.Fatal(err)
		}

		answerME, err := createCustomMediaEngine()
		if err != nil {
			t.Fatal(err)
		}
		answerer := newLoopbackPeerConnectionWithMediaEngine(t, answerME)
		defer answerer.Close()
		redTrack := newRedAudioTrack("audio", "gateway-audio")
		if _, err := answerer.AddTrack(redTrack); err != nil {
			t.Fatal(err)
		}

		gotPackets := make(chan *rtp.Packet, 4)
		offerer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
			buf := make([]byte, 1500)
			for i := 0; i < 2; i++ {
				n, _, err := track.Read(buf)
				if err != nil {
					return
				}
				pkt := &rtp.Packet{}
				if err := pkt.Unmarshal(buf[:n]); err == nil {
					gotPackets <- pkt
				}
			}
		})

		offer, err := offerer.CreateOffer(nil)
		if err != nil {
			t.Fatal(err)
		}
		offerGather := webrtc.GatheringCompletePromise(offerer)
		if err := offerer.SetLocalDescription(offer); err != nil {
			t.Fatal(err)
		}
		<-offerGather
		fullOffer := *offerer.LocalDescription()

		if err := answerer.SetRemoteDescription(fullOffer); err != nil {
			t.Fatal(err)
		}
		if err := PreferWebRTCH264PacketizationMode(answerer, fullOffer.SDP, 1); err != nil {
			t.Fatal(err)
		}
		answer, err := answerer.CreateAnswer(nil)
		if err != nil {
			t.Fatal(err)
		}
		// RED (63) must appear before Opus (111) in m=audio so browsers send RED uplink.
		var audioMLine string
		for _, line := range strings.Split(answer.SDP, "\n") {
			if strings.HasPrefix(line, "m=audio ") {
				audioMLine = strings.TrimSpace(line)
				break
			}
		}
		if !strings.HasSuffix(audioMLine, " 63 111") {
			t.Fatalf("expected answer m=audio to list RED (63) before Opus (111), got %q\nSDP:\n%s", audioMLine, answer.SDP)
		}

		waitConnected := watchLoopbackConnected(offerer, answerer)
		answerGather := webrtc.GatheringCompletePromise(answerer)
		if err := answerer.SetLocalDescription(answer); err != nil {
			t.Fatal(err)
		}
		<-answerGather
		if err := offerer.SetRemoteDescription(*answerer.LocalDescription()); err != nil {
			t.Fatal(err)
		}
		waitConnected(t)

		f1 := []byte{0xD1, 0x01, 0x02, 0x03}
		f2 := []byte{0xD2, 0x04, 0x05, 0x06}
		raw1, _ := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 111, SequenceNumber: 10, Timestamp: 960, SSRC: 1}, Payload: f1}).Marshal()
		raw2, _ := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 111, SequenceNumber: 11, Timestamp: 1920, SSRC: 1}, Payload: f2}).Marshal()
		if _, err := redTrack.Write(raw1); err != nil {
			t.Fatal(err)
		}
		if _, err := redTrack.Write(raw2); err != nil {
			t.Fatal(err)
		}

		var received []*rtp.Packet
		deadline := time.After(3 * time.Second)
		for len(received) < 2 {
			select {
			case pkt := <-gotPackets:
				received = append(received, pkt)
			case <-deadline:
				t.Fatalf("timed out waiting for RED audio packets (got %d)", len(received))
			}
		}

		if received[0].PayloadType != 63 || received[1].PayloadType != 63 {
			t.Fatalf("expected RED PT 63 on wire, got %d and %d", received[0].PayloadType, received[1].PayloadType)
		}
		blocks, err := unpackAudioRED(received[1].Timestamp, received[1].Payload)
		if err != nil {
			t.Fatalf("failed to unpack 2nd RED packet: %v", err)
		}
		if len(blocks) != 2 {
			t.Fatalf("expected 2 blocks (1 redundant + 1 primary) in 2nd packet, got %d", len(blocks))
		}
		if !bytes.Equal(blocks[0].payload, f1) || !bytes.Equal(blocks[1].payload, f2) {
			t.Fatalf("unexpected RED block payloads: got (%x, %x), want (%x, %x)", blocks[0].payload, blocks[1].payload, f1, f2)
		}
	})

	t.Run("falls_back_to_plain_opus_without_red", func(t *testing.T) {
		offerME := &webrtc.MediaEngine{}
		if err := offerME.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:  webrtc.MimeTypeOpus,
				ClockRate: 48000,
				Channels:  2,
			},
			PayloadType: 111,
		}, webrtc.RTPCodecTypeAudio); err != nil {
			t.Fatal(err)
		}

		offerer := newLoopbackPeerConnectionWithMediaEngine(t, offerME)
		defer offerer.Close()
		if _, err := offerer.AddTransceiverFromKind(
			webrtc.RTPCodecTypeAudio,
			webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
		); err != nil {
			t.Fatal(err)
		}

		answerME, err := createCustomMediaEngine()
		if err != nil {
			t.Fatal(err)
		}
		answerer := newLoopbackPeerConnectionWithMediaEngine(t, answerME)
		defer answerer.Close()
		redTrack := newRedAudioTrack("audio", "gateway-audio")
		if _, err := answerer.AddTrack(redTrack); err != nil {
			t.Fatal(err)
		}

		gotPacket := make(chan *rtp.Packet, 1)
		offerer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
			buf := make([]byte, 1500)
			n, _, err := track.Read(buf)
			if err != nil {
				return
			}
			pkt := &rtp.Packet{}
			if err := pkt.Unmarshal(buf[:n]); err == nil {
				gotPacket <- pkt
			}
		})

		offer, err := offerer.CreateOffer(nil)
		if err != nil {
			t.Fatal(err)
		}
		offerGather := webrtc.GatheringCompletePromise(offerer)
		if err := offerer.SetLocalDescription(offer); err != nil {
			t.Fatal(err)
		}
		<-offerGather
		fullOffer := *offerer.LocalDescription()

		if err := answerer.SetRemoteDescription(fullOffer); err != nil {
			t.Fatal(err)
		}
		if err := PreferWebRTCH264PacketizationMode(answerer, fullOffer.SDP, 1); err != nil {
			t.Fatal(err)
		}
		answer, err := answerer.CreateAnswer(nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(answer.SDP), "red/48000") {
			t.Fatalf("answer must not include RED when peer did not offer it:\n%s", answer.SDP)
		}
		waitConnected := watchLoopbackConnected(offerer, answerer)
		answerGather := webrtc.GatheringCompletePromise(answerer)
		if err := answerer.SetLocalDescription(answer); err != nil {
			t.Fatal(err)
		}
		<-answerGather
		if err := offerer.SetRemoteDescription(*answerer.LocalDescription()); err != nil {
			t.Fatal(err)
		}
		waitConnected(t)

		want := []byte{0xE1, 0xE2, 0xE3}
		raw, _ := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 111, SequenceNumber: 1, Timestamp: 960, SSRC: 1}, Payload: want}).Marshal()
		if _, err := redTrack.Write(raw); err != nil {
			t.Fatal(err)
		}

		select {
		case pkt := <-gotPacket:
			if pkt.PayloadType != 111 || !bytes.Equal(pkt.Payload, want) {
				t.Fatalf("expected plain Opus PT=111 payload=%x, got PT=%d payload=%x", want, pkt.PayloadType, pkt.Payload)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for plain Opus packet")
		}
	})
}

func TestPreferWebRTCH264PacketizationModeKeepsPairedRTX(t *testing.T) {
	for _, tc := range []struct {
		name        string
		mode        uint8
		wantH264    string
		wantRTX     string
		wantApt     string
		rejectOther string
	}{
		{
			name:        "mode_1_with_rtx",
			mode:        1,
			wantH264:    "a=rtpmap:102 H264/90000",
			wantRTX:     "a=rtpmap:103 rtx/90000",
			wantApt:     "a=fmtp:103 apt=102",
			rejectOther: "a=rtpmap:108 rtx/90000",
		},
		{
			name:        "mode_0_with_rtx",
			mode:        0,
			wantH264:    "a=rtpmap:107 H264/90000",
			wantRTX:     "a=rtpmap:108 rtx/90000",
			wantApt:     "a=fmtp:108 apt=107",
			rejectOther: "a=rtpmap:103 rtx/90000",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			offerME := &webrtc.MediaEngine{}
			for _, codec := range []webrtc.RTPCodecParameters{
				h264CodecParameters(102, h264ConstrainedBaselineProfile, 1, nil),
				videoRTXCodecParameters(103, 102),
				h264CodecParameters(107, h264ConstrainedBaselineProfile, 0, nil),
				videoRTXCodecParameters(108, 107),
			} {
				if err := offerME.RegisterCodec(codec, webrtc.RTPCodecTypeVideo); err != nil {
					t.Fatal(err)
				}
			}
			offerer := newLoopbackPeerConnectionWithMediaEngine(t, offerME)
			defer offerer.Close()
			if _, err := offerer.AddTransceiverFromKind(
				webrtc.RTPCodecTypeVideo,
				webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv},
			); err != nil {
				t.Fatal(err)
			}

			answerME, err := createCustomMediaEngine()
			if err != nil {
				t.Fatal(err)
			}
			answerer := newLoopbackPeerConnectionWithMediaEngine(t, answerME)
			defer answerer.Close()
			videoTrack := newPinnedVideoTrack(
				webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000},
				"video",
				"gateway-video",
			)
			if _, err := answerer.AddTrack(videoTrack); err != nil {
				t.Fatal(err)
			}

			offer, err := offerer.CreateOffer(nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := offerer.SetLocalDescription(offer); err != nil {
				t.Fatal(err)
			}
			if err := answerer.SetRemoteDescription(offer); err != nil {
				t.Fatal(err)
			}
			if err := PreferWebRTCH264PacketizationMode(answerer, offer.SDP, tc.mode); err != nil {
				t.Fatal(err)
			}
			answer, err := answerer.CreateAnswer(nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{tc.wantH264, tc.wantRTX, tc.wantApt, "a=ssrc-group:FID "} {
				if !strings.Contains(answer.SDP, want) {
					t.Fatalf("answer missing %q\nSDP:\n%s", want, answer.SDP)
				}
			}
			if strings.Contains(answer.SDP, tc.rejectOther) {
				t.Fatalf("answer unexpectedly kept %q\nSDP:\n%s", tc.rejectOther, answer.SDP)
			}
			if err := answerer.SetLocalDescription(answer); err != nil {
				t.Fatal(err)
			}
			if err := offerer.SetRemoteDescription(answer); err != nil {
				t.Fatalf("offerer rejected RTX answer: %v\n%s", err, answer.SDP)
			}
		})
	}
}

type fakeVideoTrackLocalContext struct {
	id          string
	ssrc        webrtc.SSRC
	rtxSSRC     webrtc.SSRC
	codecs      []webrtc.RTPCodecParameters
	writeStream webrtc.TrackLocalWriter
}

func (f fakeVideoTrackLocalContext) CodecParameters() []webrtc.RTPCodecParameters { return f.codecs }
func (f fakeVideoTrackLocalContext) HeaderExtensions() []webrtc.RTPHeaderExtensionParameter {
	return nil
}
func (f fakeVideoTrackLocalContext) SSRC() webrtc.SSRC                       { return f.ssrc }
func (f fakeVideoTrackLocalContext) SSRCRetransmission() webrtc.SSRC         { return f.rtxSSRC }
func (f fakeVideoTrackLocalContext) SSRCForwardErrorCorrection() webrtc.SSRC { return 0 }
func (f fakeVideoTrackLocalContext) WriteStream() webrtc.TrackLocalWriter    { return f.writeStream }
func (f fakeVideoTrackLocalContext) ID() string                              { return f.id }
func (f fakeVideoTrackLocalContext) RTCPReader() interceptor.RTCPReader      { return nil }

type recordingTrackLocalWriter struct {
	mu      sync.Mutex
	packets []*rtp.Packet
}

func (w *recordingTrackLocalWriter) WriteRTP(header *rtp.Header, payload []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	copied := make([]byte, len(payload))
	copy(copied, payload)
	w.packets = append(w.packets, &rtp.Packet{Header: *header, Payload: copied})
	return len(payload), nil
}

func (w *recordingTrackLocalWriter) Write(b []byte) (int, error) {
	pkt := &rtp.Packet{}
	if err := pkt.Unmarshal(b); err != nil {
		return 0, err
	}
	return w.WriteRTP(&pkt.Header, pkt.Payload)
}

func TestPinnedVideoTrackWriteRetransmitEmitsRFC4588RTX(t *testing.T) {
	writer := &recordingTrackLocalWriter{}
	track := newPinnedVideoTrack(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000},
		"video",
		"gateway-video",
	)
	ctx := fakeVideoTrackLocalContext{
		id:      "b1",
		ssrc:    1111,
		rtxSSRC: 2222,
		codecs: []webrtc.RTPCodecParameters{
			h264CodecParameters(102, h264ConstrainedBaselineProfile, 1, nil),
			videoRTXCodecParameters(103, 102),
		},
		writeStream: writer,
	}
	if _, err := track.Bind(ctx); err != nil {
		t.Fatal(err)
	}

	sess := &Session{ID: "rtx-nack", VideoTrack: track}
	sess.initVideoRTPHistory()

	payload := []byte{0x65, 0x88, 0x84, 0x21}
	raw, err := (&rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: 500, Timestamp: 90000, SSRC: 9999, Marker: true},
		Payload: payload,
	}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sess.CacheVideoRTPPacket(500, raw)
	if _, err := sess.WriteVideoToWebRTC(raw); err != nil {
		t.Fatal(err)
	}

	sent, missing := sess.RetransmitVideoNACK([]rtcp.NackPair{{PacketID: 500}})
	if sent != 1 || missing != 0 {
		t.Fatalf("RetransmitVideoNACK=(%d,%d), want (1,0)", sent, missing)
	}

	// Simulate mid-call renegotiation moving RTX PT from 103 to 128.
	track.SetPreferredRTXPayloadType(128)
	sent, misses := sess.repairVideo([]rtcp.NackPair{{PacketID: 500}}, time.Now().Add(80*time.Millisecond))
	missing = len(misses)
	if sent != 1 || missing != 0 {
		t.Fatalf("second RetransmitVideoNACK=(%d,%d), want (1,0)", sent, missing)
	}

	if len(writer.packets) != 3 {
		t.Fatalf("got %d written packets, want 3 (1 primary + 2 RTX)", len(writer.packets))
	}

	primary := writer.packets[0]
	if primary.SSRC != 1111 || primary.PayloadType != 102 || primary.SequenceNumber != 500 || !bytes.Equal(primary.Payload, payload) {
		t.Fatalf("primary packet mismatch: ssrc=%d pt=%d seq=%d payload=%x", primary.SSRC, primary.PayloadType, primary.SequenceNumber, primary.Payload)
	}

	rtx1 := writer.packets[1]
	if rtx1.SSRC != 2222 || rtx1.PayloadType != 103 || rtx1.Timestamp != 90000 {
		t.Fatalf("rtx1 header mismatch: ssrc=%d pt=%d ts=%d", rtx1.SSRC, rtx1.PayloadType, rtx1.Timestamp)
	}
	if len(rtx1.Payload) != 2+len(payload) || binary.BigEndian.Uint16(rtx1.Payload[:2]) != 500 || !bytes.Equal(rtx1.Payload[2:], payload) {
		t.Fatalf("rtx1 OSN/payload mismatch: %x", rtx1.Payload)
	}

	rtx2 := writer.packets[2]
	if rtx2.SSRC != 2222 || rtx2.PayloadType != 128 || rtx2.SequenceNumber != rtx1.SequenceNumber+1 {
		t.Fatalf("rtx2 mismatch after PT update: ssrc=%d pt=%d seq=%d (prev=%d)", rtx2.SSRC, rtx2.PayloadType, rtx2.SequenceNumber, rtx1.SequenceNumber)
	}
}

func TestPinnedVideoTrackWriteRetransmitFallsBackWithoutRTX(t *testing.T) {
	writer := &recordingTrackLocalWriter{}
	track := newPinnedVideoTrack(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000},
		"video",
		"gateway-video",
	)
	ctx := fakeVideoTrackLocalContext{
		id:          "b-no-rtx",
		ssrc:        3333,
		rtxSSRC:     0,
		codecs:      []webrtc.RTPCodecParameters{h264CodecParameters(96, h264ConstrainedBaselineProfile, 1, nil)},
		writeStream: writer,
	}
	if _, err := track.Bind(ctx); err != nil {
		t.Fatal(err)
	}

	payload := []byte{0x41, 0x9A, 0x01}
	raw, _ := (&rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: 77, Timestamp: 12345},
		Payload: payload,
	}).Marshal()
	if _, err := track.WriteRetransmit(raw); err != nil {
		t.Fatal(err)
	}

	if len(writer.packets) != 1 {
		t.Fatalf("got %d packets, want 1", len(writer.packets))
	}
	pkt := writer.packets[0]
	if pkt.SSRC != 3333 || pkt.PayloadType != 96 || pkt.SequenceNumber != 77 || !bytes.Equal(pkt.Payload, payload) {
		t.Fatalf("fallback packet mismatch: ssrc=%d pt=%d seq=%d payload=%x", pkt.SSRC, pkt.PayloadType, pkt.SequenceNumber, pkt.Payload)
	}
}

func TestRTXBypassBridgeRoutesRTXAroundMiddleInterceptor(t *testing.T) {
	bridge := newRTXBypassBridge()
	inner, err := bridge.innerFactory().NewInterceptor("")
	if err != nil {
		t.Fatal(err)
	}
	outer, err := bridge.outerFactory().NewInterceptor("")
	if err != nil {
		t.Fatal(err)
	}

	var rawSeen, middleSeen []uint32
	rawWriter := interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		rawSeen = append(rawSeen, h.SSRC)
		return len(payload), nil
	})
	middleInterceptor := &ssrcCountingInterceptor{seen: &middleSeen}

	chain := interceptor.NewChain([]interceptor.Interceptor{inner, middleInterceptor, outer})
	info := &interceptor.StreamInfo{SSRC: 1111, SSRCRetransmission: 2222}
	writer := chain.BindLocalStream(info, rawWriter)

	if _, err := writer.Write(&rtp.Header{SSRC: 1111, SequenceNumber: 1}, []byte{1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(&rtp.Header{SSRC: 2222, SequenceNumber: 9000}, []byte{0, 1, 1}, nil); err != nil {
		t.Fatal(err)
	}

	if len(rawSeen) != 2 || rawSeen[0] != 1111 || rawSeen[1] != 2222 {
		t.Fatalf("raw writer should receive both primary and RTX packets, got %v", rawSeen)
	}
	if len(middleSeen) != 1 || middleSeen[0] != 1111 {
		t.Fatalf("middle interceptor (SenderReport) must only see primary SSRC 1111, got %v", middleSeen)
	}
}

type ssrcCountingInterceptor struct {
	interceptor.NoOp
	seen *[]uint32
}

func (i *ssrcCountingInterceptor) BindLocalStream(_ *interceptor.StreamInfo, writer interceptor.RTPWriter) interceptor.RTPWriter {
	return interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, a interceptor.Attributes) (int, error) {
		*i.seen = append(*i.seen, h.SSRC)
		return writer.Write(h, payload, a)
	})
}

func TestMediaCodecsNormalizesAudioRED(t *testing.T) {
	if got := normalizeCodecName("audio/red"); got != "Opus/RED" {
		t.Fatalf("normalizeCodecName(audio/red) = %q, want Opus/RED", got)
	}
}

func watchLoopbackConnected(a, b *webrtc.PeerConnection) func(t *testing.T) {
	aDone := make(chan struct{})
	bDone := make(chan struct{})
	var aOnce, bOnce sync.Once
	a.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			aOnce.Do(func() { close(aDone) })
		}
	})
	b.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			bOnce.Do(func() { close(bDone) })
		}
	})
	return func(t *testing.T) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for _, ch := range []chan struct{}{aDone, bDone} {
			select {
			case <-ch:
			case <-deadline:
				t.Fatalf("timed out waiting for loopback DTLS/SRTP connection (a=%s, b=%s)", a.ConnectionState(), b.ConnectionState())
			}
		}
	}
}
