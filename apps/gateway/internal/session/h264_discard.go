package session

import (
	"sync/atomic"
	"time"
)

// Diagnostic classification only. Never change a decoder or gate decision
// to collect these counters. One reason per AU, regardless of fragment count.
type auReason uint8

const (
	auUnspecified auReason = iota
	auIncompleteMarker
	auAge
	auGap
	auBadPayload
	auOrphanFragment
	auFragmentOpen
	auFirstSlice
	auTooLarge
	auSwitch
	auClose
	auHeaders
	auReasonCount
)

var auReasonNames = [auReasonCount]string{"unknown", "missing-marker", "age", "sequence-gap", "invalid-nal", "orphan-fragment", "unfinished-fu", "first-slice", "limit", "source-reset", "end-of-track", "headers-only"}

type FirstDiscard struct {
	Stage   string `json:"stage"`
	Reason  string `json:"reason"`
	At      int64  `json:"atMs"`
	Packets int    `json:"packets"`
}
type DiscardSnapshot struct {
	Counts map[string]uint32 `json:"counts"`
	Total  uint64            `json:"total"`
	First  FirstDiscard      `json:"first"`
}
type discardMeter struct {
	counts [auReasonCount]atomic.Uint32
	first  atomic.Pointer[FirstDiscard]
}

func (d *discardMeter) snapshot() *DiscardSnapshot {
	first := d.first.Load()
	if first == nil {
		return nil
	}
	out := &DiscardSnapshot{First: *first, Counts: make(map[string]uint32, 1)}
	for i := range d.counts {
		if v := d.counts[i].Load(); v != 0 {
			out.Counts[auReasonNames[i]] = v
			out.Total += uint64(v)
		}
	}
	return out
}

func (n *H264AccessUnitNormalizer) discardReason(cause auReason) auReason {
	if n.overflow {
		return auTooLarge
	}
	if n.fault != auUnspecified {
		return n.fault
	}
	if cause == auIncompleteMarker {
		if n.fuOpen {
			return auFragmentOpen
		}
		if len(n.packets) > 0 {
			onlyHeaders := true
			for _, p := range n.packets {
				if !onlyParameterSets(p.Payload) {
					onlyHeaders = false
					break
				}
			}
			if onlyHeaders {
				return auHeaders
			}
		}
	}
	return cause
}

func (n *H264AccessUnitNormalizer) noteDiscard(cause auReason) {
	if n.config.DropSession == nil {
		return
	}
	v := n.config.DropSession.queueVideo.Load()
	if v == nil || v.leg == nil || !n.config.DropSession.PathEnabled() {
		return
	}
	d := &v.leg.discards
	why := n.discardReason(cause)
	d.counts[why].Add(1)
	if d.first.Load() != nil {
		return
	}
	q := v
	if v.peerView != nil {
		q = v.peerView
	}
	stage := "startup"
	switch {
	case q.evidence.Load() == flowDirect:
		stage = "direct"
	case q.delivered.Load() != 0:
		stage = "live"
	case q.agent.Load() != 0 || q.answer.Load() != 0:
		stage = "handoff"
	case q.evidence.Load() >= flowManual:
		stage = "prompt"
	}
	d.first.CompareAndSwap(nil, &FirstDiscard{Stage: stage, Reason: auReasonNames[why], At: time.Now().UnixMilli(), Packets: n.seen})
}
