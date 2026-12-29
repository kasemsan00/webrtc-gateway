//go:build linux && !android

package session

import (
	"encoding/binary"
	"errors"
	"net"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"golang.org/x/sys/unix"
)

func iceAddressMessage(index uint32, family, prefix byte, address, local []byte) syscall.NetlinkMessage {
	body := make([]byte, syscall.SizeofIfAddrmsg)
	body[0], body[1] = family, prefix
	binary.NativeEndian.PutUint32(body[4:], index)
	add := func(kind uint16, value []byte) {
		if len(value) == 0 {
			return
		}
		size := 4 + len(value)
		header := make([]byte, (size+3)&^3)
		binary.NativeEndian.PutUint16(header, uint16(size))
		binary.NativeEndian.PutUint16(header[2:], kind)
		copy(header[4:], value)
		body = append(body, header...)
	}
	add(syscall.IFA_ADDRESS, address)
	add(syscall.IFA_LOCAL, local)
	return syscall.NetlinkMessage{Header: syscall.NlMsghdr{Type: syscall.RTM_NEWADDR}, Data: body}
}

func TestLinuxICEAddresses(t *testing.T) {
	links := []net.Interface{{Index: 513, Name: "first"}, {Index: 3, Name: "next"}, {Index: 5, Name: "unused"}}
	done := syscall.NetlinkMessage{Header: syscall.NlMsghdr{Type: syscall.NLMSG_DONE}}
	local := []byte{192, 0, 2, 3}
	v4 := iceAddressMessage(3, syscall.AF_INET, 31, []byte{192, 0, 2, 2}, local)
	v6 := iceAddressMessage(513, syscall.AF_INET6, 64, net.ParseIP("2001:db8::4"), nil)
	items, err := indexICEAddresses(links, []syscall.NetlinkMessage{v4, v6, iceAddressMessage(3, syscall.AF_INET, 32, nil, []byte{192, 0, 2, 7}), done})
	if err != nil || len(items) != 3 {
		t.Fatalf("address list size=%d error=%v", len(items), err)
	}
	// The list outlives the receive buffer. Do not retain or alias payloads.
	clear(v6.Data)
	clear(v4.Data)
	for i, want := range [][]string{{"2001:db8::4/64"}, {"192.0.2.3/31", "192.0.2.7/32"}, nil} {
		got, err := items[i].Addrs()
		if items[i].Name != links[i].Name || len(got) != len(want) || (len(want) > 0 && err != nil) {
			t.Fatalf("link=%d count=%d err=%v", i, len(got), err)
		}
		for j, a := range got {
			if a.String() != want[j] {
				t.Fatalf("link=%d addr=%d got=%v want=%s", i, j, a, want[j])
			}
		}
	}
}

func TestLinuxICERejectIncomplete(t *testing.T) {
	links := []net.Interface{{Index: 5, Name: "one"}}
	done := syscall.NetlinkMessage{Header: syscall.NlMsghdr{Type: syscall.NLMSG_DONE}}
	v4 := iceAddressMessage(5, syscall.AF_INET, 24, []byte{192, 0, 2, 9}, nil)
	interrupted := done
	interrupted.Header.Flags = unix.NLM_F_DUMP_INTR
	failed := done
	failed.Data = []byte{1, 0, 0, 0}
	short := v4
	short.Data = short.Data[:4]
	badAttr := iceAddressMessage(5, syscall.AF_INET, 24, []byte{192, 0, 2, 9}, nil)
	binary.NativeEndian.PutUint16(badAttr.Data[syscall.SizeofIfAddrmsg:], 1000)
	for name, msgs := range map[string][]syscall.NetlinkMessage{
		"missing done":   {v4},
		"interrupted":    {v4, interrupted},
		"failed":         {v4, failed},
		"short":          {short, done},
		"malformed":      {badAttr, done},
		"link changed":   {iceAddressMessage(7, syscall.AF_INET, 23, []byte{192, 0, 2, 9}, nil), done},
		"invalid prefix": {iceAddressMessage(5, syscall.AF_INET, 33, []byte{192, 0, 2, 9}, nil), done},
		"wrong width":    {iceAddressMessage(5, syscall.AF_INET6, 64, []byte{192, 0, 2, 9}, nil), done},
	} {
		if got, err := indexICEAddresses(links, msgs); err == nil || got != nil {
			t.Errorf("%s: published incomplete data", name)
		}
	}
}

func TestLinuxICEParityAndRefresh(t *testing.T) {
	network := new(linuxICENet)
	std, err := stdnet.NewNet()
	if err != nil {
		t.Fatal(err)
	}
	want, err := std.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	got, err := readICELinks()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot mismatch links=%d expected=%d err=%v", len(got), len(want), err)
	}
	network.snapshot.Store(&iceInterfaceList{at: time.Now().Add(-time.Second)})
	links, err := network.Interfaces()
	if err != nil || !reflect.DeepEqual(links, want) {
		t.Fatalf("stale links: %v", err)
	}
	if len(links) > 0 {
		a, err := network.InterfaceByIndex(links[0].Index)
		if err != nil || a != links[0] {
			t.Fatal("index lookup missed snapshot")
		}
		b, err := network.InterfaceByName(links[0].Name)
		if err != nil || b != links[0] {
			t.Fatal("name lookup missed snapshot")
		}
	}
	if _, err := network.InterfaceByIndex(-1); !errors.Is(err, transport.ErrInterfaceNotFound) {
		t.Error("unexpected missing index")
	}
	if _, err := network.InterfaceByName(""); !errors.Is(err, transport.ErrInterfaceNotFound) {
		t.Error("unexpected missing name")
	}
}
