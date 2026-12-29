//go:build linux && !android

package session

import (
	"encoding/binary"
	"net"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"github.com/pion/webrtc/v4"
	"golang.org/x/sys/unix"
)

// stdnet.NewNet reads the entire Linux address table once per interface.
// In host networking, even container bridges filtered out later count.
// Keep standard socket behavior and replace only interface discovery.
func configureICENet(se *webrtc.SettingEngine) {
	se.SetNet(&linuxICENet{})
}

type linuxICENet struct {
	stdnet.Net
	snapshot atomic.Pointer[iceInterfaceList]
}
type iceInterfaceList struct {
	at    time.Time
	links []*transport.Interface
}

var _ transport.Net = (*linuxICENet)(nil)

func (n *linuxICENet) Interfaces() ([]*transport.Interface, error) {
	// A peer reads its list at ICE agent creation and again during gathering.
	// No shared server cache or refresh goroutine. Later ICE restarts and
	// network monitoring re-read the kernel instead of reusing stale links.
	previous := n.snapshot.Load()
	if previous != nil && time.Since(previous.at) < 250*time.Millisecond {
		return previous.links, nil
	}
	links, err := readICELinks()
	if err != nil {
		original, fallbackErr := stdnet.NewNet()
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		links, err = original.Interfaces()
		if err != nil {
			return nil, err
		}
	}
	next := &iceInterfaceList{at: time.Now(), links: links}
	n.snapshot.CompareAndSwap(previous, next)
	return links, nil
}

func (n *linuxICENet) InterfaceByIndex(index int) (*transport.Interface, error) {
	links, err := n.Interfaces()
	if err != nil {
		return nil, err
	}
	for _, link := range links {
		if link.Index == index {
			return link, nil
		}
	}
	return nil, transport.ErrInterfaceNotFound
}

func (n *linuxICENet) InterfaceByName(name string) (*transport.Interface, error) {
	links, err := n.Interfaces()
	if err != nil {
		return nil, err
	}
	for _, link := range links {
		if link.Name == name {
			return link, nil
		}
	}
	return nil, transport.ErrInterfaceNotFound
}

func readICELinks() ([]*transport.Interface, error) {
	links, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	raw, err := syscall.NetlinkRIB(syscall.RTM_GETADDR, syscall.AF_UNSPEC)
	if err != nil {
		return nil, err
	}
	messages, err := syscall.ParseNetlinkMessage(raw)
	if err != nil {
		return nil, err
	}
	return indexICEAddresses(links, messages)
}

func indexICEAddresses(links []net.Interface, messages []syscall.NetlinkMessage) ([]*transport.Interface, error) {
	list := make([]*transport.Interface, len(links))
	byIndex := make(map[int]*transport.Interface, len(links))
	for i, link := range links {
		list[i] = transport.NewInterface(link)
		byIndex[link.Index] = list[i]
	}
	for i := range messages {
		m := &messages[i]
		if m.Header.Flags&unix.NLM_F_DUMP_INTR != 0 {
			return nil, syscall.EINTR
		}
		switch m.Header.Type {
		case syscall.NLMSG_DONE:
			if len(m.Data) >= 4 && binary.NativeEndian.Uint32(m.Data) != 0 {
				return nil, syscall.EIO
			}
			return list, nil
		case syscall.RTM_NEWADDR:
			if len(m.Data) < syscall.SizeofIfAddrmsg {
				return nil, syscall.EINVAL
			}
			// Linux ifaddrmsg carries family, prefix, flags, scope and a native uint32 index.
			family, bits := m.Data[0], int(m.Data[1])
			if family != syscall.AF_INET && family != syscall.AF_INET6 {
				continue
			}
			link := byIndex[int(binary.NativeEndian.Uint32(m.Data[4:8]))]
			if link == nil {
				return nil, syscall.EAGAIN
			} // Link set changed mid-snapshot.
			attrs, err := syscall.ParseNetlinkRouteAttr(m)
			if err != nil {
				return nil, err
			}
			var address, local []byte
			for _, attr := range attrs {
				switch attr.Attr.Type {
				case syscall.IFA_ADDRESS:
					address = attr.Value
				case syscall.IFA_LOCAL:
					local = attr.Value
				}
			}
			// Point-to-point interfaces may carry the peer in IFA_ADDRESS.
			if local != nil {
				address = local
			}
			width := net.IPv4len
			if family == syscall.AF_INET6 {
				width = net.IPv6len
			}
			if len(address) != width || bits > width*8 {
				return nil, syscall.EINVAL
			}
			ip := net.IP(address).To16()
			if width == net.IPv6len {
				ip = append(net.IP(nil), ip...)
			}
			link.AddAddress(&net.IPNet{IP: ip, Mask: net.CIDRMask(bits, width*8)})
		case syscall.NLMSG_NOOP:
		default:
			return nil, syscall.EINVAL
		}
	}
	return nil, syscall.EIO // Never publish an incomplete dump.
}
