package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"webrtc-sip-gateway/internal/policy"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"

	"webrtc-sip-gateway/internal/auth"
	"webrtc-sip-gateway/internal/chatimage"
	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/push"
	"webrtc-sip-gateway/internal/session"
	"webrtc-sip-gateway/internal/sip"
	"webrtc-sip-gateway/internal/translator"
)

// Server represents the HTTP/WebSocket API server
type Server struct {
	liveWatch     watchRegistry
	activeRoutes  activeRouteCache
	wsHistory     []connectionRecord
	MediaPolicies *policy.Cache
	desktopLeases map[string]*desktopLease // protected by mu

	sessionMgr            *session.Manager
	sipMaker              SIPCallMaker
	tokenVerifier         TokenVerifier
	adminPassword         string
	publicRegistry        PublicAccountRegistry
	trunkManager          TrunkManager
	logStore              logstore.LogStore
	pushService           *push.Service
	incomingPushes        sync.Map // ringing calls a phone was pushed about: sessionID -> incomingPushRecord
	mobileProvisioner     MobileSIPProvisioner
	config                config.APIConfig
	turnConfig            config.TURNConfig
	gatewayConfig         config.GatewayConfig
	translatorCfg         config.TranslatorConfig
	translatorClient      *translator.Client
	runtimeConfig         *config.Config
	offerICEGatherTimeout time.Duration
	offerICEHasNAT1To1    bool
	offerICENAT1To1Set    bool
	upgrader              websocket.Upgrader
	wsClients             map[string]*WSClient
	wsConnections         map[*WSClient]struct{}
	agentTrunkBindings    map[int64]map[*WSClient]struct{} // agent WS refcount per trunk
	agentTrunkOpLocks     sync.Map                         // trunk ID -> *sync.Mutex; never held with mu during network I/O
	trunkStreams          map[int]chan []byte
	trunkStreamSeq        int
	sessionStreams        map[int]chan []byte
	sessionStreamSeq      int
	wsClientStreams       map[int]chan []byte
	wsClientStreamSeq     int
	diagnosticLimits      map[string]*diagnosticRateState
	chatImageStore        *chatimage.Store
	chatImageLimits       map[string]*chatImageRateState
	bridgedChatEcho       bridgedChatEchoGuard // drops the PBX copy of a body just relayed to a bridged session
	healthProviders       map[string]OperationalHealthProvider
	startTime             time.Time
	mu                    sync.RWMutex
	mobileOps             map[string]bool // reservations; mu is released before provisioning/SIP I/O
}

// TokenVerifier verifies bearer JWT tokens.
type TokenVerifier interface {
	VerifyToken(ctx context.Context, rawToken string, hint auth.TokenRealm) (*auth.VerifiedClaims, error)
}

// PublicAccountRegistry interface for managing SIP public accounts
type PublicAccountRegistry interface {
	AcquireAndRegister(ctx context.Context, domain, username, password string, port int) (accountKey string, err error)
	IncrementRefCount(accountKey string)
	DecrementRefCount(accountKey string)
	ListAccounts() []*sip.PublicAccount
}

// TrunkManager interface for managing SIP trunks
type TrunkManager interface {
	GetTrunkByID(id int64) (trunk interface{}, found bool)
	GetTrunkByPublicID(publicID string) (trunk interface{}, found bool)
	GetTrunkIDByPublicID(publicID string) (trunkID int64, found bool)
	GetDefaultTrunk() (trunk interface{}, found bool)
	RefreshTrunks() error
	CreateTrunk(ctx context.Context, payload sip.CreateTrunkPayload) (*sip.Trunk, error)
	UpdateTrunk(ctx context.Context, trunkID int64, patch sip.TrunkUpdatePatch) (*sip.Trunk, error)
	RegisterTrunk(trunkID int64, force bool) error
	UnregisterTrunk(trunkID int64, force bool) error
	ListTrunks(ctx context.Context, params sip.TrunkListParams) (*sip.TrunkListResult, error)
	GetTrunkByIDFromDB(ctx context.Context, trunkID int64) (*sip.Trunk, error)
	ListOwnedTrunks() []*sip.Trunk
	SetTrunkInUseBy(ctx context.Context, trunkID int64, username *string) error
	FindTrunkByInUseBy(ctx context.Context, inUseBy string) (*sip.Trunk, error)
	SetTrunkNotifyUserID(ctx context.Context, trunkID int64, userID *string) error
	SetTrunkNotifyUserIDAndPlatform(ctx context.Context, trunkID int64, userID *string, platform *string) error
	SetTrunkPushContact(ctx context.Context, trunkID int64, contact sip.TrunkPushContact) (bool, error)
	UpsertAgentTrunk(ctx context.Context, payload sip.AgentTrunkPayload) (*sip.Trunk, error)
	UpsertAgentDeviceTrunk(ctx context.Context, payload sip.AgentTrunkPayload) (*sip.Trunk, error)
	SetTrunkFcmToken(ctx context.Context, trunkID int64, token string) error
	ClearTrunkFcmToken(ctx context.Context, trunkID int64) error
	ListAgentDeviceTrunksByNotifyUserID(ctx context.Context, userID string) ([]*sip.Trunk, error)
	IdentityGroupTrunkIDs(trunkID int64) []int64
}

// SIPCallMaker interface for making SIP calls (implemented by SIP server)
type SIPCallMaker interface {
	MakeCall(destination, from string, sess *session.Session) error
	CancelPendingCall(sess *session.Session) error
	Hangup(sess *session.Session) error
	SendDTMF(sess *session.Session, digits string) error
	AcceptCall(sess *session.Session) error
	RejectCall(sess *session.Session, reason string) error
	// SIP Messaging
	SendMessage(destination, from, body, contentType string) error
	SendMessageForSession(sess *session.Session, body, contentType string) error
	SendMessageToSession(sess *session.Session, body, contentType string) error
	TriggerSwitchMessage(body, callerURI string) error
}

// WSClient represents a WebSocket client connection
type WSClient struct {
	lastMessage, lastPong time.Time
	fastDialV1            bool // protected by Server.mu
	answerIceV1           bool // immutable per desktop socket
	screenRecoveryV1      bool // per device socket, protected by Server.mu
	desktopKey            [32]byte

	conn            *websocket.Conn
	clientID        string // UUID assigned at connect, stable across session assignment
	sessionID       string // legacy/current session; ownedSessionIDs is authoritative for multi-call agents
	ownedSessionIDs map[string]struct{}
	pendingIncoming map[string]struct{}
	trunkResolved   bool
	resolvedTrunkID int64
	mobileTrunkID   int64 // immutable /ws provisioning target; never supplied by unregister
	availability    string
	callState       string
	multiCall       bool
	multiVideo      bool // opted in to a second (screen) video stream; never set on /ws-public
	sfuVideo        bool // opted in to additional SFU participant video streams
	activeCalls     int
	send            chan []byte
	ConnectedAt     time.Time
	authClaims      *auth.VerifiedClaims // populated when tokenVerifier is set
	publicOnly      bool                 // true for unauthenticated /ws-public clients
	agentOnly       bool                 // true for /ws-agent clients; JWT is optional
	agentDeviceOnly bool                 // true for JWT /ws-agent-device clients
	clientInfo      session.ClientInfo
	legacyNative    bool
	devicePlatform  string // android|ios from upgrade query when present
}

func (c *WSClient) isAgentPresence() bool {
	return c != nil && (c.agentOnly || c.agentDeviceOnly)
}

// WSMessage represents a WebSocket message
type WSMessage struct {
	ObserveFrameV1 bool                      `json:"observeFrameV1,omitempty"`
	ClientPlayout  *session.RendererSnapshot `json:"clientPlayout,omitempty"`
	FrameProbe     *session.FrameProbe       `json:"frameProbe,omitempty"`
	FrameReceipt   *session.FrameReceipt     `json:"frameReceipt,omitempty"`
	// Optional cumulative same-element intervals, including validated cadence.
	LiveFrames       *session.LiveFrames  `json:"liveFrames,omitempty"`
	ClientAudio      *session.ClientAudio `json:"clientAudio,omitempty"`
	ClientPlatform   string               `json:"clientPlatform,omitempty"`
	ClientVersion    string               `json:"clientVersion,omitempty"`
	ClientOS         string               `json:"clientOS,omitempty"`
	VideoPolicy      *keyframePolicy      `json:"videoPolicy,omitempty"`
	VideoMetricsV1   bool                 `json:"videoMetricsV1,omitempty"`
	ClientVideo      *session.ClientVideo `json:"clientVideo,omitempty"`
	FastDialV1       bool                 `json:"fastDialV1,omitempty"`
	ScreenRecoveryV1 bool                 `json:"screenRecoveryV1,omitempty"`
	DesktopResume    bool                 `json:"desktopResume,omitempty"`
	ResumeToken      string               `json:"resumeToken,omitempty"`
	Capabilities     *desktopCapabilities `json:"capabilities,omitempty"`

	RequestID    string          `json:"requestId,omitempty"`
	Type         string          `json:"type"`
	SessionID    string          `json:"sessionId,omitempty"`
	SDP          string          `json:"sdp,omitempty"`
	Candidate    json.RawMessage `json:"candidate,omitempty"`
	Destination  string          `json:"destination,omitempty"`
	From         string          `json:"from,omitempty"`
	To           string          `json:"to,omitempty"`
	Digits       string          `json:"digits,omitempty"`
	State        string          `json:"state,omitempty"`
	Availability string          `json:"availability,omitempty"`
	CallState    string          `json:"callState,omitempty"`
	MultiCall    bool            `json:"multiCall,omitempty"`
	// MultiVideo opts the connection in to a second (screen) video stream.
	MultiVideo bool `json:"multiVideo,omitempty"`
	// SFUVideo opts the connection in to additional SFU participant video streams.
	SFUVideo bool `json:"sfuVideo,omitempty"`
	// Stream messages (stream_update, stream_update_result, stream_state).
	// Role is "screen" or "participant"; Action is "add" or "remove"; Active is
	// the stream's state in stream_state.
	Role         string `json:"role,omitempty"`
	StreamID     string `json:"streamId,omitempty"`
	Label        string `json:"label,omitempty"`
	Action       string `json:"action,omitempty"`
	Active       *bool  `json:"active,omitempty"`
	ActiveCalls  int    `json:"activeCalls,omitempty"`
	Held         *bool  `json:"held,omitempty"`
	EndReason    string `json:"endReason,omitempty"`
	Reason       string `json:"reason,omitempty"`
	ReasonSource string `json:"reasonSource,omitempty"`
	Error        string `json:"error,omitempty"`
	Operation    string `json:"operation,omitempty"`
	// OperationSessionID correlates recoverable operation errors without using
	// SessionID, which legacy SDKs interpret as a terminal call failure.
	OperationSessionID string `json:"operationSessionId,omitempty"`
	HasVideo           string `json:"hasVideo,omitempty"`
	// Remote media presence (SIP→WebRTC): use Kind + Direction + State.
	// Kind is audio|video; Direction is remote (v1). Direction is also used by translation captions.
	Kind string `json:"kind,omitempty"`
	// Mid-call renegotiation fields. Additive for clients that support
	// renegotiate, renegotiate_answer, and renegotiate_result messages.
	RenegotiationID string `json:"renegotiationId,omitempty"`
	MediaDirection  string `json:"mediaDirection,omitempty"`
	RequiresAnswer  bool   `json:"requiresAnswer,omitempty"`
	Status          string `json:"status,omitempty"`
	// Trunk resolve fields
	SIPDomain   string `json:"sipDomain,omitempty"`
	SIPUsername string `json:"sipUsername,omitempty"`
	SIPPassword string `json:"sipPassword,omitempty"`
	SIPPort     int    `json:"sipPort,omitempty"`
	// SIP Message fields
	Body        string `json:"body,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	// SIP Public/Trunk fields (new for multi-user registration)
	// For SIP Public mode outbound call: include sipDomain, sipUsername, sipPassword, sipPort
	// For SIP Trunk mode outbound call: include trunkId or trunkPublicId
	TrunkID        int64  `json:"trunkId,omitempty"`       // Use trunk from DB (0 = not specified)
	TrunkPublicID  string `json:"trunkPublicId,omitempty"` // Stable public trunk reference
	DevicePlatform string `json:"devicePlatform,omitempty"`
	PNAppID        string `json:"pnAppId,omitempty"` // SIP Contact push app-id
	PNType         string `json:"pnType,omitempty"`  // SIP Contact push pn-type
	PNToken        string `json:"pnToken,omitempty"` // SIP Contact push pn-tok
	// S2S Translation fields
	SourceLang     string `json:"sourceLang,omitempty"`
	TargetLang     string `json:"targetLang,omitempty"`
	TTSVoice       string `json:"ttsVoice,omitempty"`
	Direction      string `json:"direction,omitempty"`
	RecognizedText string `json:"recognizedText,omitempty"`
	TranslatedText string `json:"translatedText,omitempty"`
	IsFinal        *bool  `json:"isFinal,omitempty"`
	// Session resume redirect
	RedirectURL string `json:"redirectUrl,omitempty"` // Server response: resume_redirect with new WS URL
	// Call transfer: targetSessionId selects attended transfer (the caller's
	// other call); statusCode carries the SIP status in transfer_progress.
	TargetSessionID string `json:"targetSessionId,omitempty"`
	StatusCode      int    `json:"statusCode,omitempty"`
}

// NewServer creates a new API server
func NewServer(cfg config.APIConfig, turnCfg config.TURNConfig, gatewayCfg config.GatewayConfig, translatorCfg config.TranslatorConfig, sessionMgr *session.Manager, sipMaker SIPCallMaker, publicRegistry PublicAccountRegistry, trunkMgr TrunkManager, logStore logstore.LogStore) *Server {
	cfg.TrunkPNAppID = normalizeTrunkPNAppID(cfg.TrunkPNAppID)
	return &Server{
		sessionMgr:     sessionMgr,
		sipMaker:       sipMaker,
		publicRegistry: publicRegistry,
		trunkManager:   trunkMgr,
		logStore:       logStore,
		config:         cfg,
		turnConfig:     turnCfg,
		gatewayConfig:  gatewayCfg,
		translatorCfg:  translatorCfg,
		upgrader: websocket.Upgrader{
			HandshakeTimeout: 10 * time.Second,
			ReadBufferSize:   4096,
			WriteBufferSize:  4096,
			WriteBufferPool:  &sync.Pool{},
			CheckOrigin: func(r *http.Request) bool {
				// Allow all origins for now (controlled by CORS config)
				return true
			},
		},
		wsClients:          make(map[string]*WSClient),
		wsConnections:      make(map[*WSClient]struct{}),
		agentTrunkBindings: make(map[int64]map[*WSClient]struct{}),
		trunkStreams:       make(map[int]chan []byte),
		sessionStreams:     make(map[int]chan []byte),
		wsClientStreams:    make(map[int]chan []byte),
		diagnosticLimits:   make(map[string]*diagnosticRateState),
		chatImageLimits:    make(map[string]*chatImageRateState),
		healthProviders:    make(map[string]OperationalHealthProvider),
		startTime:          time.Now(),
	}
}

// OperationalHealthProvider supplies a cached or bounded component snapshot.
// Implementations must not run network I/O from Health; readiness probes should
// be performed by their own lifecycle worker and cached by the provider.
type OperationalHealthProvider interface {
	OperationalHealth() HealthComponentResponse
}

// SetOperationalHealthProvider registers a narrow readiness adapter for a
// runtime dependency such as SIP, translator, push, or session directory.
func (s *Server) SetOperationalHealthProvider(component string, provider OperationalHealthProvider) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if provider == nil {
		delete(s.healthProviders, component)
		return
	}
	s.healthProviders[component] = provider
}

// SetTranslatorClient sets the translator client for S2S translation.
func (s *Server) SetTranslatorClient(client *translator.Client) {
	s.translatorClient = client
}

// SetLogStore sets the log store for database logging.
func (s *Server) SetLogStore(store logstore.LogStore) {
	s.logStore = store
}

// SetTokenVerifier enables JWT auth enforcement for /api/* and /ws.
func (s *Server) SetTokenVerifier(verifier TokenVerifier) {
	s.tokenVerifier = verifier
}

// SetAdminPassword enables shared-password auth for authenticated REST routes.
func (s *Server) SetAdminPassword(password string) {
	s.adminPassword = strings.TrimSpace(password)
}

func (s *Server) restAuthEnabled() bool {
	return s.tokenVerifier != nil || s.adminPassword != ""
}

// SetPushService enables push notifications on incoming calls.
func (s *Server) SetPushService(svc *push.Service) {
	s.pushService = svc
}

// SetMobileSIPProvisioner enables mobile SIP trunk provisioning during WebSocket auth.
func (s *Server) SetMobileSIPProvisioner(provisioner MobileSIPProvisioner) {
	s.mobileProvisioner = provisioner
}

// SetRuntimeConfig exposes the loaded gateway configuration for read-only inspection.
func (s *Server) SetRuntimeConfig(cfg *config.Config) {
	s.runtimeConfig = cfg
}

// SetOfferICEGatherTimeout sets the maximum wait budget for initial offer->answer
// ICE candidate gathering. Passing <= 0 falls back to APIConfig or DefaultOfferICEGatherTimeout.
func (s *Server) SetOfferICEGatherTimeout(d time.Duration) {
	if s == nil {
		return
	}
	if d <= 0 {
		s.offerICEGatherTimeout = 0
		return
	}
	s.offerICEGatherTimeout = d
}

// SetOfferICEHasNAT1To1 records whether WEBRTC_ICE_NAT1TO1_IPS is configured so
// initial offer ICE gathering can return as soon as a public/1:1 host candidate
// is ready (with short TURN relay grace when TURN is also enabled).
func (s *Server) SetOfferICEHasNAT1To1(enabled bool) {
	if s == nil {
		return
	}
	s.offerICEHasNAT1To1 = enabled
	s.offerICENAT1To1Set = true
}

func (s *Server) effectiveOfferICEGatherTimeout() time.Duration {
	if s == nil {
		return session.DefaultOfferICEGatherTimeout
	}
	if s.offerICEGatherTimeout > 0 {
		return s.offerICEGatherTimeout
	}
	if s.config.OfferICEGatherTimeoutMS > 0 {
		return time.Duration(s.config.OfferICEGatherTimeoutMS) * time.Millisecond
	}
	return session.DefaultOfferICEGatherTimeout
}

func (s *Server) effectiveOfferICEHasNAT1To1() bool {
	if s == nil {
		return false
	}
	if s.offerICENAT1To1Set {
		return s.offerICEHasNAT1To1
	}
	return s.runtimeConfig != nil && len(s.runtimeConfig.SIP.WebRTCICE.NAT1To1IPs) > 0
}

func (s *Server) effectiveOfferICEHasTURN() bool {
	if s == nil {
		return false
	}
	return strings.TrimSpace(s.turnConfig.Server) != ""
}

// Start starts the HTTP server with graceful shutdown support
func (s *Server) Start(ctx context.Context) error {
	s.startStatsCollector(ctx)
	s.startQueueNumbers(ctx)
	s.startBandwidth(ctx)
	s.startGraphHistory(ctx)
	s.startRouteSummaries(ctx)
	s.startChatImageStore(ctx)
	router := s.newRouter()

	addr := fmt.Sprintf(":%d", s.config.Port)
	fmt.Printf("\n=== API Server ===\n")
	fmt.Printf("Listening on: http://0.0.0.0%s\n", addr)
	fmt.Printf("==================\n\n")

	srv := &http.Server{
		Addr:    addr,
		Handler: router,
	}

	// Start server in a goroutine
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("API server error: %v", err)
		}
	}()

	// Wait for context cancellation for graceful shutdown
	<-ctx.Done()

	// Graceful shutdown with timeout
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// newRouter registers every HTTP/WS route and middleware.
func (s *Server) newRouter() *mux.Router {
	router := mux.NewRouter()

	// Enable CORS
	router.Use(s.corsMiddleware)
	router.Use(s.requestLogMiddleware)

	// WebSocket endpoint
	if s.config.EnableWS {
		router.HandleFunc("/ws", s.handleWebSocket)
		fmt.Printf("WebSocket endpoint enabled: /ws\n")
	}
	if s.config.EnablePublicWS {
		router.HandleFunc("/ws-public", s.handlePublicWebSocket)
		fmt.Printf("Public WebSocket endpoint enabled: /ws-public\n")
	}
	if s.config.EnableAgentWS {
		router.HandleFunc("/api/agent-video-profile", s.handleAgentVideoProfile).Methods("GET", "OPTIONS")
		router.HandleFunc("/ws-agent", s.handleAgentWebSocket)
		fmt.Printf("Agent WebSocket endpoint enabled: /ws-agent\n")
	}
	if s.config.EnableAgentDeviceWS {
		router.HandleFunc("/ws-agent-device", s.handleAgentDeviceWebSocket)
		fmt.Printf("Agent-device WebSocket endpoint enabled: /ws-agent-device\n")
	}

	// Build identity. Public and outside EnableREST so a deploy can always be
	// checked without a token; registered before the authenticated /api
	// subrouter so it is matched first.
	router.HandleFunc("/api/version", s.handleVersion).Methods("GET", "OPTIONS")

	// REST API endpoints
	if s.config.EnableREST {
		router.HandleFunc("/api/client-diagnostics", s.handleListClientDiagnostics).Methods("GET", "OPTIONS")
		router.HandleFunc("/api/client-diagnostics/sessions/{sessionId}/events", s.handleListClientDiagnosticSessionEvents).Methods("GET", "OPTIONS")
		router.HandleFunc("/api/client-diagnostics/sessions/{sessionId}/payloads", s.handleListClientDiagnosticSessionPayloads).Methods("GET", "OPTIONS")
		router.HandleFunc("/api/client-diagnostics/payloads/{payloadId}", s.handleGetClientDiagnosticPayload).Methods("GET", "OPTIONS")
		// Keep all read-only gateway log endpoints available for unauthenticated
		// operational troubleshooting. Non-log API routes remain protected.
		router.HandleFunc("/api/logs", s.handleListLogFiles).Methods("GET", "OPTIONS")
		router.HandleFunc("/api/logs/current", s.handleGetCurrentLog).Methods("GET", "OPTIONS")
		router.HandleFunc("/api/logs/{name}", s.handleGetLogFile).Methods("GET", "OPTIONS")
		// Public VRI clients have no JWT; bind uploads to a live sessionId instead.
		router.HandleFunc("/api/chat-images", s.handleUploadChatImage).Methods("POST", "OPTIONS")
		router.HandleFunc("/api/chat-images/{id}", s.handleGetChatImage).Methods("GET", "OPTIONS")

		api := router.PathPrefix("/api").Subrouter()
		if s.restAuthEnabled() {
			api.Use(s.authMiddleware)
		}
		api.HandleFunc("/offer", s.handleOffer).Methods("POST", "OPTIONS")
		api.HandleFunc("/call", s.handleCall).Methods("POST", "OPTIONS")
		api.HandleFunc("/hangup/{sessionId}", s.handleHangup).Methods("POST", "OPTIONS")
		api.HandleFunc("/sessions", s.handleListSessions).Methods("GET", "OPTIONS")
		api.HandleFunc("/sessions/stream", s.handleSessionStream).Methods("GET", "OPTIONS")
		api.HandleFunc("/session/{sessionId}", s.handleGetSession).Methods("GET", "OPTIONS")
		api.HandleFunc("/dtmf/{sessionId}", s.handleDTMF).Methods("POST", "OPTIONS")
		api.HandleFunc("/switch", s.handleSwitch).Methods("POST", "OPTIONS")
		api.HandleFunc("/sessions/history", s.handleListSessionHistory).Methods("GET", "OPTIONS")
		api.HandleFunc("/sessions/flow-summary", s.handleFlowSummary).Methods("GET", "OPTIONS")
		api.HandleFunc("/sessions/{sessionId}/live", s.handleLiveWatch).Methods("GET", "OPTIONS")
		api.HandleFunc("/sessions/{sessionId}/graph", s.handleSessionGraph).Methods("GET", "OPTIONS")
		api.HandleFunc("/sessions/{sessionId}/changes", s.handleWatchChanges).Methods("GET", "OPTIONS")
		api.HandleFunc("/sessions/{sessionId}/overview", s.handleGetSessionOverview).Methods("GET", "OPTIONS")
		api.HandleFunc("/sessions/{sessionId}/events", s.handleListSessionEvents).Methods("GET", "OPTIONS")
		api.HandleFunc("/sessions/{sessionId}/payloads", s.handleListSessionPayloads).Methods("GET", "OPTIONS")
		api.HandleFunc("/sessions/{sessionId}/dialogs", s.handleListSessionDialogs).Methods("GET", "OPTIONS")
		api.HandleFunc("/sessions/{sessionId}/stats", s.handleListSessionStats).Methods("GET", "OPTIONS")
		api.HandleFunc("/sessions/{sessionId}/diagnostics", s.handleGetSessionDiagnostics).Methods("GET", "OPTIONS")
		api.HandleFunc("/payloads/{payloadId}", s.handleGetPayload).Methods("GET", "OPTIONS")
		api.HandleFunc("/gateway/instances", s.handleListGatewayInstances).Methods("GET", "OPTIONS")
		api.HandleFunc("/session-directory", s.handleListSessionDirectory).Methods("GET", "OPTIONS")
		api.HandleFunc("/public-accounts", s.handleListPublicAccounts).Methods("GET", "OPTIONS")
		api.HandleFunc("/ws-clients/history", s.listConnectionHistory).Methods("GET", "OPTIONS")
		api.HandleFunc("/ws-clients", s.handleListWSClients).Methods("GET", "OPTIONS")
		api.HandleFunc("/ws-clients/stream", s.handleWSClientsStream).Methods("GET", "OPTIONS")
		api.HandleFunc("/dashboard", s.handleDashboard).Methods("GET", "OPTIONS")
		api.HandleFunc("/health/details", s.handleDetailedHealth).Methods("GET", "OPTIONS")
		api.HandleFunc("/dashboard/summary", s.handleDashboardSummary).Methods("GET", "OPTIONS")
		api.HandleFunc("/media-inventory", s.handleInventory).Methods("GET", "PUT", "OPTIONS")
		api.HandleFunc("/sip-servers", s.handleMedia).Methods("GET", "POST", "PUT", "OPTIONS")
		api.HandleFunc("/sip-call-profile", s.handleCallProfile).Methods("GET", "OPTIONS")
		api.HandleFunc("/config/queue-numbers", s.handleQueueNumbers).Methods("GET", "PUT", "OPTIONS")
		api.HandleFunc("/config/bandwidth", s.handleBandwidth).Methods("GET", "PUT", "OPTIONS")
		api.HandleFunc("/config/bandwidth/live", s.handleBandwidthLive).Methods("GET", "OPTIONS")
		api.HandleFunc("/config/keyframes", s.handleKeyframes).Methods("GET", "PUT", "OPTIONS")
		api.HandleFunc("/config", s.handleGetConfig).Methods("GET", "OPTIONS")
		api.HandleFunc("/client-diagnostics", s.handleClientDiagnostics).Methods("POST", "OPTIONS")
		api.HandleFunc("/trunks", s.handleListTrunks).Methods("GET", "OPTIONS")
		api.HandleFunc("/trunks/stream", s.handleTrunkStream).Methods("GET", "OPTIONS")
		api.HandleFunc("/trunks", s.handleCreateTrunk).Methods("POST", "OPTIONS")
		api.HandleFunc("/trunks/refresh", s.handleRefreshTrunks).Methods("POST", "OPTIONS")
		api.HandleFunc("/trunk/{id}", s.handleGetTrunk).Methods("GET", "OPTIONS")
		api.HandleFunc("/trunk/{id}", s.handleUpdateTrunk).Methods("PUT", "OPTIONS")
		api.HandleFunc("/trunk/{id}/register", s.handleTrunkRegister).Methods("POST", "OPTIONS")
		api.HandleFunc("/trunk/{id}/unregister", s.handleTrunkUnregister).Methods("POST", "OPTIONS")
		api.HandleFunc("/trunk/{id}/test-incoming-push", s.handleTrunkTestIncomingPush).Methods("POST", "OPTIONS")
		api.HandleFunc("/user/trunk", s.handleUserTrunkHeartbeat).Methods("PUT", "OPTIONS")
		fmt.Printf("REST API endpoints enabled: /api/*\n")
	}

	// Serve static files for test client
	router.PathPrefix("/").Handler(http.FileServer(http.Dir("./web")))
	return router
}

// corsMiddleware adds CORS headers
func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", s.config.CORSOrigins)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Session-Id")

		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		next.ServeHTTP(w, r)
	})
}
