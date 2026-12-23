package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/push"
	"webrtc-sip-gateway/internal/session"
	"webrtc-sip-gateway/internal/sip"
)

// TrunkResponse represents a SIP trunk entry for REST responses
type TrunkResponse struct {
	RTPProfile         string   `json:"rtpProfile,omitempty"`
	ID                 int64    `json:"id"`
	PublicID           string   `json:"public_id"`
	PublicIDCompat     string   `json:"publicId"`
	Name               string   `json:"name"`
	Domain             string   `json:"domain"`
	Port               int      `json:"port"`
	Username           string   `json:"username"`
	Transport          string   `json:"transport"`
	Enabled            bool     `json:"enabled"`
	IsDefault          bool     `json:"isDefault"`
	ActiveCallCount    int      `json:"activeCallCount"`
	ActiveDestinations []string `json:"activeDestinations,omitempty"`
	LeaseOwner         string   `json:"leaseOwner,omitempty"`
	LeaseUntil         string   `json:"leaseUntil,omitempty"`
	LastRegisteredAt   string   `json:"lastRegisteredAt,omitempty"`
	LastUnregisteredAt string   `json:"lastUnregisteredAt,omitempty"`
	IsRegistered       bool     `json:"isRegistered"`
	LastError          string   `json:"lastError,omitempty"`
	SipAutoRegister    bool     `json:"sipAutoRegister"`
	InUseBy            *string  `json:"inUseBy,omitempty"`
	LastOnlinePlatform string   `json:"lastOnlinePlatform,omitempty"`
	LastOnlineAt       string   `json:"lastOnlineAt,omitempty"`
	PNAppID            string   `json:"pnAppId,omitempty"`
	PNType             string   `json:"pnType,omitempty"`
	PNTokenMasked      string   `json:"pnTokenMasked,omitempty"`
	PNUpdatedAt        string   `json:"pnUpdatedAt,omitempty"`
	PushContactReady   bool     `json:"pushContactReady"`
	FcmTokenReady      bool     `json:"fcmTokenReady"`
	FcmTokenMasked     string   `json:"fcmTokenMasked,omitempty"`
	FcmUpdatedAt       string   `json:"fcmUpdatedAt,omitempty"`
	NotifyUserBound    bool     `json:"notifyUserBound"`
	CreatedAt          string   `json:"createdAt"`
	UpdatedAt          string   `json:"updatedAt"`
}

type UpdateTrunkRequest struct {
	Name      *string `json:"name"`
	Domain    *string `json:"domain"`
	Port      *int    `json:"port"`
	Username  *string `json:"username"`
	Password  *string `json:"password"`
	Transport *string `json:"transport"`
	Enabled   *bool   `json:"enabled"`
	IsDefault *bool   `json:"isDefault"`
	UpdatedBy *string `json:"updatedBy"`
}

// CreateTrunkRequest represents a request to create a new trunk
type CreateTrunkRequest struct {
	Name      string `json:"name"`
	Domain    string `json:"domain"`
	Port      int    `json:"port"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	Transport string `json:"transport"`
	Enabled   *bool  `json:"enabled"`
	IsDefault *bool  `json:"isDefault"`
}

// TrunkListResponse represents a paginated list of trunks
type TrunkListResponse struct {
	Items    []TrunkResponse `json:"items"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"pageSize"`
}

// handleCreateTrunk creates a new SIP trunk
func (s *Server) handleCreateTrunk(w http.ResponseWriter, r *http.Request) {
	if s.trunkManager == nil {
		s.respondError(w, http.StatusServiceUnavailable, "Trunk manager not available")
		return
	}

	var req CreateTrunkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.respondError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		s.respondError(w, http.StatusBadRequest, "name is required")
		return
	}
	domain := strings.TrimSpace(req.Domain)
	if domain == "" {
		s.respondError(w, http.StatusBadRequest, "domain is required")
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		s.respondError(w, http.StatusBadRequest, "username is required")
		return
	}
	password := strings.TrimSpace(req.Password)
	if password == "" {
		s.respondError(w, http.StatusBadRequest, "password is required")
		return
	}
	if req.Port < 1 || req.Port > 65535 {
		req.Port = 5060
	}
	transport := strings.ToLower(strings.TrimSpace(req.Transport))
	if transport != "tcp" && transport != "udp" {
		transport = "tcp"
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	isDefault := false
	if req.IsDefault != nil {
		isDefault = *req.IsDefault
	}

	payload := sip.CreateTrunkPayload{
		Name:      name,
		Domain:    domain,
		Port:      req.Port,
		Username:  username,
		Password:  password,
		Transport: transport,
		Enabled:   enabled,
		IsDefault: isDefault,
	}

	trunk, err := s.trunkManager.CreateTrunk(r.Context(), payload)
	if err != nil {
		switch {
		case errors.Is(err, sip.ErrTrunkValidation):
			s.respondError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, sip.ErrTrunkConflict):
			s.respondError(w, http.StatusConflict, err.Error())
		default:
			s.respondError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to create trunk: %v", err))
		}
		return
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		Category:  "rest",
		Name:      "rest_trunk_created",
		Data: map[string]interface{}{
			"trunkId":  trunk.ID,
			"name":     trunk.Name,
			"domain":   trunk.Domain,
			"username": trunk.Username,
		},
	})
	createdID := trunk.ID
	s.notifyTrunkListChanged("created", &createdID)

	s.respondJSON(w, http.StatusCreated, s.mediaTrunk(trunk, 0, nil))
}

// handleListTrunks returns trunks with pagination, search, and time filtering
func (s *Server) handleListTrunks(w http.ResponseWriter, r *http.Request) {
	if s.trunkManager == nil {
		s.respondError(w, http.StatusServiceUnavailable, "Trunk manager not available")
		return
	}

	q := r.URL.Query()

	// Parse pagination
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("pageSize"))

	// Parse filters
	trunkID, _ := strconv.ParseInt(q.Get("trunkId"), 10, 64)
	trunkPublicID := q.Get("trunkPublicId")
	if trunkPublicID != "" {
		normalized, ok := sip.NormalizeTrunkPublicID(trunkPublicID)
		if !ok {
			s.respondError(w, http.StatusBadRequest, "Invalid trunk public ID")
			return
		}
		trunkPublicID = normalized
	}
	search := q.Get("search")

	var createdAfter, createdBefore *time.Time
	if v := q.Get("createdAfter"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			createdAfter = &t
		}
	}
	if v := q.Get("createdBefore"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			createdBefore = &t
		}
	}

	// Parse sort parameters
	sortBy := q.Get("sortBy")
	sortDir := q.Get("sortDir")

	params := sip.TrunkListParams{
		Page:          page,
		PageSize:      pageSize,
		TrunkID:       trunkID,
		TrunkPublicID: trunkPublicID,
		Search:        search,
		CreatedAfter:  createdAfter,
		CreatedBefore: createdBefore,
		SortBy:        sortBy,
		SortDir:       sortDir,
	}

	result, err := s.trunkManager.ListTrunks(r.Context(), params)
	if err != nil {
		s.respondError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to list trunks: %v", err))
		return
	}

	// Build active-call count per trunk from in-memory sessions
	callInfoByTrunk := s.collectActiveCallsByTrunk()

	items := make([]TrunkResponse, 0, len(result.Items))
	for _, trunk := range result.Items {
		active := callInfoByTrunk[trunk.ID]
		items = append(items, s.mediaTrunk(trunk, active.Count, active.Destinations))
	}

	s.respondJSON(w, http.StatusOK, TrunkListResponse{
		Items:    items,
		Total:    result.Total,
		Page:     result.Page,
		PageSize: result.PageSize,
	})
}

// handleGetTrunk returns a single trunk by ID with active call count
func (s *Server) handleGetTrunk(w http.ResponseWriter, r *http.Request) {
	if s.trunkManager == nil {
		s.respondError(w, http.StatusServiceUnavailable, "Trunk manager not available")
		return
	}

	vars := mux.Vars(r)
	idStr := vars["id"]
	trunkID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || trunkID <= 0 {
		s.respondError(w, http.StatusBadRequest, "Invalid trunk ID")
		return
	}

	trunk, err := s.trunkManager.GetTrunkByIDFromDB(r.Context(), trunkID)
	if err != nil {
		s.respondError(w, http.StatusNotFound, fmt.Sprintf("Trunk not found: %v", err))
		return
	}

	callInfoByTrunk := s.collectActiveCallsByTrunk()
	active := callInfoByTrunk[trunk.ID]
	s.respondJSON(w, http.StatusOK, s.mediaTrunk(trunk, active.Count, active.Destinations))
}

// handleUpdateTrunk updates a trunk by ID with partial patch semantics.
func (s *Server) handleUpdateTrunk(w http.ResponseWriter, r *http.Request) {
	if s.trunkManager == nil {
		s.respondError(w, http.StatusServiceUnavailable, "Trunk manager not available")
		return
	}

	vars := mux.Vars(r)
	idStr := vars["id"]
	trunkID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || trunkID <= 0 {
		s.respondError(w, http.StatusBadRequest, "Invalid trunk ID")
		return
	}

	var req UpdateTrunkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.respondError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	// Validation + normalization
	if req.Name != nil {
		v := strings.TrimSpace(*req.Name)
		if v == "" {
			s.respondError(w, http.StatusBadRequest, "name cannot be empty")
			return
		}
		req.Name = &v
	}
	if req.Domain != nil {
		v := strings.TrimSpace(*req.Domain)
		if v == "" {
			s.respondError(w, http.StatusBadRequest, "domain cannot be empty")
			return
		}
		req.Domain = &v
	}
	if req.Username != nil {
		v := strings.TrimSpace(*req.Username)
		if v == "" {
			s.respondError(w, http.StatusBadRequest, "username cannot be empty")
			return
		}
		req.Username = &v
	}
	if req.Port != nil && (*req.Port < 1 || *req.Port > 65535) {
		s.respondError(w, http.StatusBadRequest, "port must be between 1 and 65535")
		return
	}
	if req.Transport != nil {
		v := strings.ToLower(strings.TrimSpace(*req.Transport))
		if v != "tcp" && v != "udp" {
			s.respondError(w, http.StatusBadRequest, "transport must be tcp or udp")
			return
		}
		req.Transport = &v
	}
	if req.Password != nil {
		trimmed := strings.TrimSpace(*req.Password)
		if trimmed == "" {
			// Optional replace: empty means no password change.
			req.Password = nil
		} else {
			req.Password = &trimmed
		}
	}

	callInfoByTrunk := s.collectActiveCallsByTrunk()
	activeCallCount := callInfoByTrunk[trunkID].Count
	if activeCallCount > 0 {
		if req.Enabled != nil && !*req.Enabled {
			s.respondError(w, http.StatusConflict, "cannot disable trunk while active calls exist")
			return
		}
		if req.Domain != nil || req.Port != nil || req.Username != nil || req.Transport != nil {
			s.respondError(w, http.StatusConflict, "cannot update domain/port/username/transport while active calls exist")
			return
		}
	}

	patch := sip.TrunkUpdatePatch{
		Name:      req.Name,
		Domain:    req.Domain,
		Port:      req.Port,
		Username:  req.Username,
		Password:  req.Password,
		Transport: req.Transport,
		Enabled:   req.Enabled,
		IsDefault: req.IsDefault,
		UpdatedBy: req.UpdatedBy,
	}

	trunk, err := s.trunkManager.UpdateTrunk(r.Context(), trunkID, patch)
	if err != nil {
		switch {
		case errors.Is(err, sip.ErrTrunkValidation):
			s.respondError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, sip.ErrTrunkNotFound):
			s.respondError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, sip.ErrTrunkConflict):
			s.respondError(w, http.StatusConflict, err.Error())
		default:
			s.respondError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to update trunk: %v", err))
		}
		return
	}

	eventData := map[string]interface{}{
		"trunkId": trunkID,
	}
	if req.UpdatedBy != nil {
		eventData["updatedBy"] = *req.UpdatedBy
	}
	if req.Enabled != nil {
		eventData["enabled"] = *req.Enabled
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		Category:  "rest",
		Name:      "rest_trunk_updated",
		Data:      eventData,
	})
	updatedID := trunk.ID
	s.notifyTrunkListChanged("updated", &updatedID)

	callInfoByTrunk = s.collectActiveCallsByTrunk()
	active := callInfoByTrunk[trunk.ID]
	s.respondJSON(w, http.StatusOK, s.mediaTrunk(trunk, active.Count, active.Destinations))
}

// handleRefreshTrunks triggers a trunk reload from the database
func (s *Server) handleRefreshTrunks(w http.ResponseWriter, r *http.Request) {
	if s.trunkManager == nil {
		s.respondError(w, http.StatusServiceUnavailable, "Trunk manager not available")
		return
	}

	if err := s.trunkManager.RefreshTrunks(); err != nil {
		s.respondError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to refresh trunks: %v", err))
		return
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		Category:  "rest",
		Name:      "rest_trunks_refreshed",
	})
	s.notifyTrunkListChanged("refreshed", nil)

	s.respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "refreshed",
		"message": "Trunk list reloaded from database",
	})
}

type trunkActiveCallInfo struct {
	Count        int
	Destinations []string
}

// collectActiveCallsByTrunk returns a map of trunkID -> active call summary.
func (s *Server) collectActiveCallsByTrunk() map[int64]trunkActiveCallInfo {
	infoByTrunk := make(map[int64]trunkActiveCallInfo)
	for _, sess := range s.sessionMgr.ListSessions() {
		state := sess.GetState()
		if state == session.StateEnded {
			continue
		}
		mode, _, trunkID, _, _, _, _ := sess.GetSIPAuthContext()
		if mode == "trunk" && trunkID > 0 {
			activeInfo := infoByTrunk[trunkID]
			activeInfo.Count++
			_, _, to, _ := sess.GetCallInfo()
			if destination := strings.TrimSpace(to); destination != "" {
				activeInfo.Destinations = append(activeInfo.Destinations, destination)
			}
			infoByTrunk[trunkID] = activeInfo
		}
	}
	return infoByTrunk
}

// handleTrunkUnregister unregisters a trunk (force)
func (s *Server) handleTrunkRegister(w http.ResponseWriter, r *http.Request) {
	if s.trunkManager == nil {
		s.respondError(w, http.StatusServiceUnavailable, "Trunk manager not available")
		return
	}

	vars := mux.Vars(r)
	idStr := vars["id"]
	trunkID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || trunkID <= 0 {
		s.respondError(w, http.StatusBadRequest, "Invalid trunk ID")
		return
	}

	if err := s.trunkManager.RegisterTrunk(trunkID, true); err != nil {
		s.respondError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to register trunk: %v", err))
		return
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		Category:  "rest",
		Name:      "rest_trunk_registered",
		Data:      map[string]interface{}{"trunkId": trunkID, "force": true},
	})
	s.notifyTrunkListChanged("registered", &trunkID)

	s.respondJSON(w, http.StatusOK, map[string]interface{}{"trunkId": trunkID, "status": "registered"})
}

// handleTrunkUnregister unregisters a trunk (force)
func (s *Server) handleTrunkUnregister(w http.ResponseWriter, r *http.Request) {
	if s.trunkManager == nil {
		s.respondError(w, http.StatusServiceUnavailable, "Trunk manager not available")
		return
	}

	vars := mux.Vars(r)
	idStr := vars["id"]
	trunkID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || trunkID <= 0 {
		s.respondError(w, http.StatusBadRequest, "Invalid trunk ID")
		return
	}

	if err := s.trunkManager.UnregisterTrunk(trunkID, true); err != nil {
		s.respondError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to unregister trunk: %v", err))
		return
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		Category:  "rest",
		Name:      "rest_trunk_unregistered",
		Data:      map[string]interface{}{"trunkId": trunkID, "force": true},
	})
	s.notifyTrunkListChanged("unregistered", &trunkID)

	s.respondJSON(w, http.StatusOK, map[string]interface{}{"trunkId": trunkID, "status": "unregistered"})
}

// handleTrunkTestIncomingPush sends a production incoming-call push payload
// for a trunk without creating a SIP or WebRTC session.
func (s *Server) handleTrunkTestIncomingPush(w http.ResponseWriter, r *http.Request) {
	if s.trunkManager == nil {
		s.respondError(w, http.StatusServiceUnavailable, "Trunk manager not available")
		return
	}
	if s.pushService == nil {
		s.respondError(w, http.StatusServiceUnavailable, "Push service not configured")
		return
	}

	vars := mux.Vars(r)
	idStr := vars["id"]
	trunkID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || trunkID <= 0 {
		s.respondError(w, http.StatusBadRequest, "Invalid trunk ID")
		return
	}

	trunk, err := s.trunkManager.GetTrunkByIDFromDB(r.Context(), trunkID)
	if err != nil || trunk == nil {
		s.respondError(w, http.StatusNotFound, "Trunk not found")
		return
	}

	var req struct {
		Style   string `json:"style"`
		Channel string `json:"channel"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			s.respondError(w, http.StatusBadRequest, "Invalid request body")
			return
		}
	}
	style, err := push.NormalizeTestPushStyle(req.Style)
	if err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	channel, err := normalizeTestPushChannel(req.Channel)
	if err != nil {
		s.respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	sessionID := "push-test-" + uuid.NewString()
	from := "sip:push-test@gateway"
	to := strings.TrimSpace(trunk.Username)
	if to == "" {
		to = "sip:unknown@gateway"
	} else if domain := strings.TrimSpace(trunk.Domain); domain != "" {
		to = "sip:" + to + "@" + domain
	}

	channels, sendErr := s.sendTestIncomingPush(trunk, sessionID, from, to, style, channel)
	if sendErr != nil {
		switch {
		case errors.Is(sendErr, errTestPushNoTarget):
			s.respondError(w, http.StatusConflict, "Trunk has no incoming push target")
		case errors.Is(sendErr, errTestPushNoFirebase):
			s.respondError(w, http.StatusConflict, "Trunk has no Firebase push target")
		case errors.Is(sendErr, errTestPushNoAPNS):
			s.respondError(w, http.StatusConflict, "Trunk has no APNs push target")
		case errors.Is(sendErr, push.ErrPushNotConfigured):
			s.respondError(w, http.StatusServiceUnavailable, "Push sender not configured")
		default:
			s.respondError(w, http.StatusBadGateway, fmt.Sprintf("Failed to send test push: %v", sendErr))
		}
		return
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		Category:  "rest",
		Name:      "rest_trunk_test_incoming_push",
		Data: map[string]interface{}{
			"trunkId":   trunkID,
			"sessionId": sessionID,
			"channel":   channel,
			"channels":  channels,
			"style":     style,
		},
	})

	s.respondJSON(w, http.StatusOK, map[string]interface{}{
		"trunkId":   trunkID,
		"sessionId": sessionID,
		"channel":   channel,
		"channels":  channels,
		"style":     style,
		"status":    "sent",
	})
}

const (
	testPushChannelDevice   = "device"
	testPushChannelFirebase = "firebase"
	testPushChannelAPNS     = "apns"
)

func normalizeTestPushChannel(channel string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "", testPushChannelDevice:
		return testPushChannelDevice, nil
	case testPushChannelFirebase:
		return testPushChannelFirebase, nil
	case testPushChannelAPNS:
		return testPushChannelAPNS, nil
	default:
		return "", fmt.Errorf("channel must be device, firebase, or apns")
	}
}

var (
	errTestPushNoTarget   = errors.New("no incoming push target")
	errTestPushNoFirebase = errors.New("no firebase push target")
	errTestPushNoAPNS     = errors.New("no apns push target")
)

func (s *Server) sendTestIncomingPush(trunk *sip.Trunk, sessionID, from, to, style, channel string) ([]string, error) {
	switch channel {
	case testPushChannelFirebase:
		return s.sendTestFirebasePush(trunk, sessionID, from, to, style)
	case testPushChannelAPNS:
		return s.sendTestAPNSPush(trunk, sessionID, from, to)
	default:
		return s.sendTestDevicePush(trunk, sessionID, from, to, style)
	}
}

func (s *Server) sendTestFirebasePush(trunk *sip.Trunk, sessionID, from, to, style string) ([]string, error) {
	if token := trunkStoredFcmToken(trunk); token != "" {
		if err := s.pushService.SendIncomingCallFCMTokenStyled(token, sessionID, from, to, false, style); err != nil {
			return nil, err
		}
		return []string{"fcm"}, nil
	}
	if !trunkHasFCMPushTarget(trunk) {
		return nil, errTestPushNoFirebase
	}
	userID := strings.TrimSpace(*trunk.NotifyUserID)
	if err := s.pushService.SendIncomingCallStyled(userID, sessionID, from, to, false, style); err != nil {
		return nil, err
	}
	return []string{"ttrs_fcm"}, nil
}

func (s *Server) sendTestAPNSPush(trunk *sip.Trunk, sessionID, from, to string) ([]string, error) {
	if !trunkHasApplePushKitTarget(trunk, s.config.TrunkPNAppID) || trunk.PNToken == nil {
		return nil, errTestPushNoAPNS
	}
	if !s.pushService.CanSendAPNS() {
		return nil, push.ErrPushNotConfigured
	}
	if err := s.pushService.SendIncomingCallAPNS(strings.TrimSpace(*trunk.PNToken), sessionID, from, to, false); err != nil {
		return nil, err
	}
	return []string{"apns"}, nil
}

func (s *Server) sendTestDevicePush(trunk *sip.Trunk, sessionID, from, to, style string) ([]string, error) {
	if token := trunkStoredFcmToken(trunk); token != "" {
		if err := s.pushService.SendIncomingCallFCMTokenStyled(token, sessionID, from, to, false, style); err != nil {
			return nil, err
		}
		return []string{"fcm"}, nil
	}

	route := selectIncomingPushRoute(trunk, s.pushService.CanSendAPNS(), s.config.TrunkPNAppID)
	channels := make([]string, 0, 2)
	if route.SendAPNS && trunk.PNToken != nil {
		if err := s.pushService.SendIncomingCallAPNS(strings.TrimSpace(*trunk.PNToken), sessionID, from, to, false); err != nil {
			return nil, err
		}
		channels = append(channels, "apns")
	}
	if route.SendFCM && trunk.NotifyUserID != nil {
		userID := strings.TrimSpace(*trunk.NotifyUserID)
		if userID != "" {
			if err := s.pushService.SendIncomingCallStyled(userID, sessionID, from, to, false, style); err != nil {
				return nil, err
			}
			channels = append(channels, "ttrs_fcm")
		}
	}
	if len(channels) == 0 {
		return nil, errTestPushNoTarget
	}
	return channels, nil
}

func trunkResponseFrom(trunk *sip.Trunk, activeCallCount int, activeDestinations []string) TrunkResponse {
	isRegistered := trunk.LastRegisteredAt != nil
	if trunk.LastError != nil && *trunk.LastError != "" {
		isRegistered = false
	}

	response := TrunkResponse{
		ID:                 trunk.ID,
		PublicID:           trunk.PublicID,
		PublicIDCompat:     trunk.PublicID,
		Name:               trunk.Name,
		Domain:             trunk.Domain,
		Port:               trunk.Port,
		Username:           trunk.Username,
		Transport:          trunk.Transport,
		Enabled:            trunk.Enabled,
		IsDefault:          trunk.IsDefault,
		ActiveCallCount:    activeCallCount,
		ActiveDestinations: append([]string(nil), activeDestinations...),
		LeaseUntil:         formatOptionalTime(trunk.LeaseUntil),
		LastRegisteredAt:   formatOptionalTime(trunk.LastRegisteredAt),
		LastUnregisteredAt: formatOptionalTime(trunk.LastUnregisteredAt),
		IsRegistered:       isRegistered,
		SipAutoRegister:    trunk.SipAutoRegister,
		CreatedAt:          trunk.CreatedAt.Format(time.RFC3339),
		UpdatedAt:          trunk.UpdatedAt.Format(time.RFC3339),
	}
	if trunk.LeaseOwner != nil {
		response.LeaseOwner = *trunk.LeaseOwner
	}
	if trunk.LastError != nil {
		response.LastError = *trunk.LastError
	}
	if trunk.InUseBy != nil {
		response.InUseBy = trunk.InUseBy
	}
	if trunk.LastOnlinePlatform != nil {
		response.LastOnlinePlatform = *trunk.LastOnlinePlatform
	}
	if trunk.LastOnlineAt != nil {
		response.LastOnlineAt = trunk.LastOnlineAt.Format(time.RFC3339)
	}
	if trunk.PNAppID != nil {
		response.PNAppID = *trunk.PNAppID
	}
	if trunk.PNType != nil {
		response.PNType = *trunk.PNType
	}
	if trunk.PNToken != nil {
		response.PNTokenMasked = maskPushToken(*trunk.PNToken)
	}
	if trunk.PNUpdatedAt != nil {
		response.PNUpdatedAt = trunk.PNUpdatedAt.Format(time.RFC3339)
	}
	if trunk.FcmToken != nil {
		response.FcmTokenMasked = maskPushToken(*trunk.FcmToken)
	}
	if trunk.FcmUpdatedAt != nil {
		response.FcmUpdatedAt = trunk.FcmUpdatedAt.Format(time.RFC3339)
	}
	response.FcmTokenReady = response.FcmTokenMasked != ""
	if trunk.NotifyUserID != nil && strings.TrimSpace(*trunk.NotifyUserID) != "" {
		response.NotifyUserBound = true
	}
	response.PushContactReady = response.PNAppID != "" && response.PNType != "" && response.PNTokenMasked != ""
	return response
}

func maskPushToken(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	if len(token) <= 12 {
		return "****"
	}
	return token[:6] + "..." + token[len(token)-6:]
}

func formatOptionalTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.Format(time.RFC3339)
}

// handleUserTrunkHeartbeat checks if a trunk is assigned to the authenticated user
// and refreshes its updated_at timestamp. If no trunk is found, logs an alert.
func (s *Server) handleUserTrunkHeartbeat(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	claims, hasClaims := AuthClaimsFromContext(ctx)
	if !hasClaims {
		s.respondError(w, http.StatusUnauthorized, "Authentication required")
		return
	}

	preferredUsername := claims.PreferredUsername
	if preferredUsername == "" {
		s.respondError(w, http.StatusBadRequest, "Token missing preferred_username claim")
		return
	}

	trunk, err := s.trunkManager.FindTrunkByInUseBy(ctx, preferredUsername)
	if err != nil {
		s.respondError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to lookup trunk: %v", err))
		return
	}

	if trunk == nil {
		log.Printf("⚠️ [User Trunk] Trunk does not exist for user %s (sub=%s), alert!", preferredUsername, claims.Subject)
		s.respondError(w, http.StatusNotFound, fmt.Sprintf("No trunk assigned to user %s", preferredUsername))
		return
	}

	// Refresh updated_at by re-setting in_use_by to the same value.
	if err := s.trunkManager.SetTrunkInUseBy(ctx, trunk.ID, &preferredUsername); err != nil {
		s.respondError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to refresh trunk: %v", err))
		return
	}

	s.respondJSON(w, http.StatusOK, map[string]interface{}{
		"trunkId":   trunk.ID,
		"publicId":  trunk.PublicID,
		"name":      trunk.Name,
		"domain":    trunk.Domain,
		"port":      trunk.Port,
		"username":  trunk.Username,
		"inUseBy":   preferredUsername,
		"updatedAt": time.Now().UTC().Format(time.RFC3339),
	})
}
