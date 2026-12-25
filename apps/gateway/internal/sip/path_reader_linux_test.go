package sip

import (
	"net"
	"testing"
	"time"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/session"
)

func TestPathReaderLinux(t *testing.T) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s := &session.Session{}
	read := newPathReader(c, s, true)
	target := c.LocalAddr().(*net.UDPAddr)
	if _, err := c.WriteToUDP([]byte("RTP"), target); err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 32)
	n, src, err := read(buf)
	if err != nil || src.Port != target.Port || string(buf[:n]) != "RTP" {
		t.Fatal(n, src, err)
	}
}

func TestPathReaderSocketOverflow(t *testing.T) {
	manager := session.NewManager(&config.Config{DB: config.DBConfig{Enable: true}})
	defer manager.Close()
	s, err := manager.CreateIncomingSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetReadBuffer(4096); err != nil {
		t.Fatal(err)
	}
	read := newPathReader(c, s, true)
	target := c.LocalAddr().(*net.UDPAddr)
	data := make([]byte, 1024)
	data[0] = 128
	data[1] = 96
	for i := 0; i < 200; i++ {
		if _, err := c.WriteToUDP(data, target); err != nil {
			t.Fatal(err)
		}
	}
	// Empty the tiny queue, then receive one fresh datagram with the kernel counter.
	c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	for {
		if _, _, err := read(data); err != nil {
			break
		}
	}
	c.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := c.WriteToUDP(data, target); err != nil {
		t.Fatal(err)
	}
	n, addr, err := read(data)
	if err != nil {
		t.Fatal(err)
	}
	s.NoteSIPIngress(true, data[:n], addr, time.Now())
	got := s.SamplePath(time.Now(), time.Second)
	if got == nil || got.Overflow[1] == nil {
		t.Skip("SO_RXQ_OVFL unavailable")
	}
	if *got.Overflow[1] == 0 {
		t.Fatal("expected kernel packet drops")
	}
	t.Logf("socket reported %d dropped datagrams", *got.Overflow[1])
}
