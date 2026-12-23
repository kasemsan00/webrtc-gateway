package session

import "time"

// A cached IDR followed immediately by live video can advance the RTP
// clock by seconds in a few milliseconds. Do not schedule those frames
// seconds into the future. Preserve legitimate pauses on static slides.
func mobileClockJump(enabled func() bool, ticks uint32, elapsed time.Duration) bool {
	const tolerance = 500 * time.Millisecond
	return ticks > 45000 && enabled != nil && enabled() &&
		time.Duration(ticks)*time.Second/90000 > elapsed+tolerance
}
