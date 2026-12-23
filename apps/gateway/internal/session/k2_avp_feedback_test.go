package session

import (
	"net"
	"testing"
)

func TestK2DirectAVPMuxFeedback(t *testing.T) {
	rtp := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 11000}
	for _, mode := range []string{"auto", "dual", "rtcp", "rtp"} {
		s := &Session{VideoFeedbackTransport: mode}
		if s.GetVideoFeedbackTransport() != mode {
			t.Fatal("unrelated calls must retain transport")
		}
		if mode == "dual" && len(s.getVideoFeedbackTargets(rtp, nil, true)) != 2 {
			t.Fatal("legacy dual feedback changed")
		}
		s.UseDirectAVPMux()
		targets := s.getVideoFeedbackTargets(rtp, nil, true)
		port := 11000
		if mode == "rtcp" {
			port++
		}
		if len(targets) != 1 || targets[0].Addr.Port != port {
			t.Errorf("%s: unexpected targets %+v", mode, targets)
		}
	}
}
