package api

import (
	"testing"

	"github.com/pion/webrtc/v4"
	"webrtc-sip-gateway/internal/session"
)

func TestPickupNegotiation(t *testing.T) {
	s := &Server{}
	c := &WSClient{answerIceV1: true, agentOnly: true, fastDialV1: true, trunkResolved: true, resolvedTrunkID: 1}
	m := WSMessage{Type: "offer", SessionID: "in", SDP: "a=group:BUNDLE 0 1\r\na=ice-options:trickle\r\n"}
	if !s.canTrickleAnswer(c, m) || s.fastOffer(c, m) {
		t.Fatal("wrong mode")
	}
	for _, mutate := range []func(*WSClient, *WSMessage){
		func(c *WSClient, _ *WSMessage) { c.answerIceV1 = false }, func(c *WSClient, _ *WSMessage) { c.agentOnly = false },
		func(c *WSClient, _ *WSMessage) { c.trunkResolved = false }, func(c *WSClient, _ *WSMessage) { c.agentDeviceOnly = true },
		func(c *WSClient, _ *WSMessage) { c.fastDialV1 = false }, func(_ *WSClient, m *WSMessage) { m.SessionID = "" },
		func(_ *WSClient, m *WSMessage) { m.Destination = "x" }, func(_ *WSClient, m *WSMessage) { m.SDP = "a=ice-options:trickle\r\n" },
		func(_ *WSClient, m *WSMessage) { m.SDP = "a=group:BUNDLE 0\r\na=ice-options:nontrickle\r\n" },
	} {
		client, msg := *c, m
		mutate(&client, &msg)
		if s.canTrickleAnswer(&client, msg) {
			t.Fatal("accepted incompatible offer")
		}
	}
}
func TestPickupNeverForwardsToAnotherOwner(t *testing.T) {
	s := &Server{}
	c := &WSClient{clientID: "a", ownedSessionIDs: map[string]struct{}{"other": {}}, send: make(chan []byte, 2)}
	p := make(chan webrtc.ICECandidateInit, 1)
	p <- webrtc.ICECandidateInit{Candidate: "candidate:late"}
	close(p)
	s.sendGatheredICE(c, &session.Session{ID: "in"}, p, nil)
	if len(c.send) != 0 {
		t.Fatal("foreign leg")
	}
}
