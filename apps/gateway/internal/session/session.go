package session

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"strings" // Used for SPS/PPS parsing in OnTrack
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/audio"
	"webrtc-sip-gateway/internal/config"
	pkg_webrtc "webrtc-sip-gateway/internal/pkg/webrtc"
	"webrtc-sip-gateway/internal/telemetry"
	"webrtc-sip-gateway/internal/translator"
)

const (
	maxFallbackDuration     = 4 * time.Second
	symmetricRTPTrustWindow = 10 * time.Second
)

// base62 characters for short ID generation
const base62Chars = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// generateShortID generates a 12-character base62 session ID
func generateShortID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		// Fallback to timestamp-based ID if crypto/rand fails
		return fmt.Sprintf("%012d", time.Now().UnixNano()%1000000000000)
	}
	for i := range b {
		b[i] = base62Chars[int(b[i])%62]
	}
	return string(b)
}

// generateSSRC generates a random 32-bit SSRC
func generateSSRC() uint32 {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		// Fallback to timestamp if crypto/rand fails
		return uint32(time.Now().UnixNano())
	}
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

// Session represents a WebRTC-SIP call session with audio and video support
type Session struct {
	queueVideo                 atomic.Pointer[queueTrace]
	path                       mediaPath
	audioPaceTS, audioPaceSSRC uint32 // under audioEgressMu
	incident                   incidentState
	clientInfo                 ClientInfo
	pinnedRTP                  string
	directAVPMux               bool
	k2VideoRecovery            atomic.Bool
	fastDialDestination        string
	fastDialCommitted          bool
	initialTrickle             chan webrtc.ICECandidateInit
	answerICE                  *AnswerICE // under mu
	offerTiming                atomic.Pointer[OfferTiming]
	ID                         string                 `json:"id"`
	PeerConnection             *webrtc.PeerConnection `json:"-"`
	AudioTrack                 AudioEgressTrack       `json:"-"`
	VideoTrack                 VideoEgressTrack       `json:"-"`
	// Make-before-break @switch: the previous WebRTC PC stays up until the
	// replacement ICE-connects so the client keeps last-frame video and audio.
	legacyPeerConnection *webrtc.PeerConnection `json:"-"`
	legacyAudioTrack     AudioEgressTrack       `json:"-"`
	legacyVideoTrack     VideoEgressTrack       `json:"-"`
	RTPConn              *net.UDPConn           `json:"-"`
	VideoRTPConn         *net.UDPConn           `json:"-"`
	AudioRTCPConn        *net.UDPConn           `json:"-"` // Dedicated RTCP port for audio (RTP+1)
	VideoRTCPConn        *net.UDPConn           `json:"-"` // Dedicated RTCP port for video (RTP+1)
	// mediaForwardReady is set after ResetMediaState and RTP listeners are bound.
	// OnTrack can fire before MakeCall/AcceptCall finishes that setup.
	mediaForwardReady bool         `json:"-"`
	SIPCallID         string       `json:"sipCallId,omitempty"`
	State             SessionState `json:"state"`
	// lastNotifiedProgressState dedupes consecutive identical WS call-progress notifies.
	lastNotifiedProgressState SessionState `json:"-"`
	// One-shot remote media-ready notifies (SIP→WebRTC presence, not call progress).
	remoteVideoReadyNotified bool `json:"-"`
	remoteAudioReadyNotified bool `json:"-"`
	// One-shot WebRTC→SIP keyframe kick when remote SIP video first appears.
	uplinkKeyframeKickOnRemoteJoinDone bool `json:"-"`
	// One-shot WebRTC→SIP keyframe kick on the first SIP video SR/RR.
	uplinkKeyframeKickOnFirstSIPRTCP bool `json:"-"`
	// First time SIP remote video SSRC went from 0 to a real SSRC.
	// An uplink IDR forwarded before this was sent to a decoder that was
	// not receiving yet, so remote-ssrc-learn must not treat it as fresh.
	remoteVideoSSRCLearnedAt time.Time `json:"-"`
	// When SIP video dest first became reachable (200 OK / first RTP dest).
	insights            videoInsights `json:"-"`
	firstVideoDest      chan struct{} `json:"-"`
	sipVideoDestReadyAt time.Time     `json:"-"`
	// Queue-bridged callee answered after this outbound session already sent
	// an auto-200 IDR. A new WebRTC→SIP IDR is required so the late joiner
	// is not stuck on P-frames.
	bridgedPeerAnsweredAt time.Time `json:"-"`
	// Bumped when periodic browser PLI is restarted so an older sender exits.
	periodicPLIEpoch       int       `json:"-"`
	Direction              string    `json:"direction"` // "inbound" or "outbound"
	From                   string    `json:"from,omitempty"`
	To                     string    `json:"to,omitempty"`
	RTPPort                int       `json:"rtpPort,omitempty"`
	VideoRTPPort           int       `json:"videoRtpPort,omitempty"`
	AudioRTCPPort          int       `json:"audioRtcpPort,omitempty"`
	VideoRTCPPort          int       `json:"videoRtcpPort,omitempty"`
	CreatedAt              time.Time `json:"createdAt"`
	UpdatedAt              time.Time `json:"updatedAt"`
	telemetryCallStarted   bool      `json:"-"`
	telemetryCallActive    bool      `json:"-"`
	telemetrySetupRecorded bool      `json:"-"`
	telemetryCallCompleted bool      `json:"-"`
	telemetryTransferred   bool      `json:"-"`
	telemetryCallStartedAt time.Time `json:"-"`
	telemetryCallActiveAt  time.Time `json:"-"`
	// First time the call reached StateActive (either direction); zero until answered.
	// Read-only for admin APIs; never cleared by ICE reconnects.
	answeredAt time.Time `json:"-"`
	// ICE-lite credentials for SIP side
	ICEUfrag string `json:"-"`
	ICEPwd   string `json:"-"`
	// Asterisk RTP endpoints for forwarding WebRTC → Asterisk
	AsteriskAudioAddr      *net.UDPAddr              `json:"-"`
	AsteriskVideoAddr      *net.UDPAddr              `json:"-"`
	AsteriskVideoRTCPAddr  *net.UDPAddr              `json:"-"`
	VideoRTCPLearnedAt     time.Time                 `json:"-"`
	VideoRTCPSource        string                    `json:"-"`
	VideoFeedbackTransport string                    `json:"-"`
	VideoRTCPFallbackUntil time.Time                 `json:"-"`
	SymmetricRTPTrustUntil time.Time                 `json:"-"`
	LastSipPLISent         time.Time                 `json:"-"`
	LastSipFIRSent         time.Time                 `json:"-"`
	LastWebRTCPLISent      time.Time                 `json:"-"`
	LastWebRTCFIRSent      time.Time                 `json:"-"`
	writeWebRTCRTCP        func([]rtcp.Packet) error `json:"-"` // nil in production; test hook for WriteRTCP errors
	LastUplinkKeyframe     time.Time                 `json:"-"`
	// uplinkIDRAccepted is set when an IDR is handed to the picture hold,
	// before that packet is written. The hold delays RecordUplinkKeyframe,
	// and FU-A continuations plus the following P-frames are not keyframes;
	// without this flag they are dropped and the flush marks one incomplete slice.
	uplinkIDRAccepted            bool          `json:"-"`
	uplinkIDRInFlight            bool          `json:"-"`
	uplinkIDRCompleteAt          time.Time     `json:"-"`
	sipKeyframeRequestSeen       bool          `json:"-"`
	sipKeyframeRequestAt         time.Time     `json:"-"`
	uplinkVideoPackets           int           `json:"-"`
	uplinkVideoWindowStart       time.Time     `json:"-"`
	uplinkVideoLastIDR           time.Time     `json:"-"`
	uplinkVideoLastIDRTimestamp  uint32        `json:"-"`
	uplinkVideoIDRTimestampSeen  bool          `json:"-"`
	lastUplinkPacketsPerSec      int           `json:"-"`
	SwitchFeedbackBurstSatisfied bool          `json:"-"`
	VideoRecoveryBurstEnabled    bool          `json:"-"`
	VideoRecoveryBurstWindow     time.Duration `json:"-"`
	VideoRecoveryBurstInterval   time.Duration `json:"-"`
	VideoRecoveryBurstStale      time.Duration `json:"-"`
	VideoRecoveryBurstFIRStale   time.Duration `json:"-"`
	VideoRecoveryBurstUntil      time.Time     `json:"-"`
	VideoRecoveryBurstStartedAt  time.Time     `json:"-"`
	VideoRecoveryBurstLastReason string        `json:"-"`
	// @switch recovery state (SIP->WebRTC): bounded keyframe recovery after agent switch.
	SwitchVideoRecoveryStartedAt          time.Time            `json:"-"`
	SwitchVideoRecoveryUntil              time.Time            `json:"-"`
	SwitchVideoRecoveryFirstKeyframeAt    time.Time            `json:"-"`
	SwitchVideoRecoveryStableWindow       time.Duration        `json:"-"`
	SwitchVideoRecoveryOneShotPLI         bool                 `json:"-"`
	SwitchVideoRecoverySummary            VideoRecoverySummary `json:"-"`
	SwitchVideoRecoveryRTPBaseline        VideoRecoverySummary `json:"-"`
	SwitchVideoRecoveryRTPBaselineAt      time.Time            `json:"-"`
	SwitchVideoRecoveryLastUnstableLog    time.Time            `json:"-"`
	SwitchVideoRecoveryUnstableCount      int                  `json:"-"`
	SwitchVideoRTPStabilityEnabled        bool                 `json:"-"`
	SwitchVideoRTPMinPacketDelta          int                  `json:"-"`
	SwitchVideoRTPMaxGapDelta             int                  `json:"-"`
	SwitchVideoRTPMaxMissingDelta         int                  `json:"-"`
	SwitchVideoRTPMaxOutOfOrderDelta      int                  `json:"-"`
	SwitchVideoRTPMaxReorderDropDelta     int                  `json:"-"`
	SwitchVideoRTPMaxReorderTimeoutDelta  int                  `json:"-"`
	SwitchTargetQueue                     string               `json:"-"`
	SwitchTargetAgent                     string               `json:"-"`
	MessageRemoteUser                     string               `json:"-"`
	SwitchTargetReceivedAt                time.Time            `json:"-"`
	MediaEpoch                            uint64               `json:"-"`
	SwitchGeneration                      int                  `json:"-"`
	SwitchMediaSSRC                       uint32               `json:"-"`
	SwitchMediaSource                     string               `json:"-"`
	SwitchDuplicateCount                  int                  `json:"-"`
	SIPVideoRTPSource                     string               `json:"-"`
	VideoRTPDisorderMonitorEnabled        bool                 `json:"-"`
	VideoRTPDisorderMinPacketDelta        int                  `json:"-"`
	VideoRTPDisorderMaxGapDelta           int                  `json:"-"`
	VideoRTPDisorderMaxMissingDelta       int                  `json:"-"`
	VideoRTPDisorderMaxOutOfOrderDelta    int                  `json:"-"`
	VideoRTPDisorderMaxReorderTimeout     int                  `json:"-"`
	VideoRTPDisorderConsecutiveWindows    int                  `json:"-"`
	VideoRTPDisorderLogInterval           time.Duration        `json:"-"`
	VideoRTPDisorderContainmentEnabled    bool                 `json:"-"`
	VideoRTPDisorderContainmentDuration   time.Duration        `json:"-"`
	VideoAUNormalizeEnabled               bool                 `json:"-"`
	SwitchVideoGateMinIDRPackets          int                  `json:"-"`
	VideoReorderPacing                    time.Duration        `json:"-"`
	VideoTimestampJumpPLI                 bool                 `json:"-"`
	VideoSameTSReuse                      bool                 `json:"-"`
	sipVideoTSRebase                      bool                 `json:"-"` // SIP_VIDEO_TS_REBASE
	sipVideoTSBase                        uint32               `json:"-"` // SIP_VIDEO_TS_BASE
	uplinkTSRebaser                       uplinkVideoTSRebaser `json:"-"` // under s.mu; reset per call
	VideoSuppressEarlyMedia               bool                 `json:"-"`
	WebRTCTWCCEnabled                     bool                 `json:"-"`
	debugVideoPackets                     bool                 `json:"-"` // DEBUG_VIDEO_PACKETS
	videoDiscontinuityIDRAt               time.Time            `json:"-"`
	switchUplinkKeyframeKickAt            time.Time            `json:"-"`
	postSwitchSIPKeyframePending          bool                 `json:"-"`
	openedVideoSSRC                       uint32               `json:"-"`
	openedVideoSource                     string               `json:"-"`
	bridgedKeyframeAt                     time.Time            `json:"-"`
	switchVideoInfoFIRAt                  time.Time            `json:"-"`
	returnRecoveryUplinkKickAt            time.Time            `json:"-"`
	returnRecoveryUplinkKicks             int                  `json:"-"`
	lastClientKeyframeRequestAt           time.Time            `json:"-"`
	clientKeyframeEpisodeAt               time.Time            `json:"-"`
	returnPathKickArmed                   bool                 `json:"-"`
	sipKeyframeRequestMode                string               `json:"-"`
	sipRTCPFBMinInterval                  time.Duration        `json:"-"`
	sipRTCPFBGuard                        time.Duration        `json:"-"`
	sipKeyframeINFO                       func(reason string)  `json:"-"`
	videoInfo                             videoInfoState
	uplinkVideoPacketSeen                 bool                 `json:"-"`
	lastUplinkPacketMarker                bool                 `json:"-"`
	lastUplinkPacketAt                    time.Time            `json:"-"`
	pendingSIPRTCPKind                    string               `json:"-"`
	pendingSIPRTCPTrigger                 string               `json:"-"`
	pendingSIPRTCPForce                   bool                 `json:"-"`
	pendingSIPRTCPHasAuthority            bool                 `json:"-"`
	pendingSIPRTCPGeneration              int                  `json:"-"`
	pendingSIPRTCPMediaEpoch              uint64               `json:"-"`
	SwitchVideoGateFailOpen               time.Duration        `json:"-"`
	SwitchVideoGateFailOpenCap            time.Duration        `json:"-"`
	SwitchVideoGateActive                 bool                 `json:"-"`
	SwitchVideoGateReleasing              bool                 `json:"-"`
	SwitchVideoGateGeneration             int                  `json:"-"`
	SwitchVideoGateAcceptedGeneration     int                  `json:"-"`
	SwitchVideoGateStartedAt              time.Time            `json:"-"`
	SwitchVideoGateStartReason            string               `json:"-"`
	SwitchVideoGateFeedbackBaseline       int                  `json:"-"`
	SwitchVideoGateRejectedCount          int                  `json:"-"`
	SwitchVideoGateLastRejectReason       string               `json:"-"`
	SwitchVideoGateLastRejectLogAt        time.Time            `json:"-"`
	SwitchVideoGateLastStallLogAt         time.Time            `json:"-"`
	SwitchVideoGateLeaseNonce             uint64               `json:"-"`
	SwitchVideoGateReservation            uint64               `json:"-"`
	SwitchVideoGateReservedPackets        int                  `json:"-"`
	SwitchVideoGateReservedSSRC           uint32               `json:"-"`
	SwitchVideoGateReservedInjection      bool                 `json:"-"`
	SwitchVideoUndersizedIDRPLIScheduled  bool                 `json:"-"`
	SwitchVideoUndersizedIDRPLIGeneration int                  `json:"-"`
	SwitchVideoGateStillEmitted           bool                 `json:"-"`
	VideoRTPDisorderLastSummary           VideoRecoverySummary `json:"-"`
	VideoRTPDisorderLastSummaryAt         time.Time            `json:"-"`
	VideoRTPDisorderConsecutiveBad        int                  `json:"-"`
	VideoRTPDisorderLastLogAt             time.Time            `json:"-"`
	VideoRTPDisorderContainmentUntil      time.Time            `json:"-"`
	VideoRTPDisorderContainmentStartedAt  time.Time            `json:"-"`
	VideoRTPDisorderContainmentReason     string               `json:"-"`
	VideoRTPDisorderContainmentSummary    VideoRecoverySummary `json:"-"`
	// @switch transition hold (SIP->WebRTC): blackout (default) blocks gate release
	// until minimum elapsed; preserve is rollback that keeps last frame visible.
	SwitchVideoTransitionMode        string    `json:"-"`
	SwitchVideoBlackoutEnabled       bool      `json:"-"`
	SwitchVideoBlackoutStarted       time.Time `json:"-"`
	SwitchVideoBlackoutUntil         time.Time `json:"-"`
	SwitchVideoBlackoutMaxWait       time.Time `json:"-"`
	SwitchVideoFirstKeyframeAt       time.Time `json:"-"`
	SwitchVideoRenegotiateGeneration int       `json:"-"`
	SwitchVideoRenegotiateHold       bool      `json:"-"` // true from @switch claim until client answers or the attempt fails
	switchReplacementPCReady         bool      `json:"-"` // replacement PeerConnection installed; client offer may wait for this
	// RTP State for re-packetization
	AudioSeq        uint16 `json:"-"`
	AudioSSRC       uint32 `json:"-"`
	VideoSeq        uint16 `json:"-"`
	VideoSSRC       uint32 `json:"-"`
	RemoteAudioSSRC uint32 `json:"-"`
	RemoteVideoSSRC uint32 `json:"-"`
	// PendingBrowserKeyframeRequest is set when a client ws-request_keyframe
	// arrives before SIP video SSRC/addr/conn are ready. Flushed on ssrc-learn / @switch.
	PendingBrowserKeyframeRequest      bool      `json:"-"`
	PendingBrowserKeyframeRequestAt    time.Time `json:"-"`
	PendingBrowserKeyframeRequestEpoch uint64    `json:"-"`
	// Cached SPS/PPS for video injection (WebRTC→SIP direction, from browser's encoder)
	CachedSPS []byte `json:"-"`
	CachedPPS []byte `json:"-"`
	// Chrome packetization-mode 0 sends every IDR slice as its own NAL type 5.
	// Inject parameter sets once per access unit, and skip that injection when
	// this access unit already forwarded SPS and PPS. A second in-band copy
	// resets TTRS OpenH264 and the old GL uploader reads past the YUV buffer.
	uplinkSPSPPSTimestamp      uint32 `json:"-"`
	uplinkSPSPPSTimestampSet   bool   `json:"-"`
	uplinkParameterObservation uplinkParameterObservation
	uplinkInBandTimestamp      uint32 `json:"-"`
	uplinkInBandTimestampSet   bool   `json:"-"`
	uplinkInBandSPS            bool   `json:"-"`
	uplinkInBandPPS            bool   `json:"-"`
	uplinkSPSWidth             int    `json:"-"`
	uplinkSPSHeight            int    `json:"-"`
	uplinkSPSDimensionBlocked  bool   `json:"-"`
	uplinkSPSDimensionLogged   bool   `json:"-"`
	// uplinkPictureSizeChange is SIP_UPLINK_PICTURE_SIZE_CHANGE. Empty means
	// accept. In accept mode a mid-call size change holds non-IDR video until
	// the first IDR of the new size, which gets the new SPS/PPS in front of it.
	uplinkPictureSizeChange     string    `json:"-"`
	uplinkPictureSizeIDRPending bool      `json:"-"`
	uplinkPictureSizeChangedAt  time.Time `json:"-"`
	uplinkPictureSizeHeld       int       `json:"-"`
	uplinkPictureSizePLIAt      time.Time `json:"-"`
	uplinkPictureSizePLIs       int       `json:"-"`
	// allowNextUplinkPictureSize accepts one SPS size change after an explicit
	// switch/source replacement, then locks that size again.
	allowNextUplinkPictureSize bool      `json:"-"`
	switchKeyframeRequestedAt  time.Time `json:"-"`
	switchKeyframeIDRPending   bool      `json:"-"`
	switchKeyframeBurstGen     uint64    `json:"-"`
	// switchEpochAt is the start of the current source-switch epoch.
	// Only an IDR whose first slice is forwarded at or after this time
	// satisfies the switch. Leftover slices of a pre-switch picture do not.
	switchEpochAt              time.Time     `json:"-"`
	proactivePLIWake           chan struct{} `json:"-"`
	proactiveBrowserPLIInitial time.Duration `json:"-"`
	proactiveBrowserPLISafety  time.Duration `json:"-"`
	sipInfoFIRAt               time.Time     `json:"-"`
	sipAnswerSDP               []byte        `json:"-"`
	// sipMediaLayout is the m-line order of the peer's latest SIP offer
	// (sip_media_layout.go). Under s.mu.
	sipMediaLayout     []SIPMediaSlot     `json:"-"`
	sdpSessionID       int64              `json:"-"`
	sdpSessionVersion  int64              `json:"-"`
	lastWireSIPAnswer  []byte             `json:"-"`
	sipMediaNegotiated bool               `json:"-"`
	sipNegotiatedMedia SIPNegotiatedMedia `json:"-"`
	// auxVideo is the open auxiliary (screen) video stream, or nil
	// (aux_video.go). auxUplinkMid is the WebRTC mid whose incoming track
	// belongs to it. Both under s.mu.
	auxVideo           *AuxVideo                 `json:"-"`
	auxUplinkMid       string                    `json:"-"`
	auxUplinkPC        *webrtc.PeerConnection    `json:"-"`
	auxUplinkSSRC      uint32                    `json:"-"`
	auxUplinkWriteRTCP func([]rtcp.Packet) error `json:"-"`
	auxUplinkIDRCache  *auxUplinkIDRCache        `json:"-"`
	// auxDownlink is the send-only transceiver that carries a received
	// auxiliary stream to the client; auxResume is what the last resume did
	// with the stream (aux_video_downlink_track.go). Both under s.mu.
	auxDownlink           *auxDownlinkTrack               `json:"-"`
	sfuPrimarySink        *primaryVideoAuxSink            `json:"-"`
	sfuMode               bool                            `json:"-"`
	sfuParticipants       map[int]*SFUParticipantStream   `json:"-"`
	sfuDownlinks          map[string]*sfuParticipantTrack `json:"-"`
	sfuScreenUplink       *AuxVideo                       `json:"-"`
	sfuScreenOpenedAt     time.Time                       `json:"-"`
	sfuScreenSlotIndex    int                             `json:"-"`
	sfuScreenSlotSet      bool                            `json:"-"`
	auxResume             AuxResumeOutcome                `json:"-"`
	lastBrowserPLIReason  string                          `json:"-"`
	mode0NeedsIDR         bool                            `json:"-"`
	mode0PLIAt            time.Time                       `json:"-"`
	uplinkStallSince      time.Time                       `json:"-"`
	uplinkStallReason     string                          `json:"-"`
	uplinkStallLogAt      time.Time                       `json:"-"`
	lastBrowserIDRRequest time.Time                       `json:"-"`
	sipInfoFIRRetryGen    uint64                          `json:"-"`
	sipInfoFIRRetryActive bool                            `json:"-"`
	firIDRSliceLog        bool                            `json:"-"`
	firIDRSliceTS         uint32                          `json:"-"`
	firIDRSliceTSSet      bool                            `json:"-"`
	uplinkPictureMu       sync.Mutex                      `json:"-"`
	uplinkPicture         uplinkPictureHold               `json:"-"`
	// SIP-side cached SPS/PPS (SIP→WebRTC direction, from SIP endpoint's encoder)
	// Used to inject parameter sets before keyframes forwarded to browser for decoder recovery.
	SIPCachedSPS             []byte                `json:"-"`
	SIPCachedPPS             []byte                `json:"-"`
	sipSPSPPSFromRTP         bool                  `json:"-"` // True once live SIP RTP populates SPS/PPS; prevents SDP overwrite
	h264AUParameterSetSeeder func(sps, pps []byte) `json:"-"`
	// Last complete SIP→WebRTC IDR. Queue/wait video is often a still with one
	// IDR; if that frame is missed because DTLS/ICE is not writable yet, PLI to
	// Asterisk does not produce another one. Replay this AU onto the WebRTC track.
	sipVideoIDR              *sipVideoIDRCache
	sipVideoIDRReplayPending bool
	sipVideoIDRReplayNotify  chan struct{}
	// iceGraceEpisode counts ICE disconnect episodes so a grace timer only
	// ends the call for the episode that armed it (ice_grace.go).
	iceGraceEpisode uint64
	// iceEndedHandler finishes calls ended by ICE (ice_grace.go).
	iceEndedHandler ICEEndedHandler
	// switchRTPMinPacketDeltaSoftened lowers the stable-window packet count
	// for the current switch recovery only (applyPostGateRecoverySofteningLocked).
	switchRTPMinPacketDeltaSoftened bool
	sipVideoIDRReplayRewriter       func([]*rtp.Packet) []*rtp.Packet
	sipVideoAUNumberer              func(*NormalizedH264AccessUnit)
	MobileScreenRecovery            atomic.Bool `json:"-"`
	videoEgressMu                   sync.Mutex
	// audioEgressMu fences WebRTC audio writes the way videoEgressMu fences
	// video: hold it while detaching audio tracks before a PeerConnection
	// closes. Lock order: videoEgressMu, audioEgressMu, mu.
	audioEgressMu     sync.Mutex
	videoEgressClosed bool
	// @switch controlled SPS/PPS injection (inject 3 copies before each of first 3 IDRs after @switch)
	SwitchSPSPPSInjectRemaining int `json:"-"` // Number of IDR frames left to inject SPS/PPS (0 = disabled, 3 = inject next 3 IDRs)
	// SIP Dialog state for BYE requests
	SIPFromTag       string   `json:"-"` // Our local tag
	SIPToTag         string   `json:"-"` // Remote tag from 200 OK
	SIPRemoteContact string   `json:"-"` // Contact header from 200 OK
	SIPCSeq          int      `json:"-"` // Last CSeq used
	SIPDomain        string   `json:"-"` // SIP domain (dialog state + auth context)
	SIPPort          int      `json:"-"` // SIP port (dialog state + auth context)
	SIPRouteSet      []string `json:"-"` // Route headers from Record-Route (reversed order)
	SIPAdvertiseIP   string   `json:"-"` // Local/public advertise IP selected for this SIP dialog
	Held             bool     `json:"held,omitempty"`
	RemoteHeld       bool     `json:"remoteHeld,omitempty"`
	EndReason        string   `json:"endReason,omitempty"`
	// SIP Codec Payload Types (for RTP rewriting between SIP <-> WebRTC)
	SIPOpusPT                  uint8    `json:"-"` // Opus payload type negotiated with SIP peer (e.g., 107, 111)
	SIPVideoPT                 uint8    `json:"-"` // Video payload type negotiated with SIP peer (e.g., 96, 99, 100, 108)
	SIPVideoCodec              string   `json:"-"` // Canonical SIP/WebRTC video codec ("H264", "VP8", "VP9"); empty defaults to H264
	sipOfferedVideoCodecs      []string `json:"-"` // Ordered supported video codecs from an inbound SIP INVITE
	SIPVideoPacketizationMode  uint8    `json:"-"` // RFC 6184 packetization-mode negotiated with SIP peer (0 or 1, H.264 only)
	webrtcMode0FallbackToMode1 bool     `json:"-"` // True when SIP is mode=0 but WebRTC offer only has mode=1 (forward FU-A directly to avoid >MTU UDP drops)
	AudioCodec                 string   `json:"-"` // Negotiated WebRTC audio codec (e.g., Opus, PCMU)
	VideoCodec                 string   `json:"-"` // Negotiated WebRTC video codec (e.g., H264)
	// Incoming call state
	IncomingSIPTx   interface{} `json:"-"` // Store SIP ServerTransaction for delayed response
	IncomingSIPReq  interface{} `json:"-"` // Store original SIP INVITE Request for 200 OK
	IncomingINVITE  []byte      `json:"-"` // Store incoming INVITE body (SDP offer)
	IncomingFromURI string      `json:"-"` // Caller URI
	IncomingToURI   string      `json:"-"` // Callee URI
	// Outbound call state for CANCEL before a dialog is established.
	OutboundSIPTx          interface{} `json:"-"`
	OutboundSIPReq         interface{} `json:"-"`
	PendingCancelRequested bool        `json:"-"`
	// SIP Authentication Context (independent of WS connection)
	SIPAuthMode              string `json:"-"` // "public" | "trunk" | ""
	SIPAccountKey            string `json:"-"` // For public mode: "username@domain:port"
	SIPTrunkID               int64  `json:"-"` // For trunk mode: trunk ID from DB
	SIPUsername              string `json:"-"` // SIP username (for public mode)
	SIPPassword              string `json:"-"` // SIP password (for public mode, not logged)
	publicAccountRefHeld     bool   `json:"-"` // True while this session owns a public registry refcount
	publicAccountRefReleased bool   `json:"-"` // Latches true on first release so late binds cannot leak
	// Incoming call claim (first-accept-wins)
	IncomingClaimed   bool   `json:"-"` // True if this incoming call has been claimed
	IncomingClaimedBy string `json:"-"` // WS client ID that claimed this call
	// REFER state is local to this dialog and protected by mu.
	referSequence  uint64
	referPending   bool
	referTarget    string
	referCompleted bool
	// Terminal signaling action guard for accept/reject/cancel/timeout/bye races.
	TerminalAction              string                     `json:"-"`
	TerminalActionAt            time.Time                  `json:"-"`
	TerminalReason              string                     `json:"-"`
	OutboundInviteStarted       bool                       `json:"-"`
	LocalICECandidateCount      int                        `json:"-"`
	RemoteICECandidateCount     int                        `json:"-"`
	FirstLocalICECandidateAt    time.Time                  `json:"-"`
	FirstRemoteICECandidateAt   time.Time                  `json:"-"`
	pendingRemoteICE            []webrtc.ICECandidateInit  `json:"-"`
	PendingMidCallRenegotiation *midCallRenegotiationState `json:"-"`
	RemoteAudioDirection        string                     `json:"-"`
	RemoteVideoDirection        string                     `json:"-"`
	MidCallHasActiveVideo       bool                       `json:"-"`
	midCallMediaSeeded          bool                       `json:"-"`
	// sipOfferIncludeVideo is nil until explicitly set. Nil defaults to true so
	// existing callers that build SIP SDP without analyzing the WebRTC offer
	// keep advertising video.
	sipOfferIncludeVideo *bool
	// PLI (Picture Loss Indication) tracking
	PLISent             int           `json:"pliSent"`
	PLIResponse         int           `json:"pliResponse"`
	LastPLISent         time.Time     `json:"-"`
	LastKeyframe        time.Time     `json:"-"`
	AudioRTCPRRCount    atomic.Uint64 `json:"-"`
	AudioRTCPSRCount    atomic.Uint64 `json:"-"`
	VideoRTCPRRCount    atomic.Uint64 `json:"-"`
	VideoRTCPSRCount    atomic.Uint64 `json:"-"`
	sipVideoRTPUnixNano atomic.Int64  `json:"-"`
	// First SIP video RTP packet or RTCP SR/RR. Same freshness rule as
	// remoteVideoSSRCLearnedAt: an earlier uplink IDR does not count.
	sipFarEndVideoSeenUnixNano atomic.Int64 `json:"-"`
	sipVideoRequireHealthyIDR  atomic.Bool  `json:"-"`
	sipVideoHealthyIDR         atomic.Bool  `json:"-"`
	FIRSeq                     uint8        `json:"-"`
	RTPBufferSize              int          `json:"-"` // RTP/RTCP packet buffer size (from Config.RTP.BufferSize, minimum 1500)
	// Video RTP retransmission cache (for WebRTC NACK handling)
	VideoRTPHistoryPackets [][]byte `json:"-"`
	VideoRTPHistorySeq     []uint16 `json:"-"`
	VideoRTPHistorySize    int      `json:"-"`
	// Browser-side NACK dedupe + log throttling (stability/noise control)
	LastBrowserNACKSig    string    `json:"-"`
	LastBrowserNACKAt     time.Time `json:"-"`
	LastNACKHandledLogSig string    `json:"-"`
	LastNACKHandledLogAt  time.Time `json:"-"`
	// Video optimization flags
	// Speech-to-Speech translation pipeline
	Translator                *translator.S2SPipeline   `json:"-"`
	InboundTranslator         *translator.S2SPipeline   `json:"-"`
	TranslatorClient          *translator.Client        `json:"-"`
	TranslatorEnabled         bool                      `json:"-"`
	TranslatorSrcLang         string                    `json:"-"`
	TranslatorTgtLang         string                    `json:"-"`
	TranslatorTTSVoice        string                    `json:"-"`
	InboundTranslatorSrcLang  string                    `json:"-"`
	InboundTranslatorTgtLang  string                    `json:"-"`
	InboundTranslatorTTSVoice string                    `json:"-"`
	TranslationCaptionHandler TranslationCaptionHandler `json:"-"`
	// ICE gathering limits, reused when a replacement PeerConnection is built
	WebRTCICE config.WebRTCICEConfig `json:"-"`
	// Shared Manager-owned DTLS certificate cache and optional ICE muxes
	dtlsCerts *dtlsCertCache `json:"-"`
	iceMux    *iceMuxSet     `json:"-"`
	// Deferred PeerConnection initialization parameters (used by lazy incoming sessions)
	turnConfig config.TURNConfig `json:"-"`
	debugTURN  bool              `json:"-"`
	closed     bool              `json:"-"`
	// Inbound audio gain (SIP → WebRTC)
	InboundGainEnabled bool                        `json:"-"`
	InboundGain        float32                     `json:"-"`
	inboundGainProc    *audio.InboundGainProcessor `json:"-"`
	ctx                context.Context             `json:"-"`
	cancel             context.CancelFunc          `json:"-"`
	videoRTPHistoryMu  sync.RWMutex
	bandwidth          *bandwidthStore
	pacing             videoPacing
	listBridgeSessions func() []*Session
	downlinkRate       downlinkController
	agentRate          agentCeiling
	videoNACKBytes     uint64
	videoRepair        repairBudget
	videoRetries       []packetRetry
	videoOriginalBytes uint64
	liveMedia          liveMediaMetrics
	pcInitMu           sync.Mutex // lock order: pcInitMu before mu
	mu                 sync.RWMutex
}

type TranslationCaptionEvent struct {
	Direction      string
	SourceLang     string
	TargetLang     string
	RecognizedText string
	TranslatedText string
	IsFinal        bool
}

type TranslationCaptionHandler func(TranslationCaptionEvent)

// Snapshot provides a thread-safe view of session metadata for logging.
type Snapshot struct {
	ID                        string
	State                     SessionState
	Direction                 string
	From                      string
	To                        string
	SIPCallID                 string
	RTPPort                   int
	VideoRTPPort              int
	AudioRTCPPort             int
	VideoRTCPPort             int
	SIPOpusPT                 uint8
	SIPVideoPT                uint8
	AudioCodec                string
	VideoCodec                string
	CreatedAt                 time.Time
	UpdatedAt                 time.Time
	TranslatorEnabled         bool
	TranslatorSrcLang         string
	TranslatorTgtLang         string
	TranslatorTTSVoice        string
	InboundTranslatorSrcLang  string
	InboundTranslatorTgtLang  string
	InboundTranslatorTTSVoice string
}

// ObservabilitySnapshot is a lock-protected, low-cost view of counters already
// maintained by the session. It deliberately does not calculate new metrics in
// RTP/RTCP packet loops.
type ObservabilitySnapshot struct {
	Ended            bool
	SessionID        string
	PLISent          int
	PLIResponse      int
	AudioRTCPRR      int
	AudioRTCPSR      int
	VideoRTCPRR      int
	VideoRTCPSR      int
	LastPLISentAt    *time.Time
	LastSipRequestMS int64
	LastKeyframeAt   *time.Time
	MediaForwardOK   bool
	VideoRecoveryOn  bool
}

// Snapshot returns a thread-safe snapshot of session metadata for logging.
func (s *Session) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	audioCodec, videoCodec := resolveMediaCodecs(s.AudioCodec, s.SIPOpusPT, s.VideoCodec, s.SIPVideoCodec, s.SIPVideoPT)

	return Snapshot{
		ID:                        s.ID,
		State:                     s.State,
		Direction:                 s.Direction,
		From:                      s.From,
		To:                        s.To,
		SIPCallID:                 s.SIPCallID,
		RTPPort:                   s.RTPPort,
		VideoRTPPort:              s.VideoRTPPort,
		AudioRTCPPort:             s.AudioRTCPPort,
		VideoRTCPPort:             s.VideoRTCPPort,
		SIPOpusPT:                 s.SIPOpusPT,
		SIPVideoPT:                s.SIPVideoPT,
		AudioCodec:                audioCodec,
		VideoCodec:                videoCodec,
		CreatedAt:                 s.CreatedAt,
		UpdatedAt:                 s.UpdatedAt,
		TranslatorEnabled:         s.TranslatorEnabled,
		TranslatorSrcLang:         s.TranslatorSrcLang,
		TranslatorTgtLang:         s.TranslatorTgtLang,
		TranslatorTTSVoice:        s.TranslatorTTSVoice,
		InboundTranslatorSrcLang:  s.InboundTranslatorSrcLang,
		InboundTranslatorTgtLang:  s.InboundTranslatorTgtLang,
		InboundTranslatorTTSVoice: s.InboundTranslatorTTSVoice,
	}
}

// Observability returns a consistent statistics snapshot for an external
// periodic collector. The caller performs persistence after this lock is
// released.
func (s *Session) Observability() ObservabilitySnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := ObservabilitySnapshot{
		Ended:           s.State == StateEnded,
		SessionID:       s.ID,
		PLISent:         s.PLISent,
		PLIResponse:     s.PLIResponse,
		AudioRTCPRR:     int(s.AudioRTCPRRCount.Load()),
		AudioRTCPSR:     int(s.AudioRTCPSRCount.Load()),
		VideoRTCPRR:     int(s.VideoRTCPRRCount.Load()),
		VideoRTCPSR:     int(s.VideoRTCPSRCount.Load()),
		MediaForwardOK:  s.mediaForwardReady,
		VideoRecoveryOn: s.VideoRecoveryBurstUntil.After(time.Now()),
	}
	if !s.LastSipPLISent.IsZero() {
		result.LastSipRequestMS = s.LastSipPLISent.UnixMilli()
	}
	if !s.LastPLISent.IsZero() {
		at := s.LastPLISent
		result.LastPLISentAt = &at
	}
	if !s.LastKeyframe.IsZero() {
		at := s.LastKeyframe
		result.LastKeyframeAt = &at
	}
	return result
}

// NoteInboundRTCP records report types with atomic increments so packet paths
// remain lock-free and the periodic collector can safely read the totals.
func (s *Session) NoteInboundRTCP(media, report string) {
	switch media + ":" + report {
	case "audio:rr":
		s.AudioRTCPRRCount.Add(1)
	case "audio:sr":
		s.AudioRTCPSRCount.Add(1)
	case "video:rr":
		s.VideoRTCPRRCount.Add(1)
	case "video:sr":
		s.VideoRTCPSRCount.Add(1)
	}
}

// newBaseSession initializes session metadata, buffers, and lifecycle context
// without allocating a Pion PeerConnection or media tracks.
func newBaseSession(id string, cfg *config.Config, turnConfig config.TURNConfig) *Session {
	if cfg == nil {
		cfg = &config.Config{}
	}

	// Initialize buffer size from config with minimum clamp (1500 bytes for MTU safety)
	rtpBufferSize := cfg.RTP.BufferSize
	if rtpBufferSize < 1500 {
		rtpBufferSize = 1500
	}

	burstWindow := time.Duration(cfg.SIP.VideoRecoveryBurstWindowMS) * time.Millisecond
	if burstWindow <= 0 {
		burstWindow = 8 * time.Second
	}
	burstInterval := time.Duration(cfg.SIP.VideoRecoveryBurstIntervalMS) * time.Millisecond
	if burstInterval <= 0 {
		burstInterval = 1000 * time.Millisecond
	}
	burstStale := time.Duration(cfg.SIP.VideoRecoveryBurstStaleMS) * time.Millisecond
	if burstStale <= 0 {
		burstStale = 4000 * time.Millisecond
	}
	burstFIRStale := time.Duration(cfg.SIP.VideoRecoveryBurstFIRStaleMS) * time.Millisecond
	if burstFIRStale <= 0 {
		burstFIRStale = 7000 * time.Millisecond
	}

	now := time.Now()
	session := &Session{
		ID:                                   id,
		State:                                StateNew,
		CreatedAt:                            now,
		UpdatedAt:                            now,
		RTPBufferSize:                        rtpBufferSize,
		SIPVideoPacketizationMode:            1,
		SwitchSPSPPSInjectRemaining:          0, // 0 = disabled, will be set to 3 when @switch message is received
		VideoRTCPSource:                      "unknown",
		VideoFeedbackTransport:               cfg.SIP.VideoFeedbackTransport,
		SymmetricRTPTrustUntil:               now.Add(symmetricRTPTrustWindow),
		VideoRecoveryBurstEnabled:            cfg.SIP.VideoRecoveryBurstEnabled,
		VideoRecoveryBurstWindow:             burstWindow,
		VideoRecoveryBurstInterval:           burstInterval,
		VideoRecoveryBurstStale:              burstStale,
		VideoRecoveryBurstFIRStale:           burstFIRStale,
		SwitchVideoTransitionMode:            cfg.SIP.SwitchVideoTransitionMode,
		SwitchVideoBlackoutEnabled:           cfg.SIP.SwitchVideoBlackoutEnabled,
		SwitchVideoRTPStabilityEnabled:       cfg.SIP.SwitchVideoRTPStabilityEnabled,
		SwitchVideoRTPMinPacketDelta:         cfg.SIP.SwitchVideoRTPMinPacketDelta,
		SwitchVideoRTPMaxGapDelta:            cfg.SIP.SwitchVideoRTPMaxGapDelta,
		SwitchVideoRTPMaxMissingDelta:        cfg.SIP.SwitchVideoRTPMaxMissingDelta,
		SwitchVideoRTPMaxOutOfOrderDelta:     cfg.SIP.SwitchVideoRTPMaxOutOfOrderDelta,
		SwitchVideoRTPMaxReorderDropDelta:    cfg.SIP.SwitchVideoRTPMaxReorderDropDelta,
		SwitchVideoRTPMaxReorderTimeoutDelta: cfg.SIP.SwitchVideoRTPMaxReorderTimeoutDelta,
		VideoRTPDisorderMonitorEnabled:       cfg.SIP.VideoRTPDisorderMonitorEnabled,
		VideoRTPDisorderMinPacketDelta:       cfg.SIP.VideoRTPDisorderMinPacketDelta,
		VideoRTPDisorderMaxGapDelta:          cfg.SIP.VideoRTPDisorderMaxGapDelta,
		VideoRTPDisorderMaxMissingDelta:      cfg.SIP.VideoRTPDisorderMaxMissingDelta,
		VideoRTPDisorderMaxOutOfOrderDelta:   cfg.SIP.VideoRTPDisorderMaxOutOfOrderDelta,
		VideoRTPDisorderMaxReorderTimeout:    cfg.SIP.VideoRTPDisorderMaxReorderTimeout,
		VideoRTPDisorderConsecutiveWindows:   cfg.SIP.VideoRTPDisorderConsecutiveWindows,
		VideoRTPDisorderLogInterval:          time.Duration(cfg.SIP.VideoRTPDisorderLogIntervalMS) * time.Millisecond,
		VideoRTPDisorderContainmentEnabled:   cfg.SIP.VideoRTPDisorderContainmentEnabled,
		VideoRTPDisorderContainmentDuration:  time.Duration(cfg.SIP.VideoRTPDisorderContainmentMS) * time.Millisecond,
		VideoAUNormalizeEnabled:              cfg.SIP.VideoAUNormalizeEnabled,
		SwitchVideoGateMinIDRPackets:         cfg.SIP.SwitchVideoGateMinIDRPackets,
		VideoReorderPacing:                   time.Duration(cfg.SIP.VideoReorderPacingMS) * time.Millisecond,
		sipKeyframeRequestMode:               cfg.SIP.KeyframeRequestMode,
		sipRTCPFBMinInterval:                 time.Duration(cfg.SIP.RTCPFBMinIntervalMS) * time.Millisecond,
		sipRTCPFBGuard:                       time.Duration(cfg.SIP.RTCPFBGuardMS) * time.Millisecond,
		uplinkPictureSizeChange:              cfg.SIP.UplinkPictureSizeChange,
		proactiveBrowserPLIInitial:           time.Duration(cfg.SIP.ProactiveBrowserPLIInitialMS) * time.Millisecond,
		proactiveBrowserPLISafety:            time.Duration(cfg.SIP.ProactiveBrowserPLISafetyMS) * time.Millisecond,
		VideoTimestampJumpPLI:                cfg.SIP.VideoTimestampJumpPLI,
		VideoSameTSReuse:                     cfg.SIP.VideoSameTSReuse,
		sipVideoTSRebase:                     cfg.SIP.VideoTSRebase,
		sipVideoTSBase:                       cfg.SIP.VideoTSBase,
		VideoSuppressEarlyMedia:              cfg.SIP.VideoSuppressEarlyMedia,
		WebRTCTWCCEnabled:                    cfg.SIP.WebRTCTWCCEnabled,
		debugVideoPackets:                    cfg.SIP.DebugVideoPackets,
		WebRTCICE:                            cfg.SIP.WebRTCICE,
		turnConfig:                           turnConfig,
		debugTURN:                            cfg.API.DebugTURN,
		SwitchVideoGateFailOpen:              time.Duration(cfg.SIP.SwitchVideoGateFailOpenMS) * time.Millisecond,
		SwitchVideoGateFailOpenCap:           time.Duration(cfg.SIP.SwitchVideoGateFailOpenCapMS) * time.Millisecond,
		sipVideoIDRReplayNotify:              make(chan struct{}, 1),
	}
	session.initVideoRTPHistory()
	session.ctx, session.cancel = context.WithCancel(context.Background())
	return session
}

// NewIncomingSession creates a session for an incoming SIP call without
// allocating a Pion PeerConnection, DTLS certificate, ICE agent, or media tracks.
// Call EnsurePeerConnection when a WebSocket/REST offer actually arrives.
func NewIncomingSession(id string, cfg *config.Config, turnConfig config.TURNConfig) (*Session, error) {
	return newBaseSession(id, cfg, turnConfig), nil
}

// NewSession creates a new session with an initialized WebRTC peer connection.
func NewSession(id string, cfg *config.Config, turnConfig config.TURNConfig) (*Session, error) {
	session := newBaseSession(id, cfg, turnConfig)
	if err := session.EnsurePeerConnection(); err != nil {
		session.Close()
		return nil, err
	}
	return session, nil
}

// HasPeerConnection reports whether a WebRTC PeerConnection is currently attached.
func (s *Session) HasPeerConnection() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.PeerConnection != nil
}

// IsClosed reports whether the session has ended or been detached/closed.
func (s *Session) IsClosed() bool {
	if s == nil {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isClosedLocked()
}

func (s *Session) isClosedLocked() bool {
	if s.State == StateEnded || s.closed {
		return true
	}
	if s.ctx != nil && s.ctx.Err() != nil {
		return true
	}
	return false
}

// Close ends the session, closes media transports, and detaches/closes any
// attached PeerConnection. Safe to call multiple times or before EnsurePeerConnection.
func (s *Session) Close() {
	if s == nil {
		return
	}
	s.SetState(StateEnded)
	s.CloseMediaTransports()
	ClosePeerConnectionAsync(s.DetachPeerConnection(), s.ID)
}

// EnsurePeerConnection lazily allocates and wires the session's Pion PeerConnection,
// audio/video tracks, and WebRTC callbacks on first call. It is idempotent and safe
// for concurrent callers, and refuses allocation if the session has already ended/closed.
func (s *Session) EnsurePeerConnection() error {
	if s == nil {
		return fmt.Errorf("session is nil")
	}

	// Fast path: already initialized or already closed.
	s.mu.RLock()
	if s.PeerConnection != nil {
		s.mu.RUnlock()
		return nil
	}
	if s.isClosedLocked() {
		id := s.ID
		s.mu.RUnlock()
		return fmt.Errorf("session %s is closed", id)
	}
	s.mu.RUnlock()

	s.pcInitMu.Lock()
	defer s.pcInitMu.Unlock()

	return s.initPeerConnectionLocked()
}

func (s *Session) getDTLSCertificate() (webrtc.Certificate, bool) {
	if s == nil {
		return webrtc.Certificate{}, false
	}
	s.mu.RLock()
	cache := s.dtlsCerts
	s.mu.RUnlock()
	if cache == nil {
		return webrtc.Certificate{}, false
	}
	return cache.Get()
}

// initPeerConnectionLocked constructs and installs the initial PeerConnection while
// s.pcInitMu is held (s.mu is NOT held across Pion construction).
func (s *Session) initPeerConnectionLocked() error {
	s.mu.RLock()
	if s.PeerConnection != nil {
		s.mu.RUnlock()
		return nil
	}
	if s.isClosedLocked() {
		id := s.ID
		s.mu.RUnlock()
		return fmt.Errorf("session %s is closed", id)
	}
	id := s.ID
	turnConfig := s.turnConfig
	twccEnabled := s.WebRTCTWCCEnabled
	iceCfg := s.WebRTCICE
	iceMux := s.iceMux
	debugTURN := s.debugTURN
	s.mu.RUnlock()

	// Build ICE servers configuration
	iceServers := pkg_webrtc.BuildICEServers(turnConfig)

	var delivery *downlinkTWCC
	if twccEnabled {
		delivery = &downlinkTWCC{}
	}
	api, err := newGatewayWebRTCAPIWithMux(twccEnabled, id, iceCfg, iceMux, delivery)
	if err != nil {
		return fmt.Errorf("failed to create WebRTC API: %w", err)
	}
	fmt.Printf("[%s] webrtc_api twcc=%v %s\n", id, twccEnabled, iceCfg.Summary())

	// Create WebRTC peer connection using custom API
	webrtcConfig := webrtc.Configuration{
		ICEServers: iceServers,
	}
	if cert, ok := s.getDTLSCertificate(); ok {
		webrtcConfig.Certificates = []webrtc.Certificate{cert}
	}

	peerConnection, err := api.NewPeerConnection(webrtcConfig)
	if err != nil {
		return fmt.Errorf("failed to create peer connection: %w", err)
	}

	// Create audio track (Opus passthrough with automatic RFC 2198 RED
	// wrapping when the WebRTC peer negotiates audio/red).
	audioTrack := newRedAudioTrack(
		"audio",
		fmt.Sprintf("pion-audio-%s", id),
	)

	// Add audio track to peer connection
	audioSender, err := peerConnection.AddTrack(audioTrack)
	if err != nil {
		_ = peerConnection.Close()
		return fmt.Errorf("failed to add audio track: %w", err)
	}

	// Create video track (H.264 for SIP compatibility) with dynamic PayloadType
	// pinning so mid-call in-place renegotiations never leave camera RTP stamped
	// with a retired payload type.
	videoTrack := newPinnedVideoTrack(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000},
		"video",
		fmt.Sprintf("pion-video-%s", id),
	)

	// Add video track to peer connection
	videoSender, err := peerConnection.AddTrack(videoTrack)
	if err != nil {
		_ = peerConnection.Close()
		return fmt.Errorf("failed to add video track: %w", err)
	}

	// Register callbacks before publishing the PeerConnection on s so any caller
	// that observes s.PeerConnection != nil immediately gets complete handlers.
	s.attachInitialPeerConnectionCallbacks(peerConnection, id, debugTURN)

	s.mu.Lock()
	if s.isClosedLocked() {
		s.mu.Unlock()
		_ = peerConnection.Close()
		return fmt.Errorf("session %s is closed", id)
	}
	if s.PeerConnection != nil {
		s.mu.Unlock()
		_ = peerConnection.Close()
		return nil
	}
	s.PeerConnection = peerConnection
	s.pacing.audio.Store(nil)
	s.pacing.delivery.Store(delivery)
	s.pacing.audioDue.Store(0)
	s.AudioTrack = audioTrack
	s.VideoTrack = videoTrack
	s.UpdatedAt = time.Now()
	s.mu.Unlock()

	// Read browser RTCP for our tracks (PLI/FIR/NACK on video). Shared with
	// replacement PeerConnections (browser_rtcp.go).
	go s.drainSenderRTCP(audioSender, peerConnection)
	go s.readVideoSenderRTCP(videoSender)

	return nil
}

func (s *Session) attachInitialPeerConnectionCallbacks(peerConnection *webrtc.PeerConnection, id string, debugTURN bool) {
	// Set up TURN/ICE debug logging if enabled
	if debugTURN {
		// Log ICE gathering state changes
		peerConnection.OnICEGatheringStateChange(func(state webrtc.ICEGatheringState) {
			fmt.Printf("[%s] 🧊 ICE Gathering State: %s\n", id, state.String())
		})
	}

	// Always count candidates so terminal diagnostics remain useful even when
	// verbose TURN logging is disabled.
	candidateLog := newLocalCandidateLog(id, "initial")
	peerConnection.OnICECandidate(func(candidate *webrtc.ICECandidate) {
		candidateLog.Observe(candidate)
		s.forwardInitialICE(peerConnection, candidate)
		if candidate == nil {
			if debugTURN {
				fmt.Printf("[%s] 🧊 ICE Candidate gathering complete\n", id)
			}
			return
		}
		count, elapsed := s.RecordLocalICECandidate()
		if debugTURN {
			fmt.Printf("[%s] 🧊 ICE Candidate: type=%s address=%s:%d protocol=%s count=%d elapsed=%s\n",
				id, candidate.Typ.String(), candidate.Address, candidate.Port, candidate.Protocol.String(), count, elapsed)
		}
	})

	// Set ICE connection state change handler
	peerConnection.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			s.VideoStage("connected")
		}
	})
	peerConnection.OnICEConnectionStateChange(func(connectionState webrtc.ICEConnectionState) {
		fmt.Printf("[%s] ICE Connection State: %s\n", id, connectionState.String())
		if connectionState == webrtc.ICEConnectionStateConnected || connectionState == webrtc.ICEConnectionStateFailed {
			logICECandidatePairDiagnostics(id, peerConnection, connectionState.String())
		}

		s.mu.Lock()
		if !iceCallbackIsForCurrentPeerConnection(s.PeerConnection, peerConnection) {
			s.mu.Unlock()
			fmt.Printf("[%s] 🧊 ICE %s ignored on replaced PeerConnection\n", id, connectionState.String())
			return
		}
		s.UpdatedAt = time.Now()
		startRecoveryBurstReason := ""
		replayIDRReason := ""
		wakeProactivePLI := false
		var afterICEEnded func()
		isTerminalCleanup := isTerminalCleanupState(s.State, s.TerminalAction)

		switch connectionState {
		case webrtc.ICEConnectionStateConnected:
			s.insights.ice.CompareAndSwap(0, time.Now().UnixMilli())
			// Log selected candidate pair if TURN debug is enabled
			if debugTURN {
				// Use GetStats to find the selected candidate pair (nominated and succeeded)
				stats := peerConnection.GetStats()
				var selectedPair *webrtc.ICECandidatePairStats
				var localCandidate *webrtc.ICECandidateStats
				var remoteCandidate *webrtc.ICECandidateStats

				// Find the nominated candidate pair (selected pair)
				for _, stat := range stats {
					if pairStats, ok := stat.(webrtc.ICECandidatePairStats); ok {
						if pairStats.Nominated {
							selectedPair = &pairStats
							break
						}
					}
				}

				if selectedPair != nil {
					// Look up local and remote candidate stats
					for _, stat := range stats {
						if candidateStats, ok := stat.(webrtc.ICECandidateStats); ok {
							if candidateStats.ID == selectedPair.LocalCandidateID {
								localCandidate = &candidateStats
							}
							if candidateStats.ID == selectedPair.RemoteCandidateID {
								remoteCandidate = &candidateStats
							}
							if localCandidate != nil && remoteCandidate != nil {
								break
							}
						}
					}

					if localCandidate != nil && remoteCandidate != nil {
						localType := localCandidate.CandidateType.String()
						remoteType := remoteCandidate.CandidateType.String()
						isUsingTURN := localCandidate.CandidateType == webrtc.ICECandidateTypeRelay || remoteCandidate.CandidateType == webrtc.ICECandidateTypeRelay
						turnIndicator := ""
						if isUsingTURN {
							turnIndicator = " ✅ TURN RELAY ACTIVE"
						}
						fmt.Printf("[%s] 🧊 Selected Candidate Pair:%s\n", id, turnIndicator)
						fmt.Printf("[%s]   Local:  type=%s address=%s:%d protocol=%s\n", id, localType, localCandidate.IP, localCandidate.Port, localCandidate.Protocol)
						fmt.Printf("[%s]   Remote: type=%s address=%s:%d protocol=%s\n", id, remoteType, remoteCandidate.IP, remoteCandidate.Port, remoteCandidate.Protocol)
					}
				}
			}

			// Call-progress state must follow SIP answer, not ICE readiness.
			// Only restore active when recovering from a post-answer ICE reconnect.
			nextState, recoveryReason, stateChanged := ApplyICEConnectedCallProgress(s.State)
			if stateChanged {
				s.State = nextState
				fmt.Printf("[%s] ✅ ICE reconnected - resuming call\n", id)
			} else if recoveryReason == "initial-call" {
				fmt.Printf("[%s] ✅ ICE connected - starting initial call recovery burst (call state=%s)\n", id, s.State)
			}
			if recoveryReason != "" {
				startRecoveryBurstReason = recoveryReason
			}
			immediateICEConnectedFIR := s.RemoteVideoSSRC != 0 && s.LastKeyframe.IsZero()
			replayIDRReason = "ice-connected"
			wakeProactivePLI = true
			go func(sendImmediateFIR bool) {
				fmt.Printf("[%s] 🚀 ICE Connected - Sending conservative FIR + PLI startup recovery (immediateFIR=%v)\n", id, sendImmediateFIR)
				if !sendImmediateFIR {
					time.Sleep(150 * time.Millisecond)
				}
				if s.GetState() == StateEnded {
					return
				}
				if sendImmediateFIR {
					s.RequestSIPVideoIDRReplay("ice-connected")
				} else {
					s.RequestSIPVideoIDRReplay("ice-startup-retry")
				}
				s.SendFIRToAsterisk()
				time.Sleep(250 * time.Millisecond)
				if s.GetState() == StateEnded {
					return
				}
				s.SendPLIToAsteriskForced("ice-connected")
				if skip, _ := s.SkipUplinkKeyframeRequest("startup", time.Now()); !skip {
					s.SendPLItoWebRTC()
				}
			}(immediateICEConnectedFIR)

		case webrtc.ICEConnectionStateDisconnected, webrtc.ICEConnectionStateClosed:
			if isTerminalCleanup {
				fmt.Printf("[%s] 🧊 ICE %s ignored during terminal cleanup (state=%s action=%s)\n", id, connectionState.String(), s.State, s.TerminalAction)
				break
			}

			// Keep session/media endpoints alive during transient ICE transitions.
			// This allows WS resume + renegotiation to recover without losing SIP RTP sockets.
			if s.enterICEReconnectGraceLocked(iceReconnectGracePeriod, connectionState.String()) {
				startRecoveryBurstReason = "ice-reconnecting"
			}

		case webrtc.ICEConnectionStateFailed:
			if isTerminalCleanup {
				fmt.Printf("[%s] 🧊 ICE failed ignored during terminal cleanup (state=%s action=%s)\n", id, s.State, s.TerminalAction)
				break
			}
			// ICE failed is truly terminal - end immediately. Preserve the
			// machine-readable cause so the API can distinguish pre-SIP failure
			// from SIP cancellation after an INVITE has started.
			s.TerminalReason = "ice_failed"
			afterICEEnded = s.endForICELocked("ice_failed")
		}
		s.mu.Unlock()
		runICEEndedHook(afterICEEnded)
		if replayIDRReason != "" {
			s.RequestSIPVideoIDRReplay(replayIDRReason)
		}
		if startRecoveryBurstReason != "" {
			s.StartVideoRecoveryBurst(startRecoveryBurstReason)
		}
		if wakeProactivePLI {
			s.signalProactivePLIWake()
		}
	})

	// Set OnTrack handler to forward WebRTC RTP → Asterisk
	peerConnection.OnTrack(func(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
		// A track on the auxiliary media section is a separate stream with
		// its own SIP port and SSRC. It must not enter the camera's path.
		if s.routeAuxUplinkTrack(peerConnection, track, receiver) {
			return
		}
		kind := track.Kind().String()
		codec := track.Codec()
		s.SetMediaCodec(kind, codec.MimeType)
		fmt.Printf("[%s] 🎬 OnTrack: kind=%s mime=%s pt=%d ssrc=%d clockRate=%d fmtp=%q\n",
			id, kind, codec.MimeType, track.PayloadType(), track.SSRC(), codec.ClockRate, codec.SDPFmtpLine)

		// Extra logging for video codec
		if kind == "video" {
			fmt.Printf("[%s] 🎬 WebRTC video codec details: %s (fmtp: %s)\n", id, codec.MimeType, codec.SDPFmtpLine)
			s.signalProactivePLIWake()
		}

		// Cache SPS/PPS if available (for Video)
		if kind == "video" {
			params := track.Codec().SDPFmtpLine
			if strings.Contains(params, "sprop-parameter-sets") {
				for _, param := range strings.Split(params, ";") {
					param = strings.TrimSpace(param)
					if strings.HasPrefix(param, "sprop-parameter-sets=") {
						sets := strings.Split(strings.TrimPrefix(param, "sprop-parameter-sets="), ",")
						if len(sets) >= 1 {
							sps, err := base64.StdEncoding.DecodeString(sets[0])
							if err == nil {
								s.mu.Lock()
								s.CachedSPS = sps
								s.mu.Unlock()
								fmt.Printf("[%s] 💾 Cached SPS from SDP (%d bytes)\n", id, len(sps))
							}
						}
						if len(sets) >= 2 {
							pps, err := base64.StdEncoding.DecodeString(sets[1])
							if err == nil {
								s.mu.Lock()
								s.CachedPPS = pps
								s.mu.Unlock()
								fmt.Printf("[%s] 💾 Cached PPS from SDP (%d bytes)\n", id, len(pps))
							}
						}
					}
				}
			}
		}

		// 1. Read receiver RTCP (sender reports and any routed feedback)
		go s.readReceiverRTCP(receiver, kind)

		// 2. Start goroutine to forward RTP packets to Asterisk
		go s.forwardRTPToAsteriskWithReceiver(track, receiver, kind)
	})
}

// SetCallInfo sets call information for a session
func (s *Session) SetCallInfo(direction, from, to, sipCallID string) {
	s.mu.Lock()
	s.Direction = direction
	s.From = from
	s.To = to
	s.SIPCallID = sipCallID
	s.UpdatedAt = time.Now()
	started, startedAt := s.beginCallTelemetryLocked(s.UpdatedAt)
	s.mu.Unlock()
	if started {
		s.emitCallStartedTelemetry(direction, startedAt)
	}
}

// SetIncomingInvite stores incoming INVITE metadata (thread-safe)
func (s *Session) SetIncomingInvite(tx interface{}, req interface{}, invite []byte, fromURI, toURI string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.IncomingSIPTx = tx
	s.IncomingSIPReq = req
	s.IncomingINVITE = invite
	s.IncomingFromURI = fromURI
	s.IncomingToURI = toURI
	s.UpdatedAt = time.Now()
}

// UpdateIncomingInviteTransaction updates transaction/request references for retransmissions (thread-safe)
func (s *Session) UpdateIncomingInviteTransaction(tx interface{}, req interface{}, invite []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.IncomingSIPTx = tx
	s.IncomingSIPReq = req
	s.IncomingINVITE = invite
	s.UpdatedAt = time.Now()
}

// GetIncomingInviteRequest returns the stored INVITE request (thread-safe)
func (s *Session) GetIncomingInviteRequest() interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.IncomingSIPReq
}

// GetIncomingInvite returns stored INVITE metadata (thread-safe).
// invite is copied to avoid races.
func (s *Session) GetIncomingInvite() (interface{}, interface{}, []byte, string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	inviteCopy := make([]byte, len(s.IncomingINVITE))
	copy(inviteCopy, s.IncomingINVITE)
	return s.IncomingSIPTx, s.IncomingSIPReq, inviteCopy, s.IncomingFromURI, s.IncomingToURI
}

// ClearIncomingInvite clears stored INVITE state (thread-safe).
func (s *Session) ClearIncomingInvite() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.IncomingSIPTx = nil
	s.IncomingSIPReq = nil
	s.IncomingINVITE = nil
	s.IncomingFromURI = ""
	s.IncomingToURI = ""
	s.UpdatedAt = time.Now()
}

// SetOutboundInvite stores outbound INVITE metadata used to CANCEL a pending call.
func (s *Session) SetOutboundInvite(tx interface{}, req interface{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.OutboundSIPTx = tx
	s.OutboundSIPReq = req
	s.UpdatedAt = time.Now()
}

// GetOutboundInvite returns stored outbound INVITE metadata.
func (s *Session) GetOutboundInvite() (interface{}, interface{}) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.OutboundSIPTx, s.OutboundSIPReq
}

// ClearOutboundInvite clears outbound INVITE metadata.
func (s *Session) ClearOutboundInvite() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.OutboundSIPTx = nil
	s.OutboundSIPReq = nil
	s.UpdatedAt = time.Now()
}

// MarkPendingCancelRequested marks an outbound pending INVITE as locally canceled.
func (s *Session) MarkPendingCancelRequested() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PendingCancelRequested = true
	s.UpdatedAt = time.Now()
}

// IsPendingCancelRequested reports whether the local client canceled a pending outbound INVITE.
func (s *Session) IsPendingCancelRequested() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.PendingCancelRequested
}

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.ctx == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return s.ctx.Done()
}

// DebugVideoPackets reports whether DEBUG_VIDEO_PACKETS is enabled for this session.
func (s *Session) DebugVideoPackets() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.debugVideoPackets
}

// SetWriteWebRTCRTCPForTest installs a test RTCP writer hook on the session.
func (s *Session) SetWriteWebRTCRTCPForTest(fn func([]rtcp.Packet) error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.writeWebRTCRTCP = fn
	s.mu.Unlock()
}

// TryClaimIncoming attempts to claim an incoming call (first-accept-wins).
// Returns true if successfully claimed, or if this client already owns the claim.
// Returns false if another client already claimed it.
func (s *Session) TryClaimIncoming(clientID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.IncomingClaimed {
		return s.IncomingClaimedBy == clientID
	}

	s.IncomingClaimed = true
	s.IncomingClaimedBy = clientID
	s.UpdatedAt = time.Now()
	return true
}

// IncomingClaimOwner returns the WS client claim id that won this incoming
// session, or empty if it is still unclaimed.
func (s *Session) IncomingClaimOwner() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.IncomingClaimed {
		return ""
	}
	return s.IncomingClaimedBy
}

// TryBeginTerminalAction atomically claims the signaling path that ends or
// consumes the pending SIP transaction. It returns false when another action won.
func (s *Session) TryBeginTerminalAction(action string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.TerminalAction != "" {
		return false
	}
	now := time.Now()
	s.TerminalAction = action
	s.TerminalActionAt = now
	s.PendingMidCallRenegotiation = nil
	s.UpdatedAt = now
	return true
}

// TryBeginIncomingTerminalAction is TryBeginTerminalAction for a ringing
// incoming call: it also requires StateIncoming under the same lock, so a
// caller cancel or ring timeout that read StateIncoming earlier cannot end a
// call that an accept has since answered.
func (s *Session) TryBeginIncomingTerminalAction(action string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.State != StateIncoming || s.TerminalAction != "" {
		return false
	}
	now := time.Now()
	s.TerminalAction = action
	s.TerminalActionAt = now
	s.PendingMidCallRenegotiation = nil
	s.UpdatedAt = now
	return true
}

// ClearTerminalAction releases the guard after a non-terminal transition such
// as a successful accept into an active dialog.
func (s *Session) ClearTerminalAction() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TerminalAction = ""
	s.TerminalActionAt = time.Time{}
	s.UpdatedAt = time.Now()
}

// GetTerminalAction returns the action that currently owns the terminal guard.
func (s *Session) GetTerminalAction() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.TerminalAction
}

// SetSIPAuthContext sets the SIP authentication context for this session (thread-safe).
// For public mode: mode="public", accountKey="user@domain" (hostname) or "user@ip:port" (IP literal), domain, username, password, port
// For trunk mode: mode="trunk", trunkID=<id>
func (s *Session) SetSIPAuthContext(mode string, accountKey string, trunkID int64, domain string, username string, password string, port int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SIPAuthMode = mode
	s.SIPAccountKey = accountKey
	s.SIPTrunkID = trunkID
	s.SIPDomain = domain
	s.SIPUsername = username
	s.SIPPassword = password
	s.SIPPort = port
	if mode == "public" && accountKey != "" && !s.publicAccountRefReleased {
		s.publicAccountRefHeld = true
	} else if mode != "public" || accountKey == "" {
		s.publicAccountRefHeld = false
	}
	s.UpdatedAt = time.Now()
}

// BindPublicAccountKeyIfActive atomically binds a registered public account key
// onto an active session and marks the public registry refcount as owned by
// this session. Returns false if the session has already been canceled, ended,
// claimed by a terminal action, or had its public refcount released.
func (s *Session) BindPublicAccountKeyIfActive(accountKey string) bool {
	if s == nil || accountKey == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.PendingCancelRequested || s.State == StateEnded || s.TerminalAction != "" || s.publicAccountRefReleased {
		return false
	}
	s.SIPAuthMode = "public"
	s.SIPAccountKey = accountKey
	s.publicAccountRefHeld = true
	s.UpdatedAt = time.Now()
	return true
}

// TakePublicAccountKeyForRelease atomically marks this session's public account
// refcount as released and returns the bound account key at most once. Subsequent
// calls return "", and subsequent BindPublicAccountKeyIfActive calls return false.
func (s *Session) TakePublicAccountKeyForRelease() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.publicAccountRefReleased = true
	if !s.publicAccountRefHeld {
		return ""
	}
	s.publicAccountRefHeld = false
	if s.SIPAuthMode != "public" || s.SIPAccountKey == "" {
		return ""
	}
	return s.SIPAccountKey
}

// GetSIPAuthContext returns the SIP authentication context (thread-safe).
func (s *Session) GetSIPAuthContext() (mode string, accountKey string, trunkID int64, domain string, username string, password string, port int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.SIPAuthMode, s.SIPAccountKey, s.SIPTrunkID, s.SIPDomain, s.SIPUsername, s.SIPPassword, s.SIPPort
}

// UpdateFromTo updates From/To only when provided (thread-safe)
func (s *Session) UpdateFromTo(fromURI, toURI string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fromURI != "" {
		s.From = fromURI
	}
	if toURI != "" {
		s.To = toURI
	}
	s.UpdatedAt = time.Now()
}

// GetFromTo returns current From/To (thread-safe)
func (s *Session) GetFromTo() (string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.From, s.To
}

// GetCallInfo returns direction, from, to, sipCallID (thread-safe)
func (s *Session) GetCallInfo() (string, string, string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Direction, s.From, s.To, s.SIPCallID
}

// ChatMessageDestination is the agent SIP user for public/VRI chat relay
// after @switch or an explicit send_message destination. It is not used to
// rewrite Electron/agent SIP MESSAGE routing.
func (s *Session) ChatMessageDestination() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if user := strings.TrimSpace(s.MessageRemoteUser); user != "" && !strings.EqualFold(user, "force send PLI") {
		return user
	}
	agent := strings.TrimSpace(s.SwitchTargetAgent)
	if agent == "" || strings.EqualFold(agent, "force send PLI") {
		return ""
	}
	return agent
}

func (s *Session) SetMessageRemoteUser(user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.MessageRemoteUser = strings.TrimSpace(user)
}

// CopyIncomingInviteFrom copies incoming INVITE state from another session (thread-safe)
func (s *Session) CopyIncomingInviteFrom(source *Session) {
	if source == nil {
		return
	}
	_tx, _req, invite, fromURI, toURI := source.GetIncomingInvite()
	s.SetIncomingInvite(_tx, _req, invite, fromURI, toURI)
	started, active, setupRecorded, startedAt, activeAt := source.transferCallTelemetry()
	s.mu.Lock()
	if started && !s.telemetryCallStarted {
		s.telemetryCallStarted = true
		s.telemetryCallActive = active
		s.telemetrySetupRecorded = setupRecorded
		s.telemetryCallStartedAt = startedAt
		s.telemetryCallActiveAt = activeAt
	}
	s.mu.Unlock()
}

func (s *Session) transferCallTelemetry() (started, active, setupRecorded bool, startedAt, activeAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.telemetryCallStarted {
		s.telemetryTransferred = true
	}
	return s.telemetryCallStarted, s.telemetryCallActive, s.telemetrySetupRecorded, s.telemetryCallStartedAt, s.telemetryCallActiveAt
}

func (s *Session) beginCallTelemetryLocked(now time.Time) (bool, time.Time) {
	if s.telemetryCallStarted || s.telemetryTransferred || (s.Direction != "inbound" && s.Direction != "outbound") {
		return false, time.Time{}
	}
	if s.State != StateIncoming && s.State != StateConnecting && s.State != StateRinging && s.State != StateActive {
		return false, time.Time{}
	}
	s.telemetryCallStarted = true
	s.telemetryCallActive = true
	s.telemetryCallStartedAt = now
	return true, now
}

func (s *Session) emitCallStartedTelemetry(direction string, _ time.Time) {
	_ = telemetry.Log(context.Background(), telemetry.LogEvent{Severity: telemetry.SeverityInfo, Component: "call", Name: "call.started", Outcome: "success", Reason: "none", Correlation: telemetry.Correlation{SessionID: s.ID}})
}

// CopyCallInfoFrom copies direction/from/to/sipCallID from another session (thread-safe)
func (s *Session) CopyCallInfoFrom(source *Session) {
	if source == nil {
		return
	}
	direction, from, to, sipCallID := source.GetCallInfo()
	s.SetCallInfo(direction, from, to, sipCallID)
}

// HasDialogState returns true if SIP dialog tags are set (thread-safe)
func (s *Session) HasDialogState() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.SIPFromTag != "" && s.SIPToTag != ""
}

// CompleteAnsweredDialogTags lets an inbound ACK fill one missing tag
// only when the other already identifies our answered dialog. Preserve
// the INVITE's routing, CSeq and contact, even for a retransmitted ACK.
func (s *Session) CompleteAnsweredDialogTags(callID, local, remote string) bool {
	if callID == "" || local == "" || remote == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.State != StateActive || s.answeredAt.IsZero() || s.Direction != "inbound" || s.SIPCallID != callID ||
		(s.TerminalAction != "" && s.TerminalAction != "accept") {
		return false
	}
	switch {
	case s.SIPFromTag == local && s.SIPToTag == "":
		s.SIPToTag = remote
	case s.SIPToTag == remote && s.SIPFromTag == "":
		s.SIPFromTag = local
	default:
		return false
	}
	s.UpdatedAt = time.Now()
	return true
}

// GetSIPDialogState returns dialog metadata (thread-safe).
func (s *Session) GetSIPDialogState() (fromTag, toTag, remoteContact string, routeSet []string, cseq int, domain string, port int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	routeCopy := make([]string, len(s.SIPRouteSet))
	copy(routeCopy, s.SIPRouteSet)
	return s.SIPFromTag, s.SIPToTag, s.SIPRemoteContact, routeCopy, s.SIPCSeq, s.SIPDomain, s.SIPPort
}

// NextSIPCSeq increments and returns the next CSeq (thread-safe).
func (s *Session) NextSIPCSeq() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SIPCSeq++
	return s.SIPCSeq
}

// SetSIPDialogState sets the SIP dialog state for BYE requests
func (s *Session) SetSIPDialogState(fromTag, toTag, remoteContact, domain string, port, cseq int, routeSet []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SIPFromTag = fromTag
	s.SIPToTag = toTag
	s.SIPRemoteContact = remoteContact
	if domain != "" {
		s.SIPDomain = domain
	}
	if port > 0 {
		s.SIPPort = port
	}
	s.SIPCSeq = cseq
	// Keep the established route set when an update omits it.
	if len(routeSet) > 0 {
		s.SIPRouteSet = routeSet
	}
	s.UpdatedAt = time.Now()
	fmt.Printf("[%s] SIP Dialog state set - FromTag: %s, ToTag: %s, Domain: %s, RouteSet: %v\n", s.ID, fromTag, toTag, domain, s.SIPRouteSet)
}

// SetSIPAdvertiseIP records the local or public advertise IP chosen for this session's SIP dialog.
func (s *Session) SetSIPAdvertiseIP(ip string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SIPAdvertiseIP = ip
}

// GetSIPAdvertiseIP returns the advertise IP recorded for this session's SIP dialog.
func (s *Session) GetSIPAdvertiseIP() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.SIPAdvertiseIP
}

// HasCachedSPSPPS checks if both SPS and PPS are cached (thread-safe)
func (s *Session) HasCachedSPSPPS() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.CachedSPS) > 0 && len(s.CachedPPS) > 0
}

// GetCachedSPSPPS returns copies of cached SPS/PPS (thread-safe)
// Returns (sps, pps, ok) where ok indicates if both are available
func (s *Session) GetCachedSPSPPS() ([]byte, []byte, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.CachedSPS) == 0 || len(s.CachedPPS) == 0 {
		return nil, nil, false
	}
	// Return copies to avoid race conditions
	sps := make([]byte, len(s.CachedSPS))
	pps := make([]byte, len(s.CachedPPS))
	copy(sps, s.CachedSPS)
	copy(pps, s.CachedPPS)
	return sps, pps, true
}

// PrimeWebRTCVideoForSIPOffer actively requests an early WebRTC keyframe while
// waiting for SPS/PPS so the SIP offer can advertise sprop-parameter-sets.
func (s *Session) PrimeWebRTCVideoForSIPOffer(ctx context.Context, timeout time.Duration) bool {
	if s.HasCachedSPSPPS() {
		fmt.Printf("[%s] 📈 video_prime_spspps_ready source=cache phase=immediate\n", s.ID)
		return true
	}
	// fastDialV1 senders publish camera frames only after the SIP leg
	// becomes active. Waiting here cannot produce an earlier SPS/PPS.
	s.mu.RLock()
	deferredVideo := s.fastDialCommitted
	s.mu.RUnlock()
	if deferredVideo {
		fmt.Printf("[%s] 📈 video_prime_skip reason=fast-dial-deferred-video\n", s.ID)
		return false
	}
	if timeout <= 0 {
		fmt.Printf("[%s] 📈 video_prime_skip reason=timeout-disabled\n", s.ID)
		return false
	}

	fmt.Printf("[%s] 📈 video_prime_start timeout=%s\n", s.ID, timeout)
	s.SendFIRToWebRTC()
	s.SendPLItoWebRTC()

	pollTicker := time.NewTicker(50 * time.Millisecond)
	defer pollTicker.Stop()
	kickTicker := time.NewTicker(400 * time.Millisecond)
	defer kickTicker.Stop()
	timeoutTimer := time.NewTimer(timeout)
	defer timeoutTimer.Stop()

	kicks := 1
	for {
		select {
		case <-ctx.Done():
			fmt.Printf("[%s] 📈 video_prime_timeout reason=context-canceled kicks=%d\n", s.ID, kicks)
			return false
		case <-pollTicker.C:
			if s.HasCachedSPSPPS() {
				s.mu.RLock()
				spsLen := len(s.CachedSPS)
				ppsLen := len(s.CachedPPS)
				s.mu.RUnlock()
				fmt.Printf("[%s] 📈 video_prime_spspps_ready source=webrtc kicks=%d sps=%d pps=%d\n", s.ID, kicks, spsLen, ppsLen)
				return true
			}
		case <-kickTicker.C:
			kicks++
			if kicks%4 == 0 {
				s.SendFIRToWebRTC()
			}
			s.SendPLItoWebRTC()
		case <-timeoutTimer.C:
			fmt.Printf("[%s] 📈 video_prime_timeout reason=spspps-not-ready timeout=%s kicks=%d\n", s.ID, timeout, kicks)
			return false
		}
	}
}

// SetTranslator configures bidirectional S2S translation pipelines for this session (thread-safe).
func (s *Session) SetTranslator(client *translator.Client, srcLang, tgtLang, outboundTTSVoice, inboundTTSVoice string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TranslatorClient = client
	s.TranslatorSrcLang = srcLang
	s.TranslatorTgtLang = tgtLang
	s.TranslatorTTSVoice = outboundTTSVoice
	s.InboundTranslatorSrcLang = tgtLang
	s.InboundTranslatorTgtLang = srcLang
	s.InboundTranslatorTTSVoice = inboundTTSVoice
}

func (s *Session) SetTranslationCaptionHandler(handler TranslationCaptionHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TranslationCaptionHandler = handler
	if s.InboundTranslator != nil {
		s.InboundTranslator.SetCaptionHandler(s.makeInboundCaptionHandlerLocked())
	}
}

func (s *Session) makeInboundCaptionHandlerLocked() translator.CaptionHandler {
	handler := s.TranslationCaptionHandler
	if handler == nil {
		return nil
	}
	return func(event translator.CaptionEvent) {
		handler(TranslationCaptionEvent{
			Direction:      "sip_to_webrtc",
			SourceLang:     event.SourceLang,
			TargetLang:     event.TargetLang,
			RecognizedText: event.RecognizedText,
			TranslatedText: event.TranslatedText,
			IsFinal:        event.IsFinal,
		})
	}
}

// EnableTranslator activates bidirectional S2S translation pipelines for this session (thread-safe).
func (s *Session) EnableTranslator() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.TranslatorClient == nil || s.TranslatorEnabled {
		return
	}
	outboundCodec, err := createOpusCodec(24000)
	if err != nil {
		fmt.Printf("[%s] Failed to create Opus codec for translator: %v\n", s.ID, err)
		return
	}

	inboundCodec, err := createOpusCodec(24000)
	if err != nil {
		outboundCodec.Close()
		fmt.Printf("[%s] Failed to create Opus codec for inbound translator: %v\n", s.ID, err)
		return
	}

	outbound := translator.NewS2SPipeline(s.TranslatorClient, outboundCodec, s.TranslatorSrcLang, s.TranslatorTgtLang, s.TranslatorTTSVoice)
	inbound := translator.NewS2SPipeline(s.TranslatorClient, inboundCodec, s.InboundTranslatorSrcLang, s.InboundTranslatorTgtLang, s.InboundTranslatorTTSVoice)
	outbound.SetDebugLabel(s.ID + " outbound")
	inbound.SetDebugLabel(s.ID + " inbound")
	inbound.SetCaptionHandler(s.makeInboundCaptionHandlerLocked())
	outbound.Start()
	inbound.Start()
	s.Translator = outbound
	s.InboundTranslator = inbound
	s.TranslatorEnabled = true
	fmt.Printf("[%s] 🎤 Translation enabled: outbound %s → %s (voice: %s), inbound %s → %s (voice: %s)\n",
		s.ID,
		s.TranslatorSrcLang,
		s.TranslatorTgtLang,
		s.TranslatorTTSVoice,
		s.InboundTranslatorSrcLang,
		s.InboundTranslatorTgtLang,
		s.InboundTranslatorTTSVoice)
}

// DisableTranslator deactivates bidirectional S2S translation pipelines (thread-safe).
func (s *Session) DisableTranslator() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Translator != nil {
		s.Translator.Stop()
		s.Translator = nil
	}
	if s.InboundTranslator != nil {
		s.InboundTranslator.Stop()
		s.InboundTranslator = nil
	}
	s.TranslatorEnabled = false
	fmt.Printf("[%s] 🎤 Translation disabled\n", s.ID)
}

// IsTranslatorEnabled returns whether translation is active (thread-safe).
func (s *Session) IsTranslatorEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.TranslatorEnabled
}

// ProcessInboundTranslator translates one SIP -> WebRTC Opus RTP packet when enabled.
func (s *Session) ProcessInboundTranslator(packet *rtp.Packet) (*rtp.Packet, error) {
	s.mu.RLock()
	pipeline := s.InboundTranslator
	enabled := s.TranslatorEnabled
	s.mu.RUnlock()
	if !enabled || pipeline == nil {
		return nil, nil
	}
	return pipeline.Process(packet)
}

// createOpusCodec creates a new OpusCodec, extracted for testability.
var createOpusCodec = func(bitrate int) (translator.OpusCodec, error) {
	return translator.NewOpusCodec(bitrate)
}
