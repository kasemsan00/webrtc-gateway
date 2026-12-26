package api

import "testing"

func TestInventorySharing(t *testing.T) {
	v := inventory{1, []mediaNodeRange{{"PBX", "::ffff:192.0.2.1", "pbx", 10000, 19999}, {"Relay", "192.0.2.1", "relay", 20000, 29999}}}
	if !v.validate() {
		t.Fatal("adjacent ranges")
	}
	v.Entries[1].Start = 19999
	if v.validate() {
		t.Fatal("overlap")
	}
	v.Entries[1].IP = "bad"
	if v.validate() {
		t.Fatal("invalid address")
	}
}
