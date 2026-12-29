package sip

import (
	"encoding/binary"
	"testing"
	"time"
	"webrtc-sip-gateway/internal/session"
)

func TestQueueLiveMatchedClockRestartWithoutBurst(t *testing.T) {
	a := newPromptAudio()
	a.auto = &session.Session{}
	at := time.Now()
	r := a.ring
	for i := 0; i < 4; i++ {
		p := handoffAudio(uint16(400+i), uint32(i*960), 24)
		b, _ := p.Marshal()
		a.forward(b, p, at.Add(time.Duration(i)*time.Millisecond), func([]byte) bool { t.Fatal("early"); return false })
	}
	if len(a.pop(at.Add(promptLead))) == 0 || r.size != 3 {
		t.Fatal("prompt missing")
	}
	p := handoffAudio(3, 900000, 24)
	if a.liveBoundary(p, true) {
		t.Fatal("unconfirmed reset")
	}
	a.agentOpus = true
	if !a.liveBoundary(p, true) || a.liveBoundary(handoffAudio(402, 900000, 24), true) || a.liveBoundary(handoffAudio(3, 2880, 24), true) || a.liveBoundary(p, false) {
		t.Fatal("weak reset evidence")
	}
	b, _ := p.Marshal()
	n := 0
	a.forwardOpus(b, p, true, at.Add(85*time.Millisecond), func(raw []byte) bool {
		n++
		if binary.BigEndian.Uint16(raw[2:]) != 401 || binary.BigEndian.Uint32(raw[4:]) != 960 {
			t.Fatal("wrong offset")
		}
		return true
	})
	if n != 1 || a.ring != nil || p.SequenceNumber != 3 || p.Timestamp != 900000 {
		t.Fatal("stale music or input header changed")
	}
	later := handoffAudio(5, 901920, 24)
	raw, _ := later.Marshal()
	a.mapLive(raw, later)
	if binary.BigEndian.Uint16(raw[2:]) != 403 || binary.BigEndian.Uint32(raw[4:]) != 2880 {
		t.Fatal("erased a genuine gap")
	}
}
