package logstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/telemetry"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultDBOpTimeout        = 3 * time.Second
	defaultDBQueryTimeout     = 5 * time.Second
	defaultDBDashboardTimeout = 10 * time.Second
)

var ErrDisabled = errors.New("database logging disabled")

// TrunkDetailsResolver is an optional interface implemented by LogStore
// implementations that return public_id and username alongside trunk
// credential resolution in a single database round-trip.
type TrunkDetailsResolver interface {
	ResolveTrunkDetailsByCredentials(ctx context.Context, domain string, port int, username, password string) (trunkID int64, publicID string, resolvedUsername string, leaseOwner *string, leaseUntil *time.Time, found bool, err error)
}

var (
	_ TrunkDetailsResolver = (*logStore)(nil)
	_ TrunkDetailsResolver = (*noopStore)(nil)
)

// SingleInstanceConfigurable is an optional interface implemented by LogStore
// implementations that can skip multi-instance session_directory writes and
// background cleanup workers in single-instance mode.
type SingleInstanceConfigurable interface {
	SetSingleInstance(enabled bool)
}

var (
	_ SingleInstanceConfigurable = (*logStore)(nil)
	_ SingleInstanceConfigurable = (*noopStore)(nil)
)

// withDefaultTimeout bounds deadline-less contexts (such as context.Background())
// with timeout while preserving any existing caller deadline.
func withDefaultTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		return ctx, func() {}
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

func effectivePoolMaxConns(configured int) int32 {
	if configured <= 0 {
		return int32(config.DefaultDBMaxConns)
	}
	if configured < config.MinDBMaxConns {
		return int32(config.MinDBMaxConns)
	}
	if configured > config.MaxDBMaxConns {
		return int32(config.MaxDBMaxConns)
	}
	return int32(configured)
}

const (
	defaultPoolMinConns              int32 = 2
	defaultPoolMinIdleConns          int32 = 2
	defaultPoolMaxConnLifetime             = time.Hour
	defaultPoolMaxConnLifetimeJitter       = 5 * time.Minute
	defaultPoolMaxConnIdleTime             = 30 * time.Minute
	defaultPoolPingTimeout                 = 2 * time.Second
)

func clampPoolMinConns(desired, maxConns int32) int32 {
	if maxConns <= 0 || desired <= 0 {
		return 0
	}
	if desired > maxConns {
		return maxConns
	}
	return desired
}

func applyPoolConfigDefaults(poolConfig *pgxpool.Config, configuredMaxConns int) {
	if poolConfig == nil {
		return
	}
	maxConns := effectivePoolMaxConns(configuredMaxConns)
	poolConfig.MaxConns = maxConns
	poolConfig.MinConns = clampPoolMinConns(defaultPoolMinConns, maxConns)
	poolConfig.MinIdleConns = clampPoolMinConns(defaultPoolMinIdleConns, maxConns)
	poolConfig.MaxConnLifetime = defaultPoolMaxConnLifetime
	poolConfig.MaxConnLifetimeJitter = defaultPoolMaxConnLifetimeJitter
	poolConfig.MaxConnIdleTime = defaultPoolMaxConnIdleTime
	poolConfig.PingTimeout = defaultPoolPingTimeout
}

// LogStore interface for database logging
type LogStore interface {
	// Lifecycle
	Start(ctx context.Context) error
	Stop() error

	// Session management
	UpsertSession(ctx context.Context, sess *SessionRecord) error

	// Event logging (async via queue)
	LogEvent(event *Event)

	// Payload storage (sync - returns payloadID)
	StorePayload(ctx context.Context, payload *PayloadRecord) (int64, error)

	// Client diagnostics that are not tied to a call session.
	StoreClientDiagnostic(ctx context.Context, diagnostic *ClientDiagnosticRecord) error
	ListClientDiagnostics(ctx context.Context, params ClientDiagnosticListParams) (*ClientDiagnosticListResult, error)

	// Stats recording (async via queue)
	RecordStats(stats *StatsRecord)

	// Dialog state
	UpsertDialog(ctx context.Context, dialog *DialogRecord) error

	// Session directory (for resume/redirect across instances)
	UpsertSessionDirectory(ctx context.Context, sessionID, ownerInstanceID, wsURL string, ttlSeconds int) error
	LookupSessionDirectory(ctx context.Context, sessionID string) (ownerInstanceID, wsURL string, found bool, err error)
	DeleteSessionDirectory(ctx context.Context, sessionID string) error

	// Gateway instance registry (for trunk redirect)
	UpsertGatewayInstance(ctx context.Context, instanceID, wsURL string, ttlSeconds int) error
	LookupGatewayInstance(ctx context.Context, instanceID string) (wsURL string, found bool, err error)

	// Trunk resolve by credentials
	ResolveTrunkByCredentials(ctx context.Context, domain string, port int, username, password string) (trunkID int64, leaseOwner *string, leaseUntil *time.Time, found bool, err error)
	ResolveOrCreateTrunk(ctx context.Context, domain string, port int, username, password, transport, instanceID string, leaseTTLSeconds int) (trunkID int64, leaseOwner *string, leaseUntil *time.Time, created bool, err error)

	// Session history (paginated)
	ListSessions(ctx context.Context, params SessionListParams) (*SessionListResult, error)

	// Session detail queries
	ListEvents(ctx context.Context, params EventListParams) (*EventListResult, error)
	ListPayloads(ctx context.Context, params PayloadListParams) (*PayloadListResult, error)
	GetPayload(ctx context.Context, payloadID int64) (*PayloadReadRecord, error)
	ListDialogs(ctx context.Context, params DialogListParams) (*DialogListResult, error)
	ListStats(ctx context.Context, params StatsListParams) (*StatsListResult, error)

	// Ops queries
	ListGatewayInstances(ctx context.Context, params GatewayInstanceListParams) (*GatewayInstanceListResult, error)
	ListSessionDirectory(ctx context.Context, params SessionDirectoryListParams) (*SessionDirectoryListResult, error)
	GetDashboardSummary(ctx context.Context, params DashboardSummaryParams) (*DashboardSummaryResult, error)

	// DB access (for TrunkManager)
	GetDB() *pgxpool.Pool
}

// logStore implements LogStore interface
type logStore struct {
	config           config.DBConfig
	pool             *pgxpool.Pool
	eventQueue       chan *Event
	statsQueue       chan *StatsRecord
	payloadQueue     chan payloadEventJob
	sessionCoalescer *sessionCoalescer
	miscQueue        chan asyncWriteJob
	eventAccepted    atomic.Uint64
	eventDropped     atomic.Uint64
	statsAccepted    atomic.Uint64
	statsDropped     atomic.Uint64
	asyncAccepted    atomic.Uint64
	asyncDropped     atomic.Uint64
	lastSuccessNS    atomic.Int64
	singleInstance   atomic.Bool
	asyncWg          sync.WaitGroup
	asyncStopCh      chan struct{}
	wg               sync.WaitGroup
	stopCh           chan struct{}
	stopOnce         sync.Once

	// Optional hooks for unit tests without a live PostgreSQL instance.
	storePayloadHook           func(ctx context.Context, payload *PayloadRecord) (int64, error)
	upsertSessionHook          func(ctx context.Context, sess *SessionRecord) error
	upsertDialogHook           func(ctx context.Context, dialog *DialogRecord) error
	upsertSessionDirHook       func(ctx context.Context, sessionID, ownerInstanceID, wsURL string, ttlSeconds int) error
	batchEventsHook            func(ctx context.Context, events []*Event) error
	batchStatsHook             func(ctx context.Context, stats []*StatsRecord) error
	copyFromHook               func(ctx context.Context, tableName pgx.Identifier, columnNames []string, rowSrc pgx.CopyFromSource) (int64, error)
	sendBatchHook              func(ctx context.Context, b *pgx.Batch) pgx.BatchResults
	sessionDirCleanupHook      func()
	gatewayInstanceCleanupHook func()
}

// noopStore is a no-op implementation when DB is disabled
type noopStore struct{}

// Noop returns a LogStore that discards all operations.
func Noop() LogStore {
	return &noopStore{}
}

func (n *noopStore) Start(ctx context.Context) error                              { return nil }
func (n *noopStore) Stop() error                                                  { return nil }
func (n *noopStore) SetSingleInstance(enabled bool)                               {}
func (n *noopStore) UpsertSession(ctx context.Context, sess *SessionRecord) error { return nil }
func (n *noopStore) LogEvent(event *Event)                                        {}
func (n *noopStore) StorePayload(ctx context.Context, payload *PayloadRecord) (int64, error) {
	return 0, nil
}
func (n *noopStore) StoreClientDiagnostic(ctx context.Context, diagnostic *ClientDiagnosticRecord) error {
	return ErrDisabled
}
func (n *noopStore) ListClientDiagnostics(ctx context.Context, params ClientDiagnosticListParams) (*ClientDiagnosticListResult, error) {
	return &ClientDiagnosticListResult{Items: []*ClientDiagnosticRecord{}, Total: 0, Page: 1, PageSize: 20}, nil
}
func (n *noopStore) RecordStats(stats *StatsRecord)                               {}
func (n *noopStore) UpsertDialog(ctx context.Context, dialog *DialogRecord) error { return nil }
func (n *noopStore) UpsertSessionDirectory(ctx context.Context, sessionID, ownerInstanceID, wsURL string, ttlSeconds int) error {
	return nil
}
func (n *noopStore) LookupSessionDirectory(ctx context.Context, sessionID string) (string, string, bool, error) {
	return "", "", false, nil
}
func (n *noopStore) DeleteSessionDirectory(ctx context.Context, sessionID string) error {
	return nil
}
func (n *noopStore) UpsertGatewayInstance(ctx context.Context, instanceID, wsURL string, ttlSeconds int) error {
	return nil
}
func (n *noopStore) LookupGatewayInstance(ctx context.Context, instanceID string) (string, bool, error) {
	return "", false, nil
}
func (n *noopStore) ResolveTrunkByCredentials(ctx context.Context, domain string, port int, username, password string) (int64, *string, *time.Time, bool, error) {
	return 0, nil, nil, false, nil
}
func (n *noopStore) ResolveTrunkDetailsByCredentials(ctx context.Context, domain string, port int, username, password string) (int64, string, string, *string, *time.Time, bool, error) {
	return 0, "", "", nil, nil, false, nil
}
func (n *noopStore) ResolveOrCreateTrunk(ctx context.Context, domain string, port int, username, password, transport, instanceID string, leaseTTLSeconds int) (int64, *string, *time.Time, bool, error) {
	return 0, nil, nil, false, nil
}
func (n *noopStore) ListSessions(ctx context.Context, params SessionListParams) (*SessionListResult, error) {
	return &SessionListResult{Items: []*SessionRecord{}, Total: 0, Page: 1, PageSize: 20}, nil
}
func (n *noopStore) GetSession(ctx context.Context, sessionID string) (*SessionRecord, error) {
	return nil, ErrDisabled
}
func (n *noopStore) ListEvents(ctx context.Context, params EventListParams) (*EventListResult, error) {
	return &EventListResult{Items: []*EventRecord{}, Total: 0, Page: 1, PageSize: 20}, nil
}
func (n *noopStore) ListPayloads(ctx context.Context, params PayloadListParams) (*PayloadListResult, error) {
	return &PayloadListResult{Items: []*PayloadReadRecord{}, Total: 0, Page: 1, PageSize: 20}, nil
}
func (n *noopStore) GetPayload(ctx context.Context, payloadID int64) (*PayloadReadRecord, error) {
	return nil, fmt.Errorf("database not available")
}
func (n *noopStore) ListDialogs(ctx context.Context, params DialogListParams) (*DialogListResult, error) {
	return &DialogListResult{Items: []*DialogRecord{}, Total: 0, Page: 1, PageSize: 20}, nil
}
func (n *noopStore) ListStats(ctx context.Context, params StatsListParams) (*StatsListResult, error) {
	return &StatsListResult{Items: []*StatsReadRecord{}, Total: 0, Page: 1, PageSize: 20}, nil
}
func (n *noopStore) ListGatewayInstances(ctx context.Context, params GatewayInstanceListParams) (*GatewayInstanceListResult, error) {
	return &GatewayInstanceListResult{Items: []*GatewayInstanceRecord{}, Total: 0, Page: 1, PageSize: 20}, nil
}
func (n *noopStore) ListSessionDirectory(ctx context.Context, params SessionDirectoryListParams) (*SessionDirectoryListResult, error) {
	return &SessionDirectoryListResult{Items: []*SessionDirectoryRecord{}, Total: 0, Page: 1, PageSize: 20}, nil
}
func (n *noopStore) GetDashboardSummary(ctx context.Context, params DashboardSummaryParams) (*DashboardSummaryResult, error) {
	return &DashboardSummaryResult{
		TotalSessions:         0,
		SessionDirectoryCount: 0,
		Series:                []DashboardSeriesPoint{},
		States:                []DashboardStateCount{},
		Directions:            []DashboardDirectionCount{},
		TopTrunks:             []DashboardTrunkCount{},
		TerminalOutcomes:      []DashboardTerminalOutcomeCount{},
		TerminalTrunks:        []DashboardTerminalTrunkCount{},
	}, nil
}
func (n *noopStore) GetDB() *pgxpool.Pool {
	return nil
}

// LogStoreHealth reports disabled persistence without making callers infer
// readiness from the non-nil no-op implementation.
func (n *noopStore) LogStoreHealth() Health {
	return Health{Enabled: false, Connected: false}
}

// New creates a new LogStore instance
func New(cfg config.DBConfig) (LogStore, error) {
	if !cfg.Enable {
		fmt.Printf("📊 Database logging: Disabled\n")
		return &noopStore{}, nil
	}

	s := &logStore{
		config: cfg,
	}
	s.ensureAsyncQueues()
	return s, nil
}

// SetSingleInstance configures whether multi-instance session_directory writes
// and cleanup workers are skipped.
func (s *logStore) SetSingleInstance(enabled bool) {
	s.singleInstance.Store(enabled)
}

// Start initializes database connection and background workers
func (s *logStore) Start(ctx context.Context) error {
	s.ensureAsyncQueues()

	// Parse DSN
	poolConfig, err := pgxpool.ParseConfig(s.config.DSN)
	if err != nil {
		return fmt.Errorf("failed to parse DSN: %w", err)
	}

	// Configure connection pool
	applyPoolConfigDefaults(poolConfig, s.config.MaxConns)

	// Create pool
	s.pool, err = pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return fmt.Errorf("failed to create pool: %w", err)
	}

	// Test connection
	if err := s.pool.Ping(ctx); err != nil {
		s.pool.Close()
		s.pool = nil
		return fmt.Errorf("failed to ping database: %w", err)
	}
	s.lastSuccessNS.Store(time.Now().UnixNano())

	fmt.Printf("✅ Database connection established\n")
	fmt.Printf("📊 Database logging: Enabled\n")
	fmt.Printf("   - Pool max conns: %d\n", poolConfig.MaxConns)
	fmt.Printf("   - Batch size: %d events\n", s.config.BatchSize)
	fmt.Printf("   - Batch interval: %d ms\n", s.config.BatchIntervalMS)
	fmt.Printf("   - Stats interval: %d ms\n", s.config.StatsIntervalMS)
	fmt.Printf("   - Log full SIP: %v\n", s.config.LogFullSIP)
	fmt.Printf("   - Single instance: %v\n", s.singleInstance.Load())

	// Start async write workers (payloads, sessions, dialogs, session_directory)
	s.startAsyncWorkers()

	// Start background batch & maintenance workers
	s.startBackgroundWorkers()

	return nil
}

func (s *logStore) startBackgroundWorkers() {
	s.ensureAsyncQueues()

	s.wg.Add(3)
	go s.eventBatchWorker()
	go s.statsBatchWorker()
	go s.partitionMaintenanceWorker()

	if !s.singleInstance.Load() {
		s.wg.Add(2)
		go s.sessionDirectoryCleanupWorker()
		go s.gatewayInstanceCleanupWorker()
	}
}

// Stop gracefully stops the log store
func (s *logStore) Stop() error {
	s.stopOnce.Do(func() {
		fmt.Printf("🛑 Stopping log store...\n")

		// Phase 1: drain async write workers first so StorePayloadAndLogEventAsync
		// finishes enqueuing linked call_events before eventBatchWorker drains.
		if s.asyncStopCh != nil {
			close(s.asyncStopCh)
		}
		s.asyncWg.Wait()

		// Phase 2: signal batch & maintenance workers to drain and stop.
		if s.stopCh != nil {
			close(s.stopCh)
		}
		s.wg.Wait()

		// Phase 3: close database pool.
		if s.pool != nil {
			s.pool.Close()
		}

		fmt.Printf("✅ Log store stopped\n")
	})
	return nil
}

// LogStoreHealth returns cached local readiness and bounded queue metrics. It
// deliberately does not issue a database probe from an HTTP request path.
func (s *logStore) LogStoreHealth() Health {
	result := Health{
		Enabled:   true,
		Connected: s.pool != nil,
		Events: QueueHealth{
			Depth:    len(s.eventQueue),
			Capacity: cap(s.eventQueue),
			Accepted: s.eventAccepted.Load(),
			Dropped:  s.eventDropped.Load(),
		},
		Stats: QueueHealth{
			Depth:    len(s.statsQueue),
			Capacity: cap(s.statsQueue),
			Accepted: s.statsAccepted.Load(),
			Dropped:  s.statsDropped.Load(),
		},
	}
	if unixNano := s.lastSuccessNS.Load(); unixNano > 0 {
		at := time.Unix(0, unixNano).UTC()
		result.LastSuccessAt = &at
	}
	return result
}

// UpsertSession inserts or updates a session record
func (s *logStore) UpsertSession(ctx context.Context, sess *SessionRecord) error {
	if s.pool == nil {
		return fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	metaJSON, err := json.Marshal(sess.Meta)
	if err != nil {
		metaJSON = []byte("{}")
	}

	query := `
		INSERT INTO call_sessions (
			session_id, created_at, updated_at, ended_at,
			direction, from_uri, to_uri,
			sip_call_id, final_state, end_reason,
			rtp_audio_port, rtp_video_port, rtcp_audio_port, rtcp_video_port,
			sip_opus_pt, audio_profile, video_profile, video_rejected,
			auth_mode, trunk_id, trunk_name, sip_username,
			meta
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23
		)
		ON CONFLICT (session_id) DO UPDATE SET
			updated_at = GREATEST(call_sessions.updated_at, EXCLUDED.updated_at),
			ended_at = COALESCE(call_sessions.ended_at, EXCLUDED.ended_at),
			direction = COALESCE(NULLIF(EXCLUDED.direction, ''), call_sessions.direction),
			from_uri = COALESCE(NULLIF(EXCLUDED.from_uri, ''), call_sessions.from_uri),
			to_uri = COALESCE(NULLIF(EXCLUDED.to_uri, ''), call_sessions.to_uri),
			sip_call_id = COALESCE(NULLIF(EXCLUDED.sip_call_id, ''), call_sessions.sip_call_id),
			final_state = CASE
				WHEN call_sessions.final_state = 'ended' OR call_sessions.ended_at IS NOT NULL THEN 'ended'
				ELSE EXCLUDED.final_state
			END,
			end_reason = CASE
				WHEN call_sessions.final_state = 'ended' OR call_sessions.ended_at IS NOT NULL
					THEN COALESCE(NULLIF(call_sessions.end_reason, ''), EXCLUDED.end_reason)
				ELSE EXCLUDED.end_reason
			END,
			rtp_audio_port = EXCLUDED.rtp_audio_port,
			rtp_video_port = EXCLUDED.rtp_video_port,
			rtcp_audio_port = EXCLUDED.rtcp_audio_port,
			rtcp_video_port = EXCLUDED.rtcp_video_port,
			sip_opus_pt = EXCLUDED.sip_opus_pt,
			audio_profile = EXCLUDED.audio_profile,
			video_profile = EXCLUDED.video_profile,
			video_rejected = EXCLUDED.video_rejected,
			auth_mode = COALESCE(NULLIF(EXCLUDED.auth_mode, ''), call_sessions.auth_mode),
			trunk_id = EXCLUDED.trunk_id,
			trunk_name = COALESCE(NULLIF(EXCLUDED.trunk_name, ''), call_sessions.trunk_name),
			sip_username = COALESCE(NULLIF(EXCLUDED.sip_username, ''), call_sessions.sip_username),
			meta = COALESCE(NULLIF(call_sessions.meta,'null'::jsonb),'{}'::jsonb) || COALESCE(NULLIF(EXCLUDED.meta,'null'::jsonb),'{}'::jsonb)
	`

	_, err = s.pool.Exec(ctx, query,
		sess.SessionID, sess.CreatedAt, sess.UpdatedAt, sess.EndedAt,
		sess.Direction, sess.FromURI, sess.ToURI,
		sess.SIPCallID, sess.FinalState, sess.EndReason,
		sess.RTPAudioPort, sess.RTPVideoPort, sess.RTCPAudioPort, sess.RTCPVideoPort,
		sess.SIPOpusPT, sess.AudioProfile, sess.VideoProfile, sess.VideoRejected,
		sess.AuthMode, sess.TrunkID, sess.TrunkName, sess.SIPUsername,
		metaJSON,
	)
	if err == nil {
		s.lastSuccessNS.Store(time.Now().UnixNano())
		return nil
	}

	// Backward compatibility: if DB has not been migrated with auth_* columns yet,
	// fall back to legacy upsert so session tracking keeps working.
	if !isUndefinedColumnError(err) {
		return err
	}

	legacyQuery := `
		INSERT INTO call_sessions (
			session_id, created_at, updated_at, ended_at,
			direction, from_uri, to_uri,
			sip_call_id, final_state, end_reason,
			rtp_audio_port, rtp_video_port, rtcp_audio_port, rtcp_video_port,
			sip_opus_pt, audio_profile, video_profile, video_rejected,
			meta
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19
		)
		ON CONFLICT (session_id) DO UPDATE SET
			updated_at = GREATEST(call_sessions.updated_at, EXCLUDED.updated_at),
			ended_at = COALESCE(call_sessions.ended_at, EXCLUDED.ended_at),
			direction = COALESCE(NULLIF(EXCLUDED.direction, ''), call_sessions.direction),
			from_uri = COALESCE(NULLIF(EXCLUDED.from_uri, ''), call_sessions.from_uri),
			to_uri = COALESCE(NULLIF(EXCLUDED.to_uri, ''), call_sessions.to_uri),
			sip_call_id = COALESCE(NULLIF(EXCLUDED.sip_call_id, ''), call_sessions.sip_call_id),
			final_state = CASE
				WHEN call_sessions.final_state = 'ended' OR call_sessions.ended_at IS NOT NULL THEN 'ended'
				ELSE EXCLUDED.final_state
			END,
			end_reason = CASE
				WHEN call_sessions.final_state = 'ended' OR call_sessions.ended_at IS NOT NULL
					THEN COALESCE(NULLIF(call_sessions.end_reason, ''), EXCLUDED.end_reason)
				ELSE EXCLUDED.end_reason
			END,
			rtp_audio_port = EXCLUDED.rtp_audio_port,
			rtp_video_port = EXCLUDED.rtp_video_port,
			rtcp_audio_port = EXCLUDED.rtcp_audio_port,
			rtcp_video_port = EXCLUDED.rtcp_video_port,
			sip_opus_pt = EXCLUDED.sip_opus_pt,
			audio_profile = EXCLUDED.audio_profile,
			video_profile = EXCLUDED.video_profile,
			video_rejected = EXCLUDED.video_rejected,
			meta = COALESCE(NULLIF(call_sessions.meta,'null'::jsonb),'{}'::jsonb) || COALESCE(NULLIF(EXCLUDED.meta,'null'::jsonb),'{}'::jsonb)
	`

	_, legacyErr := s.pool.Exec(ctx, legacyQuery,
		sess.SessionID, sess.CreatedAt, sess.UpdatedAt, sess.EndedAt,
		sess.Direction, sess.FromURI, sess.ToURI,
		sess.SIPCallID, sess.FinalState, sess.EndReason,
		sess.RTPAudioPort, sess.RTPVideoPort, sess.RTCPAudioPort, sess.RTCPVideoPort,
		sess.SIPOpusPT, sess.AudioProfile, sess.VideoProfile, sess.VideoRejected,
		metaJSON,
	)
	if legacyErr != nil {
		return fmt.Errorf("upsert session failed on new+legacy schema: new=%v legacy=%w", err, legacyErr)
	}
	s.lastSuccessNS.Store(time.Now().UnixNano())

	return nil
}

func isUndefinedColumnError(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "42703"
	}
	return false
}

// LogEvent queues an event for async batch insert
func (s *logStore) LogEvent(event *Event) {
	if (s.pool == nil && s.batchEventsHook == nil) || event == nil || s.eventQueue == nil {
		return
	}

	select {
	case s.eventQueue <- event:
		s.eventAccepted.Add(1)
	default:
		s.eventDropped.Add(1)
		telemetry.LogPersistenceDrop(context.Background())
		// Queue full - drop event and log warning
		fmt.Printf("⚠️ Event queue full, dropping event: %s/%s\n", event.Category, event.Name)
	}
}

// StorePayload stores a payload and returns its ID
func (s *logStore) StorePayload(ctx context.Context, payload *PayloadRecord) (int64, error) {
	if s.pool == nil {
		return 0, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	parsedJSON, err := json.Marshal(payload.Parsed)
	if err != nil {
		parsedJSON = []byte("{}")
	}

	query := `
		INSERT INTO call_payloads (
			ts, session_id, kind, content_type, body_text, body_bytes_b64, parsed
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7
		) RETURNING payload_id
	`

	var payloadID int64
	err = s.pool.QueryRow(ctx, query,
		payload.Timestamp, payload.SessionID, payload.Kind,
		payload.ContentType, payload.BodyText, payload.BodyBytesB64,
		parsedJSON,
	).Scan(&payloadID)
	if err == nil {
		s.lastSuccessNS.Store(time.Now().UnixNano())
	}

	return payloadID, err
}

// StoreClientDiagnostic stores a non-session client diagnostics event.
func (s *logStore) StoreClientDiagnostic(ctx context.Context, diagnostic *ClientDiagnosticRecord) error {
	if s.pool == nil {
		return fmt.Errorf("database pool not initialized")
	}
	if diagnostic == nil {
		return nil
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	dataJSON, err := json.Marshal(diagnostic.Data)
	if err != nil {
		dataJSON = []byte("{}")
	}

	query := `
		INSERT INTO client_diagnostic_events (
			ts, client_trace_id, auth_subject, auth_realm, preferred_username,
			source, level, name, app_version, platform, device_id_hash, data
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12
		)
	`
	_, err = s.pool.Exec(ctx, query,
		diagnostic.Timestamp,
		diagnostic.ClientTraceID,
		diagnostic.AuthSubject,
		diagnostic.AuthRealm,
		diagnostic.PreferredUsername,
		diagnostic.Source,
		diagnostic.Level,
		diagnostic.Name,
		diagnostic.AppVersion,
		diagnostic.Platform,
		diagnostic.DeviceIDHash,
		dataJSON,
	)
	return err
}

// ListClientDiagnostics returns non-session client diagnostics with pagination and filtering.
func (s *logStore) ListClientDiagnostics(ctx context.Context, params ClientDiagnosticListParams) (*ClientDiagnosticListResult, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBQueryTimeout)
	defer cancel()

	params.Page, params.PageSize = normalisePagination(params.Page, params.PageSize)
	where := "WHERE 1=1"
	args := []interface{}{}
	argIdx := 1

	addFilter := func(column, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		where += fmt.Sprintf(" AND %s = $%d", column, argIdx)
		args = append(args, strings.TrimSpace(value))
		argIdx++
	}
	addFilter("client_trace_id", params.ClientTraceID)
	addFilter("auth_subject", params.AuthSubject)
	addFilter("source", params.Source)
	addFilter("level", params.Level)
	addFilter("name", params.Name)

	countSQL := "SELECT COUNT(*) FROM client_diagnostic_events " + where
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count query failed: %w", err)
	}

	offset := (params.Page - 1) * params.PageSize
	dataSQL := fmt.Sprintf(`
		SELECT id, ts, COALESCE(client_trace_id,''), COALESCE(auth_subject,''),
		       COALESCE(auth_realm,''), COALESCE(preferred_username,''),
		       source, level, name, COALESCE(app_version,''), COALESCE(platform,''),
		       COALESCE(device_id_hash,''), data
		FROM client_diagnostic_events
		%s
		ORDER BY ts DESC
		LIMIT $%d OFFSET $%d
	`, where, argIdx, argIdx+1)
	args = append(args, params.PageSize, offset)

	rows, err := s.pool.Query(ctx, dataSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	items := make([]*ClientDiagnosticRecord, 0)
	for rows.Next() {
		record := &ClientDiagnosticRecord{Data: make(map[string]interface{})}
		var dataJSON []byte
		if err := rows.Scan(
			&record.ID,
			&record.Timestamp,
			&record.ClientTraceID,
			&record.AuthSubject,
			&record.AuthRealm,
			&record.PreferredUsername,
			&record.Source,
			&record.Level,
			&record.Name,
			&record.AppVersion,
			&record.Platform,
			&record.DeviceIDHash,
			&dataJSON,
		); err != nil {
			return nil, fmt.Errorf("scan failed: %w", err)
		}
		if len(dataJSON) > 0 {
			_ = json.Unmarshal(dataJSON, &record.Data)
		}
		items = append(items, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", err)
	}

	return &ClientDiagnosticListResult{Items: items, Total: total, Page: params.Page, PageSize: params.PageSize}, nil
}

// RecordStats queues stats for async batch insert
func (s *logStore) RecordStats(stats *StatsRecord) {
	if (s.pool == nil && s.batchStatsHook == nil) || stats == nil || s.statsQueue == nil {
		return
	}

	select {
	case s.statsQueue <- stats:
		s.statsAccepted.Add(1)
	default:
		s.statsDropped.Add(1)
		telemetry.LogPersistenceDrop(context.Background())
		// Queue full - drop stats and log warning
		fmt.Printf("⚠️ Stats queue full, dropping stats for session: %s\n", stats.SessionID)
	}
}

// UpsertDialog inserts or updates a SIP dialog record
func (s *logStore) UpsertDialog(ctx context.Context, dialog *DialogRecord) error {
	if s.pool == nil {
		return fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	routeSetJSON, err := json.Marshal(dialog.RouteSet)
	if err != nil {
		routeSetJSON = []byte("[]")
	}

	query := `
		INSERT INTO sip_dialogs (
			session_id, ts, sip_call_id, from_tag, to_tag, remote_contact, cseq, route_set
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8
		)
	`

	_, err = s.pool.Exec(ctx, query,
		dialog.SessionID, dialog.Timestamp, dialog.SIPCallID,
		dialog.FromTag, dialog.ToTag, dialog.RemoteContact,
		dialog.CSeq, routeSetJSON,
	)
	if err == nil {
		s.lastSuccessNS.Store(time.Now().UnixNano())
	}

	return err
}

// UpsertSessionDirectory inserts or updates session directory entry
func (s *logStore) UpsertSessionDirectory(ctx context.Context, sessionID, ownerInstanceID, wsURL string, ttlSeconds int) error {
	if s.singleInstance.Load() {
		return nil
	}
	if s.pool == nil {
		return fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	expiresAt := time.Now().Add(time.Duration(ttlSeconds) * time.Second)

	query := `
		INSERT INTO session_directory (session_id, owner_instance_id, ws_url, expires_at, updated_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (session_id)
		DO UPDATE SET
			owner_instance_id = EXCLUDED.owner_instance_id,
			ws_url = EXCLUDED.ws_url,
			expires_at = EXCLUDED.expires_at,
			updated_at = NOW()
	`

	_, err := s.pool.Exec(ctx, query, sessionID, ownerInstanceID, wsURL, expiresAt)
	if err == nil {
		s.lastSuccessNS.Store(time.Now().UnixNano())
	}
	return err
}

// LookupSessionDirectory looks up session directory entry
func (s *logStore) LookupSessionDirectory(ctx context.Context, sessionID string) (ownerInstanceID, wsURL string, found bool, err error) {
	if s.pool == nil {
		return "", "", false, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	query := `
		SELECT owner_instance_id, ws_url
		FROM session_directory
		WHERE session_id = $1 AND expires_at > NOW()
	`

	err = s.pool.QueryRow(ctx, query, sessionID).Scan(&ownerInstanceID, &wsURL)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", false, nil
		}
		return "", "", false, err
	}

	return ownerInstanceID, wsURL, true, nil
}

// DeleteSessionDirectory deletes a session directory entry
func (s *logStore) DeleteSessionDirectory(ctx context.Context, sessionID string) error {
	if s.pool == nil {
		return fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	query := `DELETE FROM session_directory WHERE session_id = $1`
	_, err := s.pool.Exec(ctx, query, sessionID)
	return err
}

// sessionDirectoryCleanupWorker periodically cleans up expired session directory entries
func (s *logStore) sessionDirectoryCleanupWorker() {
	defer s.wg.Done()

	// Cleanup every 5 minutes (hardcoded, can be made configurable later)
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	cleanup := func() {
		if s.sessionDirCleanupHook != nil {
			s.sessionDirCleanupHook()
			return
		}
		if s.pool == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		query := `DELETE FROM session_directory WHERE expires_at < NOW()`
		result, err := s.pool.Exec(ctx, query)
		if err != nil {
			fmt.Printf("⚠️ Session directory cleanup failed: %v\n", err)
			return
		}

		if result.RowsAffected() > 0 {
			fmt.Printf("🧹 Cleaned up %d expired session directory entries\n", result.RowsAffected())
		}
	}

	// Initial cleanup on startup
	cleanup()

	for {
		select {
		case <-ticker.C:
			cleanup()

		case <-s.stopCh:
			fmt.Printf("📊 Session directory cleanup worker stopped\n")
			return
		}
	}
}

// UpsertGatewayInstance inserts or updates a gateway instance registry entry
func (s *logStore) UpsertGatewayInstance(ctx context.Context, instanceID, wsURL string, ttlSeconds int) error {
	if s.pool == nil {
		return fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	expiresAt := time.Now().Add(time.Duration(ttlSeconds) * time.Second)

	query := `
		INSERT INTO gateway_instances (instance_id, ws_url, expires_at, updated_at)
		VALUES ($1, $2, $3, NOW())
		ON CONFLICT (instance_id)
		DO UPDATE SET
			ws_url = EXCLUDED.ws_url,
			expires_at = EXCLUDED.expires_at,
			updated_at = NOW()
	`

	_, err := s.pool.Exec(ctx, query, instanceID, wsURL, expiresAt)
	return err
}

// LookupGatewayInstance looks up a gateway instance registry entry
func (s *logStore) LookupGatewayInstance(ctx context.Context, instanceID string) (wsURL string, found bool, err error) {
	if s.pool == nil {
		return "", false, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	query := `
		SELECT ws_url
		FROM gateway_instances
		WHERE instance_id = $1 AND expires_at > NOW()
	`

	err = s.pool.QueryRow(ctx, query, instanceID).Scan(&wsURL)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}

	return wsURL, true, nil
}

// ResolveTrunkDetailsByCredentials resolves trunk ID, public_id, username, and lease
// metadata by credentials in a single database query without creating a new trunk.
func (s *logStore) ResolveTrunkDetailsByCredentials(ctx context.Context, domain string, port int, username, password string) (trunkID int64, publicID string, resolvedUsername string, leaseOwner *string, leaseUntil *time.Time, found bool, err error) {
	if s.pool == nil {
		return 0, "", "", nil, nil, false, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	query := `
		SELECT id, COALESCE(public_id::text, ''), username, lease_owner, lease_until
		FROM sip_trunks
		WHERE enabled = true AND domain = $1 AND port = $2 AND username = $3 AND password = $4
	`

	err = s.pool.QueryRow(ctx, query, domain, port, username, password).Scan(&trunkID, &publicID, &resolvedUsername, &leaseOwner, &leaseUntil)
	if err == nil {
		return trunkID, publicID, resolvedUsername, leaseOwner, leaseUntil, true, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", "", nil, nil, false, nil
	}
	return 0, "", "", nil, nil, false, err
}

// ResolveTrunkByCredentials resolves trunk by credentials without creating a new trunk.
func (s *logStore) ResolveTrunkByCredentials(ctx context.Context, domain string, port int, username, password string) (trunkID int64, leaseOwner *string, leaseUntil *time.Time, found bool, err error) {
	trunkID, _, _, leaseOwner, leaseUntil, found, err = s.ResolveTrunkDetailsByCredentials(ctx, domain, port, username, password)
	return trunkID, leaseOwner, leaseUntil, found, err
}

// ResolveOrCreateTrunk resolves trunk by credentials or creates a new one
func (s *logStore) ResolveOrCreateTrunk(ctx context.Context, domain string, port int, username, password, transport, instanceID string, leaseTTLSeconds int) (trunkID int64, leaseOwner *string, leaseUntil *time.Time, created bool, err error) {
	if s.pool == nil {
		return 0, nil, nil, false, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	query := `
		SELECT id, lease_owner, lease_until
		FROM sip_trunks
		WHERE enabled = true AND domain = $1 AND port = $2 AND username = $3 AND password = $4
	`

	err = s.pool.QueryRow(ctx, query, domain, port, username, password).Scan(&trunkID, &leaseOwner, &leaseUntil)
	if err == nil {
		return trunkID, leaseOwner, leaseUntil, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, nil, false, err
	}

	if port == 0 {
		port = 5060
	}
	if transport == "" {
		transport = "tcp"
	}
	lease := time.Now().Add(time.Duration(leaseTTLSeconds) * time.Second)
	name := fmt.Sprintf("auto-%s", username)
	publicID := uuid.NewString()

	insert := `
		INSERT INTO sip_trunks (public_id, name, domain, port, username, password, transport, enabled, is_default, lease_owner, lease_until)
		VALUES ($1, $2, $3, $4, $5, $6, $7, true, false, $8, $9)
		RETURNING id, lease_owner, lease_until
	`

	err = s.pool.QueryRow(ctx, insert, publicID, name, domain, port, username, password, transport, instanceID, lease).Scan(&trunkID, &leaseOwner, &leaseUntil)
	if err != nil {
		return 0, nil, nil, false, err
	}

	return trunkID, leaseOwner, leaseUntil, true, nil
}

// gatewayInstanceCleanupWorker periodically cleans up expired gateway instance entries
func (s *logStore) gatewayInstanceCleanupWorker() {
	defer s.wg.Done()

	// Cleanup every 1 minute
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	cleanup := func() {
		if s.gatewayInstanceCleanupHook != nil {
			s.gatewayInstanceCleanupHook()
			return
		}
		if s.pool == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		query := `DELETE FROM gateway_instances WHERE expires_at < NOW()`
		result, err := s.pool.Exec(ctx, query)
		if err != nil {
			fmt.Printf("⚠️ Gateway instance cleanup failed: %v\n", err)
			return
		}

		if result.RowsAffected() > 0 {
			fmt.Printf("🧹 Cleaned up %d expired gateway instances\n", result.RowsAffected())
		}
	}

	cleanup()

	for {
		select {
		case <-ticker.C:
			cleanup()
		case <-s.stopCh:
			fmt.Printf("📊 Gateway instance cleanup worker stopped\n")
			return
		}
	}
}

func buildListSessionsQueries(params SessionListParams) (countSQL, dataSQL string, countArgs, dataArgs []interface{}) {
	// Build dynamic WHERE clause
	where := "WHERE 1=1"
	args := []interface{}{}
	argIdx := 1
	eq := func(expr, value string) {
		if value == "" {
			return
		}
		where += fmt.Sprintf(" AND ("+expr+") = $%d", argIdx)
		args = append(args, value)
		argIdx++
	}
	eq(outcomeSQL, params.Outcome)
	eq("cs.meta->>'sipServer'", params.SIPServer)
	for i, value := range []string{params.MinSeconds, params.MaxSeconds} {
		if n, err := strconv.Atoi(value); err == nil && n >= 0 {
			op := []string{">=", "<="}[i]
			where += fmt.Sprintf(" AND EXTRACT(EPOCH FROM (cs.ended_at-cs.created_at)) %s $%d::double precision", op, argIdx)
			args = append(args, float64(n))
			argIdx++
		}
	}
	eq("COALESCE(NULLIF(cs.meta->>'clientPlatform',''),'unknown')", params.Platform)
	eq("cs.trunk_id::text", params.Trunk)
	eq("cs.meta->>'iceRoute'", params.ICERoute)
	eq("cs.meta->>'instance'", params.Instance)
	eq("cs.meta->>'clientVersion'", params.ClientVersion)
	eq("cs.meta->>'gatewayVersion'", params.GatewayVersion)
	eq("cs.meta->>'sipCode'", params.SIPCode)
	if params.Codec != "" {
		where += fmt.Sprintf(" AND lower($%d::text) IN (lower(cs.meta->>'audioCodec'),lower(cs.meta->>'videoCodec'))", argIdx)
		args = append(args, params.Codec)
		argIdx++
	}
	switch params.Issue {
	case "audioGap", "videoGap", "reconnecting", "highRTT":
		eq("cs.meta->>'"+params.Issue+"'", "true")
	case "any":
		where += " AND " + issueSQL
	}
	source := "call_sessions"
	if params.MediaRoute != "" {
		source = "k2_route_listing"
		// Missing evidence is Detecting on a live call. Restrict pending rows
		// before parsing SDP so a busy gateway pays nothing for live calls
		// when filtering the history of unresolved or failed attempts.
		guard := ""
		switch params.MediaRoute {
		case "unknown", "nomedia":
			guard = "cs.ended_at IS NOT NULL AND "
		case "detecting":
			guard = "cs.ended_at IS NULL AND "
		}
		if len(params.LiveRoutes) > 0 && guard == "" {
			// The ended arm retains its indexed equality. Share one local snapshot
			// across both queries. Do not let a cached result override a closed call.
			source = fmt.Sprintf(`(SELECT * FROM k2_route_listing WHERE ended_at IS NOT NULL AND filter_route=$%[1]d
     UNION ALL SELECT * FROM k2_route_listing WHERE ended_at IS NULL AND media_rev=0
      AND COALESCE($%[2]d::jsonb->>session_id,filter_route)=$%[1]d)`, argIdx, argIdx+1)
			args = append(args, params.MediaRoute, params.LiveRoutes)
			argIdx += 2
		} else {
			where += fmt.Sprintf(" AND "+guard+"cs.filter_route=$%d", argIdx)
			args = append(args, params.MediaRoute)
			argIdx++
		}
	}
	if params.SessionID != "" {
		where += fmt.Sprintf(" AND cs.session_id = $%d", argIdx)
		args = append(args, params.SessionID)
		argIdx++
	}
	if params.Direction != "" {
		where += fmt.Sprintf(" AND cs.direction = $%d", argIdx)
		args = append(args, params.Direction)
		argIdx++
	}
	if params.State != "" {
		where += fmt.Sprintf(" AND cs.final_state = $%d", argIdx)
		args = append(args, params.State)
		argIdx++
	}
	if params.EndReason != "" {
		where += fmt.Sprintf(" AND cs.end_reason = $%d", argIdx)
		args = append(args, params.EndReason)
		argIdx++
	}
	if params.Search != "" {
		where += fmt.Sprintf(" AND (cs.session_id ILIKE $%d OR COALESCE(NULLIF(cs.from_uri, ''), st.username, '') ILIKE $%d OR cs.to_uri ILIKE $%d OR cs.sip_call_id ILIKE $%d)", argIdx, argIdx+1, argIdx+2, argIdx+3)
		like := "%" + params.Search + "%"
		args = append(args, like, like, like, like)
		argIdx += 4
	}
	if params.CreatedAfter != nil {
		where += fmt.Sprintf(" AND cs.created_at >= $%d", argIdx)
		args = append(args, *params.CreatedAfter)
		argIdx++
	}
	if params.CreatedBefore != nil {
		where += fmt.Sprintf(" AND cs.created_at <= $%d", argIdx)
		args = append(args, *params.CreatedBefore)
		argIdx++
	}

	trunkJoin := `
		LEFT JOIN sip_trunks st
		  ON st.id = COALESCE(
		    cs.trunk_id,
		    CASE WHEN (cs.meta->>'trunkId') ~ '^[0-9]+$' THEN (cs.meta->>'trunkId')::bigint END
		  )
	`

	if params.Search != "" {
		countSQL = `
		SELECT COUNT(*)
		FROM ` + source + ` cs` + trunkJoin + where
	} else {
		countSQL = `
		SELECT COUNT(*)
		FROM ` + source + ` cs
		` + where
	}
	countArgs = append([]interface{}{}, args...)

	offset := (params.Page - 1) * params.PageSize
	dataSQL = fmt.Sprintf(`
		SELECT cs.session_id, cs.created_at, cs.updated_at, cs.ended_at,
		       cs.direction, COALESCE(NULLIF(cs.from_uri, ''), st.username, '') AS from_uri, cs.to_uri,
		       cs.sip_call_id, cs.final_state, cs.end_reason,
		       cs.rtp_audio_port, cs.rtp_video_port, cs.rtcp_audio_port, cs.rtcp_video_port,
		       cs.sip_opus_pt, COALESCE(cs.audio_profile,''), COALESCE(cs.video_profile,''), COALESCE(cs.video_rejected, false),
		       COALESCE(cs.auth_mode,''), cs.trunk_id, COALESCE(cs.trunk_name,''), COALESCE(cs.sip_username,''),
		       COALESCE(NULLIF(cs.meta,'null'::jsonb),'{}'::jsonb) || jsonb_build_object('outcome',`+outcomeSQL+`)
		FROM `+source+` cs%s%s
		ORDER BY cs.created_at DESC,cs.session_id
		LIMIT $%d OFFSET $%d
	`, trunkJoin, where, argIdx, argIdx+1)
	dataArgs = append(args, params.PageSize, offset)
	return countSQL, dataSQL, countArgs, dataArgs
}

// ListSessions returns call sessions from the database with pagination, search, and filtering.
func (s *logStore) ListSessions(ctx context.Context, params SessionListParams) (*SessionListResult, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBQueryTimeout)
	defer cancel()

	// Normalise pagination defaults
	params.Page, params.PageSize = normalisePagination(params.Page, params.PageSize)

	countSQL, dataSQL, countArgs, dataArgs := buildListSessionsQueries(params)

	// Count total matching rows
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, countArgs...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count query failed: %w", err)
	}

	// Fetch page
	rows, err := s.pool.Query(ctx, dataSQL, dataArgs...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	sessions := make([]*SessionRecord, 0)
	for rows.Next() {
		sess := &SessionRecord{Meta: make(map[string]interface{})}
		var metaJSON []byte
		err := rows.Scan(
			&sess.SessionID, &sess.CreatedAt, &sess.UpdatedAt, &sess.EndedAt,
			&sess.Direction, &sess.FromURI, &sess.ToURI,
			&sess.SIPCallID, &sess.FinalState, &sess.EndReason,
			&sess.RTPAudioPort, &sess.RTPVideoPort, &sess.RTCPAudioPort, &sess.RTCPVideoPort,
			&sess.SIPOpusPT, &sess.AudioProfile, &sess.VideoProfile, &sess.VideoRejected,
			&sess.AuthMode, &sess.TrunkID, &sess.TrunkName, &sess.SIPUsername,
			&metaJSON,
		)
		if err != nil {
			return nil, fmt.Errorf("scan failed: %w", err)
		}
		if len(metaJSON) > 0 {
			_ = json.Unmarshal(metaJSON, &sess.Meta)
		}
		sessions = append(sessions, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", err)
	}

	return &SessionListResult{
		Items:    sessions,
		Total:    total,
		Page:     params.Page,
		PageSize: params.PageSize,
	}, nil
}

// GetSession returns one persisted session through a dedicated typed read path.
func (s *logStore) GetSession(ctx context.Context, sessionID string) (*SessionRecord, error) {
	result, err := s.ListSessions(ctx, SessionListParams{SessionID: sessionID, Page: 1, PageSize: 1})
	if err != nil {
		return nil, err
	}
	if len(result.Items) == 0 {
		return nil, nil
	}
	return result.Items[0], nil
}

// normalisePagination normalises pagination defaults
func normalisePagination(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

// ListEvents returns call events for a session with pagination and filtering.
func (s *logStore) ListEvents(ctx context.Context, params EventListParams) (*EventListResult, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBQueryTimeout)
	defer cancel()

	params.Page, params.PageSize = normalisePagination(params.Page, params.PageSize)

	where := "WHERE session_id = $1"
	args := []interface{}{params.SessionID}
	argIdx := 2

	if params.Category != "" {
		where += fmt.Sprintf(" AND category = $%d", argIdx)
		args = append(args, params.Category)
		argIdx++
	}
	if params.Name != "" {
		where += fmt.Sprintf(" AND name ILIKE $%d", argIdx)
		args = append(args, "%"+params.Name+"%")
		argIdx++
	}
	if params.SIPStatusCode > 0 {
		where += fmt.Sprintf(" AND sip_status_code = $%d", argIdx)
		args = append(args, params.SIPStatusCode)
		argIdx++
	}

	countSQL := "SELECT COUNT(*) FROM call_events " + where
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count query failed: %w", err)
	}

	offset := (params.Page - 1) * params.PageSize
	dataSQL := fmt.Sprintf(`
		SELECT id, ts, session_id, category, name,
		       COALESCE(sip_method,''), COALESCE(sip_status_code,0), COALESCE(sip_call_id,''),
		       COALESCE(state,''), payload_id, data
		FROM call_events
		%s
		ORDER BY ts ASC
		LIMIT $%d OFFSET $%d
	`, where, argIdx, argIdx+1)
	args = append(args, params.PageSize, offset)

	rows, err := s.pool.Query(ctx, dataSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	items := make([]*EventRecord, 0)
	for rows.Next() {
		ev := &EventRecord{Data: make(map[string]interface{})}
		var dataJSON []byte
		err := rows.Scan(
			&ev.ID, &ev.Timestamp, &ev.SessionID, &ev.Category, &ev.Name,
			&ev.SIPMethod, &ev.SIPStatusCode, &ev.SIPCallID,
			&ev.State, &ev.PayloadID, &dataJSON,
		)
		if err != nil {
			return nil, fmt.Errorf("scan failed: %w", err)
		}
		if len(dataJSON) > 0 {
			_ = json.Unmarshal(dataJSON, &ev.Data)
		}
		items = append(items, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", err)
	}

	return &EventListResult{Items: items, Total: total, Page: params.Page, PageSize: params.PageSize}, nil
}

// ListPayloads returns call payloads for a session with pagination and filtering.
func (s *logStore) ListPayloads(ctx context.Context, params PayloadListParams) (*PayloadListResult, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBQueryTimeout)
	defer cancel()

	params.Page, params.PageSize = normalisePagination(params.Page, params.PageSize)

	where := "WHERE session_id = $1"
	args := []interface{}{params.SessionID}
	argIdx := 2

	if params.Kind != "" {
		where += fmt.Sprintf(" AND kind = $%d", argIdx)
		args = append(args, params.Kind)
		argIdx++
	}

	countSQL := "SELECT COUNT(*) FROM call_payloads " + where
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count query failed: %w", err)
	}

	offset := (params.Page - 1) * params.PageSize
	dataSQL := fmt.Sprintf(`
		SELECT payload_id, ts, session_id, kind, COALESCE(content_type,''),
		       COALESCE(body_text,''), COALESCE(body_bytes_b64,''), parsed
		FROM call_payloads
		%s
		ORDER BY ts ASC
		LIMIT $%d OFFSET $%d
	`, where, argIdx, argIdx+1)
	args = append(args, params.PageSize, offset)

	rows, err := s.pool.Query(ctx, dataSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	items := make([]*PayloadReadRecord, 0)
	for rows.Next() {
		p := &PayloadReadRecord{Parsed: make(map[string]interface{})}
		var parsedJSON []byte
		err := rows.Scan(
			&p.PayloadID, &p.Timestamp, &p.SessionID, &p.Kind, &p.ContentType,
			&p.BodyText, &p.BodyBytesB64, &parsedJSON,
		)
		if err != nil {
			return nil, fmt.Errorf("scan failed: %w", err)
		}
		if len(parsedJSON) > 0 {
			_ = json.Unmarshal(parsedJSON, &p.Parsed)
		}
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", err)
	}

	return &PayloadListResult{Items: items, Total: total, Page: params.Page, PageSize: params.PageSize}, nil
}

// GetPayload returns a single payload by ID.
func (s *logStore) GetPayload(ctx context.Context, payloadID int64) (*PayloadReadRecord, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBOpTimeout)
	defer cancel()

	query := `
		SELECT payload_id, ts, session_id, kind, COALESCE(content_type,''),
		       COALESCE(body_text,''), COALESCE(body_bytes_b64,''), parsed
		FROM call_payloads
		WHERE payload_id = $1
	`

	p := &PayloadReadRecord{Parsed: make(map[string]interface{})}
	var parsedJSON []byte
	err := s.pool.QueryRow(ctx, query, payloadID).Scan(
		&p.PayloadID, &p.Timestamp, &p.SessionID, &p.Kind, &p.ContentType,
		&p.BodyText, &p.BodyBytesB64, &parsedJSON,
	)
	if err != nil {
		return nil, fmt.Errorf("payload not found: %w", err)
	}
	if len(parsedJSON) > 0 {
		_ = json.Unmarshal(parsedJSON, &p.Parsed)
	}

	return p, nil
}

// ListDialogs returns SIP dialog snapshots for a session with pagination.
func (s *logStore) ListDialogs(ctx context.Context, params DialogListParams) (*DialogListResult, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBQueryTimeout)
	defer cancel()

	params.Page, params.PageSize = normalisePagination(params.Page, params.PageSize)

	where := "WHERE session_id = $1"
	args := []interface{}{params.SessionID}
	argIdx := 2

	countSQL := "SELECT COUNT(*) FROM sip_dialogs " + where
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count query failed: %w", err)
	}

	offset := (params.Page - 1) * params.PageSize
	dataSQL := fmt.Sprintf(`
		SELECT id, session_id, ts, COALESCE(sip_call_id,''),
		       COALESCE(from_tag,''), COALESCE(to_tag,''), COALESCE(remote_contact,''),
		       COALESCE(cseq,0), route_set
		FROM sip_dialogs
		%s
		ORDER BY ts ASC
		LIMIT $%d OFFSET $%d
	`, where, argIdx, argIdx+1)
	args = append(args, params.PageSize, offset)

	rows, err := s.pool.Query(ctx, dataSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	items := make([]*DialogRecord, 0)
	for rows.Next() {
		d := &DialogRecord{}
		var routeSetJSON []byte
		err := rows.Scan(
			&d.ID, &d.SessionID, &d.Timestamp, &d.SIPCallID,
			&d.FromTag, &d.ToTag, &d.RemoteContact,
			&d.CSeq, &routeSetJSON,
		)
		if err != nil {
			return nil, fmt.Errorf("scan failed: %w", err)
		}
		if len(routeSetJSON) > 0 {
			_ = json.Unmarshal(routeSetJSON, &d.RouteSet)
		}
		items = append(items, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", err)
	}

	return &DialogListResult{Items: items, Total: total, Page: params.Page, PageSize: params.PageSize}, nil
}

// ListStats returns call stats for a session with pagination.
func (s *logStore) ListStats(ctx context.Context, params StatsListParams) (*StatsListResult, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBQueryTimeout)
	defer cancel()

	params.Page, params.PageSize = normalisePagination(params.Page, params.PageSize)

	where := "WHERE session_id = $1"
	args := []interface{}{params.SessionID}
	argIdx := 2

	countSQL := "SELECT COUNT(*) FROM call_stats " + where
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count query failed: %w", err)
	}

	offset := (params.Page - 1) * params.PageSize
	dataSQL := fmt.Sprintf(`
		SELECT id, ts, session_id,
		       COALESCE(pli_sent,0), COALESCE(pli_response,0),
		       last_pli_sent_at, last_keyframe_at,
		       COALESCE(audio_rtcp_rr,0), COALESCE(audio_rtcp_sr,0),
		       COALESCE(video_rtcp_rr,0), COALESCE(video_rtcp_sr,0),
		       data
		FROM call_stats
		%s
		ORDER BY ts ASC
		LIMIT $%d OFFSET $%d
	`, where, argIdx, argIdx+1)
	args = append(args, params.PageSize, offset)

	rows, err := s.pool.Query(ctx, dataSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	items := make([]*StatsReadRecord, 0)
	for rows.Next() {
		st := &StatsReadRecord{Data: make(map[string]interface{})}
		var dataJSON []byte
		err := rows.Scan(
			&st.ID, &st.Timestamp, &st.SessionID,
			&st.PLISent, &st.PLIResponse,
			&st.LastPLISentAt, &st.LastKeyframeAt,
			&st.AudioRTCPRR, &st.AudioRTCPSR,
			&st.VideoRTCPRR, &st.VideoRTCPSR,
			&dataJSON,
		)
		if err != nil {
			return nil, fmt.Errorf("scan failed: %w", err)
		}
		if len(dataJSON) > 0 {
			_ = json.Unmarshal(dataJSON, &st.Data)
		}
		items = append(items, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", err)
	}

	return &StatsListResult{Items: items, Total: total, Page: params.Page, PageSize: params.PageSize}, nil
}

// ListGatewayInstances returns gateway instances with pagination.
func (s *logStore) ListGatewayInstances(ctx context.Context, params GatewayInstanceListParams) (*GatewayInstanceListResult, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBQueryTimeout)
	defer cancel()

	params.Page, params.PageSize = normalisePagination(params.Page, params.PageSize)

	where := "WHERE 1=1"
	args := []interface{}{}
	argIdx := 1

	if params.Search != "" {
		where += fmt.Sprintf(" AND (instance_id ILIKE $%d OR ws_url ILIKE $%d)", argIdx, argIdx+1)
		like := "%" + params.Search + "%"
		args = append(args, like, like)
		argIdx += 2
	}

	countSQL := "SELECT COUNT(*) FROM gateway_instances " + where
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count query failed: %w", err)
	}

	offset := (params.Page - 1) * params.PageSize
	dataSQL := fmt.Sprintf(`
		SELECT instance_id, ws_url, expires_at, updated_at
		FROM gateway_instances
		%s
		ORDER BY updated_at DESC
		LIMIT $%d OFFSET $%d
	`, where, argIdx, argIdx+1)
	args = append(args, params.PageSize, offset)

	rows, err := s.pool.Query(ctx, dataSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	items := make([]*GatewayInstanceRecord, 0)
	for rows.Next() {
		gi := &GatewayInstanceRecord{}
		err := rows.Scan(&gi.InstanceID, &gi.WSURL, &gi.ExpiresAt, &gi.UpdatedAt)
		if err != nil {
			return nil, fmt.Errorf("scan failed: %w", err)
		}
		items = append(items, gi)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", err)
	}

	return &GatewayInstanceListResult{Items: items, Total: total, Page: params.Page, PageSize: params.PageSize}, nil
}

// ListSessionDirectory returns session directory entries with pagination.
func (s *logStore) ListSessionDirectory(ctx context.Context, params SessionDirectoryListParams) (*SessionDirectoryListResult, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBQueryTimeout)
	defer cancel()

	params.Page, params.PageSize = normalisePagination(params.Page, params.PageSize)

	where := "WHERE 1=1"
	args := []interface{}{}
	argIdx := 1

	if params.Search != "" {
		where += fmt.Sprintf(" AND (session_id ILIKE $%d OR owner_instance_id ILIKE $%d OR ws_url ILIKE $%d)", argIdx, argIdx+1, argIdx+2)
		like := "%" + params.Search + "%"
		args = append(args, like, like, like)
		argIdx += 3
	}

	countSQL := "SELECT COUNT(*) FROM session_directory " + where
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count query failed: %w", err)
	}

	offset := (params.Page - 1) * params.PageSize
	dataSQL := fmt.Sprintf(`
		SELECT session_id, owner_instance_id, ws_url, expires_at, updated_at
		FROM session_directory
		%s
		ORDER BY updated_at DESC
		LIMIT $%d OFFSET $%d
	`, where, argIdx, argIdx+1)
	args = append(args, params.PageSize, offset)

	rows, err := s.pool.Query(ctx, dataSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	items := make([]*SessionDirectoryRecord, 0)
	for rows.Next() {
		sd := &SessionDirectoryRecord{}
		err := rows.Scan(&sd.SessionID, &sd.OwnerInstanceID, &sd.WSURL, &sd.ExpiresAt, &sd.UpdatedAt)
		if err != nil {
			return nil, fmt.Errorf("scan failed: %w", err)
		}
		items = append(items, sd)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", err)
	}

	return &SessionDirectoryListResult{Items: items, Total: total, Page: params.Page, PageSize: params.PageSize}, nil
}

// GetDashboardSummary returns aggregate metrics for dashboard cards and charts.
func (s *logStore) GetDashboardSummary(ctx context.Context, params DashboardSummaryParams) (*DashboardSummaryResult, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("database pool not initialized")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultDBDashboardTimeout)
	defer cancel()

	period := params.Period
	switch period {
	case "day", "month", "year":
	default:
		return nil, fmt.Errorf("invalid period: %s", period)
	}

	timezone := params.Timezone
	if timezone == "" {
		timezone = "Asia/Bangkok"
	}

	topTrunks := params.TopTrunks
	if topTrunks < 1 {
		topTrunks = 10
	}

	result := &DashboardSummaryResult{
		Series:           make([]DashboardSeriesPoint, 0),
		States:           make([]DashboardStateCount, 0),
		Directions:       make([]DashboardDirectionCount, 0),
		TopTrunks:        make([]DashboardTrunkCount, 0),
		TerminalOutcomes: make([]DashboardTerminalOutcomeCount, 0),
		TerminalTrunks:   make([]DashboardTerminalTrunkCount, 0),
	}

	if err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM call_sessions WHERE created_at >= $1 AND created_at < $2`,
		params.RangeStartUTC,
		params.RangeEndUTC,
	).Scan(&result.TotalSessions); err != nil {
		return nil, fmt.Errorf("dashboard total sessions query failed: %w", err)
	}

	// Duration stats: average and max call duration (seconds)
	if err := s.pool.QueryRow(ctx, `
		SELECT
			COALESCE(AVG(EXTRACT(EPOCH FROM (ended_at - created_at)))::double precision, 0),
			COALESCE(MAX(EXTRACT(EPOCH FROM (ended_at - created_at)))::int, 0)
		FROM call_sessions
		WHERE created_at >= $1 AND created_at < $2
		  AND ended_at IS NOT NULL
	`, params.RangeStartUTC, params.RangeEndUTC).Scan(&result.AvgDurationSec, &result.MaxDurationSec); err != nil {
		return nil, fmt.Errorf("dashboard duration query failed: %w", err)
	}

	if err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM session_directory WHERE expires_at >= NOW()`,
	).Scan(&result.SessionDirectoryCount); err != nil {
		return nil, fmt.Errorf("dashboard session directory count query failed: %w", err)
	}

	bucketExpr := "date_trunc('hour', created_at AT TIME ZONE $1)"
	bucketFormat := "YYYY-MM-DD HH24:00"
	if period == "month" {
		bucketExpr = "date_trunc('day', created_at AT TIME ZONE $1)"
		bucketFormat = "YYYY-MM-DD"
	} else if period == "year" {
		bucketExpr = "date_trunc('month', created_at AT TIME ZONE $1)"
		bucketFormat = "YYYY-MM"
	}

	seriesSQL := fmt.Sprintf(`
		SELECT to_char(%s, '%s') AS bucket, COUNT(*)
		FROM call_sessions
		WHERE created_at >= $2 AND created_at < $3
		GROUP BY 1
		ORDER BY 1 ASC
	`, bucketExpr, bucketFormat)

	seriesRows, err := s.pool.Query(ctx, seriesSQL, timezone, params.RangeStartUTC, params.RangeEndUTC)
	if err != nil {
		return nil, fmt.Errorf("dashboard series query failed: %w", err)
	}
	defer seriesRows.Close()

	for seriesRows.Next() {
		var item DashboardSeriesPoint
		if err := seriesRows.Scan(&item.Bucket, &item.Count); err != nil {
			return nil, fmt.Errorf("dashboard series scan failed: %w", err)
		}
		result.Series = append(result.Series, item)
	}
	if err := seriesRows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard series rows failed: %w", err)
	}

	stateRows, err := s.pool.Query(ctx, `
		SELECT COALESCE(NULLIF(final_state, ''), 'unknown') AS state, COUNT(*)
		FROM call_sessions
		WHERE created_at >= $1 AND created_at < $2
		GROUP BY 1
		ORDER BY COUNT(*) DESC, state ASC
	`, params.RangeStartUTC, params.RangeEndUTC)
	if err != nil {
		return nil, fmt.Errorf("dashboard state query failed: %w", err)
	}
	defer stateRows.Close()

	for stateRows.Next() {
		var item DashboardStateCount
		if err := stateRows.Scan(&item.State, &item.Count); err != nil {
			return nil, fmt.Errorf("dashboard state scan failed: %w", err)
		}
		result.States = append(result.States, item)
	}
	if err := stateRows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard state rows failed: %w", err)
	}

	// Direction breakdown (inbound / outbound)
	dirRows, err := s.pool.Query(ctx, `
		SELECT direction, COUNT(*)
		FROM call_sessions
		WHERE created_at >= $1 AND created_at < $2
		GROUP BY direction
		ORDER BY COUNT(*) DESC
	`, params.RangeStartUTC, params.RangeEndUTC)
	if err != nil {
		return nil, fmt.Errorf("dashboard direction query failed: %w", err)
	}
	defer dirRows.Close()

	for dirRows.Next() {
		var item DashboardDirectionCount
		if err := dirRows.Scan(&item.Direction, &item.Count); err != nil {
			return nil, fmt.Errorf("dashboard direction scan failed: %w", err)
		}
		result.Directions = append(result.Directions, item)
	}
	if err := dirRows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard direction rows failed: %w", err)
	}

	trunkRows, err := s.pool.Query(ctx, `
		SELECT
			COALESCE(trunk_id::text, 'unknown') AS trunk_key,
			COALESCE(NULLIF(trunk_name, ''), CASE WHEN trunk_id IS NOT NULL THEN CONCAT('Trunk #', trunk_id::text) ELSE 'Public/Unknown' END) AS trunk_name,
			COUNT(*)
		FROM call_sessions
		WHERE created_at >= $1 AND created_at < $2
		GROUP BY 1, 2
		ORDER BY COUNT(*) DESC, trunk_name ASC
		LIMIT $3
	`, params.RangeStartUTC, params.RangeEndUTC, topTrunks)
	if err != nil {
		return nil, fmt.Errorf("dashboard trunk query failed: %w", err)
	}
	defer trunkRows.Close()

	for trunkRows.Next() {
		var item DashboardTrunkCount
		if err := trunkRows.Scan(&item.TrunkKey, &item.TrunkName, &item.Count); err != nil {
			return nil, fmt.Errorf("dashboard trunk scan failed: %w", err)
		}
		result.TopTrunks = append(result.TopTrunks, item)
	}
	if err := trunkRows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard trunk rows failed: %w", err)
	}

	analysisRows, err := s.pool.Query(ctx, `
 SELECT COALESCE(NULLIF(cs.meta->>'clientPlatform',''),'unknown'), `+outcomeSQL+` AS result,
 COALESCE(cs.direction,''), COUNT(*),COUNT(*) FILTER (WHERE `+issueSQL+`)
 FROM call_sessions cs WHERE cs.created_at >= $1 AND cs.created_at < $2
 GROUP BY 1,2,3 ORDER BY 4 DESC`, params.RangeStartUTC, params.RangeEndUTC)
	if err != nil {
		return nil, fmt.Errorf("dashboard results: %w", err)
	}
	defer analysisRows.Close()
	for analysisRows.Next() {
		var c ClientCount
		var direction string
		if err := analysisRows.Scan(&c.Platform, &c.Outcome, &direction, &c.Count, &c.Issues); err != nil {
			return nil, err
		}
		result.Clients = append(result.Clients, c)
		result.Results = append(result.Results, DashboardTerminalOutcomeCount{Outcome: c.Outcome, Direction: direction, Count: c.Count})
	}
	if err := analysisRows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard terminal outcome rows failed: %w", err)
	}

	terminalRows, err := s.pool.Query(ctx, `
		WITH latest_terminal AS (
			SELECT DISTINCT ON (session_id)
				session_id,
				COALESCE(NULLIF(data->>'reason', ''), NULLIF(data->>'action', ''), '') AS event_reason,
				COALESCE(sip_status_code, 0) AS sip_status_code
			FROM call_events
			WHERE name = 'sip_terminal_action'
			ORDER BY session_id, ts DESC
		)
		SELECT
			COALESCE(NULLIF(cs.end_reason, ''), NULLIF(latest_terminal.event_reason, ''), NULLIF(cs.final_state, ''), 'unknown') AS outcome,
			COALESCE(NULLIF(cs.direction, ''), 'unknown') AS direction,
			COALESCE(latest_terminal.sip_status_code, 0) AS sip_status_code,
			COUNT(*)
		FROM call_sessions cs
		LEFT JOIN latest_terminal ON latest_terminal.session_id = cs.session_id
		WHERE cs.created_at >= $1 AND cs.created_at < $2
		GROUP BY 1, 2, 3
		ORDER BY COUNT(*) DESC, outcome ASC, direction ASC
	`, params.RangeStartUTC, params.RangeEndUTC)
	if err != nil {
		return nil, fmt.Errorf("dashboard terminal outcome query failed: %w", err)
	}
	defer terminalRows.Close()

	for terminalRows.Next() {
		var item DashboardTerminalOutcomeCount
		if err := terminalRows.Scan(&item.Outcome, &item.Direction, &item.SIPStatusCode, &item.Count); err != nil {
			return nil, fmt.Errorf("dashboard terminal outcome scan failed: %w", err)
		}
		result.TerminalOutcomes = append(result.TerminalOutcomes, item)
	}
	if err := terminalRows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard terminal outcome rows failed: %w", err)
	}

	terminalTrunkRows, err := s.pool.Query(ctx, `
		WITH latest_terminal AS (
			SELECT DISTINCT ON (session_id)
				session_id,
				COALESCE(NULLIF(data->>'reason', ''), NULLIF(data->>'action', ''), '') AS event_reason
			FROM call_events
			WHERE name = 'sip_terminal_action'
			ORDER BY session_id, ts DESC
		)
		SELECT
			COALESCE(cs.trunk_id::text, 'unknown') AS trunk_key,
			COALESCE(NULLIF(cs.trunk_name, ''), CASE WHEN cs.trunk_id IS NOT NULL THEN CONCAT('Trunk #', cs.trunk_id::text) ELSE 'Public/Unknown' END) AS trunk_name,
			COALESCE(NULLIF(cs.end_reason, ''), NULLIF(latest_terminal.event_reason, ''), NULLIF(cs.final_state, ''), 'unknown') AS outcome,
			COUNT(*)
		FROM call_sessions cs
		LEFT JOIN latest_terminal ON latest_terminal.session_id = cs.session_id
		WHERE cs.created_at >= $1 AND cs.created_at < $2
		GROUP BY 1, 2, 3
		ORDER BY COUNT(*) DESC, trunk_name ASC, outcome ASC
		LIMIT $3
	`, params.RangeStartUTC, params.RangeEndUTC, topTrunks)
	if err != nil {
		return nil, fmt.Errorf("dashboard terminal trunk query failed: %w", err)
	}
	defer terminalTrunkRows.Close()

	for terminalTrunkRows.Next() {
		var item DashboardTerminalTrunkCount
		if err := terminalTrunkRows.Scan(&item.TrunkKey, &item.TrunkName, &item.Outcome, &item.Count); err != nil {
			return nil, fmt.Errorf("dashboard terminal trunk scan failed: %w", err)
		}
		result.TerminalTrunks = append(result.TerminalTrunks, item)
	}
	if err := terminalTrunkRows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard terminal trunk rows failed: %w", err)
	}

	return result, nil
}

// GetDB returns the underlying database pool (for TrunkManager)
// Returns *pgxpool.Pool wrapped as interface{}
func (s *logStore) GetDB() *pgxpool.Pool {
	return s.pool
}
