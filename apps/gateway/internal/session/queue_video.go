package session

import (
	"sync/atomic"
	"time"
)

// QueueVideoSnapshot travels in the existing RTP path sample. The first new
// source packet, complete IDR at the gate and last successful track write are
// separate events. No duration here measures rendering at the browser.
type QueueVideoSnapshot struct {
	FirstSync        *FirstPictureSync   `json:"firstPictureSync,omitempty"`
	Handoff          *HandoffObservation `json:"handoff,omitempty"`
	Playout          *PlayoutSnapshot    `json:"playout,omitempty"`
	State            string              `json:"state"`
	Evidence         string              `json:"evidence,omitempty"`
	SourceChange     string              `json:"sourceChange,omitempty"`
	PeerView         bool                `json:"peerView,omitempty"`
	ClockChecked     bool                `json:"clockChecked,omitempty"`
	InputHz          uint32              `json:"correctedHz,omitempty"`
	Early            uint32              `json:"earlyMs,omitempty"`
	Late             uint32              `json:"lateMs,omitempty"`
	First            int64               `json:"firstMs"`
	Answer           int64               `json:"answerMs,omitempty"`
	Agent            int64               `json:"agentMs,omitempty"`
	Ready            int64               `json:"idrReadyMs,omitempty"`
	Delivered        int64               `json:"deliveredMs,omitempty"`
	LastPrompt       int64               `json:"lastPromptMs,omitempty"`
	LastPromptRTP    int64               `json:"lastPromptRtpMs,omitempty"`
	Waiting          uint64              `json:"waitingBytes"`
	Live             uint64              `json:"agentBytes"`
	PromptFrames     uint32              `json:"promptFrames,omitempty"`
	AudioPaced       uint32              `json:"audioPaced,omitempty"`
	Rejected         uint32              `json:"rejectedAUs,omitempty"`
	CameraRequests   uint32              `json:"cameraRequests,omitempty"`
	IncompleteIDR    uint32              `json:"incompleteIDR,omitempty"`
	AssemblyPeak     uint32              `json:"cameraAssemblyMs,omitempty"`
	AssemblyTimeouts uint32              `json:"cameraTimeouts,omitempty"`
	AgentAudio       *AgentStartSnapshot `json:"agentAudio,omitempty"`
	WireGap          *PromptGap          `json:"wireGap,omitempty"`
	AudioTiming      *QueueAudioSnapshot `json:"audioTiming,omitempty"`
	PromptPackets    uint32              `json:"promptPackets,omitempty"`
	PromptMarkers    uint32              `json:"promptMarkers,omitempty"`
	PromptLongestGap uint32              `json:"promptLongestGapMs,omitempty"`
	CameraDuplicates uint32              `json:"cameraDuplicates,omitempty"`
	CameraReordered  uint32              `json:"cameraReordered,omitempty"`
	FirstRequest     int64               `json:"firstRequestMs,omitempty"`
	FirstCameraIDR   int64               `json:"firstCameraIdrMs,omitempty"`
	NextCameraIDR    int64               `json:"nextCameraIdrMs,omitempty"`
	DeferredRequests uint32              `json:"deferredRequests,omitempty"`
	RestoredSets     bool                `json:"restoredCameraSets,omitempty"`
}

const (
	flowUnclassified uint32 = iota
	flowDirect
	flowManual
	flowBurst
	flowClock
	flowPaired
	flowSignalled
	flowQueued
	flowOffered
	flowStreamReset
)

var flowEvidence = [...]string{"", "direct-peer", "manual", "clip-burst", "clip-clock", "answered-peer", "switch-signal", "sip-182", "agent-offer", "prompt-reset"}

// A single atomic pointer is published at call setup. The inbound leg can
// observe the caller timeline, but it never feeds packets into it.
type queueTrace struct {
	rhythm                                             [2]cameraPulse
	directAccepted                                     atomic.Int64
	cue                                                atomic.Pointer[firstPictureCue]
	opus                                               atomic.Pointer[bridgeOpus]
	liveOpus                                           atomic.Bool
	leg                                                *legTiming
	matched                                            atomic.Pointer[legTiming]
	wire                                               promptWire
	paceAgent                                          atomic.Bool
	startAudio                                         atomic.Pointer[AgentAudioStart]
	peerView                                           *queueTrace
	monitor, camera                                    bool
	evidence                                           atomic.Uint32
	directStream                                       atomic.Bool
	fileCadence                                        atomic.Bool
	ringing                                            atomic.Bool
	lastPromptRTP                                      atomic.Int64
	clockChecked                                       atomic.Bool
	inputHz, early, late                               atomic.Uint32
	first, answer, agent, ready, delivered, lastPrompt atomic.Int64
	waiting, live                                      atomic.Uint64
	frames, audio, rejected, requests                  atomic.Uint32
	dropped                                            atomic.Uint32
	assemblyPeak, assemblyTimeouts                     atomic.Uint32
	assemblingUntil                                    atomic.Int64
	audioTiming                                        atomic.Pointer[QueueAudioTiming]
	promptPackets, promptMarkers, promptLongestGap     atomic.Uint32
	duplicates, reordered, deferred                    atomic.Uint32
	firstRequest, firstCameraIDR, nextCameraIDR        atomic.Int64
	change                                             atomic.Pointer[string]
	wake                                               atomic.Pointer[chan struct{}]
	cameraMatch                                        atomic.Pointer[queueCameraMatch]
	idrProof                                           atomic.Pointer[queueIDRProof]
	restoredSets                                       atomic.Bool
	retireDirectIDR                                    atomic.Bool
	audioBridge                                        atomic.Bool
	signal                                             atomic.Bool
}

func (s *Session) WatchCallFlow(automatic, monitor, camera bool) {
	q := &queueTrace{monitor: monitor, camera: camera}
	if monitor {
		q.leg = &legTiming{}
	}
	if !automatic {
		q.evidence.Store(flowManual)
	}
	s.queueVideo.Store(q)
}

func (s *Session) flow() *queueTrace {
	q := s.queueVideo.Load()
	if q == nil || q.peerView != nil {
		return nil
	}
	return q
}

// NoteFlowPacket is called by the single validated RTP consumer after
// source detection, including packets arriving through the RTCP rescue port.
func (s *Session) NoteFlowPacket(n int, at time.Time) {
	s.NoteFlowVideo(n, at, false)
}

func (s *Session) NoteFlowVideo(n int, at time.Time, marker bool) {
	q := s.flow()
	if q == nil {
		return
	}
	ms := at.UnixMilli()
	first := q.first.Load()
	if first == 0 {
		q.first.CompareAndSwap(0, ms)
	}
	if q.agent.Load() != 0 {
		if q.monitor {
			q.live.Add(uint64(n))
		}
		return
	}
	if !q.directStream.Load() && first > 0 && ms-first >= 300 {
		q.directStream.Store(true)
	}
	if q.monitor && q.evidence.Load() != flowDirect {
		prev := q.lastPromptRTP.Load()
		if ms > prev {
			q.lastPromptRTP.Store(ms)
		}
		q.promptPackets.Add(1)
		if marker {
			q.promptMarkers.Add(1)
		}
		if prev > 0 && ms-prev > int64(q.promptLongestGap.Load()) {
			q.promptLongestGap.Store(uint32(ms - prev))
		}
		q.waiting.Add(uint64(n))
	}
}

func (s *Session) queueSnapshot() *QueueVideoSnapshot { return s.queueSnapshotAt(time.Now()) }
func (s *Session) queueSnapshotAt(now time.Time) *QueueVideoSnapshot {
	q := s.queueVideo.Load()
	if q == nil {
		return nil
	}
	peer := q.peerView != nil
	if peer {
		q = q.peerView
	}
	if !q.monitor {
		return nil
	}
	e := q.evidence.Load()
	v := &QueueVideoSnapshot{State: "unknown", Evidence: flowEvidence[e], PeerView: peer, First: q.first.Load(), Playout: q.playout()}
	if e < flowManual {
		if e == flowDirect || q.directStream.Load() {
			v.State = "direct"
			v.DeferredRequests = q.deferred.Load()
		}
		return v
	}
	v.ClockChecked, v.InputHz, v.Early, v.Late = q.clockChecked.Load(), q.inputHz.Load(), q.early.Load(), q.late.Load()
	v.Answer, v.Agent, v.Ready, v.Delivered = q.answer.Load(), q.agent.Load(), q.ready.Load(), q.delivered.Load()
	v.LastPrompt, v.PromptFrames, v.AudioPaced = q.lastPrompt.Load(), q.frames.Load(), q.audio.Load()
	v.LastPromptRTP = q.lastPromptRTP.Load()
	v.WireGap = s.promptGap(q, v, now)
	if a := q.startAudio.Load(); a != nil {
		v.AgentAudio = a.sample.Load()
	}
	v.CameraRequests, v.Rejected = q.requests.Load(), q.rejected.Load()
	v.IncompleteIDR = q.dropped.Load()
	v.AssemblyPeak, v.AssemblyTimeouts = q.assemblyPeak.Load(), q.assemblyTimeouts.Load()
	v.AudioTiming = q.audioTiming.Load().snapshot()
	v.PromptPackets, v.PromptMarkers, v.PromptLongestGap = q.promptPackets.Load(), q.promptMarkers.Load(), q.promptLongestGap.Load()
	v.CameraDuplicates, v.CameraReordered = q.duplicates.Load(), q.reordered.Load()
	v.FirstRequest, v.FirstCameraIDR, v.NextCameraIDR = q.firstRequest.Load(), q.firstCameraIDR.Load(), q.nextCameraIDR.Load()
	v.RestoredSets = q.restoredSets.Load()
	if c := q.cue.Load(); c != nil {
		v.FirstSync = c.result.Load()
	}
	v.DeferredRequests = q.deferred.Load()
	if !peer {
		v.Waiting, v.Live = q.waiting.Load(), q.live.Load()
	}
	if reason := q.change.Load(); reason != nil {
		v.SourceChange = *reason
	}
	switch {
	case v.Delivered != 0:
		v.State = "agent-live"
	case v.Answer != 0 || v.Agent != 0 || q.signal.Load():
		v.State = "switching"
	case v.First != 0:
		v.State = "waiting-video"
	}
	v.Handoff = handoffObservation(v)
	return v
}

// DetectQueuePrompt is evidence of a prompt, never an instruction to route
// the call. A known direct peer cannot be reclassified by jitter or an IDR.
func (s *Session) DetectQueuePrompt(clock bool) bool {
	q := s.flow()
	if q == nil || q.answer.Load() != 0 || q.agent.Load() != 0 {
		return false
	}
	code := flowBurst
	if clock {
		code = flowClock
	}
	q.evidence.CompareAndSwap(flowUnclassified, code)
	if q.evidence.Load() < flowManual {
		return false
	}
	q.fileCadence.Store(true)
	return true
}
func (s *Session) QueueWaiting() bool {
	q := s.flow()
	return q != nil && q.evidence.Load() >= flowManual && q.agent.Load() == 0 && !q.signal.Load()
}
func (s *Session) QueueDirectPeer() bool {
	q := s.flow()
	return q != nil && q.evidence.Load() == flowDirect
}

// Early playout reserve requires independent video/queue evidence. An
// unpaired call with regular media never qualifies by its number or PT.
func (s *Session) QueueFileEvidence() bool {
	q := s.flow()
	if q == nil || q.answer.Load() != 0 || q.agent.Load() != 0 || q.signal.Load() {
		return false
	}
	return q.fileCadence.Load() && q.evidence.Load() >= flowManual
}

func (s *Session) QueueAudioProbeAllowed() bool {
	q := s.flow()
	return q != nil && !q.directStream.Load() && q.evidence.Load() != flowDirect &&
		q.answer.Load() == 0 && q.agent.Load() == 0 && !q.signal.Load()
}
func (s *Session) QueueAnswered() bool {
	q := s.flow()
	return q != nil && q.answer.Load() != 0
}
func (s *Session) QueueSignal() {
	if q := s.flow(); q != nil {
		q.evidence.Store(flowSignalled)
		q.signal.Store(true)
	}
}
func (s *Session) NoteSIPQueued() {
	if q := s.flow(); q != nil {
		q.evidence.CompareAndSwap(flowUnclassified, flowQueued)
	}
}
func (s *Session) NotePromptReset() {
	if q := s.flow(); q != nil {
		q.evidence.CompareAndSwap(flowUnclassified, flowStreamReset)
	}
}
func (s *Session) QueuePeerRinging() bool {
	q := s.flow()
	return q != nil && q.ringing.Load() && q.answer.Load() == 0 && !q.signal.Load()
}
func (s *Session) QueueSignalled() bool {
	q := s.flow()
	return q != nil && q.signal.Load() && q.agent.Load() == 0
}
func (s *Session) QueueSourceChanged() bool {
	q := s.flow()
	return q != nil && (q.agent.Load() != 0 || q.signal.Load())
}

// Only a source change accepted by the media path splits ingress counters.
// A P-frame or even a reserved IDR never sets Agent Live by itself.
func (s *Session) NoteQueueSource(reason string, at time.Time) {
	q := s.flow()
	if q == nil || q.evidence.Load() < flowManual || s.QueuePeerRinging() || !q.agent.CompareAndSwap(0, at.UnixMilli()) {
		return
	}
	// Reset the session cache as well as the RTP reader's AU cache. A
	// single fresh PPS must never re-seed a prompt SPS (or vice versa).
	if q.camera && q.answer.Load() != 0 && at.UnixMilli() >= q.answer.Load() {
		s.mu.Lock()
		if s.VideoAUNormalizeEnabled && (s.SIPVideoCodec == "" || s.SIPVideoCodec == VideoCodecH264) {
			s.clearSIPVideoParameterSetsLocked()
			// Initial SDP belongs to the previous source. Keep late SDP
			// fallback disabled until the next explicit media reset.
			s.sipSPSPPSFromRTP = true
		}
		s.mu.Unlock()
	}
	q.change.Store(&reason)
	q.cameraCue(cueVideo)
	q.wakeCamera()
}

func (q *queueTrace) wakeCamera() {
	if wake := q.wake.Load(); wake != nil {
		select {
		case *wake <- struct{}{}:
		default:
		}
	}
}

func (s *Session) NoteFlowFrame(at time.Time) {
	q := s.flow()
	if q != nil && q.monitor && q.agent.Load() == 0 && q.evidence.Load() != flowDirect {
		q.lastPrompt.Store(at.UnixMilli())
		q.frames.Add(1)
	}
}
func (s *Session) NoteFlowAudio() {
	if q := s.flow(); q != nil && q.monitor {
		q.audio.Add(1)
	}
}
func (s *Session) NoteFlowGate(accepted bool, at time.Time) {
	q := s.flow()
	if q == nil || q.agent.Load() == 0 || q.delivered.Load() != 0 {
		return
	}
	if accepted {
		q.ready.CompareAndSwap(0, at.UnixMilli())
	} else {
		q.rejected.Add(1)
	}
}
func (s *Session) NoteFlowDelivery(at time.Time) {
	if q := s.flow(); q != nil && q.ready.Load() != 0 {
		if q.delivered.CompareAndSwap(0, at.UnixMilli()) {
			q.idrProof.Store(nil)
		}
	}
}
func (s *Session) NoteQueueClock(hz uint32, early, late int) {
	if q := s.flow(); q != nil && q.monitor && q.agent.Load() == 0 {
		q.inputHz.Store(hz)
		q.early.Store(uint32(early))
		q.late.Store(uint32(late))
		q.clockChecked.Store(true)
	}
}
