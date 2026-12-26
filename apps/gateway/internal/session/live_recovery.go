package session

// Recovery is only built for existing SSE subscribers. Read the same counters
// as VideoQualityCounters without cloning histograms, feedback or client data.
type Recovery struct {
	RequestMS  int64    `json:"requestMs,omitempty"`
	KeyframeMS int64    `json:"keyframeMs,omitempty"`
	Gaps       uint64   `json:"gaps"`
	ClientAt   int64    `json:"clientAt,omitempty"`
	Freezes    *float64 `json:"freezes,omitempty"`
	FrozenMS   *float64 `json:"frozenMs,omitempty"`
}

func (s *Session) LiveRecovery(v ObservabilitySnapshot) Recovery {
	r := Recovery{RequestMS: v.LastSipRequestMS, Gaps: s.liveMedia.inGaps.count.Load()}
	if v.LastKeyframeAt != nil {
		r.KeyframeMS = v.LastKeyframeAt.UnixMilli()
	}
	s.insights.mu.Lock()
	if c := s.insights.client; c != nil {
		r.ClientAt = c.At
		r.Freezes = c.Video.Freezes
		r.FrozenMS = c.Video.FrozenMs
	}
	s.insights.mu.Unlock()
	return r
}
