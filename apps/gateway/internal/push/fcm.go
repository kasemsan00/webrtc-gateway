package push

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"webrtc-sip-gateway/internal/telemetry"
)

const (
	fcmScope                    = "https://www.googleapis.com/auth/firebase.messaging"
	fcmBaseURL                  = "https://fcm.googleapis.com/v1/projects"
	pushTokenEarlyExpiry        = 60 * time.Second
	pushHTTPMaxIdleConns        = 64
	pushHTTPMaxIdleConnsPerHost = 32
	pushHTTPIdleConnTimeout     = 90 * time.Second
)

func newPushTokenSource(src oauth2.TokenSource) oauth2.TokenSource {
	return oauth2.ReuseTokenSourceWithExpiry(nil, src, pushTokenEarlyExpiry)
}

func newPushHTTPTransport() *http.Transport {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	}
	tr.MaxIdleConns = pushHTTPMaxIdleConns
	tr.MaxIdleConnsPerHost = pushHTTPMaxIdleConnsPerHost
	tr.IdleConnTimeout = pushHTTPIdleConnTimeout
	return tr
}

// FCMSender sends push notifications via Firebase Cloud Messaging HTTP v1 API.
type FCMSender struct {
	projectID   string
	tokenSource oauth2.TokenSource
	httpClient  *http.Client
}

// NewFCMSender creates an FCMSender from a service account JSON file.
func NewFCMSender(credentialsFile, projectID string) (*FCMSender, error) {
	data, err := os.ReadFile(credentialsFile)
	if err != nil {
		return nil, fmt.Errorf("fcm: read credentials file: %w", err)
	}

	conf, err := google.JWTConfigFromJSON(data, fcmScope)
	if err != nil {
		return nil, fmt.Errorf("fcm: parse credentials: %w", err)
	}

	ts := conf.TokenSource(context.Background())

	return &FCMSender{
		projectID:   projectID,
		tokenSource: newPushTokenSource(ts),
		httpClient: &http.Client{
			Timeout:   10 * time.Second,
			Transport: newPushHTTPTransport(),
		},
	}, nil
}

// fcmRequest is the top-level FCM v1 send request.
type fcmRequest struct {
	Message fcmMessage `json:"message"`
}

// fcmMessage represents a single FCM message.
type fcmMessage struct {
	Token        string                  `json:"token"`
	Notification *fcmNotificationPayload `json:"notification,omitempty"`
	Data         map[string]string       `json:"data,omitempty"`
	Android      *fcmAndroidConfig       `json:"android,omitempty"`
}

type fcmNotificationPayload struct {
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
}

type fcmAndroidConfig struct {
	Priority string `json:"priority,omitempty"`
	TTL      string `json:"ttl,omitempty"`
}

// SendPush sends a push using the production incoming-call style for the device.
func (s *FCMSender) SendPush(ctx context.Context, token, title, notificationBody string, data map[string]string, mobileDevice string) error {
	return s.sendPush(ctx, token, title, notificationBody, data, mobileDevice, false)
}

// SendDisplayPush always includes a visible notification title/body.
func (s *FCMSender) SendDisplayPush(ctx context.Context, token, title, notificationBody string, data map[string]string, mobileDevice string) error {
	return s.sendPush(ctx, token, title, notificationBody, data, mobileDevice, true)
}

func (s *FCMSender) sendPush(ctx context.Context, token, title, notificationBody string, data map[string]string, mobileDevice string, forceNotification bool) error {
	return s.send(ctx, buildFCMPayload(token, title, notificationBody, data, mobileDevice, forceNotification))
}

// SendDataPush sends an Android data-only message with its own priority and TTL.
func (s *FCMSender) SendDataPush(ctx context.Context, token string, data map[string]string, options DataPushOptions) error {
	return s.send(ctx, buildFCMDataPayload(token, data, options))
}

func (s *FCMSender) send(ctx context.Context, payload fcmRequest) (err error) {
	started := time.Now()
	defer func() { telemetry.LogDependency(ctx, "push_fcm", started, err) }()
	url := fmt.Sprintf("%s/%s/messages:send", fcmBaseURL, s.projectID)

	requestBody, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("fcm: marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(requestBody))
	if err != nil {
		return fmt.Errorf("fcm: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	// Inject OAuth2 bearer token
	oauthToken, err := s.tokenSource.Token()
	if err != nil {
		return fmt.Errorf("fcm: obtain token: %w", err)
	}
	oauthToken.SetAuthHeader(req)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("fcm: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("fcm: unexpected status %d: %s", resp.StatusCode, string(respBody))
	}

	return nil
}

func buildFCMDataPayload(token string, data map[string]string, options DataPushOptions) fcmRequest {
	return fcmRequest{
		Message: fcmMessage{
			Token:   token,
			Data:    data,
			Android: &fcmAndroidConfig{Priority: options.Priority, TTL: options.TTL},
		},
	}
}

func buildFCMPayload(token, title, notificationBody string, data map[string]string, mobileDevice string, forceNotification bool) fcmRequest {
	var notification *fcmNotificationPayload
	isAndroid := len(mobileDevice) >= 8 && mobileDevice[:8] == "android_"
	// Android incoming call pushes stay data-only so the background handler can
	// wake immediately and foreground the app for the call UI. Test "message"
	// style can force a visible notification on Android.
	if (forceNotification || !isAndroid) && (title != "" || notificationBody != "") {
		notification = &fcmNotificationPayload{
			Title: title,
			Body:  notificationBody,
		}
	}

	var android *fcmAndroidConfig
	if isAndroid {
		android = &fcmAndroidConfig{
			Priority: "high",
			TTL:      "30s",
		}
	}

	return fcmRequest{
		Message: fcmMessage{
			Token:        token,
			Notification: notification,
			Data:         data,
			Android:      android,
		},
	}
}
