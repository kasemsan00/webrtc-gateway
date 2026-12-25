package session

import (
	"encoding/binary"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

// One sequence space for the negotiated tracks of one PeerConnection.
type transportSend struct {
	at    time.Time
	bytes int
	seq   uint16
}
type deliverySample struct {
	bps, loss int
	at        time.Time
}
type downlinkTWCC struct {
	interceptor.NoOp
	mu       sync.Mutex
	sequence uint16
	history  [2048]transportSend
	last     deliverySample
}

func (d *downlinkTWCC) NewInterceptor(string) (interceptor.Interceptor, error) { return d, nil }
func (d *downlinkTWCC) BindLocalStream(info *interceptor.StreamInfo, w interceptor.RTPWriter) interceptor.RTPWriter {
	for _, ext := range info.RTPHeaderExtensions {
		if ext.URI != transportCCURI || ext.ID < 1 || ext.ID > 255 {
			continue
		}
		id := uint8(ext.ID)
		return interceptor.RTPWriterFunc(func(h *rtp.Header, p []byte, a interceptor.Attributes) (int, error) {
			header := h.Clone()
			d.mu.Lock()
			seq := d.sequence
			if err := header.SetExtension(id, binary.BigEndian.AppendUint16(nil, seq)); err != nil {
				d.mu.Unlock()
				return w.Write(h, p, a)
			}
			d.sequence++
			d.history[int(seq)%len(d.history)] = transportSend{time.Now(), header.MarshalSize() + len(p) + 28, seq}
			d.mu.Unlock()
			return w.Write(&header, p, a)
		})
	}
	return w
}
func (d *downlinkTWCC) BindRTCPReader(reader interceptor.RTCPReader) interceptor.RTCPReader {
	return interceptor.RTCPReaderFunc(func(buf []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		n, attr, err := reader.Read(buf, a)
		if err == nil && n > 0 {
			if attr == nil {
				attr = interceptor.Attributes{}
			}
			packets, _ := attr.GetRTCPPackets(buf[:n])
			for _, pkt := range packets {
				if fb, ok := pkt.(*rtcp.TransportLayerCC); ok {
					d.record(fb, time.Now())
				}
			}
		}
		return n, attr, err
	})
}

// Estimate delivered throughput, not unused capacity. Do not assume all
// feedback refers to known packets or that status-vector padding is data.
func (d *downlinkTWCC) record(f *rtcp.TransportLayerCC, now time.Time) {
	n := int(f.PacketStatusCount)
	if n < 4 || n > len(d.history) {
		return
	}
	statuses := make([]uint16, 0, n)
	for _, chunk := range f.PacketChunks {
		switch x := chunk.(type) {
		case *rtcp.RunLengthChunk:
			if int(x.RunLength) > n-len(statuses) {
				return
			}
			for i := 0; i < int(x.RunLength); i++ {
				statuses = append(statuses, x.PacketStatusSymbol)
			}
		case *rtcp.StatusVectorChunk:
			statuses = append(statuses, x.SymbolList[:min(n-len(statuses), len(x.SymbolList))]...)
		default:
			return
		}
	}
	if len(statuses) != n {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var bytes, received, missing int
	var elapsed int64
	for i, status := range statuses {
		seq := f.BaseSequenceNumber + uint16(i)
		s := d.history[int(seq)%len(d.history)]
		if s.seq != seq || s.at.IsZero() || now.Sub(s.at) > 3*time.Second || now.Before(s.at) {
			return
		}
		if status == rtcp.TypeTCCPacketNotReceived {
			missing++
			continue
		}
		if status > rtcp.TypeTCCPacketReceivedLargeDelta || received >= len(f.RecvDeltas) || f.RecvDeltas[received] == nil {
			return
		}
		if received > 0 {
			elapsed += f.RecvDeltas[received].Delta
			bytes += s.bytes
		}
		received++
	}
	if received != len(f.RecvDeltas) || received < 3 || elapsed < 15000 || elapsed > 2000000 {
		return
	}
	for i := 0; i < n; i++ {
		d.history[int(f.BaseSequenceNumber+uint16(i))%len(d.history)] = transportSend{}
	}
	rate := int(int64(bytes) * 8000000 / elapsed)
	if now.Sub(d.last.at) < 1500*time.Millisecond {
		rate = (3*d.last.bps + rate) / 4
	}
	d.last = deliverySample{rate, missing * 100 / n, now}
}
func (d *downlinkTWCC) sample(now time.Time) deliverySample {
	if d == nil {
		return deliverySample{}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if now.Before(d.last.at) || now.Sub(d.last.at) > 1500*time.Millisecond {
		return deliverySample{}
	}
	return d.last
}
