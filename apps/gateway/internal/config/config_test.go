package config

import "testing"

func TestNormalizeSwitchVideoTransitionMode(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "preserve", value: "preserve", want: SIPSwitchVideoTransitionPreserve},
		{name: "blackout", value: "blackout", want: SIPSwitchVideoTransitionBlackout},
		{name: "trim and lower", value: " Preserve ", want: SIPSwitchVideoTransitionPreserve},
		{name: "invalid falls back", value: "disabled", want: SIPSwitchVideoTransitionBlackout},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeSwitchVideoTransitionMode(tt.value); got != tt.want {
				t.Fatalf("normalizeSwitchVideoTransitionMode(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestTrunkPNAppIDConfigDefault(t *testing.T) {
	t.Setenv("PUSH_TRUNK_PN_APP_ID", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.API.TrunkPNAppID != DefaultTrunkPNAppID {
		t.Fatalf("expected default trunk PN app ID %q, got %q", DefaultTrunkPNAppID, cfg.API.TrunkPNAppID)
	}
}

func TestTrunkPNAppIDConfigCanBeCustomizedAndTrimmed(t *testing.T) {
	t.Setenv("PUSH_TRUNK_PN_APP_ID", " th.or.ttrs.video.staging ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.API.TrunkPNAppID != "th.or.ttrs.video.staging" {
		t.Fatalf("expected custom trunk PN app ID to be trimmed, got %q", cfg.API.TrunkPNAppID)
	}
}

func TestSIPKeyframeRequestConfigDefaults(t *testing.T) {
	t.Setenv("SIP_KEYFRAME_REQUEST_MODE", "")
	t.Setenv("SIP_RTCP_FB_MIN_INTERVAL_MS", "")
	t.Setenv("SIP_RTCP_FB_GUARD_MS", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.KeyframeRequestMode != SIPKeyframeRequestModeInfo {
		t.Fatalf("mode = %q, want %q", cfg.SIP.KeyframeRequestMode, SIPKeyframeRequestModeInfo)
	}
	if cfg.SIP.RTCPFBMinIntervalMS != 2000 {
		t.Fatalf("minInterval = %d, want 2000", cfg.SIP.RTCPFBMinIntervalMS)
	}
	if cfg.SIP.RTCPFBGuardMS != 1500 {
		t.Fatalf("guard = %d, want 1500", cfg.SIP.RTCPFBGuardMS)
	}
}

func TestSIPKeyframeRequestConfigCanBeCustomized(t *testing.T) {
	t.Setenv("SIP_KEYFRAME_REQUEST_MODE", "both")
	t.Setenv("SIP_RTCP_FB_MIN_INTERVAL_MS", "2500")
	t.Setenv("SIP_RTCP_FB_GUARD_MS", "800")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.KeyframeRequestMode != SIPKeyframeRequestModeBoth {
		t.Fatalf("mode = %q, want both", cfg.SIP.KeyframeRequestMode)
	}
	if cfg.SIP.RTCPFBMinIntervalMS != 2500 {
		t.Fatalf("minInterval = %d, want 2500", cfg.SIP.RTCPFBMinIntervalMS)
	}
	if cfg.SIP.RTCPFBGuardMS != 800 {
		t.Fatalf("guard = %d, want 800", cfg.SIP.RTCPFBGuardMS)
	}
}

func TestSIPKeyframeRequestConfigClampsAndRejectsInvalid(t *testing.T) {
	t.Setenv("SIP_KEYFRAME_REQUEST_MODE", "pls")
	t.Setenv("SIP_RTCP_FB_MIN_INTERVAL_MS", "50")
	t.Setenv("SIP_RTCP_FB_GUARD_MS", "9000")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.KeyframeRequestMode != SIPKeyframeRequestModeInfo {
		t.Fatalf("invalid mode = %q, want info", cfg.SIP.KeyframeRequestMode)
	}
	if cfg.SIP.RTCPFBMinIntervalMS != 500 {
		t.Fatalf("minInterval = %d, want 500", cfg.SIP.RTCPFBMinIntervalMS)
	}
	if cfg.SIP.RTCPFBGuardMS != 5000 {
		t.Fatalf("guard = %d, want 5000", cfg.SIP.RTCPFBGuardMS)
	}

	t.Setenv("SIP_RTCP_FB_GUARD_MS", "0")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.RTCPFBGuardMS != 0 {
		t.Fatalf("guard 0 should disable, got %d", cfg.SIP.RTCPFBGuardMS)
	}
}

func TestProactiveBrowserPLIConfigDefaults(t *testing.T) {
	t.Setenv("SIP_PROACTIVE_BROWSER_PLI_INITIAL_MS", "")
	t.Setenv("SIP_PROACTIVE_BROWSER_PLI_SAFETY_MS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.ProactiveBrowserPLIInitialMS != 2000 {
		t.Fatalf("initial = %d, want 2000", cfg.SIP.ProactiveBrowserPLIInitialMS)
	}
	if cfg.SIP.ProactiveBrowserPLISafetyMS != 10000 {
		t.Fatalf("safety = %d, want 10000", cfg.SIP.ProactiveBrowserPLISafetyMS)
	}
}

func TestProactiveBrowserPLIConfigCanBeCustomized(t *testing.T) {
	t.Setenv("SIP_PROACTIVE_BROWSER_PLI_INITIAL_MS", "1500")
	t.Setenv("SIP_PROACTIVE_BROWSER_PLI_SAFETY_MS", "15000")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.ProactiveBrowserPLIInitialMS != 1500 {
		t.Fatalf("initial = %d, want 1500", cfg.SIP.ProactiveBrowserPLIInitialMS)
	}
	if cfg.SIP.ProactiveBrowserPLISafetyMS != 15000 {
		t.Fatalf("safety = %d, want 15000", cfg.SIP.ProactiveBrowserPLISafetyMS)
	}
}

func TestPublicWebSocketConfigDefaultDisabled(t *testing.T) {
	t.Setenv("API_ENABLE_PUBLIC_WS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.API.EnablePublicWS {
		t.Fatalf("expected public WebSocket endpoint to be disabled by default")
	}
}

func TestPublicWebSocketConfigCanBeEnabled(t *testing.T) {
	t.Setenv("API_ENABLE_PUBLIC_WS", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.API.EnablePublicWS {
		t.Fatalf("expected public WebSocket endpoint to be enabled by env")
	}
}

func TestAgentWebSocketConfigDefaultDisabled(t *testing.T) {
	t.Setenv("API_ENABLE_AGENT_WS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.API.EnableAgentWS {
		t.Fatalf("expected agent WebSocket endpoint to be disabled by default")
	}
}

func TestAgentWebSocketConfigCanBeEnabled(t *testing.T) {
	t.Setenv("API_ENABLE_AGENT_WS", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.API.EnableAgentWS {
		t.Fatalf("expected agent WebSocket endpoint to be enabled by env")
	}
}

func TestAgentDeviceWebSocketConfigDefaultDisabled(t *testing.T) {
	t.Setenv("API_ENABLE_AGENT_DEVICE_WS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.API.EnableAgentDeviceWS {
		t.Fatalf("expected agent-device WebSocket endpoint to be disabled by default")
	}
}

func TestAgentDeviceWebSocketConfigCanBeEnabled(t *testing.T) {
	t.Setenv("API_ENABLE_AGENT_DEVICE_WS", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.API.EnableAgentDeviceWS {
		t.Fatalf("expected agent-device WebSocket endpoint to be enabled by env")
	}
}

func TestVideoAUNormalizationConfigDefaultsEnabled(t *testing.T) {
	t.Setenv("SIP_VIDEO_AU_NORMALIZE_ENABLE", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.SIP.VideoAUNormalizeEnabled {
		t.Fatal("expected SIP video AU normalization to be enabled by default")
	}
}

func TestSwitchVideoGateMinIDRPacketsConfig(t *testing.T) {
	t.Setenv("SIP_SWITCH_VIDEO_GATE_MIN_IDR_PACKETS", "")
	t.Setenv("SIP_VIDEO_REORDER_PACING_MS", "")
	t.Setenv("SIP_VIDEO_TIMESTAMP_JUMP_PLI", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.SwitchVideoGateMinIDRPackets != 1 {
		t.Fatalf("min IDR packets = %d, want 1", cfg.SIP.SwitchVideoGateMinIDRPackets)
	}
	if cfg.SIP.VideoReorderPacingMS != 1 {
		t.Fatalf("reorder pacing = %d, want 1", cfg.SIP.VideoReorderPacingMS)
	}
	if !cfg.SIP.VideoTimestampJumpPLI {
		t.Fatal("expected timestamp-jump PLI enabled by default")
	}

	t.Setenv("SIP_SWITCH_VIDEO_GATE_MIN_IDR_PACKETS", "24")
	t.Setenv("SIP_VIDEO_REORDER_PACING_MS", "0")
	t.Setenv("SIP_VIDEO_TIMESTAMP_JUMP_PLI", "false")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.SwitchVideoGateMinIDRPackets != 24 || cfg.SIP.VideoReorderPacingMS != 0 || cfg.SIP.VideoTimestampJumpPLI {
		t.Fatalf("override not applied: %+v", cfg.SIP)
	}
}

func TestVideoForwardEarlyMediaDefaultsOn(t *testing.T) {
	t.Setenv("SIP_VIDEO_FORWARD_EARLY_MEDIA", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.VideoSuppressEarlyMedia {
		t.Fatal("expected pre-answer video to be forwarded by default")
	}

	t.Setenv("SIP_VIDEO_FORWARD_EARLY_MEDIA", "false")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.SIP.VideoSuppressEarlyMedia {
		t.Fatal("expected SIP_VIDEO_FORWARD_EARLY_MEDIA=false to suppress pre-answer video")
	}
}

func TestBridgedABRSwitch(t *testing.T) {
	for _, value := range []string{"", "false"} {
		t.Setenv("WEBRTC_BRIDGED_ABR_ENABLE", value)
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.SIP.BridgedABREnabled != (value == "") {
			t.Fatalf("unexpected bridged ABR setting for %q", value)
		}
	}
}

func TestWebRTCTWCCDefaultsOn(t *testing.T) {
	t.Setenv("WEBRTC_TWCC_ENABLE", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.SIP.WebRTCTWCCEnabled {
		t.Fatal("expected WebRTC TWCC enabled by default")
	}

	t.Setenv("WEBRTC_TWCC_ENABLE", "false")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.WebRTCTWCCEnabled {
		t.Fatal("expected WEBRTC_TWCC_ENABLE=false to disable TWCC")
	}
}

func TestSwitchVideoGateFailOpenDefaults(t *testing.T) {
	t.Setenv("SIP_SWITCH_VIDEO_GATE_FAIL_OPEN_MS", "")
	t.Setenv("SIP_SWITCH_VIDEO_GATE_FAIL_OPEN_CAP_MS", "")
	t.Setenv("SIP_SWITCH_VIDEO_INFO_FIR_ENABLE", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.SwitchVideoGateFailOpenMS != 3000 || cfg.SIP.SwitchVideoGateFailOpenCapMS != 5000 || cfg.SIP.SwitchVideoInfoFIREnable {
		t.Fatalf("unexpected fail-open defaults: %+v", cfg.SIP)
	}

	t.Setenv("SIP_SWITCH_VIDEO_INFO_FIR_ENABLE", "true")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.SIP.SwitchVideoInfoFIREnable {
		t.Fatal("expected SIP_SWITCH_VIDEO_INFO_FIR_ENABLE=true")
	}
}

func TestVideoAUNormalizationConfigCanBeDisabled(t *testing.T) {
	t.Setenv("SIP_VIDEO_AU_NORMALIZE_ENABLE", "false")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.VideoAUNormalizeEnabled {
		t.Fatal("expected SIP video AU normalization rollback switch to disable the path")
	}
}

func TestFrontendPasswordConfigIsTrimmed(t *testing.T) {
	t.Setenv("FRONTEND_PASSWORD", " ops-secret ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Auth.FrontendPassword != "ops-secret" {
		t.Fatalf("expected trimmed FRONTEND_PASSWORD, got %q", cfg.Auth.FrontendPassword)
	}
}

func TestChatImageConfigDefaults(t *testing.T) {
	t.Setenv("CHAT_IMAGE_ENABLE", "")
	t.Setenv("CHAT_IMAGE_DIR", "")
	t.Setenv("CHAT_IMAGE_PUBLIC_BASE_URL", "")
	t.Setenv("CHAT_IMAGE_MAX_BYTES", "")
	t.Setenv("CHAT_IMAGE_MAX_PER_SESSION", "")
	t.Setenv("CHAT_IMAGE_TTL_SECONDS", "")
	t.Setenv("CHAT_IMAGE_CLEANUP_INTERVAL_SECONDS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.ChatImage.Enable {
		t.Fatal("expected chat images enabled by default")
	}
	if cfg.ChatImage.Dir != DefaultChatImageDir {
		t.Fatalf("dir = %q, want %q", cfg.ChatImage.Dir, DefaultChatImageDir)
	}
	if cfg.ChatImage.MaxBytes != DefaultChatImageMaxBytes {
		t.Fatalf("maxBytes = %d", cfg.ChatImage.MaxBytes)
	}
	if cfg.ChatImage.MaxPerSession != DefaultChatImageMaxPerSession {
		t.Fatalf("maxPerSession = %d", cfg.ChatImage.MaxPerSession)
	}
	if cfg.ChatImage.TTLSeconds != DefaultChatImageTTLSeconds {
		t.Fatalf("ttl = %d", cfg.ChatImage.TTLSeconds)
	}
}

func TestChatImageConfigCanBeCustomized(t *testing.T) {
	t.Setenv("CHAT_IMAGE_ENABLE", "false")
	t.Setenv("CHAT_IMAGE_DIR", " /var/lib/webrtc-gateway/chat-images ")
	t.Setenv("CHAT_IMAGE_PUBLIC_BASE_URL", " https://k2-gateway.kasemsan.com/ ")
	t.Setenv("CHAT_IMAGE_MAX_BYTES", "1048576")
	t.Setenv("CHAT_IMAGE_MAX_PER_SESSION", "5")
	t.Setenv("CHAT_IMAGE_TTL_SECONDS", "3600")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.ChatImage.Enable {
		t.Fatal("expected chat images disabled")
	}
	if cfg.ChatImage.Dir != "/var/lib/webrtc-gateway/chat-images" {
		t.Fatalf("dir = %q", cfg.ChatImage.Dir)
	}
	if cfg.ChatImage.PublicBaseURL != "https://k2-gateway.kasemsan.com" {
		t.Fatalf("publicBaseURL = %q", cfg.ChatImage.PublicBaseURL)
	}
	if cfg.ChatImage.MaxBytes != 1048576 || cfg.ChatImage.MaxPerSession != 5 || cfg.ChatImage.TTLSeconds != 3600 {
		t.Fatalf("unexpected chat image limits %#v", cfg.ChatImage)
	}
}

func TestChatImageConfigPromotesLegacyTwoMegabyteLimit(t *testing.T) {
	t.Setenv("CHAT_IMAGE_MAX_BYTES", "2097152")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.ChatImage.MaxBytes != DefaultChatImageMaxBytes {
		t.Fatalf("maxBytes = %d, want %d", cfg.ChatImage.MaxBytes, DefaultChatImageMaxBytes)
	}
}

func TestSIPUplinkPictureSizeChangeConfig(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.UplinkPictureSizeChange != SIPUplinkPictureSizeAccept {
		t.Fatalf("default = %q, want accept", cfg.SIP.UplinkPictureSizeChange)
	}
	t.Setenv("SIP_UPLINK_PICTURE_SIZE_CHANGE", " Reject ")
	if cfg, err = Load(); err != nil || cfg.SIP.UplinkPictureSizeChange != SIPUplinkPictureSizeReject {
		t.Fatalf("reject = %q err=%v", cfg.SIP.UplinkPictureSizeChange, err)
	}
	t.Setenv("SIP_UPLINK_PICTURE_SIZE_CHANGE", "drop")
	if cfg, err = Load(); err != nil || cfg.SIP.UplinkPictureSizeChange != SIPUplinkPictureSizeAccept {
		t.Fatalf("invalid = %q err=%v, want accept", cfg.SIP.UplinkPictureSizeChange, err)
	}
}

// Leftover k2 env for the removed pacer, IDR pace, and lossy-assist flags
// must not fail startup. godotenv keeps unknown keys; Load only reads known ones.
func TestRemovedUplinkMediaFlagsAreIgnored(t *testing.T) {
	t.Setenv("SIP_LOSSY_KEYFRAME_ASSIST", "off")
	t.Setenv("SIP_LOSSY_LOSS_THRESHOLD_PCT", "9")
	t.Setenv("SIP_LOSSY_EXTRA_IDR_DELAY_MS", "1500")
	t.Setenv("SIP_LOSSY_EARLY_WINDOW_MS", "8000")
	t.Setenv("SIP_LOSSY_SAFETY_IDR_INTERVAL_MS", "2500")
	t.Setenv("SIP_UPLINK_IDR_PACE_MS", "0")
	t.Setenv("SIP_UPLINK_VIDEO_PACER_ENABLE", "false")
	t.Setenv("SIP_UPLINK_VIDEO_PACER_BPS", "3500000")
	t.Setenv("SIP_UPLINK_VIDEO_PACER_BURST_PACKETS", "4")
	t.Setenv("SIP_UPLINK_VIDEO_PACER_MAX_QUEUE_MS", "500")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.UplinkPictureSizeChange != SIPUplinkPictureSizeAccept || !cfg.SIP.VideoTSRebase {
		t.Fatalf("known media flags changed: picture=%q rebase=%v", cfg.SIP.UplinkPictureSizeChange, cfg.SIP.VideoTSRebase)
	}
}

func TestSIPVideoSameTSReuseConfig(t *testing.T) {
	for value, want := range map[string]bool{"": true, "on": true, "off": false, "false": false, "maybe": true} {
		t.Setenv("SIP_VIDEO_SAME_TS_REUSE", value)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if cfg.SIP.VideoSameTSReuse != want {
			t.Fatalf("SIP_VIDEO_SAME_TS_REUSE=%q -> %v, want %v", value, cfg.SIP.VideoSameTSReuse, want)
		}
	}
}

func TestSIPVideoTSRebaseConfig(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.SIP.VideoTSRebase || cfg.SIP.VideoTSBase != 5400000 {
		t.Fatalf("defaults rebase=%v base=%d", cfg.SIP.VideoTSRebase, cfg.SIP.VideoTSBase)
	}
	t.Setenv("SIP_VIDEO_TS_REBASE", "off")
	t.Setenv("SIP_VIDEO_TS_BASE", "691110")
	if cfg, err = Load(); err != nil || cfg.SIP.VideoTSRebase || cfg.SIP.VideoTSBase != 691110 {
		t.Fatalf("override rebase=%v base=%d err=%v", cfg.SIP.VideoTSRebase, cfg.SIP.VideoTSBase, err)
	}
	for _, bad := range []string{"691020", "0", "-1", "2147483648", "4200000000", "abc"} {
		t.Setenv("SIP_VIDEO_TS_BASE", bad)
		if cfg, err = Load(); err != nil || cfg.SIP.VideoTSBase != 5400000 {
			t.Fatalf("SIP_VIDEO_TS_BASE=%s -> %d err=%v, want default", bad, cfg.SIP.VideoTSBase, err)
		}
	}
	t.Setenv("SIP_VIDEO_TS_BASE", "2147483647")
	if cfg, err = Load(); err != nil || cfg.SIP.VideoTSBase != 2147483647 {
		t.Fatalf("max base -> %d err=%v", cfg.SIP.VideoTSBase, err)
	}
}

func TestDBMaxConnsConfig(t *testing.T) {
	t.Setenv("DB_MAX_CONNS", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DB.MaxConns != DefaultDBMaxConns {
		t.Fatalf("default DB.MaxConns = %d, want %d", cfg.DB.MaxConns, DefaultDBMaxConns)
	}

	t.Setenv("DB_MAX_CONNS", "40")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DB.MaxConns != 40 {
		t.Fatalf("DB.MaxConns = %d, want 40", cfg.DB.MaxConns)
	}

	for _, low := range []string{"0", "-5", "1", "3"} {
		t.Setenv("DB_MAX_CONNS", low)
		cfg, err = Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if cfg.DB.MaxConns != MinDBMaxConns {
			t.Fatalf("DB_MAX_CONNS=%q -> %d, want clamp %d", low, cfg.DB.MaxConns, MinDBMaxConns)
		}
	}

	t.Setenv("DB_MAX_CONNS", "500")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DB.MaxConns != MaxDBMaxConns {
		t.Fatalf("DB_MAX_CONNS=500 -> %d, want clamp %d", cfg.DB.MaxConns, MaxDBMaxConns)
	}
}

func TestOfferVideoPrimeMSConfig(t *testing.T) {
	t.Setenv("SIP_OFFER_VIDEO_PRIME_MS", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.OfferVideoPrimeMS != DefaultOfferVideoPrimeMS {
		t.Fatalf("default SIP.OfferVideoPrimeMS = %d, want %d", cfg.SIP.OfferVideoPrimeMS, DefaultOfferVideoPrimeMS)
	}

	t.Setenv("SIP_OFFER_VIDEO_PRIME_MS", "0")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.OfferVideoPrimeMS != 0 {
		t.Fatalf("SIP_OFFER_VIDEO_PRIME_MS=0 -> %d, want 0", cfg.SIP.OfferVideoPrimeMS)
	}

	t.Setenv("SIP_OFFER_VIDEO_PRIME_MS", "450")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.OfferVideoPrimeMS != 450 {
		t.Fatalf("SIP_OFFER_VIDEO_PRIME_MS=450 -> %d, want 450", cfg.SIP.OfferVideoPrimeMS)
	}

	t.Setenv("SIP_OFFER_VIDEO_PRIME_MS", "-25")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.OfferVideoPrimeMS != 0 {
		t.Fatalf("SIP_OFFER_VIDEO_PRIME_MS=-25 -> %d, want clamp 0", cfg.SIP.OfferVideoPrimeMS)
	}
}

func TestOfferICEGatherTimeoutMSConfig(t *testing.T) {
	t.Setenv("WEBRTC_OFFER_ICE_GATHER_TIMEOUT_MS", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.API.OfferICEGatherTimeoutMS != DefaultOfferICEGatherTimeoutMS {
		t.Fatalf("default API.OfferICEGatherTimeoutMS = %d, want %d", cfg.API.OfferICEGatherTimeoutMS, DefaultOfferICEGatherTimeoutMS)
	}

	t.Setenv("WEBRTC_OFFER_ICE_GATHER_TIMEOUT_MS", "2200")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.API.OfferICEGatherTimeoutMS != 2200 {
		t.Fatalf("WEBRTC_OFFER_ICE_GATHER_TIMEOUT_MS=2200 -> %d, want 2200", cfg.API.OfferICEGatherTimeoutMS)
	}

	for _, bad := range []string{"0", "-100"} {
		t.Setenv("WEBRTC_OFFER_ICE_GATHER_TIMEOUT_MS", bad)
		cfg, err = Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if cfg.API.OfferICEGatherTimeoutMS != DefaultOfferICEGatherTimeoutMS {
			t.Fatalf("WEBRTC_OFFER_ICE_GATHER_TIMEOUT_MS=%q -> %d, want default %d", bad, cfg.API.OfferICEGatherTimeoutMS, DefaultOfferICEGatherTimeoutMS)
		}
	}
}

func TestGatewaySingleInstanceConfig(t *testing.T) {
	if (GatewayConfig{}).SingleInstance {
		t.Fatalf("expected zero-value GatewayConfig.SingleInstance to be false")
	}

	t.Setenv("GATEWAY_SINGLE_INSTANCE", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Gateway.SingleInstance {
		t.Fatalf("default Gateway.SingleInstance = false, want true")
	}

	t.Setenv("GATEWAY_SINGLE_INSTANCE", "false")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Gateway.SingleInstance {
		t.Fatalf("GATEWAY_SINGLE_INSTANCE=false -> true, want false")
	}

	t.Setenv("GATEWAY_SINGLE_INSTANCE", "true")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Gateway.SingleInstance {
		t.Fatalf("GATEWAY_SINGLE_INSTANCE=true -> false, want true")
	}
}

func TestSIPAutoLocalIPConfig(t *testing.T) {
	t.Setenv("SIP_AUTO_LOCAL_IP", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SIP.AutoLocalIP {
		t.Fatalf("default SIP.AutoLocalIP = true, want false")
	}

	t.Setenv("SIP_AUTO_LOCAL_IP", "true")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.SIP.AutoLocalIP {
		t.Fatalf("SIP_AUTO_LOCAL_IP=true -> false, want true")
	}
}
