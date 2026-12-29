//go:build !linux || android

package session

import "github.com/pion/webrtc/v4"

// Use Pion's native network discovery on other operating systems.
func configureICENet(*webrtc.SettingEngine) {}
