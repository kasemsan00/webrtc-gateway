package session

import (
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"
)

const (
	reorderWindowSize       = 64
	defaultReorderTimeoutMS = 60
	maxReorderPacing        = 10 * time.Millisecond
)

var reorderTimeout = loadReorderTimeout()

func loadReorderTimeout() time.Duration {
	timeoutMS := defaultReorderTimeoutMS
	envValue := os.Getenv("SIP_VIDEO_REORDER_TIMEOUT_MS")
	if envValue != "" {
		parsed, err := strconv.Atoi(envValue)
		if err == nil {
			if parsed < 20 {
				parsed = 20
			}
			if parsed > 200 {
				parsed = 200
			}
			timeoutMS = parsed
		}
	}
	return time.Duration(timeoutMS) * time.Millisecond
}

// reorderEntry holds a buffered RTP packet with metadata.
type reorderEntry struct {
	entered, arrived time.Time
	data             []byte
	isKeyframe       bool
}

type reorderWrite struct {
	entered, arrived time.Time
	data             []byte
	isKeyframe       bool
	paced            bool
}

type reorderSkip struct {
	count int
	from  uint16
	to    uint16
}

// VideoReorderBuffer provides a small bounded reorder window for SIP->WebRTC video RTP.
// Out-of-order packets are held briefly and flushed in sequence order, reducing
// H.264 decoder poisoning from network jitter without adding significant latency.
//
// Design:
//   - Window of 64 packets (~2 frames at 30fps, ~100ms)
//   - 25ms timeout to flush when a gap isn't filled
//   - Packets behind nextSeq are dropped (old/duplicate)
//   - Packets too far ahead force-flush the gap
//   - Skip callbacks fire only for unrecovered gaps (after timeout/force-flush)
type VideoReorderBuffer struct {
	// Set before the first Push. Includes the synchronous release callback.
	OnRelease func(time.Duration)
	mu        sync.Mutex
	emitMu    sync.Mutex
	packets   map[uint16]*reorderEntry
	nextSeq   uint16
	hasBase   bool
	sessID    string
	writeFn   func(data []byte, isKeyframe bool, arrived time.Time)
	onSkip    func(skipped int, fromSeq, toSeq uint16)
	pace      time.Duration
	timer     *time.Timer
	closed    bool

	// Stats (read under mu)
	Buffered   int64 // packets inserted into buffer (not immediate flush)
	Released   int64 // packets flushed in-order (immediate or consecutive)
	DroppedOld int64 // packets dropped (behind nextSeq)
	TimedOut   int64 // gap-skipped slots (timeout or force-flush)
	SkipEvents int64 // unrecovered gap events (timeout or force-flush)
	Rebases    int64 // sequence baselines re-established after a backward jump

	// oldRunPackets holds consecutive in-order packets far behind nextSeq;
	// oldLast is the last of them (noteOldLocked).
	oldRunPackets []reorderWrite
	oldLast       uint16
}

// NewVideoReorderBuffer creates a reorder buffer for SIP->WebRTC video.
// writeFn is called for each packet in sequence order when flushed.
func NewVideoReorderBuffer(sessID string, writeFn func(data []byte, isKeyframe bool)) *VideoReorderBuffer {
	if writeFn == nil {
		return NewTimedVideoReorderBuffer(sessID, nil)
	}
	return NewTimedVideoReorderBuffer(sessID, func(data []byte, key bool, _ time.Time) { writeFn(data, key) })
}

// NewTimedVideoReorderBuffer preserves the original socket arrival through
// reordering. The window, timeout and OnRelease still use the entry clock.
func NewTimedVideoReorderBuffer(sessID string, writeFn func([]byte, bool, time.Time)) *VideoReorderBuffer {
	return &VideoReorderBuffer{
		packets: make(map[uint16]*reorderEntry, reorderWindowSize),
		sessID:  sessID,
		writeFn: writeFn,
	}
}

// SetSkipHandler registers a callback for unrecovered sequence gaps. It is
// invoked without the buffer lock held, after the skip has been applied.
func (b *VideoReorderBuffer) SetSkipHandler(fn func(skipped int, fromSeq, toSeq uint16)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onSkip = fn
}

// SetPacing spaces consecutive packets released from a filled gap. 0 disables.
func (b *VideoReorderBuffer) SetPacing(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if d < 0 {
		d = 0
	}
	if d > maxReorderPacing {
		d = maxReorderPacing
	}
	b.pace = d
}

// Ordering: Push (RTP goroutine), timeoutFlush (timer goroutine) and Drain
// each hold emitMu from collecting their batch under mu until the batch is
// written. Taking emitMu only for the write let a later batch go out first
// (timer collects 105..110, RTP collects 111, RTP writes 111 first), and the
// AU normalizer then dropped the out-of-order access unit, often the recovery
// IDR. Lock order: emitMu, then mu. Skip callbacks run after emitMu is
// released because they send keyframe requests.

// writeLocked writes a collected batch. Caller must hold emitMu.
func (b *VideoReorderBuffer) writeLocked(writes []reorderWrite) {
	burst := false
	for _, w := range writes {
		if w.paced {
			burst = true
			break
		}
	}
	for i, w := range writes {
		if i > 0 && burst && b.pace > 0 {
			time.Sleep(b.pace)
		}
		if b.writeFn != nil {
			b.writeFn(w.data, w.isKeyframe, w.arrived)
			if b.OnRelease != nil && !w.entered.IsZero() {
				b.OnRelease(time.Since(w.entered))
			}
		}
	}
}

func (b *VideoReorderBuffer) notifySkips(skips []reorderSkip) {
	if b.onSkip == nil {
		return
	}
	for _, s := range skips {
		if s.count > 0 {
			b.onSkip(s.count, s.from, s.to)
		}
	}
}

// Serialize runs fn in the same order as the buffer's own writes. Video
// written past the buffer (a replayed IDR) must use it so it cannot
// interleave with a batch being released.
func (b *VideoReorderBuffer) Serialize(fn func()) {
	b.emitMu.Lock()
	defer b.emitMu.Unlock()
	fn()
}

// Push adds a packet to the reorder buffer. It may trigger immediate or
// deferred flushes depending on sequence position relative to nextSeq.
func (b *VideoReorderBuffer) Push(seq uint16, data []byte, isKeyframe bool) {
	b.PushAt(seq, data, isKeyframe, time.Time{})
}

func (b *VideoReorderBuffer) PushAt(seq uint16, data []byte, isKeyframe bool, arrived time.Time) {
	if b == nil {
		return
	}
	b.emitMu.Lock()
	writes, skips := b.pushCollect(seq, data, isKeyframe, arrived)
	b.writeLocked(writes)
	b.emitMu.Unlock()
	b.notifySkips(skips)
}

// pushCollect places a packet and returns what is now ready to write.
func (b *VideoReorderBuffer) pushCollect(seq uint16, data []byte, isKeyframe bool, arrived time.Time) (writes []reorderWrite, skips []reorderSkip) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, nil
	}

	// Copy data since the caller's buffer may be reused.
	pkt := make([]byte, len(data))
	copy(pkt, data)

	if !b.hasBase {
		// First packet: establish baseline and flush immediately.
		b.nextSeq = seq + 1
		b.hasBase = true
		b.Released++
		writes = append(writes, reorderWrite{entered: time.Now(), arrived: arrived, data: pkt, isKeyframe: isKeyframe})
		return writes, nil
	}

	offset := uint16(seq - b.nextSeq)

	switch {
	case offset == 0:
		// Exactly the next expected packet: flush immediately, then any that were waiting.
		writes = append(writes, reorderWrite{entered: time.Now(), arrived: arrived, data: pkt, isKeyframe: isKeyframe})
		b.Released++
		b.nextSeq++
		b.flushConsecutiveLocked(&writes)

	case offset < 0x8000 && offset < reorderWindowSize:
		// Ahead of nextSeq but within window: buffer it.
		if _, exists := b.packets[seq]; !exists {
			b.packets[seq] = &reorderEntry{entered: time.Now(), arrived: arrived, data: pkt, isKeyframe: isKeyframe}
			b.Buffered++
			b.resetTimerLocked()
		}

	case offset < 0x8000 && offset >= reorderWindowSize:
		// Too far ahead: force-flush the gap so the buffer stays bounded.
		newBase := seq - reorderWindowSize/2
		b.forceFlushToLocked(newBase, &writes, &skips)
		if _, exists := b.packets[seq]; !exists {
			b.packets[seq] = &reorderEntry{entered: time.Now(), arrived: arrived, data: pkt, isKeyframe: isKeyframe}
			b.Buffered++
		}
		b.flushConsecutiveLocked(&writes)
		if len(b.packets) > 0 {
			b.resetTimerLocked()
		}

	default:
		// Behind nextSeq (old/duplicate): drop, unless a run of consecutive
		// packets far behind shows the source sequence jumped backward.
		b.noteOldLocked(seq, pkt, isKeyframe, arrived, &writes)
		return writes, skips
	}
	b.resetOldRunLocked()
	return writes, skips
}

const (
	// reorderRebaseRun is how many consecutive in-order packets behind
	// nextSeq mean the sender restarted its sequence (same SSRC) rather than
	// late duplicates.
	reorderRebaseRun = 16
	// reorderRebaseMinBehind keeps late bursts out of the rebase: a NACK
	// retransmission or a delayed burst sits just behind recently released
	// numbers, a restart lands far away.
	reorderRebaseMinBehind = 1024
)

// noteOldLocked handles a packet behind nextSeq. Usually it is dropped. A
// run of reorderRebaseRun in-order packets at least reorderRebaseMinBehind
// behind means the sender restarted its numbering: pending packets from the
// old numbering are dropped and the whole run is released as the new
// baseline. The SIP loop normally catches a restart first (backward sequence
// with a far timestamp, sip_video_seq_restart) and resets the buffer; this is
// the fallback when the timestamp did not jump. Caller must hold mu.
func (b *VideoReorderBuffer) noteOldLocked(seq uint16, pkt []byte, isKeyframe bool, arrived time.Time, writes *[]reorderWrite) {
	if uint16(b.nextSeq-seq) < reorderRebaseMinBehind {
		b.resetOldRunLocked()
		b.DroppedOld++
		return
	}
	if len(b.oldRunPackets) == 0 || seq != b.oldLast+1 {
		b.DroppedOld += int64(len(b.oldRunPackets))
		b.oldRunPackets = b.oldRunPackets[:0]
	}
	b.oldLast = seq
	b.oldRunPackets = append(b.oldRunPackets, reorderWrite{entered: time.Now(), arrived: arrived, data: pkt, isKeyframe: isKeyframe})
	if len(b.oldRunPackets) < reorderRebaseRun {
		return
	}
	fmt.Printf("[%s] reorder: rebase after %d in-order packets behind nextSeq (old next=%d new next=%d pending_dropped=%d)\n",
		b.sessID, len(b.oldRunPackets), b.nextSeq, seq+1, len(b.packets))
	for pending := range b.packets {
		delete(b.packets, pending)
		b.DroppedOld++
	}
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	*writes = append(*writes, b.oldRunPackets...)
	b.Released += int64(len(b.oldRunPackets))
	b.oldRunPackets = nil
	b.nextSeq = seq + 1
	b.Rebases++
}

// resetOldRunLocked drops a pending run of old packets. Caller must hold mu.
func (b *VideoReorderBuffer) resetOldRunLocked() {
	if len(b.oldRunPackets) > 0 {
		b.DroppedOld += int64(len(b.oldRunPackets))
		b.oldRunPackets = b.oldRunPackets[:0]
	}
}

// flushConsecutiveLocked appends all consecutive buffered packets starting from nextSeq.
// Must be called with mu held.
func (b *VideoReorderBuffer) flushConsecutiveLocked(writes *[]reorderWrite) {
	for {
		entry, ok := b.packets[b.nextSeq]
		if !ok {
			break
		}
		delete(b.packets, b.nextSeq)
		*writes = append(*writes, reorderWrite{entered: entry.entered, arrived: entry.arrived, data: entry.data, isKeyframe: entry.isKeyframe, paced: true})
		b.Released++
		b.nextSeq++
	}
	// Cancel timer if buffer is now empty.
	if len(b.packets) == 0 && b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
}

// forceFlushToLocked advances nextSeq to target, flushing any buffered packets
// in between and counting gaps as timed-out.
func (b *VideoReorderBuffer) forceFlushToLocked(target uint16, writes *[]reorderWrite, skips *[]reorderSkip) {
	start := b.nextSeq
	skipped := 0
	for b.nextSeq != target {
		entry, ok := b.packets[b.nextSeq]
		if ok {
			delete(b.packets, b.nextSeq)
			*writes = append(*writes, reorderWrite{entered: entry.entered, arrived: entry.arrived, data: entry.data, isKeyframe: entry.isKeyframe, paced: true})
			b.Released++
		} else {
			skipped++
			b.TimedOut++
		}
		b.nextSeq++
	}
	if skipped > 0 {
		b.SkipEvents++
		*skips = append(*skips, reorderSkip{count: skipped, from: start, to: target - 1})
	}
}

// resetTimerLocked starts or resets the flush timeout timer.
// Must be called with mu held.
func (b *VideoReorderBuffer) resetTimerLocked() {
	if b.timer != nil {
		b.timer.Stop()
	}
	b.timer = time.AfterFunc(reorderTimeout, b.timeoutFlush)
}

// timeoutFlush is called when the reorder timer fires.
// It skips the gap to the lowest buffered packet and flushes consecutive from there.
func (b *VideoReorderBuffer) timeoutFlush() {
	b.emitMu.Lock()
	writes, skips := b.timeoutCollect()
	b.writeLocked(writes)
	b.emitMu.Unlock()
	b.notifySkips(skips)
}

func (b *VideoReorderBuffer) timeoutCollect() (writes []reorderWrite, skips []reorderSkip) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || len(b.packets) == 0 {
		return nil, nil
	}

	// Find the lowest buffered seq that is ahead of nextSeq.
	var lowestSeq uint16
	found := false
	for seq := range b.packets {
		offset := uint16(seq - b.nextSeq)
		if offset < 0x8000 { // ahead of nextSeq
			if !found || seqBeforeU16(seq, lowestSeq) {
				lowestSeq = seq
				found = true
			}
		}
	}

	if !found {
		// All buffered packets are behind nextSeq (stale); clear them.
		for seq := range b.packets {
			delete(b.packets, seq)
			b.DroppedOld++
		}
		return nil, nil
	}

	// Skip gap: advance to the lowest buffered packet.
	skipped := uint16(lowestSeq - b.nextSeq)
	if skipped > 0 {
		fmt.Printf("[%s] reorder: timeout-skip gap=%d (seq %d..%d)\n",
			b.sessID, skipped, b.nextSeq, lowestSeq-1)
		skips = append(skips, reorderSkip{count: int(skipped), from: b.nextSeq, to: lowestSeq - 1})
		b.SkipEvents++
	}
	b.nextSeq = lowestSeq
	b.TimedOut += int64(skipped)

	// Flush consecutive from lowestSeq.
	b.flushConsecutiveLocked(&writes)

	// If still have buffered packets, restart timer.
	if len(b.packets) > 0 {
		b.resetTimerLocked()
	}
	return writes, skips
}

// GetStats returns current reorder buffer statistics.
func (b *VideoReorderBuffer) GetStats() (buffered, released, droppedOld, timedOut int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffered, b.Released, b.DroppedOld, b.TimedOut
}

// SkipEventCount returns unrecovered gap events after reordering.
func (b *VideoReorderBuffer) SkipEventCount() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.SkipEvents
}

// Pending returns the number of packets currently buffered (waiting for flush).
func (b *VideoReorderBuffer) Pending() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.packets)
}

// Reset drops packets pending from the previous SIP media generation and lets
// the next packet establish a fresh source sequence baseline.
func (b *VideoReorderBuffer) Reset() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	for seq := range b.packets {
		delete(b.packets, seq)
	}
	b.hasBase = false
	b.oldRunPackets = nil
}

// Drain flushes all remaining buffered packets and stops the timer.
// Called on session teardown.
func (b *VideoReorderBuffer) Drain() {
	if b == nil {
		return
	}
	var writes []reorderWrite

	b.emitMu.Lock()
	defer b.emitMu.Unlock()
	b.mu.Lock()
	b.closed = true
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}

	// Collect remaining packets in order, skipping gaps. Teardown does not
	// pace or emit skip callbacks — the session is going away.
	for len(b.packets) > 0 {
		entry, ok := b.packets[b.nextSeq]
		if ok {
			delete(b.packets, b.nextSeq)
			writes = append(writes, reorderWrite{entered: entry.entered, arrived: entry.arrived, data: entry.data, isKeyframe: entry.isKeyframe})
			b.Released++
		}
		b.nextSeq++

		// Safety: check if we've advanced past all remaining packets.
		if !ok && len(b.packets) > 0 {
			anyAhead := false
			for seq := range b.packets {
				offset := uint16(seq - b.nextSeq)
				if offset < 0x8000 {
					anyAhead = true
					break
				}
			}
			if !anyAhead {
				// Remaining are all stale; discard.
				for seq := range b.packets {
					delete(b.packets, seq)
					b.DroppedOld++
				}
				break
			}
		}
	}
	b.mu.Unlock()
	b.writeLocked(writes)
}

// seqBeforeU16 returns true if a comes before b in 16-bit sequence space.
func seqBeforeU16(a, b uint16) bool {
	d := uint16(b - a)
	return d != 0 && d < 0x8000
}
