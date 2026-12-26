package sip

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"
	"webrtc-sip-gateway/internal/policy"

	"github.com/emiago/sipgo"
	sipgoSip "github.com/emiago/sipgo/sip"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
)

// StateNotifier interface for notifying session state changes
type StateNotifier interface {
	NotifySessionState(sessionID string, state session.SessionState)
}

// MidCallRenegotiationNotifier notifies clients about WebRTC-assisted
// renegotiation needed after an accepted SIP mid-call offer.
// RemoteHoldNotifier is told when the SIP far end holds or resumes a call.
type RemoteHoldNotifier interface {
	NotifyRemoteHold(sessionID string, held bool)
}

type MidCallRenegotiationNotifier interface {
	NotifyMidCallRenegotiation(sessionID string, renegotiation session.MidCallRenegotiationSnapshot, validation session.MidCallSDPValidation)
}

// RemoteMediaNotifier notifies clients when remote SIP media first becomes ready.
type RemoteMediaNotifier interface {
	NotifyRemoteMedia(sessionID, kind, direction, state string)
}

// SwitchVideoRenegotiationStarter starts client-assisted WebRTC renegotiation
// when an authoritative @switch MESSAGE is accepted.
type SwitchVideoRenegotiationStarter interface {
	StartSwitchVideoRenegotiation(sessionID string, generation int)
}

// IncomingCallNotifier interface for notifying about incoming calls
type IncomingCallNotifier interface {
	NotifyIncomingCall(sessionID, from, to string, trunkID int64)
	NotifyIncomingCancel(sessionID string, trunkID int64, reason string)
}

// MessageNotifier interface for notifying about incoming SIP messages
type MessageNotifier interface {
	NotifySIPMessage(to, from, body, contentType string)
	// NotifySIPMessageOnDialog delivers chat to the WebSocket bound to the
	// SIP dialog Call-ID first (Linphone in-dialog MESSAGE), then falls back
	// to To-header matching for out-of-dialog messages.
	NotifySIPMessageOnDialog(sipCallID, to, from, body, contentType string)
}

// SessionCreator interface for creating sessions from incoming calls
type SessionCreator interface {
	CreateSessionForIncoming(turnConfig config.TURNConfig) (*session.Session, error)
}

// SessionManager interface for finding sessions
type SessionManager interface {
	GetSessionBySIPCallID(callID string) (*session.Session, bool)
	GetSessionByFromUsername(username string) (*session.Session, bool) // For @switch message handling
	ListSessions() []*session.Session
	DeleteSession(id string)
}

// DTMFNotifier interface for notifying about received DTMF from SIP side
type DTMFNotifier interface {
	NotifyDTMF(sessionID, digit string)
}

// DefaultOfferVideoPrimeTimeout bounds how long outbound MakeCall waits for
// WebRTC H.264 SPS/PPS before sending SIP INVITE when not already cached from
// SDP. Set to 0 via SetOfferVideoPrimeTimeout(0) to skip blocking entirely and
// rely on in-band SPS+PPS+IDR injection.
const DefaultOfferVideoPrimeTimeout = 300 * time.Millisecond

// Server represents a SIP server
type Server struct {
	MediaPolicies   *policy.Cache
	sipServer       *sipgo.Server
	sipClient       *sipgo.Client
	sipUserAgent    *sipgo.UserAgent
	queueNumbers    atomic.Pointer[QueuePolicy]
	config          config.SIPConfig
	rtpConfig       config.RTPConfig
	turnConfig      config.TURNConfig // For creating sessions for incoming calls
	unicastAddress  string
	publicAddress   string // Public IP address for NAT traversal
	sipPort         int
	sessionMgr      SessionManager // For finding sessions by Call-ID
	sessionCreator  SessionCreator // For creating sessions for incoming calls
	stateNotifier   StateNotifier  // For notifying WebSocket clients
	midCallNotifier MidCallRenegotiationNotifier
	// Auxiliary (screen) video negotiation (aux_stream.go). inDialogInvite
	// and glareBackoff are nil in production; tests set them to stand in for
	// the SIP peer and to skip the RFC 3261 glare wait.
	auxRejects     auxRejectCache
	inDialogInvite inDialogInviteFunc
	glareBackoff   func(sess *session.Session) time.Duration
	// screenConfirmTimeout overrides how long a sharing leg waits for the
	// far end to confirm; zero means the default.
	screenConfirmTimeout time.Duration
	// screenKeyframeFollowupDelay overrides the post-confirm PLI follow-up delay; zero means 500ms.
	screenKeyframeFollowupDelay time.Duration
	remoteMediaNotifier         RemoteMediaNotifier
	switchRenegotiationStarter  SwitchVideoRenegotiationStarter
	incomingNotifier            IncomingCallNotifier // For notifying incoming calls
	messageNotifier             MessageNotifier      // For notifying incoming SIP messages
	dtmfNotifier                DTMFNotifier         // For notifying received DTMF
	logStore                    logstore.LogStore
	logFullSIP                  bool
	// SIP Public & Trunk management
	publicRegistry *PublicAccountRegistry
	trunkManager   *TrunkManager
	// Static registration state (ensures single refresh goroutine)
	regState *registrationState
	// Outbound video priming wait budget (0 disables blocking wait).
	offerVideoPrimeTimeoutNS  atomic.Int64
	offerVideoPrimeTimeoutSet atomic.Bool
	// Lock-free round-robin slot cursor for O(1) RTP port allocation.
	rtpPortCursor atomic.Uint64
	// switchHandlerTestHook is nil in production. Tests use it to pause a
	// handler after atomic acceptance and observe stale-token cancellation.
	switchHandlerTestHook func(stage string, decision session.SwitchTargetDecision)
}

// NewServer creates a new SIP server
func NewServer(cfg config.SIPConfig, rtpCfg config.RTPConfig, unicastAddress string, sipPort int) (*Server, error) {
	var server *Server
	sipUserAgent, err := sipgo.NewUA(
		sipgo.WithUserAgentTransactionLayerOptions(
			sipgoSip.WithTransactionLayerUnhandledResponseHandler(func(res *sipgoSip.Response) {
				if server != nil {
					server.handleUnhandledSIPResponse(res)
				}
			}),
			sipgoSip.WithTransactionLayerTerminateOnConnClose(),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create SIP user agent: %w", err)
	}

	// Create SIP server
	sipServer, err := sipgo.NewServer(sipUserAgent)
	if err != nil {
		return nil, fmt.Errorf("failed to create SIP server: %w", err)
	}

	// Determine public address (use configured public IP or fall back to unicast address)
	publicAddr := unicastAddress
	if cfg.PublicIP != "" {
		publicAddr = cfg.PublicIP
		fmt.Printf("Using configured Public IP: %s for SIP/SDP\n", publicAddr)
	} else {
		fmt.Printf("No Public IP configured, using local address: %s\n", publicAddr)
	}

	server = &Server{
		sipServer:      sipServer,
		sipUserAgent:   sipUserAgent,
		config:         cfg,
		rtpConfig:      rtpCfg,
		unicastAddress: unicastAddress,
		publicAddress:  publicAddr,
		sipPort:        sipPort,
		regState:       &registrationState{},
	}

	// Setup SIP handlers
	server.setupHandlers()

	return server, nil
}

// SetSessionManager sets the session manager for the server
func (s *Server) SetSessionManager(mgr SessionManager) {
	s.sessionMgr = mgr
}

// SetOfferVideoPrimeTimeout configures how long outbound calls wait for
// WebRTC SPS/PPS before sending SIP INVITE. Passing <= 0 disables waiting.
func (s *Server) SetOfferVideoPrimeTimeout(d time.Duration) {
	if s == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	s.offerVideoPrimeTimeoutNS.Store(int64(d))
	s.offerVideoPrimeTimeoutSet.Store(true)
}

// OfferVideoPrimeTimeout returns the active outbound video prime timeout,
// defaulting to DefaultOfferVideoPrimeTimeout (300ms) when unset.
func (s *Server) OfferVideoPrimeTimeout() time.Duration {
	if s == nil || !s.offerVideoPrimeTimeoutSet.Load() {
		return DefaultOfferVideoPrimeTimeout
	}
	return time.Duration(s.offerVideoPrimeTimeoutNS.Load())
}

// SetStateNotifier sets the state notifier for the server
func (s *Server) SetStateNotifier(notifier StateNotifier) {
	s.stateNotifier = notifier
}

func (s *Server) SetMidCallRenegotiationNotifier(notifier MidCallRenegotiationNotifier) {
	s.midCallNotifier = notifier
}

func (s *Server) SetRemoteMediaNotifier(notifier RemoteMediaNotifier) {
	s.remoteMediaNotifier = notifier
}

func (s *Server) notifyRemoteMediaReady(sess *session.Session, kind string) {
	if sess == nil || s.remoteMediaNotifier == nil {
		return
	}
	s.remoteMediaNotifier.NotifyRemoteMedia(sess.ID, kind, "remote", "receiving")
}

func (s *Server) notifyRemoteMediaStopped(sess *session.Session, kind string) {
	if sess == nil || s.remoteMediaNotifier == nil {
		return
	}
	s.remoteMediaNotifier.NotifyRemoteMedia(sess.ID, kind, "remote", "stopped")
}

func (s *Server) SetSwitchVideoRenegotiationStarter(starter SwitchVideoRenegotiationStarter) {
	s.switchRenegotiationStarter = starter
}

func (s *Server) notifySessionStateChange(sess *session.Session, state session.SessionState) {
	if sess == nil || s.stateNotifier == nil {
		return
	}
	switch state {
	case session.StateConnecting, session.StateRinging, session.StateActive, session.StateEnded:
		// Call-progress states forwarded to WebSocket clients.
	default:
		return
	}
	if !sess.TakeProgressNotify(state) {
		return
	}
	s.stateNotifier.NotifySessionState(sess.ID, state)
}

// SetSessionCreator sets the session creator for incoming calls
func (s *Server) SetSessionCreator(creator SessionCreator) {
	s.sessionCreator = creator
}

// SetIncomingCallNotifier sets the notifier for incoming calls
func (s *Server) SetIncomingCallNotifier(notifier IncomingCallNotifier) {
	s.incomingNotifier = notifier
}

// SetMessageNotifier sets the notifier for incoming SIP messages
func (s *Server) SetMessageNotifier(notifier MessageNotifier) {
	s.messageNotifier = notifier
}

// SetDTMFNotifier sets the notifier for received DTMF from SIP side
func (s *Server) SetDTMFNotifier(notifier DTMFNotifier) {
	s.dtmfNotifier = notifier
}

// SetLogStore sets the log store for database logging.
func (s *Server) SetLogStore(store logstore.LogStore) {
	s.logStore = store
}

// SetLogFullSIP controls whether to store full SIP messages in payload logs.
func (s *Server) SetLogFullSIP(enabled bool) {
	s.logFullSIP = enabled
}

// SetTURNConfig sets the TURN configuration for creating sessions
func (s *Server) SetTURNConfig(cfg config.TURNConfig) {
	s.turnConfig = cfg
}

// SetPublicAccountRegistry sets the public account registry
func (s *Server) SetPublicAccountRegistry(registry *PublicAccountRegistry) {
	s.publicRegistry = registry
}

// SetTrunkManager sets the trunk manager
func (s *Server) SetTrunkManager(mgr *TrunkManager) {
	s.trunkManager = mgr
}

// GetUserAgent returns the SIP user agent (for PublicAccountRegistry and TrunkManager)
func (s *Server) GetUserAgent() *sipgo.UserAgent {
	return s.sipUserAgent
}

// GetPublicAddress returns the public address
func (s *Server) GetPublicAddress() string {
	return s.publicAddress
}

// advertiseIPForPeer returns the local or public advertise IP for peerHostOrAddr.
func (s *Server) advertiseIPForPeer(peerHostOrAddr string) string {
	if s == nil {
		return ""
	}
	return resolveAdvertiseIP(s.publicAddress, s.config.AutoLocalIP, peerHostOrAddr)
}

// advertiseIPForSession returns the advertise IP pinned for sess, falling back
// to peer-based resolution from the session's SIP domain and then s.publicAddress.
func (s *Server) advertiseIPForSession(sess *session.Session) string {
	if s == nil {
		return ""
	}
	if sess != nil {
		if ip := sess.GetSIPAdvertiseIP(); ip != "" {
			return ip
		}
		if _, _, _, domain, _, _, _ := sess.GetSIPAuthContext(); domain != "" {
			return s.advertiseIPForPeer(domain)
		}
	}
	return s.publicAddress
}

// GetSIPPort returns the SIP port
func (s *Server) GetSIPPort() int {
	return s.sipPort
}

// InitializeAndRegisterSIPServer creates, starts, and registers SIP server
// This consolidates initialization logic from runLegacyMode and runAPIMode
func (s *Server) InitializeAndRegisterSIPServer(ctx context.Context) error {
	// Start SIP server listener in background (required for receiving responses)
	go func() {
		if err := s.Start(ctx); err != nil {
			fmt.Printf("SIP server error: %v\n", err)
		}
	}()

	// Wait a moment for the listener to start
	time.Sleep(500 * time.Millisecond)

	// Perform SIP registration automatically (after listener is started)
	if err := s.Register(ctx); err != nil {
		return fmt.Errorf("SIP registration failed: %w", err)
	}

	return nil
}

// Start starts SIP listeners based on configured transports.
// TCP is enabled by default; UDP can be enabled for providers/clients that route INVITE over UDP.
func (s *Server) Start(ctx context.Context) error {
	fmt.Println("Starting SIP Listener")

	// Use LocalIP from config to bind listeners
	// If set to specific IPv4 address, prevents IPv6 Via headers
	listenAddr := fmt.Sprintf("%s:%d", s.config.LocalIP, s.sipPort)
	listenTCP := s.config.ListenTCP
	listenUDP := s.config.ListenUDP

	if !listenTCP && !listenUDP {
		return fmt.Errorf("SIP server error: both TCP and UDP listeners are disabled")
	}

	errCh := make(chan error, 2)

	if listenUDP {
		go func() {
			fmt.Printf("Starting UDP listener on %s\n", listenAddr)
			if err := s.sipServer.ListenAndServe(ctx, "udp", listenAddr); err != nil && ctx.Err() == nil {
				errCh <- fmt.Errorf("SIP UDP server error: %w", err)
			}
		}()
	}

	if listenTCP {
		go func() {
			fmt.Printf("Starting TCP listener on %s\n", listenAddr)
			if err := s.sipServer.ListenAndServe(ctx, "tcp", listenAddr); err != nil && ctx.Err() == nil {
				errCh <- fmt.Errorf("SIP TCP server error: %w", err)
			}
		}()
	}

	select {
	case <-ctx.Done():
		return nil
	case err := <-errCh:
		return err
	}
}
