package api

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/push"
	"webrtc-sip-gateway/internal/session"
	"webrtc-sip-gateway/internal/sip"
)

const (
	// Timeout for loading trunk notify_user_id from DB before dispatching push.
	incomingPushTrunkLookupTimeout = 5 * time.Second

	defaultIncomingRingTimeout = 30 * time.Second
)

const (
	clientAvailabilityIdle          = "idle"
	clientAvailabilityBusy          = "busy"
	clientAvailabilityUnavailable   = "unavailable"
	incomingOfflinePolicyPush480    = "push_then_480"
	incomingCancelAnsweredElsewhere = "answered_elsewhere"
)

const (
	devicePlatformAndroid = "android"
	devicePlatformIOS     = "ios"
)

type incomingPushRoute struct {
	SendFCM                 bool
	SendAPNS                bool
	UnknownPlatformFallback bool
	Reason                  string
}

func normalizeClientAvailability(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case clientAvailabilityBusy:
		return clientAvailabilityBusy
	case clientAvailabilityUnavailable:
		return clientAvailabilityUnavailable
	default:
		return clientAvailabilityIdle
	}
}

func normalizeClientCallState(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return string(session.StateNew)
	}
	return value
}

func isBusyCallState(value string) bool {
	switch normalizeClientCallState(value) {
	case string(session.StateConnecting), string(session.StateRinging), string(session.StateActive), string(session.StateIncoming), "calling", "incall":
		return true
	default:
		return false
	}
}

func isClientAvailableForIncoming(client *WSClient) bool {
	if client == nil {
		return false
	}
	// A multi-call client (agent, or a /ws phone that opted into call waiting)
	// is offered a new call while busy; only "unavailable" turns it away.
	if normalizeClientAvailability(client.availability) != clientAvailabilityIdle {
		return client.multiCall && normalizeClientAvailability(client.availability) != clientAvailabilityUnavailable
	}
	if client.multiCall {
		return true
	}
	return !isBusyCallState(client.callState)
}

func (s *Server) incomingRingTimeout() time.Duration {
	if s.config.IncomingRingTimeoutSeconds <= 0 {
		return defaultIncomingRingTimeout
	}
	return time.Duration(s.config.IncomingRingTimeoutSeconds) * time.Second
}

func (s *Server) rejectIncomingSession(sessionID, statusReason, source string) {
	if s.sessionMgr == nil {
		return
	}
	sess, ok := s.sessionMgr.GetSession(sessionID)
	if !ok || sess == nil {
		return
	}
	if sess.GetState() != session.StateIncoming && sess.GetState() != session.StateNew {
		return
	}
	if !sess.TryBeginTerminalAction(source) {
		log.Printf("📲 Incoming terminal action already claimed: sessionID=%s action=%s winner=%s", sessionID, source, sess.GetTerminalAction())
		return
	}

	statusCode := 486
	if statusReason == "no_answer" || statusReason == "unavailable" || statusReason == "offline" {
		statusCode = 480
	}
	s.logTerminalAction(sess, source, statusCode, statusReason, "gateway")
	s.rejectAndCloseIncoming(sess, statusReason)
}

// Only for terminal paths which always remove the pending call. The SIP
// layer normally saves the final snapshot. If the transport failed, save
// the local decision before deleting the session and keep the error visible.
func (s *Server) rejectAndCloseIncoming(sess *session.Session, reason string) {
	if s.sipMaker != nil {
		if err := s.sipMaker.RejectCall(sess, reason); err != nil {
			log.Printf("⚠️ Failed to reject incoming session %s reason=%s: %v", sess.ID, reason, err)
		}
	}
	if sess.GetState() != session.StateEnded {
		sess.UpdateState(session.StateEnded)
		s.logSessionSnapshot(context.Background(), sess, "sip_reject_failed")
		sess.ClearIncomingInvite()
	}
	s.sessionMgr.DeleteSession(sess.ID)
}

func (s *Server) incomingTargetTrunkIDs(trunkID int64) map[int64]struct{} {
	ids := map[int64]struct{}{}
	if trunkID > 0 {
		ids[trunkID] = struct{}{}
	}
	if s.trunkManager == nil || trunkID <= 0 {
		return ids
	}
	for _, id := range s.trunkManager.IdentityGroupTrunkIDs(trunkID) {
		if id > 0 {
			ids[id] = struct{}{}
		}
	}
	return ids
}

func (s *Server) isAgentPresenceTrunk(trunkID int64) bool {
	if s.trunkManager == nil || trunkID <= 0 {
		return false
	}
	raw, ok := s.trunkManager.GetTrunkByID(trunkID)
	if !ok {
		return false
	}
	trunk, ok := raw.(*sip.Trunk)
	if !ok || trunk == nil {
		return false
	}
	return sip.IsAgentTrunkName(trunk.Name) || sip.IsAgentDeviceTrunkName(trunk.Name)
}

func (s *Server) isAgentDeviceTrunk(trunkID int64) bool {
	if s.trunkManager == nil || trunkID <= 0 {
		return false
	}
	raw, ok := s.trunkManager.GetTrunkByID(trunkID)
	if !ok {
		return false
	}
	trunk, ok := raw.(*sip.Trunk)
	if !ok || trunk == nil {
		return false
	}
	return sip.IsAgentDeviceTrunkName(trunk.Name)
}

func trunkStoredFcmToken(trunk *sip.Trunk) string {
	if trunk == nil || trunk.FcmToken == nil {
		return ""
	}
	return strings.TrimSpace(*trunk.FcmToken)
}

type batchTrunkLoader interface {
	GetTrunksByIDsFromDB(ctx context.Context, trunkIDs []int64) ([]*sip.Trunk, error)
}

type ramBatchTrunkLoader interface {
	GetTrunksByIDsFromRAM(trunkIDs []int64) ([]*sip.Trunk, []int64)
}

func (s *Server) loadTrunksByIDSliceFromDB(ctx context.Context, ids []int64, logContext, sessionID string) []*sip.Trunk {
	if s.trunkManager == nil || len(ids) == 0 {
		return nil
	}
	if batchLoader, ok := s.trunkManager.(batchTrunkLoader); ok {
		trunks, err := batchLoader.GetTrunksByIDsFromDB(ctx, ids)
		if err != nil {
			if logContext != "" {
				log.Printf("🔔 [Push] Skip %s: failed to batch-load trunks from DB (sessionID=%s trunkIDs=%v err=%v)", logContext, sessionID, ids, err)
			}
			return nil
		}
		return trunks
	}

	trunks := make([]*sip.Trunk, 0, len(ids))
	for _, id := range ids {
		trunk, err := s.trunkManager.GetTrunkByIDFromDB(ctx, id)
		if err != nil {
			if logContext != "" {
				log.Printf("🔔 [Push] Skip %s: failed to load trunk from DB (sessionID=%s trunkID=%d err=%v)", logContext, sessionID, id, err)
			}
			continue
		}
		if trunk != nil {
			trunks = append(trunks, trunk)
		}
	}
	return trunks
}

func (s *Server) loadTrunksByIDsForPush(targetIDs map[int64]struct{}, logContext, sessionID string) []*sip.Trunk {
	if s.trunkManager == nil || len(targetIDs) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(targetIDs))
	for id := range targetIDs {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)

	var found []*sip.Trunk
	dbIDs := ids
	if s.gatewayConfig.SingleInstance {
		if ramLoader, ok := s.trunkManager.(ramBatchTrunkLoader); ok {
			found, dbIDs = ramLoader.GetTrunksByIDsFromRAM(ids)
			if len(dbIDs) == 0 {
				return found
			}
		}
	}

	lookupCtx, cancel := context.WithTimeout(context.Background(), incomingPushTrunkLookupTimeout)
	defer cancel()
	fromDB := s.loadTrunksByIDSliceFromDB(lookupCtx, dbIDs, logContext, sessionID)
	if len(found) == 0 {
		return fromDB
	}
	if len(fromDB) == 0 {
		return found
	}
	combined := make([]*sip.Trunk, 0, len(found)+len(fromDB))
	combined = append(combined, found...)
	combined = append(combined, fromDB...)
	return combined
}

func (s *Server) trunkHasIncomingPushTargetRecord(trunk *sip.Trunk) bool {
	if trunk == nil || s.pushService == nil {
		return false
	}
	if trunkStoredFcmToken(trunk) != "" {
		return true
	}
	route := selectIncomingPushRoute(trunk, s.pushService.CanSendAPNS(), s.config.TrunkPNAppID)
	return route.SendFCM || route.SendAPNS
}

func (s *Server) findIncomingPushTargetTrunks(trunkID int64) ([]*sip.Trunk, bool) {
	if s.config.IncomingOfflinePolicy != "" && s.config.IncomingOfflinePolicy != incomingOfflinePolicyPush480 {
		return nil, false
	}
	if s.pushService == nil || s.trunkManager == nil || trunkID <= 0 {
		return nil, false
	}
	trunks := s.loadTrunksByIDsForPush(s.incomingTargetTrunkIDs(trunkID), "", "")
	for _, trunk := range trunks {
		if s.trunkHasIncomingPushTargetRecord(trunk) {
			return trunks, true
		}
	}
	return nil, false
}

func (s *Server) hasIncomingPushTarget(trunkID int64) bool {
	_, ok := s.findIncomingPushTargetTrunks(trunkID)
	return ok
}

func trunkHasFCMPushTarget(trunk *sip.Trunk) bool {
	return trunk != nil && trunk.NotifyUserID != nil && strings.TrimSpace(*trunk.NotifyUserID) != ""
}

func trunkHasApplePushKitTarget(trunk *sip.Trunk, expectedAppID string) bool {
	if trunk == nil || trunk.PNAppID == nil || trunk.PNType == nil || trunk.PNToken == nil {
		return false
	}
	return strings.TrimSpace(*trunk.PNAppID) == normalizeTrunkPNAppID(expectedAppID) &&
		strings.EqualFold(strings.TrimSpace(*trunk.PNType), trunkPNType) &&
		strings.TrimSpace(*trunk.PNToken) != ""
}

func normalizeDevicePlatform(platform string) (string, bool) {
	value := strings.ToLower(strings.TrimSpace(platform))
	if value == "" || value == devicePlatformAndroid || value == devicePlatformIOS {
		return value, true
	}
	return "", false
}

func selectIncomingPushRoute(trunk *sip.Trunk, canSendAPNS bool, expectedAppID string) incomingPushRoute {
	hasFCM := trunkHasFCMPushTarget(trunk)
	hasAPNS := canSendAPNS && trunkHasApplePushKitTarget(trunk, expectedAppID)
	if trunk == nil || (!hasFCM && !hasAPNS) {
		return incomingPushRoute{Reason: "missing_push_target"}
	}

	platform := ""
	if trunk.LastOnlinePlatform != nil {
		platform, _ = normalizeDevicePlatform(*trunk.LastOnlinePlatform)
	}

	switch platform {
	case devicePlatformAndroid:
		if hasFCM {
			return incomingPushRoute{SendFCM: true, Reason: "android_fcm"}
		}
		return incomingPushRoute{Reason: "android_missing_fcm_target"}
	case devicePlatformIOS:
		if hasAPNS {
			return incomingPushRoute{SendAPNS: true, Reason: "ios_apns"}
		}
		return incomingPushRoute{Reason: "ios_missing_apns_target"}
	default:
		return incomingPushRoute{
			SendFCM:                 hasFCM,
			SendAPNS:                hasAPNS,
			UnknownPlatformFallback: true,
			Reason:                  "unknown_platform_fallback",
		}
	}
}

func (s *Server) incomingSessionHasVideo(sessionID string) bool {
	if s.sessionMgr == nil {
		return false
	}
	sess, ok := s.sessionMgr.GetSession(sessionID)
	if !ok || sess == nil {
		return false
	}
	_, _, inviteBody, _, _ := sess.GetIncomingInvite()
	return hasActiveVideoMedia(string(inviteBody))
}

// incomingPushRecord is what call_ended needs about a call that was pushed to a phone.
type incomingPushRecord struct {
	from      string
	to        string
	trunkID   int64
	startedAt time.Time
}

// dispatchCallEndedPush tells the phones pushed about sessionID that it stopped ringing, so they
// stop ringing without a WebSocket and can record a missed call. winner is the client that answered,
// if any. Only calls that got an incoming push get one, and at most once.
func (s *Server) dispatchCallEndedPush(sessionID, reason string, winner *WSClient) {
	if s.pushService == nil || s.trunkManager == nil {
		return
	}
	value, ok := s.incomingPushes.LoadAndDelete(sessionID)
	if !ok {
		return
	}
	record := value.(incomingPushRecord)
	var winnerTrunkID int64
	if winner != nil {
		s.mu.RLock()
		winnerTrunkID = winner.resolvedTrunkID
		s.mu.RUnlock()
	}
	ended := push.CallEnded{SessionID: sessionID, From: record.from, To: record.to, Reason: reason, StartedAt: record.startedAt}
	targetIDs := s.incomingTargetTrunkIDs(record.trunkID)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("🔔 [Push] call_ended push panic recovered: sessionID=%s panic=%v", sessionID, r)
			}
		}()
		trunks := s.loadTrunksByIDsForPush(targetIDs, "call_ended push", sessionID)
		for _, trunk := range trunks {
			if trunk == nil {
				continue
			}
			id := trunk.ID
			if token := trunkStoredFcmToken(trunk); token != "" {
				// A stored token is one device, and that device answered.
				if id != winnerTrunkID {
					s.pushService.NotifyCallEndedFCMToken(token, ended)
				}
				continue
			}
			if selectIncomingPushRoute(trunk, s.pushService.CanSendAPNS(), s.config.TrunkPNAppID).SendFCM {
				s.pushService.NotifyCallEnded(*trunk.NotifyUserID, ended)
			}
		}
	}()
}

func (s *Server) dispatchIncomingPush(sessionID, from, to string, trunkID int64, hasVideo bool, preloadedTrunks ...*sip.Trunk) {
	if s.pushService == nil || s.trunkManager == nil {
		return
	}
	s.incomingPushes.Store(sessionID, incomingPushRecord{from: from, to: to, trunkID: trunkID, startedAt: time.Now()})
	var targetIDs map[int64]struct{}
	if len(preloadedTrunks) == 0 {
		targetIDs = s.incomingTargetTrunkIDs(trunkID)
	}
	trunksSnapshot := preloadedTrunks
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("🔔 [Push] Incoming call push panic recovered: sessionID=%s trunkID=%d panic=%v", sessionID, trunkID, r)
			}
		}()

		trunks := trunksSnapshot
		if len(trunks) == 0 {
			trunks = s.loadTrunksByIDsForPush(targetIDs, "incoming call push", sessionID)
		}

		dispatched := false
		for _, trunk := range trunks {
			if trunk == nil {
				continue
			}
			id := trunk.ID
			if token := trunkStoredFcmToken(trunk); token != "" {
				log.Printf("🔔 [Push] Dispatch incoming call stored FCM: sessionID=%s trunkID=%d", sessionID, id)
				s.pushService.NotifyIncomingCallFCMToken(token, sessionID, from, to, hasVideo)
				dispatched = true
				continue
			}
			route := selectIncomingPushRoute(trunk, s.pushService.CanSendAPNS(), s.config.TrunkPNAppID)
			if route.UnknownPlatformFallback {
				log.Printf("🔔 [Push] Incoming push using unknown platform fallback: sessionID=%s trunkID=%d", sessionID, id)
			}
			if route.SendAPNS {
				s.pushService.NotifyIncomingCallAPNS(*trunk.PNToken, sessionID, from, to, hasVideo)
				dispatched = true
			}
			if route.SendFCM {
				log.Printf("🔔 [Push] Dispatch incoming call FCM fallback: userID=%s sessionID=%s trunkID=%d", *trunk.NotifyUserID, sessionID, id)
				s.pushService.NotifyIncomingCall(*trunk.NotifyUserID, sessionID, from, to, hasVideo)
				dispatched = true
			}
			if !route.SendAPNS && !route.SendFCM {
				log.Printf("🔔 [Push] Skip incoming call push: route=%s sessionID=%s trunkID=%d", route.Reason, sessionID, id)
			}
		}
		if !dispatched {
			log.Printf("🔔 [Push] Skip incoming call push: no stored FCM or TTRS target sessionID=%s trunkID=%d", sessionID, trunkID)
		}
	}()
}

func (s *Server) startIncomingRingTimeout(sessionID string, trunkID int64) {
	timeout := s.incomingRingTimeout()
	go func() {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		<-timer.C
		// Every pushed call gets this timer, so answered and declined calls do not stay in the map.
		defer s.incomingPushes.Delete(sessionID)

		if s.sessionMgr == nil {
			return
		}
		sess, ok := s.sessionMgr.GetSession(sessionID)
		if !ok || sess == nil || sess.GetState() != session.StateIncoming {
			return
		}
		if !sess.TryBeginIncomingTerminalAction("timeout") {
			return
		}
		log.Printf("⏱️ Incoming call timed out: sessionID=%s trunkID=%d timeout=%s", sessionID, trunkID, timeout)
		s.logTerminalAction(sess, "timeout", 480, "no_answer", "gateway")
		if trunkID > 0 {
			s.NotifyIncomingCancel(sessionID, trunkID, "no_answer")
		}
		s.rejectAndCloseIncoming(sess, "no_answer")
	}()
}

// NotifyIncomingCall notifies eligible WebSocket clients about an incoming call for a specific trunk.
func (s *Server) NotifyIncomingCall(sessionID, from, to string, trunkID int64) {
	if trunkID <= 0 {
		log.Printf("📲 Skipping incoming call notification for session %s: missing trunkID", sessionID)
		return
	}
	hasVideo := s.incomingSessionHasVideo(sessionID)
	if hasVideo && s.sessionMgr != nil {
		if incoming, ok := s.sessionMgr.GetSession(sessionID); ok {
			if peer := s.findBridgedPublicSession(incoming); peer != nil {
				peer.NoteBridgeOffer(incoming)
			}
		}
	}
	hasVideoValue := strconv.FormatBool(hasVideo)
	targetIDs := s.incomingTargetTrunkIDs(trunkID)

	s.mu.RLock()
	totalConnections := len(s.wsConnections)
	matchingClients := 0
	busyClients := 0
	unavailableClients := 0
	idleClients := make([]*WSClient, 0)
	recipientSessionIDs := make([]string, 0)

	for client := range s.wsConnections {
		if client == nil || !client.trunkResolved {
			continue
		}
		if _, ok := targetIDs[client.resolvedTrunkID]; !ok {
			continue
		}
		matchingClients++
		if isClientAvailableForIncoming(client) {
			idleClients = append(idleClients, client)
			continue
		}
		if normalizeClientAvailability(client.availability) == clientAvailabilityUnavailable {
			unavailableClients++
		} else {
			busyClients++
		}
	}
	s.mu.RUnlock()

	if len(idleClients) > 0 {
		for _, client := range idleClients {
			s.markPendingIncoming(client, sessionID)
			recipientSessionIDs = append(recipientSessionIDs, client.sessionID)
			s.sendWSMessage(client, WSMessage{
				Type:      "incoming",
				SessionID: sessionID,
				From:      from,
				To:        to,
				HasVideo:  hasVideoValue,
			})
			log.Printf("📲 Sent incoming call notification to resolved client (sessionID=%s trunkID=%d)", sessionID, client.resolvedTrunkID)
		}
		// A connected phone still needs FCM to bring the app forward and answer.
		// Desktop /ws-agent stays websocket-only while that client is live.
		if s.isAgentDeviceTrunk(trunkID) || !s.isAgentPresenceTrunk(trunkID) {
			if pushTrunks, ok := s.findIncomingPushTargetTrunks(trunkID); ok {
				s.dispatchIncomingPush(sessionID, from, to, trunkID, hasVideo, pushTrunks...)
			}
		}
		s.startIncomingRingTimeout(sessionID, trunkID)
		log.Printf("📲 Incoming fanout summary: sessionID=%s trunkID=%d recipients=%d recipientSessionIDs=%v filtered=%d total=%d", sessionID, trunkID, len(idleClients), recipientSessionIDs, totalConnections-len(idleClients), totalConnections)
		return
	}

	if matchingClients > 0 {
		reason := "busy"
		if busyClients == 0 && unavailableClients > 0 {
			reason = "unavailable"
		}
		log.Printf("📲 Incoming admission rejected: sessionID=%s trunkID=%d reason=%s matching=%d busy=%d unavailable=%d", sessionID, trunkID, reason, matchingClients, busyClients, unavailableClients)
		s.rejectIncomingSession(sessionID, reason, reason)
		return
	}

	if totalConnections == 0 {
		log.Printf("⚠️ No WebSocket clients connected for incoming call notification")
	}

	if pushTrunks, ok := s.findIncomingPushTargetTrunks(trunkID); ok {
		s.dispatchIncomingPush(sessionID, from, to, trunkID, hasVideo, pushTrunks...)
		s.startIncomingRingTimeout(sessionID, trunkID)
		return
	}

	log.Printf("📲 Incoming admission rejected: sessionID=%s trunkID=%d reason=offline_no_push", sessionID, trunkID)
	s.rejectIncomingSession(sessionID, "offline", "offline")
}

// NotifyIncomingCancel notifies connected WebSocket clients that an incoming call was cancelled by caller.
func (s *Server) NotifyIncomingCancel(sessionID string, trunkID int64, reason string) {
	s.fanoutIncomingCancel(sessionID, trunkID, reason, nil)
	s.dispatchCallEndedPush(sessionID, reason, nil)
}

func (s *Server) notifyIncomingAnsweredElsewhere(sessionID string, trunkID int64, winner *WSClient) {
	s.fanoutIncomingCancel(sessionID, trunkID, incomingCancelAnsweredElsewhere, winner)
	s.dispatchCallEndedPush(sessionID, incomingCancelAnsweredElsewhere, winner)
}

func (s *Server) sendIncomingAnsweredElsewhere(client *WSClient, sessionID string) {
	s.sendWSMessage(client, WSMessage{
		Type:      "cancel",
		SessionID: sessionID,
		Reason:    incomingCancelAnsweredElsewhere,
	})
}

func wsClientClaimID(client *WSClient) string {
	if client == nil {
		return ""
	}
	return fmt.Sprintf("%p", client)
}

func (s *Server) incomingClaimedByOther(sess *session.Session, client *WSClient) bool {
	if sess == nil || client == nil {
		return false
	}
	owner := sess.IncomingClaimOwner()
	return owner != "" && owner != wsClientClaimID(client)
}

func (s *Server) fanoutIncomingCancel(sessionID string, trunkID int64, reason string, skip *WSClient) {
	s.mu.RLock()

	if trunkID <= 0 {
		s.mu.RUnlock()
		s.clearPendingIncoming(sessionID)
		log.Printf("📲 Skipping incoming cancel notification for session %s: missing trunkID", sessionID)
		return
	}

	totalConnections := len(s.wsConnections)
	recipients := 0
	recipientSessionIDs := make([]string, 0)
	targetIDs := s.incomingTargetTrunkIDs(trunkID)

	for client := range s.wsConnections {
		if client == nil || client == skip || !client.trunkResolved {
			continue
		}
		if _, ok := targetIDs[client.resolvedTrunkID]; !ok {
			continue
		}
		recipients++
		recipientSessionIDs = append(recipientSessionIDs, client.sessionID)
		s.sendWSMessage(client, WSMessage{
			Type:      "cancel",
			SessionID: sessionID,
			Reason:    reason,
		})
		log.Printf("📲 Sent incoming cancel notification to resolved client (sessionID=%s trunkID=%d reason=%s)", sessionID, client.resolvedTrunkID, reason)
	}
	s.mu.RUnlock()
	s.clearPendingIncoming(sessionID)

	if totalConnections == 0 {
		log.Printf("⚠️ No WebSocket clients connected for incoming cancel notification")
	} else {
		log.Printf("📲 Incoming cancel fanout summary: sessionID=%s trunkID=%d reason=%s recipients=%d recipientSessionIDs=%v filtered=%d total=%d", sessionID, trunkID, reason, recipients, recipientSessionIDs, totalConnections-recipients, totalConnections)
	}
}

// handleWSAccept handles WebSocket accept messages for incoming calls
func (s *Server) handleWSAccept(client *WSClient, msg WSMessage) {
	if msg.SessionID == "" {
		s.sendWSError(client, "", "Session ID required")
		return
	}

	log.Printf("📞 [Accept] Incoming sessionID: %s, Client sessionID: %s", msg.SessionID, client.sessionID)

	// Get the incoming call session (this has the SIP transaction but no WebRTC)
	incomingSess, ok := s.sessionMgr.GetSession(msg.SessionID)
	if !ok {
		// Another client already accepted and the presented incoming session
		// was consumed. Stop the loser's ringing UI instead of leaving it up.
		s.sendIncomingAnsweredElsewhere(client, msg.SessionID)
		return
	}
	if s.incomingClaimedByOther(incomingSess, client) {
		s.sendIncomingAnsweredElsewhere(client, msg.SessionID)
		return
	}
	if incomingSess.GetState() != session.StateIncoming {
		s.sendWSMessage(client, WSMessage{Type: "state", SessionID: msg.SessionID, State: string(incomingSess.GetState())})
		return
	}

	// Find the client's existing WebRTC session (this has WebRTC but no SIP)
	var webrtcSess *session.Session
	webrtcSessionFound := false
	webrtcPeerConnectionReady := false
	if client.sessionID == msg.SessionID {
		if sess, ok := s.sessionMgr.GetSession(client.sessionID); ok {
			webrtcSessionFound = true
			if sess.HasPeerConnection() {
				webrtcSess = sess
				webrtcPeerConnectionReady = true
				log.Printf("📞 Incoming session already owns client's WebRTC session: %s", webrtcSess.ID)
			}
		}
	} else if client.sessionID != "" {
		if sess, ok := s.sessionMgr.GetSession(client.sessionID); ok {
			webrtcSessionFound = true
			if sess.HasPeerConnection() {
				webrtcSess = sess
				webrtcPeerConnectionReady = true
				log.Printf("📞 Found client's WebRTC session: %s", webrtcSess.ID)
			} else {
				log.Printf("⚠️ Client session %s has no PeerConnection", client.sessionID)
			}
		} else {
			log.Printf("⚠️ Client session %s not found in sessionMgr", client.sessionID)
		}
	} else {
		log.Printf("⚠️ No valid client.sessionID (empty=%v, same=%v)", client.sessionID == "", client.sessionID == msg.SessionID)
	}

	log.Printf("📈 [Accept] decision incomingSessionID=%s clientSessionID=%s webrtcSessionFound=%v webrtcPeerConnectionReady=%v willTransferSIP=%v",
		msg.SessionID, client.sessionID, webrtcSessionFound, webrtcPeerConnectionReady, webrtcSess != nil)

	if webrtcSess == nil {
		log.Printf("⚠️ [Accept] Rejecting accept without ready WebRTC session: incomingSessionID=%s clientSessionID=%s", msg.SessionID, client.sessionID)
		s.logEvent(&logstore.Event{
			Timestamp: time.Now(),
			SessionID: incomingSess.ID,
			Category:  "ws",
			Name:      "ws_accept_without_webrtc_session",
			Data: map[string]interface{}{
				"incomingSessionId":         msg.SessionID,
				"clientSessionId":           client.sessionID,
				"webrtcSessionFound":        webrtcSessionFound,
				"webrtcPeerConnectionReady": webrtcPeerConnectionReady,
				"result":                    "rejected",
			},
		})
		s.sendWSError(client, msg.SessionID, "WebRTC session required before accepting incoming call")
		return
	}

	if !incomingSess.TryBeginIncomingTerminalAction("accept") {
		if s.incomingClaimedByOther(incomingSess, client) {
			s.sendIncomingAnsweredElsewhere(client, msg.SessionID)
			return
		}
		s.sendWSMessage(client, WSMessage{Type: "state", SessionID: msg.SessionID, State: string(incomingSess.GetState())})
		return
	}

	// First-accept-wins: claim the incoming call. The same client may already
	// own the claim from an in-place offer used to prepare WebRTC.
	clientID := wsClientClaimID(client)
	if !incomingSess.TryClaimIncoming(clientID) {
		log.Printf("⚠️ [Accept] Session %s already claimed by another client", msg.SessionID)
		incomingSess.ClearTerminalAction()
		s.logEvent(&logstore.Event{
			Timestamp: time.Now(),
			SessionID: incomingSess.ID,
			Category:  "ws",
			Name:      "ws_incoming_action_result",
			Data: map[string]interface{}{
				"incomingAction": "sending_accept",
				"result":         "already_claimed",
				"sessionId":      msg.SessionID,
			},
		})
		s.sendIncomingAnsweredElsewhere(client, msg.SessionID)
		return
	}

	log.Printf("✅ [Accept] Session %s claimed by client %s", msg.SessionID, clientID)

	ctx := context.Background()
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: incomingSess.ID,
		Category:  "ws",
		Name:      "ws_accept_request",
	})

	// If we have a WebRTC session, transfer SIP data to it
	log.Printf("📞 Transferring SIP data from session %s to WebRTC session %s", incomingSess.ID, webrtcSess.ID)

	// Transfer SIP transaction and request to WebRTC session (thread-safe)
	webrtcSess.VideoStage("accept")
	webrtcSess.CopyIncomingInviteFrom(incomingSess)
	_, from, to, sipCallID := incomingSess.GetCallInfo()
	webrtcSess.SetCallInfo("inbound", from, to, sipCallID)
	authMode, accountKey, trunkID, sipDomain, sipUsername, sipPassword, sipPort := incomingSess.GetSIPAuthContext()
	webrtcSess.SetSIPAuthContext(authMode, accountKey, trunkID, sipDomain, sipUsername, sipPassword, sipPort)

	// Determine which session to use for the call
	callSession := webrtcSess
	incomingSessionID := msg.SessionID // Remember for later deletion
	log.Printf("📈 [Accept] selected_call_session incomingSessionID=%s callSessionID=%s transferredSIP=true", incomingSessionID, callSession.ID)

	// Associate client with the call session
	if client.sessionID == "" || client.sessionID != callSession.ID || !s.clientOwnsSession(client, callSession.ID) {
		s.bindClientSession(client, callSession.ID)
		s.notifyWSClientChanged("updated", client)
	}

	if trunkID <= 0 {
		trunkID = client.resolvedTrunkID
	}
	// The SIP layer already handles non-fatal retransmission warnings.
	// A failed answer must never signal "active" or "answered_elsewhere".
	var acceptErr error
	if s.sipMaker == nil {
		acceptErr = fmt.Errorf("SIP service unavailable")
	} else {
		acceptErr = s.sipMaker.AcceptCall(callSession)
	}
	if acceptErr != nil {
		s.finishFailedIncomingAccept(client, incomingSess, callSession, trunkID, acceptErr)
		return
	}

	// At this point the winning desktop has applied the answer, bound
	// this exact engine and successfully accepted the SIP transaction.
	if incomingSess == callSession && client.answerIceV1 {
		if pending := callSession.TakeAnswerICE(client.clientID); pending != nil {
			go s.sendGatheredICE(client, callSession, pending.Candidates(), pending)
		}
	}
	s.upsertSessionDirectory(ctx, callSession.ID)
	if incomingSessionID != callSession.ID {
		s.sessionMgr.DeleteSession(incomingSessionID)
	}
	s.sendWSMessage(client, WSMessage{
		Type: "state", SessionID: callSession.ID, State: string(session.StateActive),
	})
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: callSession.ID,
		Category:  "ws",
		Name:      "ws_incoming_action_result",
		Data: map[string]interface{}{
			"incomingAction": "sending_accept",
			"result":         "accepted",
			"sessionId":      callSession.ID,
		},
	})
	callSession.ClearTerminalAction()
	s.notifyIncomingAnsweredElsewhere(incomingSessionID, trunkID, client)
	s.kickBridgedCallerUplinkOnAccept(callSession)
}

// finishFailedIncomingAccept owns cleanup once "accept" has won the
// terminal guard. The CANCEL callback cannot claim the same INVITE.
func (s *Server) finishFailedIncomingAccept(client *WSClient, incoming, call *session.Session, trunkID int64, err error) {
	reason, endReason := "failed", "sip_accept_failed"
	if sip.IsTransactionCanceled(err) {
		reason, endReason = "caller_cancelled", "sip_cancel_received"
	}
	log.Printf("[Accept] session=%s reason=%s: %v", call.ID, reason, err)
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: call.ID,
		Category:  "ws",
		Name:      "ws_incoming_action_result",
		Data: map[string]interface{}{
			"incomingAction": "sending_accept",
			"result":         "failed",
			"reason":         reason,
			"sessionId":      call.ID,
		},
	})
	end := func(sess *session.Session) {
		sess.SetDecision(reason)
		if reason == "failed" {
			sess.SetEndReason(reason)
		}
		sess.UpdateState(session.StateEnded)
		sess.ClearIncomingInvite()
		s.logSessionSnapshot(context.Background(), sess, endReason)
	}
	if incoming.ID != call.ID {
		end(incoming)
	}
	end(call)
	s.NotifyIncomingCancel(incoming.ID, trunkID, reason)
	s.sendWSMessage(client, WSMessage{Type: "state", SessionID: call.ID, State: string(session.StateEnded)})
	s.unbindClientSession(client, call.ID)
	// The transferred session owns the same account reference.
	s.releaseSessionAccount(call)
	if incoming.ID != call.ID {
		s.sessionMgr.DeleteSession(incoming.ID)
	}
	s.sessionMgr.DeleteSession(call.ID)
}

type periodicPLIRestarter interface {
	RestartPeriodicPLI(sess *session.Session)
}

// kickBridgedCallerUplinkOnAccept asks the queue-bridged public/mobile leg for a
// fresh IDR. Queue auto-200 already consumed the dest-ready PLI window, so a
// late agent answer otherwise joins mid-GOP until the caller moves the camera.
func (s *Server) kickBridgedCallerUplinkOnAccept(agentSess *session.Session) {
	if agentSess == nil {
		return
	}
	peer := s.findBridgedPublicSession(agentSess)
	if peer == nil || peer.ID == agentSess.ID || peer.GetState() == session.StateEnded {
		return
	}
	if !peer.MarkBridgedPeerAnswered() {
		return
	}
	peer.NoteBridgeAnswer(agentSess, time.Now())
	log.Printf("[%s] 📈 bridged_peer_answered kicking caller uplink keyframe session=%s", agentSess.ID, peer.ID)
	peer.KickUplinkKeyframeForSIPDecoder("bridged-peer-answered")
	if restarter, ok := s.sipMaker.(periodicPLIRestarter); ok {
		restarter.RestartPeriodicPLI(peer)
	}
}

func isBenignIncomingRejectError(err error) bool {
	if err == nil {
		return false
	}
	errMsg := strings.ToLower(err.Error())
	return strings.Contains(errMsg, "transaction terminated")
}

// handleWSReject handles WebSocket reject messages for incoming calls
func (s *Server) handleWSReject(client *WSClient, msg WSMessage) {
	if msg.SessionID == "" {
		s.sendWSError(client, "", "Session ID required")
		return
	}

	sess, ok := s.sessionMgr.GetSession(msg.SessionID)
	if !ok {
		s.sendWSError(client, msg.SessionID, "Session not found")
		return
	}
	if sess.GetState() != session.StateIncoming {
		s.sendWSMessage(client, WSMessage{Type: "state", SessionID: msg.SessionID, State: string(sess.GetState())})
		return
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "ws",
		Name:      "ws_reject_request",
		Data: map[string]interface{}{
			"incomingAction": "sending_reject",
			"reason":         msg.Reason,
			"reasonSource":   msg.ReasonSource,
		},
	})

	reason := msg.Reason
	if reason == "" {
		reason = "busy" // Default to busy
	}
	reasonSource := strings.TrimSpace(msg.ReasonSource)
	if reasonSource == "" {
		reasonSource = "client_unspecified"
	}
	log.Printf("📴 [Reject] Received incoming reject via WS (session=%s, reason=%s, source=%s)", msg.SessionID, reason, reasonSource)
	if !sess.TryBeginIncomingTerminalAction("reject") {
		log.Printf("📴 [Reject] Duplicate incoming reject ignored (session=%s winner=%s)", msg.SessionID, sess.GetTerminalAction())
		s.sendWSMessage(client, WSMessage{Type: "state", SessionID: msg.SessionID, State: string(session.StateEnded)})
		return
	}
	statusCode := 486
	if reason == "no_answer" || reason == "unavailable" || reason == "offline" {
		statusCode = 480
	}
	s.logTerminalAction(sess, "reject", statusCode, reason, "client:"+reasonSource)

	// Decrement public account refcount if applicable (before deleting session)
	s.releasePublicAccountRef(sess)

	// Reject the incoming call
	if s.sipMaker != nil {
		if err := s.sipMaker.RejectCall(sess, reason); err != nil {
			if isBenignIncomingRejectError(err) {
				log.Printf("⚠️ [Reject] Incoming reject reached terminated transaction, treating as ended (session=%s): %v", msg.SessionID, err)
				s.logEvent(&logstore.Event{
					Timestamp: time.Now(),
					SessionID: sess.ID,
					Category:  "ws",
					Name:      "ws_incoming_action_result",
					Data: map[string]interface{}{
						"incomingAction": "sending_reject",
						"reason":         reason,
						"reasonSource":   reasonSource,
						"result":         "already_terminated",
						"sessionId":      msg.SessionID,
					},
				})
			} else {
				s.logEvent(&logstore.Event{
					Timestamp: time.Now(),
					SessionID: sess.ID,
					Category:  "ws",
					Name:      "ws_incoming_action_result",
					Data: map[string]interface{}{
						"incomingAction": "sending_reject",
						"reason":         reason,
						"reasonSource":   reasonSource,
						"result":         "failed",
						"sessionId":      msg.SessionID,
						"error":          err.Error(),
					},
				})
				s.sendWSError(client, msg.SessionID, fmt.Sprintf("Failed to reject call: %v", err))
				return
			}
		} else {
			log.Printf("✅ [Reject] Incoming rejection completed (session=%s, reason=%s, source=%s)", msg.SessionID, reason, reasonSource)
			s.logEvent(&logstore.Event{
				Timestamp: time.Now(),
				SessionID: sess.ID,
				Category:  "ws",
				Name:      "ws_incoming_action_result",
				Data: map[string]interface{}{
					"incomingAction": "sending_reject",
					"reason":         reason,
					"reasonSource":   reasonSource,
					"result":         "rejected",
					"sessionId":      msg.SessionID,
				},
			})
		}
	}

	// Ensure terminal state is reflected for clients even if SIP transaction already ended.
	sess.UpdateState(session.StateEnded)

	// Delete session
	s.clearPendingIncoming(msg.SessionID)
	s.sessionMgr.DeleteSession(msg.SessionID)

	// Send state update
	response := WSMessage{
		Type:      "state",
		SessionID: msg.SessionID,
		State:     string(session.StateEnded),
	}
	s.sendWSMessage(client, response)
}

// notifyPendingIncomingForClient replays queued incoming calls to a specific client.
// This is used after trunk_resolve so UI can pick up incoming calls that arrived before resolve.
func (s *Server) notifyPendingIncomingForClient(client *WSClient, trunkID int64) {
	if s.sessionMgr == nil || client == nil {
		return
	}

	targetIDs := s.incomingTargetTrunkIDs(trunkID)
	for _, sess := range s.sessionMgr.ListSessions() {
		if sess == nil || sess.GetState() != session.StateIncoming {
			continue
		}
		authMode, _, sessTrunkID, _, _, _, _ := sess.GetSIPAuthContext()
		if authMode != "trunk" {
			continue
		}
		if _, ok := targetIDs[sessTrunkID]; !ok {
			continue
		}
		if !isClientAvailableForIncoming(client) {
			continue
		}
		_, from, to, _ := sess.GetCallInfo()
		_, _, inviteBody, _, _ := sess.GetIncomingInvite()
		hasVideoValue := strconv.FormatBool(hasActiveVideoMedia(string(inviteBody)))
		s.markPendingIncoming(client, sess.ID)
		s.sendWSMessage(client, WSMessage{
			Type:      "incoming",
			SessionID: sess.ID,
			From:      from,
			To:        to,
			HasVideo:  hasVideoValue,
		})
	}
}
