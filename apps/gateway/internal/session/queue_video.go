package session

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"time"
)

// QueueVideoSnapshot splits caller-side video by the observed source switch.
// It travels in the existing RTP path sample; there is no per-frame log.
type QueueVideoSnapshot struct {
	ClockChecked bool   `json:"clockChecked,omitempty"`
	InputHz      uint32 `json:"correctedHz,omitempty"`
	Early        uint32 `json:"earlyMs,omitempty"`
	Late         uint32 `json:"lateMs,omitempty"`
	First        int64  `json:"firstMs"`
	Agent        int64  `json:"agentMs,omitempty"`
	Waiting      uint64 `json:"waitingBytes"`
	Live         uint64 `json:"agentBytes"`
}
type queueTrace struct {
	clockChecked         atomic.Bool
	inputHz, early, late atomic.Uint32
	first, agent         atomic.Int64
	waiting, live        atomic.Uint64
	// The RTP reader and the dedicated RTCP port rescue path can race.
	// Bypass this lock once the agent is live.
	mu            sync.Mutex
	source, stamp uint32
}

func (q *queueTrace) packet(b []byte, at time.Time) {
	if q.agent.Load() != 0 {
		q.live.Add(uint64(len(b)))
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.agent.Load() != 0 {
		q.live.Add(uint64(len(b)))
		return
	}
	ts := binary.BigEndian.Uint32(b[4:])
	ssrc := binary.BigEndian.Uint32(b[8:])
	first := q.first.Load()
	if first == 0 {
		q.source = ssrc
		q.first.Store(at.UnixMilli())
	} else if at.UnixMilli()-first >= 650 && (ssrc != q.source || int32(ts-q.stamp) > 270000 || int32(ts-q.stamp) < -270000) {
		q.agent.Store(at.UnixMilli())
		q.live.Add(uint64(len(b)))
		return
	}
	q.stamp = ts
	q.waiting.Add(uint64(len(b)))
}
func (s *Session) queueSnapshot() *QueueVideoSnapshot {
	q := s.queueVideo.Load()
	if q == nil || q.first.Load() == 0 {
		return nil
	}
	return &QueueVideoSnapshot{ClockChecked: q.clockChecked.Load(), InputHz: q.inputHz.Load(), Early: q.early.Load(), Late: q.late.Load(), First: q.first.Load(), Agent: q.agent.Load(), Waiting: q.waiting.Load(), Live: q.live.Load()}
}

// Values describe the observed first H.264 prompt, not the scheduler
// frequency of the remote PBX. Only the video queue updates these maxima.
func (s *Session) NoteQueueClock(hz uint32, early, late int) {
	if q := s.queueVideo.Load(); q != nil && q.agent.Load() == 0 {
		q.inputHz.Store(hz)
		q.early.Store(uint32(early))
		q.late.Store(uint32(late))
		q.clockChecked.Store(true)
	}
}
func (s *Session) QueueAgentLive() bool {
	q := s.queueVideo.Load()
	return q != nil && q.agent.Load() != 0
}

// ObserveQueueVideo counts RTP locally without contacting the PBX.
func (s *Session) ObserveQueueVideo() {
	if s.queueVideo.Load() == nil {
		s.queueVideo.Store(&queueTrace{})
	}
}
