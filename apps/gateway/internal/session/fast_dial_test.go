package session

import (
	"context"
	"testing"
	"time"
)

func TestFastDialVideoPriming(t *testing.T) {
	s := &Session{}
	if !s.ConfirmDial("legacy") || s.fastDialCommitted {
		t.Fatal("legacy dial changed")
	}
	s.PrepareFastDial("202")
	if s.ConfirmDial("303") || s.fastDialCommitted {
		t.Fatal("mismatched confirmation")
	}
	if !s.ConfirmDial("202") || s.ConfirmDial("202") {
		t.Fatal("expected one commit")
	}
	done := make(chan bool, 1)
	go func() { done <- s.PrimeWebRTCVideoForSIPOffer(context.Background(), 5*time.Second) }()
	select {
	case ready := <-done:
		if ready {
			t.Fatal("no SPS/PPS was supplied")
		}
	case <-time.After(time.Second):
		t.Fatal("waited for camera before connected")
	}
}
