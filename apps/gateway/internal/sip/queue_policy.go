package sip

import (
	"errors"
	"regexp"
)

type QueueNumber struct {
	Number string `json:"number"`
	Mode   string `json:"mode"`
}

// QueueControls is copied once per outbound call. Automatic never consults
// the saved number list. Direct protection and decoder safety are mandatory.
type QueueControls struct {
	Detection     string `json:"detection"`
	VideoTiming   bool   `json:"videoTiming"`
	AdaptiveAudio bool   `json:"adaptiveAudio"`
	AgentKeyframe bool   `json:"agentKeyframe"`
	Monitor       bool   `json:"monitor"`
}

// Immutable after publication. No locks, allocations or database queries in the media path.
type QueuePolicy struct {
	revision int64
	controls QueueControls
	rules    map[string]queueHandoffOptions
}

var queueDigits = regexp.MustCompile("^[0-9]{1,32}$")

func NewQueuePolicy(revision int64, rows []QueueNumber) (*QueuePolicy, error) {
	return NewQueuePolicyWithControls(revision, rows, QueueControls{Detection: "manual", VideoTiming: true, AdaptiveAudio: true, Monitor: true, AgentKeyframe: true})
}

func NewQueuePolicyWithControls(revision int64, rows []QueueNumber, controls QueueControls) (*QueuePolicy, error) {
	if revision < 1 || rows == nil || len(rows) > 256 {
		return nil, errors.New("invalid queue list or revision")
	}
	switch controls.Detection {
	case "automatic", "manual", "disabled":
	default:
		return nil, errors.New("invalid queue detection mode")
	}
	p := &QueuePolicy{revision: revision, controls: controls, rules: make(map[string]queueHandoffOptions, len(rows))}
	for _, row := range rows {
		if !queueDigits.MatchString(row.Number) || (row.Mode != "continuous" && row.Mode != "single") {
			return nil, errors.New("invalid queue number or mode")
		}
		if _, ok := p.rules[row.Number]; ok {
			return nil, errors.New("duplicate queue number")
		}
		p.rules[row.Number] = queueHandoffOptions{paceAudio: controls.AdaptiveAudio, continuous: row.Mode == "continuous", stretchVideo: row.Mode == "single",
			noTiming: !controls.VideoTiming, noKeyframe: !controls.AgentKeyframe, noMonitor: !controls.Monitor}
	}
	return p, nil
}

func (s *Server) QueueRevision() int64 {
	if p := s.queueNumbers.Load(); p != nil {
		return p.revision
	}
	return 0
}

func (s *Server) PublishQueuePolicy(p *QueuePolicy) {
	for {
		old := s.queueNumbers.Load()
		if old != nil && old.revision >= p.revision {
			return
		}
		if s.queueNumbers.CompareAndSwap(old, p) {
			return
		}
	}
}
