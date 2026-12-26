package api

import "testing"

func TestScreenRecoveryRequiresCurrentPrivateRegistration(t *testing.T) {
	for _, desktop := range []bool{false, true} {
		c := &WSClient{agentOnly: desktop, agentDeviceOnly: !desktop, trunkResolved: true, resolvedTrunkID: 7, multiVideo: true}
		if c.screenRecoveryLocked() {
			t.Fatal("legacy client")
		}
		c.screenRecoveryV1 = true
		if !c.screenRecoveryLocked() {
			t.Fatal("negotiated client")
		}
		c.multiVideo = false
		if c.screenRecoveryLocked() {
			t.Fatal("single video")
		}
		c.multiVideo = true
		c.trunkResolved = false
		if c.screenRecoveryLocked() {
			t.Fatal("expired registration")
		}
		c.trunkResolved = true
		c.publicOnly = true
		if c.screenRecoveryLocked() {
			t.Fatal("public client")
		}
	}
}
