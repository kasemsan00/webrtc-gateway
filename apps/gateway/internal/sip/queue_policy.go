package sip

import (
	"errors"
	"regexp"
)

type QueueNumber struct {
	Number string `json:"number"`
	Mode   string `json:"mode"`
}

// Immutable after publication. No locks, allocations or database queries in the media path.
type QueuePolicy struct {
	revision int64
	rules    map[string]queueHandoffOptions
}

var queueDigits = regexp.MustCompile("^[0-9]{1,32}$")

func NewQueuePolicy(revision int64, rows []QueueNumber) (*QueuePolicy, error) {
	if revision < 1 || rows == nil || len(rows) > 256 {
		return nil, errors.New("invalid queue list or revision")
	}
	p := &QueuePolicy{revision: revision, rules: make(map[string]queueHandoffOptions, len(rows))}
	for _, row := range rows {
		if !queueDigits.MatchString(row.Number) || (row.Mode != "continuous" && row.Mode != "single") {
			return nil, errors.New("invalid queue number or mode")
		}
		if _, ok := p.rules[row.Number]; ok {
			return nil, errors.New("duplicate queue number")
		}
		p.rules[row.Number] = queueHandoffOptions{paceAudio: true, continuous: row.Mode == "continuous", stretchVideo: row.Mode == "single"}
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
