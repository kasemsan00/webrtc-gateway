// Package callstats builds consistent periodic and terminal diagnostics.
package callstats

import (
	"time"
	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

type Recorder interface{ RecordStats(*logstore.StatsRecord) }

// Record uses the existing bounded async queue. A terminal observation is only
// emitted for a SIP endpoint not covered by the last scheduled observation.
func Record(store Recorder, s *session.Session, now time.Time, step time.Duration, final bool) {
	v := s.Observability()
	// A rejected INVITE can remain in the manager until its owner disconnects.
	// Do not enqueue blank 5s samples after the terminal snapshot.
	if v.Ended && !final {
		return
	}
	var path *session.PathSnapshot
	if final {
		path = s.FinalPath(now)
		if path == nil {
			return
		}
	} else {
		path = s.SamplePath(now, step)
	}
	data := map[string]any{
		"pulse":               s.MediaPulse(now, !final),
		"videoQuality":        s.VideoQualityCounters(),
		"mediaForwardReady":   v.MediaForwardOK,
		"videoRecoveryActive": v.VideoRecoveryOn,
	}
	if v.LastSipRequestMS > 0 {
		data["sipRequestMs"] = v.LastSipRequestMS
	}
	if path != nil {
		data["rtpPath"] = path
	}
	if final {
		data["terminalPath"] = true
	}
	store.RecordStats(&logstore.StatsRecord{
		Timestamp: now.UTC(), SessionID: v.SessionID, PLISent: v.PLISent, PLIResponse: v.PLIResponse,
		AudioRTCPRR: v.AudioRTCPRR, AudioRTCPSR: v.AudioRTCPSR, VideoRTCPRR: v.VideoRTCPRR, VideoRTCPSR: v.VideoRTCPSR,
		LastPLISentAt: v.LastPLISentAt, LastKeyframeAt: v.LastKeyframeAt, Data: data,
	})
}
