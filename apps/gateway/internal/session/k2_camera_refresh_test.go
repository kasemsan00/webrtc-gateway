package session

import (
	"testing"
	"time"

	"github.com/pion/rtcp"
)

func TestK2CameraRefreshAfterScreenSSRCChange(t *testing.T) {
	for _, tc := range []string{"paired", "bidirectional", "legacy-rx", "legacy-tx", "no-gate", "no-screen", "wrong-direction", "tx-not-shared", "primary", "sfu", "ended", "ambiguous", "other-caller", "unknown-peer"} {
		t.Run(tc, func(t *testing.T) {
			newLeg := func(id, dir, media string) *Session {
				s := &Session{ID: id, State: StateActive, auxVideo: &AuxVideo{sipDirection: media}}
				s.SetCallInfo(dir, "sip:caller@example.org", "sip:dest@example.org", id)
				return s
			}
			rx := newLeg("rx", "inbound", "recvonly")
			tx := newLeg("tx", "outbound", "sendonly")
			rx.SwitchVideoGateActive = true
			tx.LastUplinkKeyframe = time.Now()
			tx.VideoSSRC = 13579
			if tc != "legacy-rx" {
				rx.EnableK2VideoRecovery()
			}
			if tc != "legacy-tx" {
				tx.EnableK2VideoRecovery()
			}
			legs := []*Session{rx, tx}
			want := 0
			switch tc {
			case "paired":
				want = 1
			case "bidirectional":
				rx.auxVideo.SetSIPDirection("sendrecv")
				tx.auxVideo.SetSIPDirection("sendrecv")
				want = 1
			case "no-gate":
				rx.SwitchVideoGateActive = false
			case "no-screen":
				rx.auxVideo = nil
			case "wrong-direction":
				rx.auxVideo.SetSIPDirection("sendonly")
			case "tx-not-shared":
				tx.auxVideo.SetSIPDirection("recvonly")
			case "primary":
				rx.auxVideo.SetPrimaryVideo(true)
			case "sfu":
				tx.SetSFUMode(true)
			case "ended":
				rx.State = StateEnded
			case "ambiguous":
				legs = append(legs, newLeg("third", "outbound", "sendonly"))
			case "other-caller":
				tx.SetCallInfo("outbound", "sip:other@example.org", "", "tx")
			case "unknown-peer":
				legs = legs[:1]
			}
			sent := 0
			tx.SetWriteWebRTCRTCPForTest(func(packets []rtcp.Packet) error {
				for _, packet := range packets {
					pli, ok := packet.(*rtcp.PictureLossIndication)
					if !ok || pli.MediaSSRC != tx.VideoSSRC {
						t.Fatalf("expected a camera PLI, got %v", packet)
					}
					sent++
				}
				return nil
			})
			for i := 0; i < 2; i++ {
				rx.RequestK2CameraRefresh(func() []*Session {
					if tc == "legacy-rx" || tc == "no-screen" || tc == "no-gate" {
						t.Fatal("unexpected session lookup")
					}
					return legs
				})
			}
			if sent != want {
				t.Fatalf("camera PLIs = %d, want %d", sent, want)
			}
		})
	}
}
