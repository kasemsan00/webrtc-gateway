package session

import (
	"context"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

const answerTestHost = "a=candidate:1 1 udp 1 1.1.1.7 20001 typ host\r\n"
const answerTestRelay = "a=candidate:2 1 udp 2 198.51.100.55 30001 typ relay\r\n"

func TestPickupCandidateSelection(t *testing.T) {
	for _, v := range []string{"", "a=candidate:local", answerTestRelay,
		"a=candidate:1 1 udp 1 10.1.1.1 1 typ host",
		"a=candidate:1 1 udp 1 192.0.2.7 10 typ host",
		"a=candidate:1 1 udp 1 198.18.1.7 10 typ srflx",
		"a=candidate:1 1 udp 1 203.0.113.7 10 typ host",
		"a=candidate:1 1 udp 1 251.1.1.1 10 typ host",
		"a=candidate:1 1 udp 1 100.65.1.1 1 typ srflx",
		"a=candidate:1 1 udp 1 127.0.0.1 1 typ host",
		"a=candidate:1 1 udp 1 ::1 1 typ host",
		"a=candidate:1 2 udp 1 1.1.1.7 1 typ host",
		"a=candidate:1 1 tcp 1 1.1.1.7 1 typ host",
		"a=candidate:1 1 udp 1 1.1.1.7 0 typ host",
		"a=candidate:1 1 udp 1 example.local 991 typ host"} {
		if earlyAnswerCandidate(v) {
			t.Fatal("premature", v)
		}
	}
	for _, v := range []string{answerTestHost, "a=candidate:1 1 UDP 123 1.1.1.8 19501 typ srflx raddr 10.1.0.5 rport 19000"} {
		if !earlyAnswerCandidate(v) {
			t.Fatal("missing path")
		}
		if waitForOfferICEGathering(nil, nil, func() string { return v }, false, true, 2*time.Millisecond, time.Hour, 0, 0) {
			t.Fatal("cut legacy wait")
		}
		if !waitForOfferICEGathering(nil, nil, func() string { return v }, false, true, time.Second, time.Hour, 0, 0, &AnswerICE{ready: make(chan struct{}, 1)}) {
			t.Fatal("new wait blocked")
		}
	}
	a := &AnswerICE{ready: make(chan struct{}, 1)}
	reads := 0
	if !waitForOfferICEGathering(nil, nil, func() string {
		reads++
		if reads == 1 {
			a.ready <- struct{}{}
			return ""
		}
		return answerTestHost
	}, false, true, time.Second, time.Hour, 0, 0, a) || reads != 2 {
		t.Fatal("missed coalesced callback")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitForOfferICEGathering(ctx, nil, func() string { return answerTestHost }, false, true, time.Second, time.Hour, 0, 0, a) {
		t.Fatal("cancelled")
	}
}
func TestPickupAcceptBoundToPeer(t *testing.T) {
	pc := newLoopbackPeerConnection(t)
	defer pc.Close()
	s := &Session{PeerConnection: pc, State: StateIncoming}
	a := s.PrepareAnswerICE(pc, "one")
	if a == nil || s.PrepareAnswerICE(pc, "two") != nil || s.TakeAnswerICE("one") != nil {
		t.Fatal("unexpected owner")
	}
	c := &webrtc.ICECandidate{Address: "1.1.1.7", Foundation: "1", Component: 1, Priority: 1, Port: 20001, Protocol: webrtc.ICEProtocolUDP, Typ: webrtc.ICECandidateTypeHost}
	s.forwardInitialICE(pc, c)
	if !s.ArmAnswerICE(a, "a="+c.ToJSON().Candidate+"\r\n") || s.TakeAnswerICE("two") != nil {
		t.Fatal("foreign")
	}
	s.State = StateActive
	if s.TakeAnswerICE("one") != a || s.TakeAnswerICE("one") != nil || !s.CurrentAnswerICE(a) {
		t.Fatal("one winner")
	}
	if !a.InAnswer(<-a.Candidates()) {
		t.Fatal("duplicate")
	}
	c.Port++
	s.forwardInitialICE(pc, c)
	if a.InAnswer(<-a.Candidates()) {
		t.Fatal("late lost")
	}
	s.forwardInitialICE(pc, nil)
	s.forwardInitialICE(pc, nil)
	if _, ok := <-a.Candidates(); ok {
		t.Fatal("not closed")
	}
	s.PeerConnection = nil
	if s.CurrentAnswerICE(a) {
		t.Fatal("replacement")
	}
	s.EndAnswerICE(a)
	if s.answerICE != nil {
		t.Fatal("retained")
	}
}
func TestPickupCompleteAndCancelled(t *testing.T) {
	pc := newLoopbackPeerConnection(t)
	defer pc.Close()
	s := &Session{PeerConnection: pc, State: StateIncoming}
	for _, v := range []string{answerTestRelay, answerTestHost + "a=end-of-candidates\r\n", ""} {
		if s.ArmAnswerICE(s.PrepareAnswerICE(pc, "a"), v) || s.answerICE != nil {
			t.Fatal("must remain full")
		}
	}
	a := s.PrepareAnswerICE(pc, "x")
	s.State = StateEnded
	if s.ArmAnswerICE(a, answerTestHost) || s.TakeAnswerICE("x") != nil {
		t.Fatal("ended")
	}
}
