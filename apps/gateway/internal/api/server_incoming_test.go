package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	gosip "github.com/emiago/sipgo/sip"

	"webrtc-sip-gateway/internal/config"
	"webrtc-sip-gateway/internal/push"
	"webrtc-sip-gateway/internal/session"
	"webrtc-sip-gateway/internal/sip"
)

type incomingTestSIPCallMaker struct {
	acceptCount     int
	acceptErr       error
	rejectCount     int
	lastReject      string
	rejectErr       error
	hangupCount     int
	cancelCount     int
	lastHangup      *session.Session
	restartPLICount int
	lastRestartPLI  *session.Session
}

func (s *incomingTestSIPCallMaker) MakeCall(destination, from string, sess *session.Session) error {
	return nil
}
func (s *incomingTestSIPCallMaker) Hangup(sess *session.Session) error {
	s.hangupCount++
	s.lastHangup = sess
	return nil
}
func (s *incomingTestSIPCallMaker) CancelPendingCall(sess *session.Session) error {
	s.cancelCount++
	return nil
}
func (s *incomingTestSIPCallMaker) SendDTMF(sess *session.Session, digits string) error { return nil }
func (s *incomingTestSIPCallMaker) AcceptCall(sess *session.Session) error {
	s.acceptCount++
	if s.acceptErr != nil {
		return s.acceptErr
	}
	sess.SetSIPDialogState(
		"local-tag",
		"remote-tag",
		"<sip:00025@203.150.245.42:5060>",
		"203.151.21.121",
		5060,
		1,
		nil,
	)
	sess.UpdateState(session.StateActive)
	return nil
}
func (s *incomingTestSIPCallMaker) RejectCall(sess *session.Session, reason string) error {
	s.rejectCount++
	s.lastReject = reason
	return s.rejectErr
}
func (s *incomingTestSIPCallMaker) SendMessage(destination, from, body, contentType string) error {
	return nil
}
func (s *incomingTestSIPCallMaker) SendMessageForSession(sess *session.Session, body, contentType string) error {
	return nil
}
func (s *incomingTestSIPCallMaker) SendMessageToSession(sess *session.Session, body, contentType string) error {
	return nil
}
func (s *incomingTestSIPCallMaker) TriggerSwitchMessage(body, callerURI string) error {
	return nil
}
func (s *incomingTestSIPCallMaker) RestartPeriodicPLI(sess *session.Session) {
	s.restartPLICount++
	s.lastRestartPLI = sess
}

type incomingNotifyTestTrunkManager struct {
	trunkByID             map[int64]*sip.Trunk
	getTrunkByIDCalls     int
	getTrunkByDBCalls     int
	getTrunkByDBErr       error
	getTrunkByDBCompleted chan struct{}
	identityGroup         map[int64][]int64
}

func (s *incomingNotifyTestTrunkManager) signalDBLookupComplete() {
	if s.getTrunkByDBCompleted == nil {
		return
	}
	select {
	case s.getTrunkByDBCompleted <- struct{}{}:
	default:
	}
}

func (s *incomingNotifyTestTrunkManager) GetTrunkByID(id int64) (interface{}, bool) {
	s.getTrunkByIDCalls++
	trunk, ok := s.trunkByID[id]
	if !ok {
		return nil, false
	}
	return trunk, true
}

func (s *incomingNotifyTestTrunkManager) GetTrunkByPublicID(publicID string) (interface{}, bool) {
	return nil, false
}

func (s *incomingNotifyTestTrunkManager) GetTrunkIDByPublicID(publicID string) (int64, bool) {
	return 0, false
}

func (s *incomingNotifyTestTrunkManager) GetDefaultTrunk() (interface{}, bool) {
	return nil, false
}

func (s *incomingNotifyTestTrunkManager) RefreshTrunks() error {
	return nil
}

func (s *incomingNotifyTestTrunkManager) CreateTrunk(ctx context.Context, payload sip.CreateTrunkPayload) (*sip.Trunk, error) {
	return nil, errors.New("not implemented")
}

func (s *incomingNotifyTestTrunkManager) UpdateTrunk(ctx context.Context, trunkID int64, patch sip.TrunkUpdatePatch) (*sip.Trunk, error) {
	return nil, errors.New("not implemented")
}

func (s *incomingNotifyTestTrunkManager) RegisterTrunk(trunkID int64, force bool) error {
	return nil
}

func (s *incomingNotifyTestTrunkManager) UnregisterTrunk(trunkID int64, force bool) error {
	return nil
}

func (s *incomingNotifyTestTrunkManager) ListTrunks(ctx context.Context, params sip.TrunkListParams) (*sip.TrunkListResult, error) {
	return &sip.TrunkListResult{Items: []*sip.Trunk{}, Total: 0, Page: 1, PageSize: 10}, nil
}

func (s *incomingNotifyTestTrunkManager) GetTrunkByIDFromDB(ctx context.Context, trunkID int64) (*sip.Trunk, error) {
	s.getTrunkByDBCalls++
	defer s.signalDBLookupComplete()
	if s.getTrunkByDBErr != nil {
		return nil, s.getTrunkByDBErr
	}
	trunk, ok := s.trunkByID[trunkID]
	if !ok {
		return nil, nil
	}
	return trunk, nil
}

func (s *incomingNotifyTestTrunkManager) ListOwnedTrunks() []*sip.Trunk {
	return []*sip.Trunk{}
}

func (s *incomingNotifyTestTrunkManager) SetTrunkInUseBy(ctx context.Context, trunkID int64, username *string) error {
	return nil
}

func (s *incomingNotifyTestTrunkManager) FindTrunkByInUseBy(ctx context.Context, inUseBy string) (*sip.Trunk, error) {
	return nil, nil
}

func (s *incomingNotifyTestTrunkManager) SetTrunkNotifyUserID(ctx context.Context, trunkID int64, userID *string) error {
	return nil
}

func (s *incomingNotifyTestTrunkManager) SetTrunkNotifyUserIDAndPlatform(ctx context.Context, trunkID int64, userID *string, platform *string) error {
	return nil
}

func (s *incomingNotifyTestTrunkManager) SetTrunkPushContact(ctx context.Context, trunkID int64, contact sip.TrunkPushContact) (bool, error) {
	return true, nil
}

func (s *incomingNotifyTestTrunkManager) UpsertAgentTrunk(_ context.Context, _ sip.AgentTrunkPayload) (*sip.Trunk, error) {
	return nil, errors.New("not implemented")
}

func (s *incomingNotifyTestTrunkManager) UpsertAgentDeviceTrunk(_ context.Context, _ sip.AgentTrunkPayload) (*sip.Trunk, error) {
	return nil, errors.New("not implemented")
}

func (s *incomingNotifyTestTrunkManager) SetTrunkFcmToken(_ context.Context, _ int64, _ string) error {
	return nil
}

func (s *incomingNotifyTestTrunkManager) ClearTrunkFcmToken(_ context.Context, _ int64) error {
	return nil
}

func (s *incomingNotifyTestTrunkManager) ListAgentDeviceTrunksByNotifyUserID(_ context.Context, _ string) ([]*sip.Trunk, error) {
	return nil, nil
}

func (s *incomingNotifyTestTrunkManager) IdentityGroupTrunkIDs(trunkID int64) []int64 {
	if s.identityGroup == nil {
		return nil
	}
	return append([]int64(nil), s.identityGroup[trunkID]...)
}

func waitForDBLookups(t *testing.T, trunkMgr *incomingNotifyTestTrunkManager, want int) {
	t.Helper()
	for i := 0; i < want; i++ {
		select {
		case <-trunkMgr.getTrunkByDBCompleted:
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("expected DB lookup %d/%d to complete", i+1, want)
		}
	}
}

func TestHandleWSAccept_FirstAcceptWins(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-1")

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)

	webrtcSess1, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create first webrtc session: %v", err)
	}
	webrtcSess2, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create second webrtc session: %v", err)
	}
	client1 := &WSClient{sessionID: webrtcSess1.ID, send: make(chan []byte, 8)}
	client2 := &WSClient{sessionID: webrtcSess2.ID, send: make(chan []byte, 8)}

	srv.handleWSAccept(client1, WSMessage{
		Type:      "accept",
		SessionID: incomingSess.ID,
	})

	msgs1 := readWSMessages(t, client1.send)
	if len(msgs1) != 1 {
		t.Fatalf("expected 1 message for first accept, got %d", len(msgs1))
	}
	if msgs1[0].Type != "state" || msgs1[0].State != "active" {
		t.Fatalf("expected active state for first accept, got type=%s state=%s", msgs1[0].Type, msgs1[0].State)
	}

	srv.handleWSAccept(client2, WSMessage{
		Type:      "accept",
		SessionID: incomingSess.ID,
	})

	msgs2 := readWSMessages(t, client2.send)
	if len(msgs2) != 1 {
		t.Fatalf("expected 1 message for second accept, got %d", len(msgs2))
	}
	if msgs2[0].Type != "cancel" || msgs2[0].Reason != incomingCancelAnsweredElsewhere {
		t.Fatalf("expected stale second accept to receive answered_elsewhere cancel, got type=%s reason=%s", msgs2[0].Type, msgs2[0].Reason)
	}

	if sipMaker.acceptCount != 1 {
		t.Fatalf("expected AcceptCall once, got %d", sipMaker.acceptCount)
	}
}

func TestHandleWSAccept_FailedAnswerNeverAdvertisesActive(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		reason string
		same   bool
	}{
		{"cancel_during_accept", gosip.ErrTransactionCanceled, "caller_cancelled", true},
		{"cancel_during_transfer", gosip.ErrTransactionCanceled, "caller_cancelled", false},
		{"transport", errors.New("failed to send 200 OK"), "failed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newTestSessionManager()
			incoming, err := mgr.CreateSession(config.TURNConfig{})
			if err != nil {
				t.Fatal(err)
			}
			defer mgr.DeleteSession(incoming.ID)
			incoming.SetState(session.StateIncoming)
			incoming.SetCallInfo("inbound", "1001", "00025", "sip-cancel-accept")
			incoming.SetSIPAuthContext("trunk", "", 7, "sip.example.test", "00025", "", 5060)
			incoming.SetIncomingInvite("tx", "request", []byte("offer"), "1001", "00025")
			call := incoming
			if !tc.same {
				call, err = mgr.CreateSession(config.TURNConfig{})
				if err != nil {
					t.Fatal(err)
				}
				defer mgr.DeleteSession(call.ID)
			}
			maker := &incomingTestSIPCallMaker{acceptErr: tc.err}
			srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, maker, nil, nil, nil)
			owner := &WSClient{sessionID: call.ID, trunkResolved: true, resolvedTrunkID: 7, send: make(chan []byte, 8)}
			other := &WSClient{sessionID: "another", trunkResolved: true, resolvedTrunkID: 7, send: make(chan []byte, 8)}
			for _, cl := range []*WSClient{owner, other} {
				srv.wsConnections[cl] = struct{}{}
				srv.markPendingIncoming(cl, incoming.ID)
			}
			srv.handleWSAccept(owner, WSMessage{Type: "accept", SessionID: incoming.ID})
			for _, cl := range []*WSClient{owner, other} {
				var ended, cancel bool
				for _, msg := range readWSMessages(t, cl.send) {
					switch {
					case msg.Type == "cancel" && msg.SessionID == incoming.ID && msg.Reason == tc.reason:
						cancel = true
					case msg.Type == "state" && msg.State == "ended" && msg.SessionID == call.ID:
						ended = true
					default:
						t.Fatalf("unexpected message: %+v", msg)
					}
				}
				if !cancel || ended != (cl == owner) || len(cl.pendingIncoming) != 0 {
					t.Fatalf("owner=%t cancel=%t ended=%t pending=%d", cl == owner, cancel, ended, len(cl.pendingIncoming))
				}
			}
			if maker.acceptCount != 1 || maker.restartPLICount != 0 || srv.clientOwnsSession(owner, call.ID) {
				t.Fatal("failed answer retained a live owner or triggered PLI")
			}
			for _, sess := range []*session.Session{incoming, call} {
				if _, found := mgr.GetSession(sess.ID); found || !sess.AnsweredAt().IsZero() || sess.GetState() != session.StateEnded {
					t.Fatal("failed answer retained an active session")
				}
				if tx, _, _, _, _ := sess.GetIncomingInvite(); tx != nil {
					t.Fatal("stale INVITE retained")
				}
			}
		})
	}
}

func TestHandleWSAccept_CancelsOtherSameTrunkClients(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "00025", "sip-call-fork")
	incomingSess.SetSIPAuthContext("trunk", "", 7, "sip.example.test", "00025", "secret", 5060)

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)

	webrtcSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create webrtc session: %v", err)
	}
	winner := &WSClient{
		sessionID:       webrtcSess.ID,
		trunkResolved:   true,
		resolvedTrunkID: 7,
		send:            make(chan []byte, 8),
	}
	loser := &WSClient{
		sessionID:       "loser",
		trunkResolved:   true,
		resolvedTrunkID: 7,
		send:            make(chan []byte, 8),
	}
	srv.wsConnections[winner] = struct{}{}
	srv.wsConnections[loser] = struct{}{}
	srv.markPendingIncoming(winner, incomingSess.ID)
	srv.markPendingIncoming(loser, incomingSess.ID)

	srv.handleWSAccept(winner, WSMessage{Type: "accept", SessionID: incomingSess.ID})

	msgsWinner := readWSMessages(t, winner.send)
	if len(msgsWinner) != 1 || msgsWinner[0].Type != "state" || msgsWinner[0].State != "active" {
		t.Fatalf("expected winner active state, got %+v", msgsWinner)
	}
	for _, msg := range msgsWinner {
		if msg.Type == "cancel" {
			t.Fatalf("winner must not receive cancel, got %+v", msgsWinner)
		}
	}

	msgsLoser := readWSMessages(t, loser.send)
	if len(msgsLoser) != 1 || msgsLoser[0].Type != "cancel" || msgsLoser[0].Reason != incomingCancelAnsweredElsewhere {
		t.Fatalf("expected loser answered_elsewhere cancel, got %+v", msgsLoser)
	}
	if sipMaker.acceptCount != 1 {
		t.Fatalf("expected AcceptCall once, got %d", sipMaker.acceptCount)
	}
}

func TestHandleWSAccept_InPlaceSecondAcceptGetsCancelNotActive(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "00025", "sip-call-inplace")
	incomingSess.SetSIPAuthContext("trunk", "", 7, "sip.example.test", "00025", "secret", 5060)

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)

	winner := &WSClient{
		sessionID:       incomingSess.ID,
		trunkResolved:   true,
		resolvedTrunkID: 7,
		send:            make(chan []byte, 8),
	}
	loser := &WSClient{
		sessionID:       incomingSess.ID,
		trunkResolved:   true,
		resolvedTrunkID: 7,
		send:            make(chan []byte, 8),
	}
	srv.wsConnections[winner] = struct{}{}
	srv.wsConnections[loser] = struct{}{}
	srv.bindClientSession(winner, incomingSess.ID)
	srv.markPendingIncoming(loser, incomingSess.ID)

	srv.handleWSAccept(winner, WSMessage{Type: "accept", SessionID: incomingSess.ID})
	_ = readWSMessages(t, winner.send)
	fanout := readWSMessages(t, loser.send)
	if len(fanout) != 1 || fanout[0].Type != "cancel" || fanout[0].Reason != incomingCancelAnsweredElsewhere {
		t.Fatalf("expected fanout cancel to the other ringer, got %+v", fanout)
	}

	srv.handleWSAccept(loser, WSMessage{Type: "accept", SessionID: incomingSess.ID})
	msgsLoser := readWSMessages(t, loser.send)
	if len(msgsLoser) != 1 {
		t.Fatalf("expected 1 message for in-place loser accept, got %+v", msgsLoser)
	}
	if msgsLoser[0].Type == "state" && msgsLoser[0].State == "active" {
		t.Fatalf("loser must not receive state=active for a claimed in-place session, got %+v", msgsLoser)
	}
	if msgsLoser[0].Type != "cancel" || msgsLoser[0].Reason != incomingCancelAnsweredElsewhere {
		t.Fatalf("expected answered_elsewhere cancel, got %+v", msgsLoser)
	}
	if sipMaker.acceptCount != 1 {
		t.Fatalf("expected AcceptCall once, got %d", sipMaker.acceptCount)
	}
}

func TestHandleWSoffer_IncomingAlreadyClaimedSendsCancel(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)

	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, nil, nil, nil, nil)
	winner := &WSClient{send: make(chan []byte, 8)}
	loser := &WSClient{send: make(chan []byte, 8)}
	if !incomingSess.TryClaimIncoming(wsClientClaimID(winner)) {
		t.Fatal("expected first client to claim incoming session")
	}

	srv.handleWSoffer(loser, WSMessage{Type: "offer", SessionID: incomingSess.ID, SDP: "v=0"})

	msgs := readWSMessages(t, loser.send)
	if len(msgs) != 1 || msgs[0].Type != "cancel" || msgs[0].Reason != incomingCancelAnsweredElsewhere {
		t.Fatalf("expected answered_elsewhere cancel for later offer, got %+v", msgs)
	}
	if incomingSess.IncomingClaimOwner() != wsClientClaimID(winner) {
		t.Fatalf("expected first client to keep the incoming claim, got %q", incomingSess.IncomingClaimOwner())
	}
}

func TestHandleWSReject_DefaultReasonAndDeletesSession(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-2")

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	client := &WSClient{send: make(chan []byte, 8)}

	srv.handleWSReject(client, WSMessage{
		Type:      "reject",
		SessionID: incomingSess.ID,
	})

	msgs := readWSMessages(t, client.send)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message for reject, got %d", len(msgs))
	}
	if msgs[0].Type != "state" {
		t.Fatalf("expected state message, got %s", msgs[0].Type)
	}
	if msgs[0].State != string(session.StateEnded) {
		t.Fatalf("expected ended state, got %s", msgs[0].State)
	}
	if sipMaker.rejectCount != 1 {
		t.Fatalf("expected RejectCall once, got %d", sipMaker.rejectCount)
	}
	if sipMaker.lastReject != "busy" {
		t.Fatalf("expected default reject reason busy, got %q", sipMaker.lastReject)
	}
	if _, ok := mgr.GetSession(incomingSess.ID); ok {
		t.Fatalf("expected session %s to be deleted after reject", incomingSess.ID)
	}
}

func TestHandleWSReject_WithReasonSourceUnavailableEndsSessionOnce(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-2-source")

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	client := &WSClient{send: make(chan []byte, 8)}

	srv.handleWSReject(client, WSMessage{
		Type:         "reject",
		SessionID:    incomingSess.ID,
		Reason:       "unavailable",
		ReasonSource: "callkeep_create_incoming_connection_failed",
	})

	msgs := readWSMessages(t, client.send)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message for source-aware reject, got %d", len(msgs))
	}
	if msgs[0].Type != "state" || msgs[0].State != string(session.StateEnded) {
		t.Fatalf("expected ended state, got type=%s state=%s", msgs[0].Type, msgs[0].State)
	}
	if sipMaker.rejectCount != 1 {
		t.Fatalf("expected RejectCall once, got %d", sipMaker.rejectCount)
	}
	if sipMaker.lastReject != "unavailable" {
		t.Fatalf("expected unavailable reject reason, got %q", sipMaker.lastReject)
	}
}

func TestHandleWSReject_DuplicateRejectSendsSingleTerminalResponse(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-reject-race")

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	client1 := &WSClient{send: make(chan []byte, 8)}
	client2 := &WSClient{send: make(chan []byte, 8)}

	srv.handleWSReject(client1, WSMessage{Type: "reject", SessionID: incomingSess.ID, Reason: "busy", ReasonSource: "in_app_decline"})
	srv.handleWSReject(client2, WSMessage{Type: "reject", SessionID: incomingSess.ID, Reason: "unavailable", ReasonSource: "callkeep_create_incoming_connection_failed"})

	if sipMaker.rejectCount != 1 {
		t.Fatalf("expected only one RejectCall for duplicate rejects, got %d", sipMaker.rejectCount)
	}
	if sipMaker.lastReject != "busy" {
		t.Fatalf("expected first reject reason to win, got %q", sipMaker.lastReject)
	}

	msgs1 := readWSMessages(t, client1.send)
	if len(msgs1) != 1 || msgs1[0].Type != "state" || msgs1[0].State != string(session.StateEnded) {
		t.Fatalf("expected first client ended state, got %+v", msgs1)
	}
	msgs2 := readWSMessages(t, client2.send)
	if len(msgs2) != 1 || msgs2[0].Type != "error" {
		t.Fatalf("expected second client to see error for missing session after winner cleanup, got %+v", msgs2)
	}
}

func TestHandleWSReject_BenignTransactionTerminatedIsTreatedAsEnded(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-terminated")

	sipMaker := &incomingTestSIPCallMaker{
		rejectErr: errors.New("failed to send reject response: transaction terminated"),
	}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	client := &WSClient{send: make(chan []byte, 8)}

	srv.handleWSReject(client, WSMessage{
		Type:      "reject",
		SessionID: incomingSess.ID,
		Reason:    "decline",
	})

	msgs := readWSMessages(t, client.send)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message for reject benign path, got %d", len(msgs))
	}
	if msgs[0].Type != "state" || msgs[0].State != string(session.StateEnded) {
		t.Fatalf("expected ended state for benign reject path, got type=%s state=%s", msgs[0].Type, msgs[0].State)
	}
	if _, ok := mgr.GetSession(incomingSess.ID); ok {
		t.Fatalf("expected session %s to be deleted after benign reject path", incomingSess.ID)
	}
}

func TestHandleWSReject_NonBenignErrorReturnsWSError(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-fail")

	sipMaker := &incomingTestSIPCallMaker{
		rejectErr: errors.New("network timeout"),
	}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	client := &WSClient{send: make(chan []byte, 8)}

	srv.handleWSReject(client, WSMessage{
		Type:      "reject",
		SessionID: incomingSess.ID,
		Reason:    "decline",
	})

	msgs := readWSMessages(t, client.send)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message for reject non-benign path, got %d", len(msgs))
	}
	if msgs[0].Type != "error" {
		t.Fatalf("expected error response for non-benign reject path, got %s", msgs[0].Type)
	}
	if _, ok := mgr.GetSession(incomingSess.ID); !ok {
		t.Fatalf("expected session %s to remain when reject fails with non-benign error", incomingSess.ID)
	}
}

func TestNotifyIncomingCall_AllClientsBusyRejectsBusy(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-busy")
	incomingSess.SetSIPAuthContext("trunk", "", 7, "sip.example.com", "1002", "secret", 5060)

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	busyClient := &WSClient{
		send:            make(chan []byte, 8),
		trunkResolved:   true,
		resolvedTrunkID: 7,
		availability:    clientAvailabilityBusy,
		callState:       "incall",
	}
	srv.wsConnections[busyClient] = struct{}{}

	srv.NotifyIncomingCall(incomingSess.ID, "1001", "1002", 7)

	if sipMaker.rejectCount != 1 || sipMaker.lastReject != "busy" {
		t.Fatalf("expected busy reject once, got count=%d reason=%q", sipMaker.rejectCount, sipMaker.lastReject)
	}
	if msgs := readWSMessages(t, busyClient.send); len(msgs) != 0 {
		t.Fatalf("expected no incoming sent to busy client, got %d messages", len(msgs))
	}
	if _, ok := mgr.GetSession(incomingSess.ID); ok {
		t.Fatalf("expected busy incoming session deleted")
	}
}

func TestNotifyIncomingCall_BusyClientWithPushTargetDoesNotDispatchPush(t *testing.T) {
	notifyUserID := "user-1"
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			7: {ID: 7, NotifyUserID: &notifyUserID},
		},
		getTrunkByDBCompleted: make(chan struct{}, 1),
	}

	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-busy-push")
	incomingSess.SetSIPAuthContext("trunk", "", 7, "sip.example.com", "1002", "secret", 5060)

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, trunkMgr, nil)
	srv.SetPushService(&push.Service{})
	busyClient := &WSClient{
		send:            make(chan []byte, 8),
		trunkResolved:   true,
		resolvedTrunkID: 7,
		availability:    clientAvailabilityBusy,
		callState:       "incall",
	}
	srv.wsConnections[busyClient] = struct{}{}

	srv.NotifyIncomingCall(incomingSess.ID, "1001", "1002", 7)

	if sipMaker.rejectCount != 1 || sipMaker.lastReject != "busy" {
		t.Fatalf("expected busy reject once, got count=%d reason=%q", sipMaker.rejectCount, sipMaker.lastReject)
	}
	select {
	case <-trunkMgr.getTrunkByDBCompleted:
		t.Fatal("did not expect push DB lookup for busy matching client")
	case <-time.After(100 * time.Millisecond):
	}
	if trunkMgr.getTrunkByDBCalls != 0 {
		t.Fatalf("expected no push DB lookup, got %d", trunkMgr.getTrunkByDBCalls)
	}
}

func TestNotifyIncomingCall_NoOnlineNoPushRejectsOffline480Reason(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-offline")
	incomingSess.SetSIPAuthContext("trunk", "", 8, "sip.example.com", "1002", "secret", 5060)

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)

	srv.NotifyIncomingCall(incomingSess.ID, "1001", "1002", 8)

	if sipMaker.rejectCount != 1 || sipMaker.lastReject != "offline" {
		t.Fatalf("expected offline reject once, got count=%d reason=%q", sipMaker.rejectCount, sipMaker.lastReject)
	}
	if _, ok := mgr.GetSession(incomingSess.ID); ok {
		t.Fatalf("expected offline incoming session deleted")
	}
}

func TestNotifyIncomingCall_PushPathTimesOutNoAnswer(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-timeout")
	incomingSess.SetSIPAuthContext("trunk", "", 9, "sip.example.com", "1002", "secret", 5060)

	notifyUserID := "user-1"
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			9: {ID: 9, NotifyUserID: &notifyUserID},
		},
	}
	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(
		config.APIConfig{IncomingRingTimeoutSeconds: 1},
		config.TURNConfig{},
		config.GatewayConfig{},
		config.TranslatorConfig{},
		mgr,
		sipMaker,
		nil,
		trunkMgr,
		nil,
	)
	srv.pushService = push.NewService(nil, nil)

	srv.NotifyIncomingCall(incomingSess.ID, "1001", "1002", 9)

	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		// Deletion follows the asynchronous rejection and synchronizes both
		// observations through the session manager lock.
		if _, pending := mgr.GetSession(incomingSess.ID); !pending {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, ok := mgr.GetSession(incomingSess.ID); ok {
		t.Fatalf("expected timed out incoming session deleted")
	}
	if sipMaker.rejectCount != 1 || sipMaker.lastReject != "no_answer" {
		t.Fatalf("expected no_answer timeout reject once, got count=%d reason=%q", sipMaker.rejectCount, sipMaker.lastReject)
	}
}

func TestHandleWSAcceptThenRejectSendsExactlyOneFinalResponse(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-race")
	webrtcSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create webrtc session: %v", err)
	}

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	client := &WSClient{sessionID: webrtcSess.ID, send: make(chan []byte, 8)}

	srv.handleWSAccept(client, WSMessage{Type: "accept", SessionID: incomingSess.ID})
	srv.handleWSReject(client, WSMessage{Type: "reject", SessionID: incomingSess.ID, Reason: "busy"})

	if sipMaker.acceptCount != 1 {
		t.Fatalf("expected AcceptCall once, got %d", sipMaker.acceptCount)
	}
	if sipMaker.rejectCount != 0 {
		t.Fatalf("expected RejectCall not to run after accept, got %d", sipMaker.rejectCount)
	}
}

func TestHandleWSAcceptRejectsWithoutWebRTCSession(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-no-webrtc")

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	client := &WSClient{send: make(chan []byte, 8)}

	srv.handleWSAccept(client, WSMessage{Type: "accept", SessionID: incomingSess.ID})

	if sipMaker.acceptCount != 0 {
		t.Fatalf("expected AcceptCall not to run without WebRTC session, got %d", sipMaker.acceptCount)
	}
	msgs := readWSMessages(t, client.send)
	if len(msgs) != 1 || msgs[0].Type != "error" {
		t.Fatalf("expected one error message, got %+v", msgs)
	}
}

func TestHandleWSAcceptKicksBridgedCallerUplinkKeyframe(t *testing.T) {
	mgr := newTestSessionManager()
	publicSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create public session: %v", err)
	}
	publicSess.SetCallInfo("outbound", "sip:lab90001@kasemsan.com", "sip:14131@kasemsan.com", "pub-call")
	publicSess.SetSIPAuthContext("public", "", 0, "kasemsan.com", "lab90001", "secret", 5060)
	publicSess.SetState(session.StateActive)
	publicSess.RecordUplinkKeyframe()
	time.Sleep(2 * time.Millisecond)

	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "sip:lab90001@kasemsan.com", "sip:00025@kasemsan.com", "agent-call")
	incomingSess.SetSIPAuthContext("trunk", "", 1320, "kasemsan.com", "00025", "secret", 5060)

	webrtcSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create webrtc session: %v", err)
	}

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	client := &WSClient{sessionID: webrtcSess.ID, send: make(chan []byte, 8)}

	if publicSess.NeedsBridgedPeerAnswerUplinkKeyframe() {
		t.Fatal("queued caller must not owe a post-answer IDR before accept")
	}

	srv.handleWSAccept(client, WSMessage{Type: "accept", SessionID: incomingSess.ID})

	if sipMaker.acceptCount != 1 {
		t.Fatalf("expected AcceptCall once, got %d", sipMaker.acceptCount)
	}
	if !publicSess.NeedsBridgedPeerAnswerUplinkKeyframe() {
		t.Fatal("expected queued caller to request a fresh uplink IDR after the agent answers")
	}
	if sipMaker.restartPLICount != 1 {
		t.Fatalf("expected periodic PLI restart on the caller session, got %d", sipMaker.restartPLICount)
	}
	if sipMaker.lastRestartPLI == nil || sipMaker.lastRestartPLI.ID != publicSess.ID {
		t.Fatalf("expected PLI restart on public session %s, got %+v", publicSess.ID, sipMaker.lastRestartPLI)
	}

	time.Sleep(2 * time.Millisecond)
	publicSess.RecordUplinkKeyframe()
	if publicSess.NeedsBridgedPeerAnswerUplinkKeyframe() {
		t.Fatal("expected post-answer uplink IDR to satisfy the late joiner")
	}
}

func newQueueHangupFixture(t *testing.T) (*Server, *session.Manager, *incomingTestSIPCallMaker, *WSClient, *WSClient, *session.Session, *session.Session) {
	t.Helper()
	mgr := newTestSessionManager()
	publicSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create public session: %v", err)
	}
	publicSess.SetCallInfo("outbound", "sip:0000178992569@sipclient.ttrs.or.th", "sip:14131@sipclient.ttrs.or.th", "pub-call")
	publicSess.SetSIPAuthContext("public", "", 0, "sipclient.ttrs.or.th", "0000178992569", "secret", 5060)
	publicSess.SetState(session.StateActive)
	publicSess.SetSIPDialogState("pub-from", "pub-to", "<sip:14131@example.com>", "example.com", 5060, 1, nil)

	agentSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create agent session: %v", err)
	}
	agentSess.SetCallInfo("inbound", "sip:0000178992569@sipclient.ttrs.or.th", "sip:00025@sipagent.ttrs.or.th", "agent-call")
	agentSess.SetSIPAuthContext("trunk", "", 1, "sipagent.ttrs.or.th", "00025", "secret", 5060)
	agentSess.SetState(session.StateActive)
	agentSess.SetSIPDialogState("agent-from", "agent-to", "<sip:caller@example.com>", "example.com", 5060, 1, nil)

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	publicClient := &WSClient{sessionID: publicSess.ID, publicOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	agentClient := &WSClient{sessionID: agentSess.ID, agentOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	srv.mu.Lock()
	srv.wsClients[publicSess.ID] = publicClient
	srv.wsClients[agentSess.ID] = agentClient
	srv.wsConnections[publicClient] = struct{}{}
	srv.wsConnections[agentClient] = struct{}{}
	srv.mu.Unlock()

	return srv, mgr, sipMaker, agentClient, publicClient, agentSess, publicSess
}

func TestHandleWSHangup_TransferredQueue(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested bool
		code      int
		preserve  bool
	}{
		{"accepted", true, 0, false}, {"trying", true, 180, false}, {"failed", true, 486, false}, {"unsolicited", false, 200, false}, {"success", true, 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, mgr, maker, agent, public, origin, peer := newQueueHangupFixture(t)
			if tc.requested {
				origin.BeginRefer("")
			}
			if tc.code != 0 {
				srv.NotifyTransferProgress(origin.ID, tc.code, "", tc.code >= 200)
			}
			srv.handleWSHangup(agent, WSMessage{Type: "hangup", SessionID: origin.ID})
			if _, ok := mgr.GetSession(origin.ID); ok {
				t.Fatal("origin still bound")
			}
			if _, ok := mgr.GetSession(peer.ID); ok != tc.preserve {
				t.Fatalf("peer live=%v", ok)
			}
			if tc.preserve && (maker.hangupCount != 1 || peer.GetState() != session.StateActive || len(public.send) > 0) {
				t.Fatal("transferred caller was interrupted")
			}
			if !tc.preserve && maker.hangupCount != 2 {
				t.Fatal("ordinary bridge was not cleaned up")
			}
		})
	}
}

func TestHandleWSHangup_AgentAlsoEndsBridgedPublicSession(t *testing.T) {
	srv, mgr, sipMaker, agentClient, publicClient, agentSess, publicSess := newQueueHangupFixture(t)
	srv.handleWSHangup(agentClient, WSMessage{Type: "hangup", SessionID: agentSess.ID})

	if sipMaker.hangupCount != 2 {
		t.Fatalf("expected BYE on agent and bridged public sessions, got %d", sipMaker.hangupCount)
	}
	if _, ok := mgr.GetSession(publicSess.ID); ok {
		t.Fatalf("public VRI session should be deleted after agent hangup")
	}
	if _, ok := mgr.GetSession(agentSess.ID); ok {
		t.Fatalf("agent session should be deleted after hangup")
	}
	publicMsgs := readWSMessages(t, publicClient.send)
	gotEnded := false
	for _, msg := range publicMsgs {
		if msg.Type == "state" && msg.State == string(session.StateEnded) && msg.SessionID == publicSess.ID {
			gotEnded = true
		}
	}
	if !gotEnded {
		t.Fatalf("expected public VRI to receive state=ended, got %+v", publicMsgs)
	}
}

func TestHandleWSHangup_CancelsOutboundBeforeDialog(t *testing.T) {
	mgr := newTestSessionManager()
	sess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	sess.SetState(session.StateRinging)

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	client := &WSClient{send: make(chan []byte, 8)}

	srv.handleWSHangup(client, WSMessage{Type: "hangup", SessionID: sess.ID})
	srv.handleWSHangup(client, WSMessage{Type: "hangup", SessionID: sess.ID})

	if sipMaker.cancelCount != 1 {
		t.Fatalf("expected CancelPendingCall once, got %d", sipMaker.cancelCount)
	}
	if sipMaker.hangupCount != 0 || sipMaker.rejectCount != 0 {
		t.Fatalf("expected no BYE/reject for pending outbound, got hangup=%d reject=%d", sipMaker.hangupCount, sipMaker.rejectCount)
	}
}

func TestHandleWSHangup_UsesByeForActiveDialog(t *testing.T) {
	mgr := newTestSessionManager()
	sess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	sess.SetState(session.StateActive)
	sess.SetSIPDialogState("from-tag", "to-tag", "<sip:1002@example.com>", "example.com", 5060, 1, nil)

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	client := &WSClient{send: make(chan []byte, 8)}

	srv.handleWSHangup(client, WSMessage{Type: "hangup", SessionID: sess.ID})

	if sipMaker.hangupCount != 1 {
		t.Fatalf("expected Hangup/BYE once, got %d", sipMaker.hangupCount)
	}
	if sipMaker.cancelCount != 0 || sipMaker.rejectCount != 0 {
		t.Fatalf("expected no CANCEL/reject for active dialog, got cancel=%d reject=%d", sipMaker.cancelCount, sipMaker.rejectCount)
	}
}

func TestHandleWSHangup_RejectsIncomingBeforeAccept(t *testing.T) {
	mgr := newTestSessionManager()
	sess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	sess.SetState(session.StateIncoming)

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	client := &WSClient{send: make(chan []byte, 8)}

	srv.handleWSHangup(client, WSMessage{Type: "hangup", SessionID: sess.ID})

	if sipMaker.rejectCount != 1 || sipMaker.lastReject != "busy" {
		t.Fatalf("expected incoming hangup to reject busy once, got count=%d reason=%q", sipMaker.rejectCount, sipMaker.lastReject)
	}
	if sipMaker.cancelCount != 0 || sipMaker.hangupCount != 0 {
		t.Fatalf("expected no CANCEL/BYE for incoming reject, got cancel=%d hangup=%d", sipMaker.cancelCount, sipMaker.hangupCount)
	}
}

func TestNotifyIncomingCall_SendsOnlyClientsResolvedOnSameTrunk(t *testing.T) {
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, nil, nil, nil, nil, nil)
	clientA := &WSClient{sessionID: "a", trunkResolved: true, resolvedTrunkID: 1, send: make(chan []byte, 8)}
	clientB := &WSClient{sessionID: "b", trunkResolved: true, resolvedTrunkID: 1, send: make(chan []byte, 8)}
	clientC := &WSClient{sessionID: "c", trunkResolved: true, resolvedTrunkID: 2, send: make(chan []byte, 8)}
	clientD := &WSClient{sessionID: "d", trunkResolved: false, resolvedTrunkID: 1, send: make(chan []byte, 8)}

	srv.mu.Lock()
	srv.wsConnections[clientA] = struct{}{}
	srv.wsConnections[clientB] = struct{}{}
	srv.wsConnections[clientC] = struct{}{}
	srv.wsConnections[clientD] = struct{}{}
	srv.mu.Unlock()

	srv.NotifyIncomingCall("incoming-123", "sip:alice@example.com", "sip:bob@example.com", 1)

	msgsA := readWSMessages(t, clientA.send)
	msgsB := readWSMessages(t, clientB.send)
	msgsC := readWSMessages(t, clientC.send)
	msgsD := readWSMessages(t, clientD.send)
	if len(msgsA) != 1 || len(msgsB) != 1 || len(msgsC) != 0 || len(msgsD) != 0 {
		t.Fatalf("expected incoming only for same-trunk resolved clients, got A=%d B=%d C=%d D=%d", len(msgsA), len(msgsB), len(msgsC), len(msgsD))
	}

	msg := msgsA[0]
	if msg.Type != "incoming" {
		t.Fatalf("resolved client expected incoming, got %s", msg.Type)
	}
	if msg.SessionID != "incoming-123" {
		t.Fatalf("resolved client expected session incoming-123, got %s", msg.SessionID)
	}
	if msg.From != "sip:alice@example.com" || msg.To != "sip:bob@example.com" {
		t.Fatalf("resolved client unexpected from/to: from=%s to=%s", msg.From, msg.To)
	}
}

func TestNotifyIncomingCall_TargetsResolvedTrunkID(t *testing.T) {
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, nil, nil, nil, nil, nil)
	clientTrunk1 := &WSClient{sessionID: "trunk-1-client", trunkResolved: true, resolvedTrunkID: 1, send: make(chan []byte, 8)}
	clientTrunk2 := &WSClient{sessionID: "trunk-2-client", trunkResolved: true, resolvedTrunkID: 2, send: make(chan []byte, 8)}

	srv.mu.Lock()
	srv.wsConnections[clientTrunk1] = struct{}{}
	srv.wsConnections[clientTrunk2] = struct{}{}
	srv.mu.Unlock()

	srv.NotifyIncomingCall("incoming-trunk-2", "sip:alice@example.com", "sip:00025@203.151.21.121:5090", 2)

	msgs1 := readWSMessages(t, clientTrunk1.send)
	msgs2 := readWSMessages(t, clientTrunk2.send)
	if len(msgs1) != 0 {
		t.Fatalf("expected trunk-1 client to receive no incoming, got %d", len(msgs1))
	}
	if len(msgs2) != 1 {
		t.Fatalf("expected trunk-2 client to receive one incoming, got %d", len(msgs2))
	}
	if msgs2[0].Type != "incoming" || msgs2[0].SessionID != "incoming-trunk-2" {
		t.Fatalf("unexpected message for trunk-2 client: %+v", msgs2[0])
	}
}

func TestNotifyIncomingCall_IdleClientAlsoDispatchesPushWhenTargetExists(t *testing.T) {
	notifyUserID := "user-1"
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			1: {ID: 1, NotifyUserID: &notifyUserID},
		},
		getTrunkByDBCompleted: make(chan struct{}, 2),
	}

	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, nil, nil, nil, trunkMgr, nil)
	srv.SetPushService(&push.Service{})
	client := &WSClient{
		sessionID:       "mobile-client",
		trunkResolved:   true,
		resolvedTrunkID: 1,
		availability:    clientAvailabilityIdle,
		callState:       string(session.StateNew),
		send:            make(chan []byte, 8),
	}
	srv.wsConnections[client] = struct{}{}

	srv.NotifyIncomingCall("incoming-ws-push", "sip:alice@example.com", "sip:bob@example.com", 1)

	msgs := readWSMessages(t, client.send)
	if len(msgs) != 1 || msgs[0].Type != "incoming" || msgs[0].SessionID != "incoming-ws-push" {
		t.Fatalf("expected one WS incoming message, got %+v", msgs)
	}
	waitForDBLookups(t, trunkMgr, 1)
	if trunkMgr.getTrunkByDBCalls != 1 {
		t.Fatalf("expected single reused DB lookup for push target check and dispatch, got %d", trunkMgr.getTrunkByDBCalls)
	}
	if _, ok := srv.incomingPushes.Load("incoming-ws-push"); !ok {
		t.Fatalf("expected incoming push dispatch to be recorded for incoming-ws-push")
	}
}

func TestNotifyIncomingCall_IdleClientWithoutPushTargetSendsWSOnly(t *testing.T) {
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			1: {ID: 1, NotifyUserID: nil},
		},
		getTrunkByDBCompleted: make(chan struct{}, 2),
	}

	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, nil, nil, nil, trunkMgr, nil)
	srv.SetPushService(&push.Service{})
	client := &WSClient{
		sessionID:       "mobile-client",
		trunkResolved:   true,
		resolvedTrunkID: 1,
		availability:    clientAvailabilityIdle,
		callState:       string(session.StateNew),
		send:            make(chan []byte, 8),
	}
	srv.wsConnections[client] = struct{}{}

	srv.NotifyIncomingCall("incoming-ws-only", "sip:alice@example.com", "sip:bob@example.com", 1)

	msgs := readWSMessages(t, client.send)
	if len(msgs) != 1 || msgs[0].Type != "incoming" || msgs[0].SessionID != "incoming-ws-only" {
		t.Fatalf("expected one WS incoming message, got %+v", msgs)
	}
	waitForDBLookups(t, trunkMgr, 1)
	select {
	case <-trunkMgr.getTrunkByDBCompleted:
		t.Fatal("did not expect dispatch DB lookup when push target is missing")
	case <-time.After(100 * time.Millisecond):
	}
	if trunkMgr.getTrunkByDBCalls != 1 {
		t.Fatalf("expected only push target check DB lookup, got %d", trunkMgr.getTrunkByDBCalls)
	}
}

func TestNotifyIncomingCancel_SendsOnlyClientsResolvedOnSameTrunk(t *testing.T) {
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, nil, nil, nil, nil, nil)
	clientA := &WSClient{sessionID: "a", trunkResolved: true, resolvedTrunkID: 1, send: make(chan []byte, 8)}
	clientB := &WSClient{sessionID: "b", trunkResolved: true, resolvedTrunkID: 1, send: make(chan []byte, 8)}
	clientC := &WSClient{sessionID: "c", trunkResolved: true, resolvedTrunkID: 2, send: make(chan []byte, 8)}
	clientD := &WSClient{sessionID: "d", trunkResolved: false, resolvedTrunkID: 1, send: make(chan []byte, 8)}

	srv.mu.Lock()
	srv.wsConnections[clientA] = struct{}{}
	srv.wsConnections[clientB] = struct{}{}
	srv.wsConnections[clientC] = struct{}{}
	srv.wsConnections[clientD] = struct{}{}
	srv.mu.Unlock()

	srv.NotifyIncomingCancel("incoming-123", 1, "caller_cancelled")

	msgsA := readWSMessages(t, clientA.send)
	msgsB := readWSMessages(t, clientB.send)
	msgsC := readWSMessages(t, clientC.send)
	msgsD := readWSMessages(t, clientD.send)
	if len(msgsA) != 1 || len(msgsB) != 1 || len(msgsC) != 0 || len(msgsD) != 0 {
		t.Fatalf("expected cancel only for same-trunk resolved clients, got A=%d B=%d C=%d D=%d", len(msgsA), len(msgsB), len(msgsC), len(msgsD))
	}

	msg := msgsA[0]
	if msg.Type != "cancel" {
		t.Fatalf("resolved client expected cancel, got %s", msg.Type)
	}
	if msg.SessionID != "incoming-123" {
		t.Fatalf("resolved client expected session incoming-123, got %s", msg.SessionID)
	}
	if msg.Reason != "caller_cancelled" {
		t.Fatalf("resolved client expected reason caller_cancelled, got %s", msg.Reason)
	}
}

func newCallProgressTestServer(t *testing.T) (*Server, *session.Session, *WSClient) {
	t.Helper()
	mgr := newTestSessionManager()
	sess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	sess.SetCallInfo("outbound", "1001", "1002", "call-progress")
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, nil, nil, nil, nil)
	client := &WSClient{sessionID: sess.ID, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	srv.mu.Lock()
	srv.wsClients[sess.ID] = client
	srv.wsConnections[client] = struct{}{}
	srv.mu.Unlock()
	return srv, sess, client
}

func TestNotifySessionState_EndedCarriesTheFailureReason(t *testing.T) {
	srv, sess, client := newCallProgressTestServer(t)
	sess.SetEndReason("busy")

	srv.NotifySessionState(sess.ID, session.StateEnded)

	msgs := readWSMessages(t, client.send)
	if len(msgs) == 0 || msgs[0].Type != "state" || msgs[0].State != string(session.StateEnded) || msgs[0].EndReason != "busy" {
		t.Fatalf("expected ended state with endReason busy, got %+v", msgs)
	}
}

func TestNotifySessionState_NormalProgressHasNoEndReason(t *testing.T) {
	srv, sess, client := newCallProgressTestServer(t)

	srv.NotifySessionState(sess.ID, session.StateEnded)

	msgs := readWSMessages(t, client.send)
	if len(msgs) == 0 || msgs[0].EndReason != "" {
		t.Fatalf("expected no endReason, got %+v", msgs)
	}
}

func TestNotifyRemoteHold_SendsHeldToTheCallClient(t *testing.T) {
	srv, sess, client := newCallProgressTestServer(t)

	srv.NotifyRemoteHold(sess.ID, true)

	msgs := readWSMessages(t, client.send)
	if len(msgs) != 1 || msgs[0].Type != "remote_hold" || msgs[0].SessionID != sess.ID || msgs[0].Held == nil || !*msgs[0].Held {
		t.Fatalf("expected remote_hold held=true, got %+v", msgs)
	}
}

func TestNotifySIPMessage_TargetsMatchingSessionOnly(t *testing.T) {
	mgr := newTestSessionManager()
	targetSession, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create target session: %v", err)
	}
	targetSession.SetCallInfo("outbound", "1100200372057", "14131", "call-target")
	targetSession.SetState(session.StateActive)

	otherSession, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create other session: %v", err)
	}
	otherSession.SetCallInfo("outbound", "1100200999999", "14132", "call-other")
	otherSession.SetState(session.StateActive)

	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, nil, nil, nil, nil)
	targetClient := &WSClient{sessionID: targetSession.ID, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	otherClient := &WSClient{sessionID: otherSession.ID, send: make(chan []byte, 8), ConnectedAt: time.Now()}

	srv.mu.Lock()
	srv.wsClients[targetSession.ID] = targetClient
	srv.wsClients[otherSession.ID] = otherClient
	srv.wsConnections[targetClient] = struct{}{}
	srv.wsConnections[otherClient] = struct{}{}
	srv.mu.Unlock()

	srv.NotifySIPMessage("sip:1100200372057@203.151.21.121:5060", "00025", "hello", "text/plain")

	targetMsgs := readWSMessages(t, targetClient.send)
	otherMsgs := readWSMessages(t, otherClient.send)
	if len(targetMsgs) != 1 {
		t.Fatalf("expected target client to receive one message, got %d", len(targetMsgs))
	}
	if len(otherMsgs) != 0 {
		t.Fatalf("expected other client to receive no message, got %d", len(otherMsgs))
	}
	if targetMsgs[0].Type != "message" || targetMsgs[0].SessionID != targetSession.ID {
		t.Fatalf("unexpected target message: %+v", targetMsgs[0])
	}
	if targetMsgs[0].From != "00025" || targetMsgs[0].To != "sip:1100200372057@203.151.21.121:5060" || targetMsgs[0].Body != "hello" {
		t.Fatalf("unexpected message payload: %+v", targetMsgs[0])
	}
}

func TestNotifySIPMessage_DoesNotDeliverCallerAddressedChatToAgentSession(t *testing.T) {
	mgr := newTestSessionManager()
	publicSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create public session: %v", err)
	}
	publicSess.SetCallInfo("outbound", "sip:0000178990031@sipclient.ttrs.or.th", "sip:14131@sipclient.ttrs.or.th", "pub-call")
	publicSess.SetSIPAuthContext("public", "", 0, "sipclient.ttrs.or.th", "0000178990031", "secret", 5060)
	publicSess.SetState(session.StateActive)

	agentSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create agent session: %v", err)
	}
	agentSess.SetCallInfo("inbound", "sip:0000178990031@sipclient.ttrs.or.th", "sip:00025@sipagent.ttrs.or.th", "agent-call")
	agentSess.SetSIPAuthContext("trunk", "", 1, "sipagent.ttrs.or.th", "00025", "secret", 5060)
	agentSess.SetState(session.StateActive)

	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, nil, nil, nil, nil)
	publicClient := &WSClient{sessionID: publicSess.ID, publicOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	agentClient := &WSClient{sessionID: agentSess.ID, agentOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	srv.mu.Lock()
	srv.wsClients[publicSess.ID] = publicClient
	srv.wsClients[agentSess.ID] = agentClient
	srv.wsConnections[publicClient] = struct{}{}
	srv.wsConnections[agentClient] = struct{}{}
	srv.mu.Unlock()

	srv.NotifySIPMessage("sip:0000178990031@203.150.245.39:5060", "00025", "หฟกก", "text/plain")

	publicMsgs := readWSMessages(t, publicClient.send)
	agentMsgs := readWSMessages(t, agentClient.send)
	if len(publicMsgs) != 1 || publicMsgs[0].Body != "หฟกก" || publicMsgs[0].SessionID != publicSess.ID {
		t.Fatalf("expected public VRI to receive caller-addressed chat, got %+v", publicMsgs)
	}
	if len(agentMsgs) != 0 {
		t.Fatalf("agent session must not receive chat addressed to the public caller, got %+v", agentMsgs)
	}
}

func TestNotifySIPMessage_DedupesStaleWSClientMapEntries(t *testing.T) {
	mgr := newTestSessionManager()
	targetSession, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create target session: %v", err)
	}
	targetSession.SetCallInfo("outbound", "1100200372057", "14131", "call-target")
	targetSession.SetState(session.StateActive)

	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, nil, nil, nil, nil)
	client := &WSClient{sessionID: targetSession.ID, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	staleClient := &WSClient{sessionID: targetSession.ID, send: make(chan []byte, 8), ConnectedAt: time.Now().Add(-time.Minute)}

	srv.mu.Lock()
	srv.wsClients[targetSession.ID] = client
	srv.wsClients["old-offer-session"] = client
	srv.wsClients["older-offer-session"] = staleClient
	srv.wsConnections[client] = struct{}{}
	srv.wsConnections[staleClient] = struct{}{}
	srv.mu.Unlock()

	srv.NotifySIPMessage("sip:1100200372057@203.151.21.121:5060", "00025", "hello", "text/plain")

	msgs := readWSMessages(t, client.send)
	staleMsgs := readWSMessages(t, staleClient.send)
	if len(msgs) != 1 {
		t.Fatalf("expected canonical client to receive one message, got %d", len(msgs))
	}
	if len(staleMsgs) != 0 {
		t.Fatalf("expected stale client to receive no message, got %d", len(staleMsgs))
	}
	if msgs[0].SessionID != targetSession.ID {
		t.Fatalf("expected message session %s, got %s", targetSession.ID, msgs[0].SessionID)
	}
}

func TestNotifySIPMessage_OutOfDialogTargetsResolvedTrunk(t *testing.T) {
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			1: {ID: 1, Username: "01001"},
			2: {ID: 2, Username: "01002"},
		},
	}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, nil, nil, nil, trunkMgr, nil)
	matching := &WSClient{
		clientID:        "agent-01001",
		send:            make(chan []byte, 8),
		ConnectedAt:     time.Now(),
		trunkResolved:   true,
		resolvedTrunkID: 1,
		agentOnly:       true,
	}
	other := &WSClient{
		clientID:        "agent-01002",
		send:            make(chan []byte, 8),
		ConnectedAt:     time.Now(),
		trunkResolved:   true,
		resolvedTrunkID: 2,
		agentOnly:       true,
	}
	unresolved := &WSClient{clientID: "unresolved", send: make(chan []byte, 8), ConnectedAt: time.Now()}

	srv.mu.Lock()
	srv.wsConnections[matching] = struct{}{}
	srv.wsConnections[other] = struct{}{}
	srv.wsConnections[unresolved] = struct{}{}
	srv.mu.Unlock()

	srv.NotifySIPMessage("sip:01001@161.118.203.7:5060", "DND", "DND1", "text/plain")

	matchingMsgs := readWSMessages(t, matching.send)
	otherMsgs := readWSMessages(t, other.send)
	unresolvedMsgs := readWSMessages(t, unresolved.send)
	if len(matchingMsgs) != 1 {
		t.Fatalf("expected matching agent to receive one message, got %d", len(matchingMsgs))
	}
	if len(otherMsgs) != 0 {
		t.Fatalf("expected other agent to receive no message, got %d", len(otherMsgs))
	}
	if len(unresolvedMsgs) != 0 {
		t.Fatalf("expected unresolved client to receive no message, got %d", len(unresolvedMsgs))
	}
	msg := matchingMsgs[0]
	if msg.Type != "message" || msg.From != "DND" || msg.Body != "DND1" {
		t.Fatalf("unexpected out-of-dialog message: %+v", msg)
	}
	if msg.To != "sip:01001@161.118.203.7:5060" {
		t.Fatalf("expected original To URI, got %q", msg.To)
	}
	if msg.SessionID != "" {
		t.Fatalf("expected empty sessionId for out-of-dialog MESSAGE, got %q", msg.SessionID)
	}
}

func TestNotifySIPMessage_OutOfDialogFansOutToAllMatchingAgents(t *testing.T) {
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			1: {ID: 1, Username: "01001"},
		},
	}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, nil, nil, nil, trunkMgr, nil)
	first := &WSClient{
		clientID:        "agent-a",
		send:            make(chan []byte, 8),
		ConnectedAt:     time.Now().Add(-time.Minute),
		trunkResolved:   true,
		resolvedTrunkID: 1,
		agentOnly:       true,
	}
	second := &WSClient{
		clientID:        "agent-b",
		send:            make(chan []byte, 8),
		ConnectedAt:     time.Now(),
		trunkResolved:   true,
		resolvedTrunkID: 1,
		agentOnly:       true,
	}

	srv.mu.Lock()
	srv.wsConnections[first] = struct{}{}
	srv.wsConnections[second] = struct{}{}
	srv.mu.Unlock()

	srv.NotifySIPMessage("sip:01001@161.118.203.7:5060", "DND", "DND0", "text/plain")

	if got := readWSMessages(t, first.send); len(got) != 1 || got[0].Body != "DND0" {
		t.Fatalf("expected first matching agent to receive DND0, got %+v", got)
	}
	if got := readWSMessages(t, second.send); len(got) != 1 || got[0].Body != "DND0" {
		t.Fatalf("expected second matching agent to receive DND0, got %+v", got)
	}
}

func TestPublicSendMessageRelaysToAgentWSWithoutSIP(t *testing.T) {
	mgr := newTestSessionManager()
	publicSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create public session: %v", err)
	}
	publicSess.SetCallInfo("outbound", "sip:0000178993659@sipclient.ttrs.or.th", "sip:14131@sipclient.ttrs.or.th", "pub-call")
	publicSess.SetState(session.StateActive)
	publicSess.PrepareAndActivateSwitchVideoTarget("14131", "00025", time.Now(), time.Minute, true)

	agentSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create agent session: %v", err)
	}
	agentSess.SetCallInfo("inbound", "sip:0000178993659@sipclient.ttrs.or.th", "sip:00025@sipagent.ttrs.or.th", "agent-call")
	agentSess.SetSIPAuthContext("trunk", "", 1, "sipagent.ttrs.or.th", "00025", "secret", 5060)
	agentSess.SetState(session.StateActive)

	maker := &agentMessageSIPMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, maker, nil, nil, nil)
	publicClient := &WSClient{sessionID: publicSess.ID, publicOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	agentClient := &WSClient{sessionID: agentSess.ID, agentOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	srv.mu.Lock()
	srv.wsClients[publicSess.ID] = publicClient
	srv.wsClients[agentSess.ID] = agentClient
	srv.wsConnections[publicClient] = struct{}{}
	srv.wsConnections[agentClient] = struct{}{}
	srv.mu.Unlock()

	srv.handleWSSendMessage(publicClient, WSMessage{
		Type:      "send_message",
		SessionID: publicSess.ID,
		Body:      "hello from vri",
	})

	if maker.inDialogCount != 0 || maker.outOfDialogCount != 0 {
		t.Fatalf("public chat must not SIP MESSAGE to 00025 on sipclient, sip calls=%d/%d", maker.inDialogCount, maker.outOfDialogCount)
	}
	publicMsgs := readWSMessages(t, publicClient.send)
	if len(publicMsgs) != 1 || publicMsgs[0].Type != "messageSent" {
		t.Fatalf("expected public messageSent, got %+v", publicMsgs)
	}
	agentMsgs := readWSMessages(t, agentClient.send)
	if len(agentMsgs) != 1 || agentMsgs[0].Type != "message" || agentMsgs[0].Body != "hello from vri" {
		t.Fatalf("expected agent to receive chat body, got %+v", agentMsgs)
	}
	if agentMsgs[0].From != "0000178993659" || agentMsgs[0].SessionID != agentSess.ID {
		t.Fatalf("unexpected agent payload: %+v", agentMsgs[0])
	}
}

func TestPublicSendMessageRelaysToInboundAgentBySharedCaller(t *testing.T) {
	mgr := newTestSessionManager()
	publicSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create public session: %v", err)
	}
	publicSess.SetCallInfo("outbound", "sip:0000178996046@sipclient.ttrs.or.th", "sip:14131@sipclient.ttrs.or.th", "pub-call")
	publicSess.SetState(session.StateActive)

	agentSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create agent session: %v", err)
	}
	agentSess.SetCallInfo("inbound", "sip:0000178996046@sipclient.ttrs.or.th", "sip:00025@sipagent.ttrs.or.th", "agent-call")
	agentSess.SetSIPAuthContext("trunk", "", 1, "sipagent.ttrs.or.th", "00025", "secret", 5060)
	agentSess.SetState(session.StateActive)

	maker := &agentMessageSIPMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, maker, nil, nil, nil)
	publicClient := &WSClient{sessionID: publicSess.ID, publicOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	agentClient := &WSClient{sessionID: agentSess.ID, agentOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	srv.mu.Lock()
	srv.wsClients[publicSess.ID] = publicClient
	srv.wsClients[agentSess.ID] = agentClient
	srv.wsConnections[publicClient] = struct{}{}
	srv.wsConnections[agentClient] = struct{}{}
	srv.mu.Unlock()

	srv.handleWSSendMessage(publicClient, WSMessage{
		Type:      "send_message",
		SessionID: publicSess.ID,
		Body:      "Bhg",
	})

	if maker.inDialogCount != 0 {
		t.Fatalf("bridged public chat must not fall back to SIP 14131, sip calls=%d", maker.inDialogCount)
	}
	agentMsgs := readWSMessages(t, agentClient.send)
	if len(agentMsgs) != 1 || agentMsgs[0].Body != "Bhg" {
		t.Fatalf("expected inbound agent to receive bridged chat, got %+v", agentMsgs)
	}
}

func TestAgentSendMessageRelaysToPublicWS(t *testing.T) {
	mgr := newTestSessionManager()
	publicSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create public session: %v", err)
	}
	publicSess.SetCallInfo("outbound", "sip:0000178995763@sipclient.ttrs.or.th", "sip:14131@sipclient.ttrs.or.th", "pub-call")
	publicSess.SetSIPAuthContext("public", "", 0, "sipclient.ttrs.or.th", "0000178995763", "secret", 5060)
	publicSess.SetState(session.StateActive)

	agentSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create agent session: %v", err)
	}
	agentSess.SetCallInfo("inbound", "sip:0000178995763@sipclient.ttrs.or.th", "sip:00025@sipagent.ttrs.or.th", "agent-call")
	agentSess.SetSIPAuthContext("trunk", "", 1, "sipagent.ttrs.or.th", "00025", "secret", 5060)
	agentSess.SetState(session.StateActive)

	maker := &agentMessageSIPMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, maker, nil, nil, nil)
	publicClient := &WSClient{sessionID: publicSess.ID, publicOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	agentClient := &WSClient{sessionID: agentSess.ID, agentOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	srv.mu.Lock()
	srv.wsClients[publicSess.ID] = publicClient
	srv.wsClients[agentSess.ID] = agentClient
	srv.wsConnections[publicClient] = struct{}{}
	srv.wsConnections[agentClient] = struct{}{}
	srv.mu.Unlock()

	srv.handleWSSendMessage(agentClient, WSMessage{
		Type:      "send_message",
		SessionID: agentSess.ID,
		Body:      "zxcasdasd",
	})

	if maker.inDialogCount == 0 {
		t.Fatalf("agent chat should still SIP MESSAGE to the caller")
	}
	publicMsgs := readWSMessages(t, publicClient.send)
	if len(publicMsgs) != 1 || publicMsgs[0].Type != "message" || publicMsgs[0].Body != "zxcasdasd" {
		t.Fatalf("expected public VRI to receive agent chat over WS, got %+v", publicMsgs)
	}
	if publicMsgs[0].From != "00025" || publicMsgs[0].SessionID != publicSess.ID {
		t.Fatalf("unexpected public payload: %+v", publicMsgs[0])
	}
}

func TestNotifySIPMessage_PrefersPublicClientWhenAgentMappedToPublicSession(t *testing.T) {
	mgr := newTestSessionManager()
	publicSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create public session: %v", err)
	}
	publicSess.SetCallInfo("outbound", "sip:0000178992569@sipclient.ttrs.or.th", "sip:14131@sipclient.ttrs.or.th", "pub-call")
	publicSess.SetSIPAuthContext("public", "", 0, "sipclient.ttrs.or.th", "0000178992569", "secret", 5060)
	publicSess.SetState(session.StateActive)

	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, nil, nil, nil, nil)
	publicClient := &WSClient{sessionID: publicSess.ID, publicOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	agentClient := &WSClient{sessionID: publicSess.ID, agentOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now().Add(-time.Minute)}
	srv.mu.Lock()
	srv.wsClients[publicSess.ID] = agentClient
	srv.wsConnections[publicClient] = struct{}{}
	srv.wsConnections[agentClient] = struct{}{}
	srv.mu.Unlock()

	srv.NotifySIPMessage("sip:0000178992569@203.150.245.39:5060", "00025", "Hello", "text/plain")

	publicMsgs := readWSMessages(t, publicClient.send)
	agentMsgs := readWSMessages(t, agentClient.send)
	if len(publicMsgs) != 1 || publicMsgs[0].Body != "Hello" || publicMsgs[0].SessionID != publicSess.ID {
		t.Fatalf("expected displaced public VRI to receive chat, got %+v", publicMsgs)
	}
	if len(agentMsgs) != 0 {
		t.Fatalf("agent WS mapped over public session must not steal VRI chat, got %+v", agentMsgs)
	}
}

func TestNotifySIPMessageOnDialog_UsesCallIDSession(t *testing.T) {
	mgr := newTestSessionManager()
	publicSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create public session: %v", err)
	}
	publicSess.SetCallInfo("outbound", "sip:0000178992569@sipclient.ttrs.or.th", "sip:14131@sipclient.ttrs.or.th", "public-dialog-id")
	publicSess.SetSIPAuthContext("public", "", 0, "sipclient.ttrs.or.th", "0000178992569", "secret", 5060)
	publicSess.SetState(session.StateActive)

	otherSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("create other session: %v", err)
	}
	otherSess.SetCallInfo("outbound", "sip:0000178992569@sipclient.ttrs.or.th", "sip:14131@sipclient.ttrs.or.th", "other-dialog-id")
	otherSess.SetSIPAuthContext("public", "", 0, "sipclient.ttrs.or.th", "0000178992569", "secret", 5060)
	otherSess.SetState(session.StateActive)

	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, nil, nil, nil, nil)
	publicClient := &WSClient{sessionID: publicSess.ID, publicOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	otherClient := &WSClient{sessionID: otherSess.ID, publicOnly: true, send: make(chan []byte, 8), ConnectedAt: time.Now()}
	srv.mu.Lock()
	srv.wsClients[publicSess.ID] = publicClient
	srv.wsClients[otherSess.ID] = otherClient
	srv.wsConnections[publicClient] = struct{}{}
	srv.wsConnections[otherClient] = struct{}{}
	srv.mu.Unlock()

	srv.NotifySIPMessageOnDialog("public-dialog-id", "sip:0000178992569@sipclient.ttrs.or.th", "00025", "Hello", "text/plain")

	publicMsgs := readWSMessages(t, publicClient.send)
	otherMsgs := readWSMessages(t, otherClient.send)
	if len(publicMsgs) != 1 || publicMsgs[0].Body != "Hello" || publicMsgs[0].SessionID != publicSess.ID {
		t.Fatalf("expected Call-ID session to receive in-dialog chat, got %+v", publicMsgs)
	}
	if len(otherMsgs) != 0 {
		t.Fatalf("To-header fallback must not win over matching Call-ID, got %+v", otherMsgs)
	}
}

func TestNotifyIncomingCall_PushLookupUsesDBPath(t *testing.T) {
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			1: {
				ID:           1,
				NotifyUserID: nil,
			},
		},
		getTrunkByDBCompleted: make(chan struct{}, 1),
	}

	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, nil, nil, nil, trunkMgr, nil)
	srv.SetPushService(&push.Service{})

	srv.NotifyIncomingCall("incoming-db-lookup", "sip:alice@example.com", "sip:bob@example.com", 1)

	select {
	case <-trunkMgr.getTrunkByDBCompleted:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected DB lookup to complete for push path")
	}

	if trunkMgr.getTrunkByDBCalls != 1 {
		t.Fatalf("expected GetTrunkByIDFromDB to be called once, got %d", trunkMgr.getTrunkByDBCalls)
	}
	if trunkMgr.getTrunkByIDCalls != 0 {
		t.Fatalf("expected cache GetTrunkByID not to be used, got %d", trunkMgr.getTrunkByIDCalls)
	}
}

func TestNotifyIncomingCall_PushLookupDBErrorStillAvoidsCachePath(t *testing.T) {
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID:             map[int64]*sip.Trunk{},
		getTrunkByDBErr:       errors.New("db unavailable"),
		getTrunkByDBCompleted: make(chan struct{}, 1),
	}

	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, nil, nil, nil, trunkMgr, nil)
	srv.SetPushService(&push.Service{})

	srv.NotifyIncomingCall("incoming-db-error", "sip:alice@example.com", "sip:bob@example.com", 1)

	select {
	case <-trunkMgr.getTrunkByDBCompleted:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected DB lookup attempt for push path")
	}

	if trunkMgr.getTrunkByDBCalls != 1 {
		t.Fatalf("expected GetTrunkByIDFromDB to be called once, got %d", trunkMgr.getTrunkByDBCalls)
	}
	if trunkMgr.getTrunkByIDCalls != 0 {
		t.Fatalf("expected cache GetTrunkByID not to be used, got %d", trunkMgr.getTrunkByIDCalls)
	}
}

func TestSelectIncomingPushRoute_AndroidUsesFCMOnly(t *testing.T) {
	notifyUserID := "user-1"
	platform := "android"
	appID := config.DefaultTrunkPNAppID
	pnType := trunkPNType
	token := "D6F5DF83B03398129B4AC01DFE5971662B46130F3F5424AF93CF0A8C02A74CCF"
	trunk := &sip.Trunk{
		ID:                 1,
		NotifyUserID:       &notifyUserID,
		LastOnlinePlatform: &platform,
		PNAppID:            &appID,
		PNType:             &pnType,
		PNToken:            &token,
	}

	route := selectIncomingPushRoute(trunk, true, config.DefaultTrunkPNAppID)

	if !route.SendFCM || route.SendAPNS {
		t.Fatalf("expected android route to use FCM only, got %+v", route)
	}
}

func TestSelectIncomingPushRoute_IOSUsesAPNSOnly(t *testing.T) {
	notifyUserID := "user-1"
	platform := "ios"
	appID := config.DefaultTrunkPNAppID
	pnType := trunkPNType
	token := "D6F5DF83B03398129B4AC01DFE5971662B46130F3F5424AF93CF0A8C02A74CCF"
	trunk := &sip.Trunk{
		ID:                 1,
		NotifyUserID:       &notifyUserID,
		LastOnlinePlatform: &platform,
		PNAppID:            &appID,
		PNType:             &pnType,
		PNToken:            &token,
	}

	route := selectIncomingPushRoute(trunk, true, config.DefaultTrunkPNAppID)

	if !route.SendAPNS || route.SendFCM {
		t.Fatalf("expected ios route to use APNS only, got %+v", route)
	}
}

func TestSelectIncomingPushRoute_UnknownPlatformKeepsFallback(t *testing.T) {
	notifyUserID := "user-1"
	appID := config.DefaultTrunkPNAppID
	pnType := trunkPNType
	token := "D6F5DF83B03398129B4AC01DFE5971662B46130F3F5424AF93CF0A8C02A74CCF"
	trunk := &sip.Trunk{
		ID:           1,
		NotifyUserID: &notifyUserID,
		PNAppID:      &appID,
		PNType:       &pnType,
		PNToken:      &token,
	}

	route := selectIncomingPushRoute(trunk, true, config.DefaultTrunkPNAppID)

	if !route.SendAPNS || !route.SendFCM || !route.UnknownPlatformFallback {
		t.Fatalf("expected unknown platform fallback to use both targets, got %+v", route)
	}
}

func TestSelectIncomingPushRoute_UsesConfiguredPNAppIDForAPNSTarget(t *testing.T) {
	notifyUserID := "user-1"
	platform := "ios"
	appID := "th.or.ttrs.video.staging"
	pnType := trunkPNType
	token := "D6F5DF83B03398129B4AC01DFE5971662B46130F3F5424AF93CF0A8C02A74CCF"
	trunk := &sip.Trunk{
		ID:                 1,
		NotifyUserID:       &notifyUserID,
		LastOnlinePlatform: &platform,
		PNAppID:            &appID,
		PNType:             &pnType,
		PNToken:            &token,
	}

	route := selectIncomingPushRoute(trunk, true, "th.or.ttrs.video.staging")

	if !route.SendAPNS || route.SendFCM {
		t.Fatalf("expected configured app ID to enable APNS route, got %+v", route)
	}
}

func TestIncomingAcceptThenHangup_UsesSessionWithDialogState(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "sip:00025@203.150.245.42:5060", "sip:1100@203.151.21.121:5060", "sip-call-3")
	incomingSess.SetSIPAuthContext("trunk", "", 25, "203.150.245.41", "1100", "secret", 5060)

	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, nil, nil)
	webrtcSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create webrtc session: %v", err)
	}
	client := &WSClient{sessionID: webrtcSess.ID, send: make(chan []byte, 16)}

	srv.handleWSAccept(client, WSMessage{
		Type:      "accept",
		SessionID: incomingSess.ID,
	})
	srv.handleWSHangup(client, WSMessage{
		Type:      "hangup",
		SessionID: webrtcSess.ID,
	})

	if sipMaker.hangupCount != 1 {
		t.Fatalf("expected Hangup once, got %d", sipMaker.hangupCount)
	}
	if sipMaker.lastHangup == nil {
		t.Fatalf("expected hangup session to be captured")
	}
	fromTag, toTag, _, _, _, domain, port := sipMaker.lastHangup.GetSIPDialogState()
	if fromTag == "" || toTag == "" {
		t.Fatalf("expected dialog tags to be present on hangup session")
	}
	if domain == "" || port == 0 {
		t.Fatalf("expected dialog domain/port to be present on hangup session, got domain=%q port=%d", domain, port)
	}
	authMode, _, trunkID, authDomain, authUsername, authPassword, authPort := sipMaker.lastHangup.GetSIPAuthContext()
	// Dialog establishment may replace SIPDomain with the dialog next hop; the
	// trunk ID and credentials must still survive the incoming->WebRTC transfer.
	if authMode != "trunk" || trunkID != 25 || authDomain == "" || authUsername != "1100" || authPassword != "secret" || authPort != 5060 {
		t.Fatalf("incoming SIP auth context was not transferred to call session: mode=%q trunk=%d domain=%q username=%q port=%d", authMode, trunkID, authDomain, authUsername, authPort)
	}
}

func TestNotifyIncomingCall_AgentDeviceOfflineUsesStoredFCMNotTTRS(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-device-fcm")
	incomingSess.SetSIPAuthContext("trunk", "", 11, "sip.example.com", "1001", "secret", 5060)

	token := "fcm-device-token"
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			11: {
				ID:       11,
				Name:     "sipclient-agent-device-1001@sip.example.com:5060",
				FcmToken: &token,
			},
		},
		getTrunkByDBCompleted: make(chan struct{}, 4),
	}
	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(
		config.APIConfig{IncomingRingTimeoutSeconds: 30},
		config.TURNConfig{},
		config.GatewayConfig{},
		config.TranslatorConfig{},
		mgr,
		sipMaker,
		nil,
		trunkMgr,
		nil,
	)
	srv.SetPushService(push.NewService(nil, nil))

	logs := captureStandardLogs(t, func() {
		srv.NotifyIncomingCall(incomingSess.ID, "sip:2002@example.com", "sip:1001@example.com", 11)
		waitForDBLookups(t, trunkMgr, 1)
		time.Sleep(100 * time.Millisecond)
	})
	if !strings.Contains(logs, "Dispatch incoming call stored FCM") && !strings.Contains(logs, "Stored FCM skipped") {
		t.Fatalf("expected stored FCM dispatch path, logs=%s", logs)
	}
	if strings.Contains(logs, "Start incoming call push") || strings.Contains(logs, "FCM fallback") {
		t.Fatalf("stored FCM path must not use TTRS lookup, logs=%s", logs)
	}
	if sipMaker.rejectCount != 0 {
		t.Fatalf("expected ring wait, not immediate reject, got %d", sipMaker.rejectCount)
	}
}

func TestNotifyIncomingCall_AgentDeviceOnlineStillSendsStoredFCM(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-device-online-fcm")
	incomingSess.SetSIPAuthContext("trunk", "", 11, "sip.example.com", "1001", "secret", 5060)

	token := "fcm-device-token"
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			11: {
				ID:       11,
				Name:     "sipclient-agent-device-1001@sip.example.com:5060",
				FcmToken: &token,
			},
		},
		getTrunkByDBCompleted: make(chan struct{}, 4),
	}
	srv := NewServer(
		config.APIConfig{IncomingRingTimeoutSeconds: 30},
		config.TURNConfig{},
		config.GatewayConfig{},
		config.TranslatorConfig{},
		mgr,
		&incomingTestSIPCallMaker{},
		nil,
		trunkMgr,
		nil,
	)
	srv.SetPushService(push.NewService(nil, nil))
	device := &WSClient{
		sessionID:       "device-live",
		send:            make(chan []byte, 8),
		trunkResolved:   true,
		resolvedTrunkID: 11,
		agentDeviceOnly: true,
		availability:    clientAvailabilityIdle,
	}
	srv.wsConnections[device] = struct{}{}

	logs := captureStandardLogs(t, func() {
		srv.NotifyIncomingCall(incomingSess.ID, "sip:2002@example.com", "sip:1001@example.com", 11)
		waitForDBLookups(t, trunkMgr, 1)
		time.Sleep(100 * time.Millisecond)
	})
	msgs := readWSMessages(t, device.send)
	if len(msgs) != 1 || msgs[0].Type != "incoming" {
		t.Fatalf("expected websocket incoming while connected, got %+v", msgs)
	}
	if !strings.Contains(logs, "Dispatch incoming call stored FCM") && !strings.Contains(logs, "Stored FCM skipped") {
		t.Fatalf("expected stored FCM while the device websocket is connected, logs=%s", logs)
	}
}

func TestNotifyIncomingCall_AgentOnlyOnlineDoesNotSendFCM(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-agent-online")
	incomingSess.SetSIPAuthContext("trunk", "", 12, "sip.example.com", "1001", "secret", 5060)

	token := "fcm-should-not-send"
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			12: {
				ID:       12,
				Name:     "sipclient-agent-1001@sip.example.com:5060",
				FcmToken: &token,
			},
		},
		getTrunkByDBCompleted: make(chan struct{}, 2),
	}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, &incomingTestSIPCallMaker{}, nil, trunkMgr, nil)
	srv.SetPushService(push.NewService(nil, nil))
	agent := &WSClient{
		sessionID:       "agent-live",
		send:            make(chan []byte, 8),
		trunkResolved:   true,
		resolvedTrunkID: 12,
		agentOnly:       true,
		availability:    clientAvailabilityIdle,
	}
	srv.wsConnections[agent] = struct{}{}

	logs := captureStandardLogs(t, func() {
		srv.NotifyIncomingCall(incomingSess.ID, "1001", "1002", 12)
		time.Sleep(50 * time.Millisecond)
	})
	if strings.Contains(logs, "Dispatch incoming call stored FCM") || strings.Contains(logs, "Stored FCM skipped") {
		t.Fatalf("desktop agent must not push while connected, logs=%s", logs)
	}
}

func TestNotifyIncomingCall_AgentOnlyOfflineHasNoFCM(t *testing.T) {
	mgr := newTestSessionManager()
	incomingSess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatalf("failed to create incoming session: %v", err)
	}
	incomingSess.SetState(session.StateIncoming)
	incomingSess.SetCallInfo("inbound", "1001", "1002", "sip-call-agent-offline")
	incomingSess.SetSIPAuthContext("trunk", "", 12, "sip.example.com", "1001", "secret", 5060)

	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			12: {ID: 12, Name: "sipclient-agent-1001@sip.example.com:5060"},
		},
		getTrunkByDBCompleted: make(chan struct{}, 2),
	}
	sipMaker := &incomingTestSIPCallMaker{}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, mgr, sipMaker, nil, trunkMgr, nil)
	srv.SetPushService(push.NewService(nil, nil))

	srv.NotifyIncomingCall(incomingSess.ID, "1001", "1002", 12)
	if sipMaker.rejectCount != 1 || sipMaker.lastReject != "offline" {
		t.Fatalf("expected offline reject for agent-only, count=%d reason=%q", sipMaker.rejectCount, sipMaker.lastReject)
	}
}

func TestNotifyIncomingCall_IdentityGroupFansOutToAgentAndDevice(t *testing.T) {
	trunkMgr := &incomingNotifyTestTrunkManager{
		trunkByID: map[int64]*sip.Trunk{
			10: {ID: 10, Name: "sipclient-agent-1001@sip.example.com:5060"},
			20: {ID: 20, Name: "sipclient-agent-device-1001@sip.example.com:5060"},
		},
		identityGroup: map[int64][]int64{10: {20}, 20: {10}},
	}
	srv := NewServer(config.APIConfig{}, config.TURNConfig{}, config.GatewayConfig{}, config.TranslatorConfig{}, nil, nil, nil, trunkMgr, nil)
	agent := &WSClient{
		sessionID:       "agent-live",
		send:            make(chan []byte, 8),
		trunkResolved:   true,
		resolvedTrunkID: 10,
		agentOnly:       true,
		availability:    clientAvailabilityIdle,
	}
	device := &WSClient{
		sessionID:       "device-live",
		send:            make(chan []byte, 8),
		trunkResolved:   true,
		resolvedTrunkID: 20,
		agentDeviceOnly: true,
		availability:    clientAvailabilityIdle,
	}
	srv.wsConnections[agent] = struct{}{}
	srv.wsConnections[device] = struct{}{}

	srv.NotifyIncomingCall("incoming-identity", "sip:2002@example.com", "sip:1001@example.com", 10)

	agentMsgs := readWSMessages(t, agent.send)
	deviceMsgs := readWSMessages(t, device.send)
	if len(agentMsgs) != 1 || agentMsgs[0].Type != "incoming" {
		t.Fatalf("expected agent incoming, got %+v", agentMsgs)
	}
	if len(deviceMsgs) != 1 || deviceMsgs[0].Type != "incoming" {
		t.Fatalf("expected device incoming, got %+v", deviceMsgs)
	}
}

func TestRejectAndCloseIncomingPersistsTransportFailure(t *testing.T) {
	mgr := newTestSessionManager()
	sess, err := mgr.CreateSession(config.TURNConfig{})
	if err != nil {
		t.Fatal(err)
	}
	sess.SetState(session.StateIncoming)
	sess.SetCallInfo("inbound", "1001", "1002", "lost-tx")
	if !sess.TryBeginIncomingTerminalAction("timeout") {
		t.Fatal("timeout claim failed")
	}
	sess.SetDecision("no_answer")
	store := &snapshotTestStore{}
	maker := &incomingTestSIPCallMaker{rejectErr: errors.New("transport closed")}
	srv := &Server{sessionMgr: mgr, sipMaker: maker, logStore: store}
	srv.rejectAndCloseIncoming(sess, "no_answer")
	if _, ok := mgr.GetSession(sess.ID); ok {
		t.Fatal("expired call still present")
	}
	if maker.rejectCount != 1 || store.upsertCount != 1 || store.last.EndedAt == nil || store.last.EndReason != "sip_reject_failed" || store.last.Meta["decision"] != "no_answer" {
		t.Fatalf("lost local decision after failed reject: calls=%d writes=%d record=%+v", maker.rejectCount, store.upsertCount, store.last)
	}
}
