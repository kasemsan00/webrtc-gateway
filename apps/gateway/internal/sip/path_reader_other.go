//go:build !linux

package sip

import (
	"net"
	"webrtc-sip-gateway/internal/session"
)

func newPathReader(conn *net.UDPConn, _ *session.Session, _ bool) func([]byte) (int, *net.UDPAddr, error) {
	return conn.ReadFromUDP
}
