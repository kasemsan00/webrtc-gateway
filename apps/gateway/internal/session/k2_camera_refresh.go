package session

import "fmt"

// RequestK2CameraRefresh runs only when a new camera SSRC has just armed
// the IDR gate. Adding a second video stream can change Asterisk's camera
// SSRC. An IDR from before that switch cannot open the new gate, even if
// it was sent a few milliseconds ago. Ask the browser on the other leg
// for one camera PLI, subject to the ordinary WebRTC feedback throttle.
func (s *Session) RequestK2CameraRefresh(list func() []*Session) {
	if list == nil || !s.k2ScreenLeg() || !s.IsSwitchVideoGateActive() {
		return
	}
	rx := s.AuxVideo()
	if !rx.HasDownlink() || rx.IsPrimaryVideo() {
		return
	}
	peer := FindBridgedGatewayPeer(list(), s)
	if !peer.k2ScreenLeg() {
		return
	}
	tx := peer.AuxVideo()
	if !tx.HasUplink() || tx.IsPrimaryVideo() {
		return
	}
	fmt.Printf("[%s] k2_camera_refresh_requested peer=%s reason=screen-ssrc-change\n", s.ID, peer.ID)
	peer.SendPLItoWebRTC()
}

func (s *Session) k2ScreenLeg() bool {
	return s != nil && s.k2VideoRecovery.Load() && s.GetState() == StateActive && !s.IsSFUMode()
}
