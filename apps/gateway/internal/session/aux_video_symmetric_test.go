package session

import (
	"net"
	"testing"
)

func TestAuxVideoLearnSymmetricRTPAndRTCP(t *testing.T) {
	sess := &Session{ID: "aux-sym"}
	aux, err := sess.OpenAuxVideo(nil, nil, 12004, 12005)
	if err != nil {
		t.Fatalf("OpenAuxVideo: %v", err)
	}
	t.Cleanup(func() { sess.CloseAuxVideo("done") })

	aux.SetRemoteEndpoints(
		&net.UDPAddr{IP: net.ParseIP("10.0.0.5"), Port: 20006},
		&net.UDPAddr{IP: net.ParseIP("10.0.0.5"), Port: 20007},
		false,
	)

	// Different IP must never hijack the auxiliary destination.
	aux.LearnSymmetricRTP(&net.UDPAddr{IP: net.ParseIP("198.51.100.9"), Port: 40000})
	if got := aux.RemoteRTPAddr(); got.String() != "10.0.0.5:20006" {
		t.Fatalf("different IP changed RemoteRTPAddr to %s", got)
	}

	// Same IP from NAT/rtpengine on a new source port updates RTP (and consecutive RTCP).
	aux.LearnSymmetricRTP(&net.UDPAddr{IP: net.ParseIP("10.0.0.5"), Port: 31006})
	if got := aux.RemoteRTPAddr(); got.String() != "10.0.0.5:31006" {
		t.Fatalf("RemoteRTPAddr = %s, want 10.0.0.5:31006", got)
	}
	if got := aux.RemoteRTCPAddr(); got.String() != "10.0.0.5:31007" {
		t.Fatalf("RemoteRTCPAddr = %s, want 10.0.0.5:31007", got)
	}

	aux.LearnSymmetricRTCP(&net.UDPAddr{IP: net.ParseIP("10.0.0.5"), Port: 31099})
	if got := aux.RemoteRTCPAddr(); got.String() != "10.0.0.5:31099" {
		t.Fatalf("RemoteRTCPAddr = %s, want 10.0.0.5:31099", got)
	}
}

func TestSFUScreenUplinkIgnoresInboundSIPRTPWithoutPanic(t *testing.T) {
	var nilReorder *VideoReorderBuffer
	nilReorder.Reset()
	nilReorder.Push(1, []byte{0x80, 0x60, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 0x65}, true)
	nilReorder.Drain()

	var nilAux *AuxVideo
	nilAux.HandleSIPRTP([]byte{0x80, 0x60, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 0x65})

	sess := &Session{ID: "sfu-uplink-sym"}
	aux, err := sess.OpenSFUScreenUplink(nil, nil, 12014, 12015)
	if err != nil {
		t.Fatalf("OpenSFUScreenUplink: %v", err)
	}
	t.Cleanup(func() { sess.CloseSFUScreenUplink("done") })

	aux.SetRemoteEndpoints(
		&net.UDPAddr{IP: net.ParseIP("10.0.0.5"), Port: 20010},
		nil,
		true,
	)

	// Uplink-only sendonly stream must not let inbound RTP overwrite its SIP target.
	aux.LearnSymmetricRTP(&net.UDPAddr{IP: net.ParseIP("10.0.0.5"), Port: 31010})
	if got := aux.RemoteRTPAddr(); got.String() != "10.0.0.5:20010" {
		t.Fatalf("uplink RemoteRTPAddr = %s, want 10.0.0.5:20010", got)
	}

	// Stray RTP arriving on the SFU uplink socket (nil reorder) must be dropped without panicking.
	rtpPkt := []byte{
		0x80, 0x60, 0x00, 0x01,
		0x00, 0x00, 0x0b, 0xb8,
		0x12, 0x34, 0x56, 0x78,
		0x65, 0x88, 0x84, 0x21,
	}
	aux.HandleSIPRTP(rtpPkt)

	stats := aux.Stats()
	if stats.DownlinkPackets != 1 || stats.DownlinkDropped != 1 {
		t.Fatalf("unexpected stats on uplink HandleSIPRTP: %+v", stats)
	}
}
