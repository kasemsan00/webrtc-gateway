package sip

import (
	"encoding/binary"
	"golang.org/x/sys/unix"
	"net"
	"webrtc-sip-gateway/internal/session"
)

// Linux reports cumulative drops on the next delivered datagram. Enable
// once and reuse ancillary storage on the existing socket reader.
func newPathReader(conn *net.UDPConn, s *session.Session, video bool) func([]byte) (int, *net.UDPAddr, error) {
	// Use the normal reader when monitoring was off at socket setup.
	if !s.PathEnabled() {
		return conn.ReadFromUDP
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return conn.ReadFromUDP
	}
	var ok bool
	if raw.Control(func(fd uintptr) { ok = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RXQ_OVFL, 1) == nil }) != nil || !ok {
		return conn.ReadFromUDP
	}
	s.NoteSocketDrops(video, 0)
	var last uint32
	var control [128]byte
	return func(buf []byte) (int, *net.UDPAddr, error) {
		n, cn, _, addr, err := conn.ReadMsgUDP(buf, control[:])
		for rest := control[:cn]; len(rest) > 0; {
			h, data, tail, e := unix.ParseOneSocketControlMessage(rest)
			if e != nil {
				break
			}
			if h.Level == unix.SOL_SOCKET && h.Type == unix.SO_RXQ_OVFL && len(data) >= 4 {
				current := binary.NativeEndian.Uint32(data)
				s.NoteSocketDrops(video, current-last)
				last = current
			}
			rest = tail
		}
		return n, addr, err
	}
}
