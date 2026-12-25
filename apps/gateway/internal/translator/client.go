package translator

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"

	"webrtc-sip-gateway/internal/telemetry"
	"webrtc-sip-gateway/internal/translator/pb"
)

const (
	defaultConnectTimeout   = 5 * time.Second
	defaultKeepaliveTime    = 30 * time.Second
	defaultKeepaliveTimeout = 10 * time.Second
)

type Client struct {
	conn           *grpc.ClientConn
	client         pb.SpeechTranslatorClient
	cfg            Config
	dialOpts       []grpc.DialOption
	connectTimeout time.Duration
	mu             sync.RWMutex
	closeCh        chan struct{}
	closed         bool
}

type Config struct {
	Addr        string
	SourceLang  string
	TargetLang  string
	TTSVoice    string
	OpusBitrate int
}

func NewClient(cfg Config) *Client {
	return &Client{cfg: cfg}
}

func translatorKeepaliveParams() keepalive.ClientParameters {
	return keepalive.ClientParameters{
		Time:                defaultKeepaliveTime,
		Timeout:             defaultKeepaliveTimeout,
		PermitWithoutStream: true,
	}
}

func translatorDialOptions(extra ...grpc.DialOption) []grpc.DialOption {
	opts := make([]grpc.DialOption, 0, 2+len(extra))
	opts = append(opts,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithKeepaliveParams(translatorKeepaliveParams()),
	)
	opts = append(opts, extra...)
	return opts
}

func waitForConnReady(ctx context.Context, conn *grpc.ClientConn) error {
	for {
		state := conn.GetState()
		switch state {
		case connectivity.Ready:
			return nil
		case connectivity.Shutdown:
			return fmt.Errorf("connection shut down before becoming ready")
		case connectivity.Idle:
			conn.Connect()
		}
		if !conn.WaitForStateChange(ctx, state) {
			return fmt.Errorf("translator connection not ready (last state: %s): %w", conn.GetState(), ctx.Err())
		}
	}
}

func (c *Client) Connect(ctx context.Context) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	defer func() { telemetry.LogDependency(ctx, "translator", started, err) }()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return fmt.Errorf("client is closed")
	}
	if c.closeCh == nil {
		c.closeCh = make(chan struct{})
	}
	closeCh := c.closeCh
	addr := c.cfg.Addr
	dialOpts := append([]grpc.DialOption(nil), c.dialOpts...)
	timeout := c.connectTimeout
	c.mu.Unlock()

	if strings.TrimSpace(addr) == "" {
		return fmt.Errorf("failed to dial translator: empty address")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("failed to dial translator at %s: %w", addr, err)
	}
	if timeout <= 0 {
		timeout = defaultConnectTimeout
	}

	conn, err := grpc.NewClient(addr, translatorDialOptions(dialOpts...)...)
	if err != nil {
		return fmt.Errorf("failed to dial translator at %s: %w", addr, err)
	}

	connectCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stopCloseWatch := make(chan struct{})
	defer close(stopCloseWatch)
	go func() {
		select {
		case <-closeCh:
			cancel()
		case <-stopCloseWatch:
		}
	}()

	if err := waitForConnReady(connectCtx, conn); err != nil {
		_ = conn.Close()
		c.mu.RLock()
		closed := c.closed
		c.mu.RUnlock()
		if closed {
			return fmt.Errorf("client is closed")
		}
		return fmt.Errorf("failed to dial translator at %s: %w", addr, err)
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = conn.Close()
		return fmt.Errorf("client is closed")
	}
	prevConn := c.conn
	c.conn = conn
	c.client = pb.NewSpeechTranslatorClient(conn)
	c.mu.Unlock()

	if prevConn != nil {
		_ = prevConn.Close()
	}
	return nil
}

func (c *Client) TranslateStream(ctx context.Context) (stream pb.SpeechTranslator_TranslateClient, err error) {
	started := time.Now()
	defer func() { telemetry.LogDependency(ctx, "translator", started, err) }()
	c.mu.RLock()
	client := c.client
	c.mu.RUnlock()

	if client == nil {
		return nil, fmt.Errorf("translator client not connected")
	}

	stream, err = client.Translate(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create translate stream: %w", err)
	}
	return stream, nil
}

func (c *Client) CheckHealth(ctx context.Context) (err error) {
	started := time.Now()
	defer func() { telemetry.LogDependency(ctx, "translator", started, err) }()
	c.mu.RLock()
	conn := c.conn
	c.mu.RUnlock()

	if conn == nil {
		return fmt.Errorf("not connected")
	}
	return pb.CheckHealth(ctx, conn)
}

func (c *Client) Send(ctx context.Context, audioData []byte) (result *pb.TranslationResult, err error) {
	started := time.Now()
	defer func() { telemetry.LogDependency(ctx, "translator", started, err) }()
	stream, err := c.TranslateStream(ctx)
	if err != nil {
		return nil, err
	}

	req := &pb.TranslationRequest{
		SourceLanguage: c.cfg.SourceLang,
		TargetLanguage: c.cfg.TargetLang,
		ReturnAudio:    true,
		TTSVoiceName:   c.cfg.TTSVoice,
		AudioData:      audioData,
		Mode:           pb.TranslationMode_MODE_S2S,
	}

	if err := stream.Send(req); err != nil {
		stream.CloseSend()
		return nil, fmt.Errorf("failed to send translation request: %w", err)
	}

	resp, err := stream.Recv()
	if err != nil {
		stream.CloseSend()
		if err == io.EOF {
			return nil, fmt.Errorf("stream closed by server with no result")
		}
		return nil, fmt.Errorf("failed to receive translation result: %w", err)
	}
	stream.CloseSend()
	return resp, nil
}

func (c *Client) SynthesizeText(ctx context.Context, lang, text, voiceName string) (audioResult []byte, err error) {
	started := time.Now()
	defer func() { telemetry.LogDependency(ctx, "translator", started, err) }()
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}

	var lastErr error
	for _, voice := range synthesizeVoiceCandidates(lang, voiceName) {
		audio, err := c.synthesizeTextOnce(ctx, lang, text, voice)
		if err != nil {
			lastErr = err
			continue
		}
		if len(audio) > 0 {
			return audio, nil
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

func (c *Client) synthesizeTextOnce(ctx context.Context, lang, text, voiceName string) ([]byte, error) {
	stream, err := c.TranslateStream(ctx)
	if err != nil {
		return nil, err
	}

	sourceLang := normalizeSpeechLocale(lang)
	targetLang := normalizeTranslationTarget(lang)
	if err := stream.Send(&pb.TranslationRequest{
		SourceLanguage: sourceLang,
		TargetLanguage: targetLang,
		ReturnAudio:    true,
		TTSVoiceName:   voiceName,
		Mode:           pb.TranslationMode_MODE_T2S,
	}); err != nil {
		stream.CloseSend()
		return nil, fmt.Errorf("failed to send T2S config: %w", err)
	}

	if err := stream.Send(&pb.TranslationRequest{
		SourceLanguage: sourceLang,
		TargetLanguage: targetLang,
		ReturnAudio:    true,
		TTSVoiceName:   voiceName,
		TextInput:      text,
		Mode:           pb.TranslationMode_MODE_T2S,
	}); err != nil {
		stream.CloseSend()
		return nil, fmt.Errorf("failed to send T2S text: %w", err)
	}
	_ = stream.CloseSend()

	for {
		resp, err := stream.Recv()
		if err != nil {
			if err == io.EOF {
				return nil, nil
			}
			return nil, fmt.Errorf("failed to receive T2S result: %w", err)
		}
		if len(resp.GetAudioData()) > 0 {
			return resp.GetAudioData(), nil
		}
	}
}

func synthesizeVoiceCandidates(lang, requested string) []string {
	defaultVoice := defaultTTSVoiceForLang(lang)
	candidates := make([]string, 0, 3)
	add := func(voice string) {
		voice = strings.TrimSpace(voice)
		for _, existing := range candidates {
			if strings.EqualFold(existing, voice) {
				return
			}
		}
		candidates = append(candidates, voice)
	}
	add(requested)
	add(defaultVoice)
	add("")
	return candidates
}

func defaultTTSVoiceForLang(lang string) string {
	switch strings.ToLower(normalizeTranslationTarget(lang)) {
	case "th":
		return "th-TH-PremwadeeNeural"
	case "en":
		return "en-US-AriaNeural"
	case "zh":
		return "zh-CN-XiaoxiaoNeural"
	case "ko":
		return "ko-KR-SunHiNeural"
	case "ja":
		return "ja-JP-NanamiNeural"
	case "ru":
		return "ru-RU-SvetlanaNeural"
	case "hi":
		return "hi-IN-SwaraNeural"
	case "de":
		return "de-DE-KatjaNeural"
	case "fr":
		return "fr-FR-DeniseNeural"
	default:
		return ""
	}
}

func (c *Client) Config() Config {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg
}

func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	conn := c.conn
	c.conn = nil
	c.client = nil
	closeCh := c.closeCh
	c.closeCh = nil
	c.mu.Unlock()

	if closeCh != nil {
		close(closeCh)
	}
	if conn != nil {
		return conn.Close()
	}
	return nil
}
