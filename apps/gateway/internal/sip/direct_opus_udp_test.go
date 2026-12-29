package sip

import (
	"github.com/pion/rtp"
	"net"
	"testing"
	"time"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

// One localhost UDP reader, no SIP stack, registrar or browser.
func TestDirectOpusUDPDeadlineReleasesAndResumes(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{rtpConfig: config.RTPConfig{BufferSize: 1500}}
	track := &promptTestTrack{writes: make(chan []byte, 8)}
	s := &session.Session{ID: "out", From: "caller", To: "callee", Direction: "outbound", State: session.StateActive, AudioTrack: track}
	peer := &session.Session{ID: "in", From: "caller", To: "callee", Direction: "inbound", State: session.StateActive}
	s.WatchCallFlow(true, true, false)
	s.SetQueueAudioPacing(true)
	s.SetSIPOpusPT(107)
	s.NoteBridgeOffer(peer)
	s.NoteBridgeAnswer(peer, time.Now())
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleAudioRTPPacketsForSession(conn, s, queueHandoffOptions{automatic: true, paceAudio: true})
	}()
	defer func() {
		s.SetState(session.StateEnded)
		conn.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("reader did not stop")
		}
	}()
	sender, err := net.DialUDP("udp4", nil, conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	for i := range 3 {
		p := handoffAudio(uint16(65535+i), uint32(i*960), 1)
		p.PayloadType = 107
		buf, _ := p.Marshal()
		at := time.Now()
		if _, err := sender.Write(buf); err != nil {
			t.Fatal(err)
		}
		select {
		case b := <-track.writes:
			if i == 0 && time.Since(at) < liveOpusLead {
				t.Fatal("startup lead bypassed")
			}
			var received rtp.Packet
			if err := received.Unmarshal(b); err != nil || received.PayloadType != 111 || received.Timestamp != p.Timestamp || received.SequenceNumber != p.SequenceNumber {
				t.Fatal("bad rewrite")
			}
		case <-done:
			t.Fatal("reader stopped")
		case <-time.After(time.Second):
			t.Fatal("pending audio stranded")
		}
		time.Sleep(25 * time.Millisecond)
	}
}
