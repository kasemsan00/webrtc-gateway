package session

import (
	"sync"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
)

// rtxBypassBridge keeps RFC 4588 RTX retransmission packets (sent on a track's
// secondary rtxSSRC) from passing through pion's report.SenderInterceptor.
// Without this bypass, SenderInterceptor.processRTP would mix the independent
// RTX sequence-number space into the primary SSRC's SenderReport counters and
// RTP-timestamp tracking.
type rtxBypassBridge struct {
	rawWriters sync.Map // map[uint32]interceptor.RTPWriter keyed by primary SSRC
}

func newRTXBypassBridge() *rtxBypassBridge {
	return &rtxBypassBridge{}
}

func (b *rtxBypassBridge) innerFactory() interceptor.Factory {
	return &rtxBypassInnerFactory{bridge: b}
}

func (b *rtxBypassBridge) outerFactory() interceptor.Factory {
	return &rtxBypassOuterFactory{bridge: b}
}

type rtxBypassInnerFactory struct {
	bridge *rtxBypassBridge
}

func (f *rtxBypassInnerFactory) NewInterceptor(string) (interceptor.Interceptor, error) {
	return &rtxBypassInner{bridge: f.bridge}, nil
}

type rtxBypassInner struct {
	interceptor.NoOp
	bridge *rtxBypassBridge
}

func (i *rtxBypassInner) BindLocalStream(info *interceptor.StreamInfo, writer interceptor.RTPWriter) interceptor.RTPWriter {
	if info != nil && info.SSRC != 0 && writer != nil {
		i.bridge.rawWriters.Store(info.SSRC, writer)
	}
	return writer
}

func (i *rtxBypassInner) UnbindLocalStream(info *interceptor.StreamInfo) {
	if info != nil && info.SSRC != 0 {
		i.bridge.rawWriters.Delete(info.SSRC)
	}
}

type rtxBypassOuterFactory struct {
	bridge *rtxBypassBridge
}

func (f *rtxBypassOuterFactory) NewInterceptor(string) (interceptor.Interceptor, error) {
	return &rtxBypassOuter{bridge: f.bridge}, nil
}

type rtxBypassOuter struct {
	interceptor.NoOp
	bridge *rtxBypassBridge
}

func (o *rtxBypassOuter) BindLocalStream(info *interceptor.StreamInfo, writer interceptor.RTPWriter) interceptor.RTPWriter {
	if info == nil || info.SSRC == 0 {
		return writer
	}
	primarySSRC := info.SSRC
	return interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, a interceptor.Attributes) (int, error) {
		if header != nil && header.SSRC != primarySSRC {
			if raw, ok := o.bridge.rawWriters.Load(primarySSRC); ok {
				if direct, ok := raw.(interceptor.RTPWriter); ok && direct != nil {
					return direct.Write(header, payload, a)
				}
			}
		}
		return writer.Write(header, payload, a)
	})
}
