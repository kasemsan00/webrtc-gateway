package sip

import (
	"net"
	"testing"

	"github.com/pion/stun/v4"
)

func TestHandleSTUNBindingRequestWithStunV4(t *testing.T) {
	req, err := stun.Build(stun.TransactionID, stun.BindingRequest)
	if err != nil {
		t.Fatalf("build STUN binding request: %v", err)
	}

	if !IsSTUNPacket(req.Raw) {
		t.Fatal("expected IsSTUNPacket to detect STUN binding request")
	}
	if IsSTUNPacket([]byte{0x80, 0x6f, 0x00, 0x01}) {
		t.Fatal("expected IsSTUNPacket to reject RTP packet")
	}

	remote := &net.UDPAddr{IP: net.ParseIP("203.0.113.42"), Port: 54321}
	creds := &ICECredentials{LocalUfrag: "ufrag1", LocalPwd: "secret-ice-password"}

	rawResp, err := HandleSTUNBindingRequest(req.Raw, remote, creds)
	if err != nil {
		t.Fatalf("HandleSTUNBindingRequest failed: %v", err)
	}

	resp := new(stun.Message)
	resp.Raw = rawResp
	if err := resp.Decode(); err != nil {
		t.Fatalf("decode STUN response: %v", err)
	}
	if resp.Type != stun.BindingSuccess {
		t.Fatalf("response type = %s, want %s", resp.Type, stun.BindingSuccess)
	}
	if resp.TransactionID != req.TransactionID {
		t.Fatalf("transaction ID mismatch: got %x, want %x", resp.TransactionID, req.TransactionID)
	}

	var xorAddr stun.XORMappedAddress
	if err := xorAddr.GetFrom(resp); err != nil {
		t.Fatalf("read XOR-MAPPED-ADDRESS: %v", err)
	}
	if !xorAddr.IP.Equal(remote.IP) || xorAddr.Port != remote.Port {
		t.Fatalf("XOR-MAPPED-ADDRESS = %s:%d, want %s:%d", xorAddr.IP, xorAddr.Port, remote.IP, remote.Port)
	}

	if err := stun.NewShortTermIntegrity(creds.LocalPwd).Check(resp); err != nil {
		t.Fatalf("MESSAGE-INTEGRITY check failed: %v", err)
	}
	if err := stun.Fingerprint.Check(resp); err != nil {
		t.Fatalf("FINGERPRINT check failed: %v", err)
	}
}
