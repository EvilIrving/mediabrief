package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

// Config configures a pure-Go multi-protocol LLM HTTPAdapter.
type Config struct {
	Provider       string
	Protocol       string // "openai", "anthropic", "gemini"
	BaseURL        string
	APIKey         string
	Model          string
	ProxyURL       string
	HTTPClient     *http.Client
	MaxRetries     int           // defaults to 2 (3 total attempts) on 429/5xx
	RetryBaseDelay time.Duration // defaults to 400ms
	Now            func() time.Time
}

// ToolCall represents a single model-requested tool invocation.
type ToolCall struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Arguments        string `json:"arguments"`
	ThoughtSignature string `json:"thought_signature,omitempty"`
}

// Message is a protocol-neutral chat turn message.
type Message struct {
	Role       string     `json:"role"` // "system", "user", "assistant", "tool"
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolName   string     `json:"tool_name,omitempty"`
}

// ToolSpec defines one function tool callable by the LLM.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ChatRequest describes one streaming LLM chat completion call.
type ChatRequest struct {
	Model       string
	Messages    []Message
	Tools       []ToolSpec
	MaxTokens   int
	Temperature *float64
}

// ChatResponse aggregates streamed text and tool calls from one LLM turn.
type ChatResponse struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string
}

// PingResult reports latency, HTTP status, and optional discovered models from Ping.
type PingResult struct {
	StatusCode int
	Latency    time.Duration
	Models     []contracts.LLMModelInfo
}

// Error is a sanitized, user-safe error returned by HTTPAdapter.
type Error struct {
	StatusCode int
	Retryable  bool
	Message    string
}

func (e *Error) Error() string {
	return e.Message
}

// Client is the narrow streaming chat interface consumed by agentloop and pipeline.
type Client interface {
	StreamChat(ctx context.Context, req ChatRequest, onDelta func(text string)) (ChatResponse, error)
}

// Adapter extends Client with provider metadata, live model discovery, and connectivity probes.
type Adapter interface {
	Client
	ProviderID() string
	Protocol() string
	ListModels(ctx context.Context) ([]contracts.LLMModelInfo, error)
	Ping(ctx context.Context) (PingResult, error)
}

// HTTPAdapter implements Adapter over standard net/http for OpenAI-compatible,
// Anthropic Messages, and Google Gemini v1beta protocols.
type HTTPAdapter struct {
	cfg        Config
	httpClient *http.Client
	proxyErr   error
}

// NewAdapter constructs an HTTPAdapter from cfg.
func NewAdapter(cfg Config) *HTTPAdapter {
	cfg.Provider = strings.ToLower(strings.TrimSpace(cfg.Provider))
	cfg.Protocol = strings.ToLower(strings.TrimSpace(cfg.Protocol))
	cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.Model = strings.TrimSpace(cfg.Model)
	cfg.ProxyURL = strings.TrimSpace(cfg.ProxyURL)

	if cfg.Provider == "" {
		if cfg.Protocol == "" && cfg.BaseURL == "" {
			cfg.Provider = "openai"
		} else {
			cfg.Provider = DetectProviderID(cfg.Protocol, cfg.BaseURL)
		}
	}
	if spec, ok := ProviderByID(cfg.Provider); ok {
		cfg.Provider = spec.ID
		if cfg.Protocol == "" {
			cfg.Protocol = spec.Protocol
		}
		if cfg.BaseURL == "" {
			cfg.BaseURL = spec.BaseURL
		}
	}
	if cfg.Protocol == "" {
		cfg.Protocol = "openai"
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURLForProtocol(cfg.Protocol)
	}

	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = 2
	} else if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	}
	if cfg.RetryBaseDelay <= 0 {
		cfg.RetryBaseDelay = 400 * time.Millisecond
	}

	var proxyErr error
	hc := cfg.HTTPClient
	if hc == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		if cfg.ProxyURL != "" {
			u, err := url.Parse(cfg.ProxyURL)
			if err != nil || u.Scheme == "" || u.Host == "" {
				proxyErr = fmt.Errorf("invalid proxy URL")
			} else {
				transport.Proxy = http.ProxyURL(u)
			}
		}
		transport.ResponseHeaderTimeout = 60 * time.Second
		hc = &http.Client{Transport: transport}
	}

	return &HTTPAdapter{
		cfg:        cfg,
		httpClient: hc,
		proxyErr:   proxyErr,
	}
}

// NewAdapterFromSettings constructs an HTTPAdapter from normalized contracts.Settings.
func NewAdapterFromSettings(s contracts.Settings) *HTTPAdapter {
	NormalizeSettings(&s)
	return NewAdapter(Config{
		Provider: s.LLMProvider,
		Protocol: s.LLMProtocol,
		BaseURL:  s.LLMBaseURL,
		APIKey:   s.LLMAPIKey,
		Model:    s.LLMModel,
		ProxyURL: s.ProxyURL,
	})
}

// ProviderID returns the normalized provider identifier (for example "deepseek", "gemini", or "custom").
func (a *HTTPAdapter) ProviderID() string {
	return a.cfg.Provider
}

// Protocol returns the active wire protocol ("openai", "anthropic", or "gemini").
func (a *HTTPAdapter) Protocol() string {
	return a.cfg.Protocol
}

func (a *HTTPAdapter) nowTime() time.Time {
	if a.cfg.Now != nil {
		return a.cfg.Now()
	}
	return time.Time{}
}

func (a *HTTPAdapter) fallbackModel() string {
	if a.cfg.Model != "" {
		return a.cfg.Model
	}
	if spec, ok := ProviderByID(a.cfg.Provider); ok && spec.DefaultModel != "" {
		return spec.DefaultModel
	}
	return DefaultModelForProtocol(a.cfg.Protocol)
}

func (a *HTTPAdapter) checkPreconditions() error {
	if a.proxyErr != nil {
		return &Error{
			StatusCode: http.StatusBadRequest,
			Message:    a.sanitizeText(a.proxyErr.Error()),
		}
	}
	if a.cfg.APIKey == "" {
		return &Error{
			StatusCode: http.StatusUnauthorized,
			Message:    "LLM API key is not configured. Please set it in Settings.",
		}
	}
	return nil
}

// StreamChat executes one streaming chat turn with automatic retry on transient 429/5xx errors.
func (a *HTTPAdapter) StreamChat(ctx context.Context, req ChatRequest, onDelta func(text string)) (ChatResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.checkPreconditions(); err != nil {
		return ChatResponse{}, err
	}
	req.Model = strings.TrimSpace(req.Model)
	if req.Model == "" {
		req.Model = a.cfg.Model
	}
	if req.Model == "" {
		return ChatResponse{}, &Error{
			StatusCode: http.StatusBadRequest,
			Message:    "LLM model is not configured. Please choose a model in Settings.",
		}
	}

	var out ChatResponse
	err := a.runWithRetry(ctx, func() (bool, time.Duration, error) {
		emitted := false
		wrappedDelta := func(s string) {
			if s == "" {
				return
			}
			emitted = true
			if onDelta != nil {
				onDelta(s)
			}
		}

		var (
			resp       ChatResponse
			retryAfter time.Duration
			callErr    error
		)
		switch a.cfg.Protocol {
		case "anthropic":
			resp, retryAfter, callErr = a.doAnthropicStreamChat(ctx, req, wrappedDelta)
		case "gemini":
			resp, retryAfter, callErr = a.doGeminiStreamChat(ctx, req, wrappedDelta)
		default:
			resp, retryAfter, callErr = a.doOpenAIStreamChat(ctx, req, wrappedDelta)
		}
		if callErr == nil {
			out = resp
			return false, 0, nil
		}
		return !emitted, retryAfter, callErr
	})
	if err != nil {
		return ChatResponse{}, err
	}
	return out, nil
}

// ListModels queries the upstream provider's online models endpoint and returns only
// latest-generation (within 2 years) chat/reasoning models.
func (a *HTTPAdapter) ListModels(ctx context.Context) ([]contracts.LLMModelInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.checkPreconditions(); err != nil {
		return nil, err
	}

	var models []contracts.LLMModelInfo
	err := a.runWithRetry(ctx, func() (bool, time.Duration, error) {
		var (
			res        []contracts.LLMModelInfo
			retryAfter time.Duration
			callErr    error
		)
		switch a.cfg.Protocol {
		case "anthropic":
			res, retryAfter, callErr = a.doAnthropicListModels(ctx)
		case "gemini":
			res, retryAfter, callErr = a.doGeminiListModels(ctx)
		default:
			res, retryAfter, callErr = a.doOpenAIListModels(ctx)
		}
		if callErr == nil {
			models = res
			return false, 0, nil
		}
		return true, retryAfter, callErr
	})
	if err != nil {
		return nil, err
	}
	return models, nil
}

// Ping verifies connectivity and credentials against the configured provider, falling back
// to a minimal 1-token chat request when an OpenAI-compatible or Anthropic gateway omits /models.
func (a *HTTPAdapter) Ping(ctx context.Context) (PingResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.checkPreconditions(); err != nil {
		return PingResult{}, err
	}

	started := time.Now()
	var out PingResult
	err := a.runWithRetry(ctx, func() (bool, time.Duration, error) {
		var (
			res        PingResult
			retryAfter time.Duration
			callErr    error
		)
		switch a.cfg.Protocol {
		case "anthropic":
			res, retryAfter, callErr = a.doAnthropicPing(ctx)
		case "gemini":
			res, retryAfter, callErr = a.doGeminiPing(ctx)
		default:
			res, retryAfter, callErr = a.doOpenAIPing(ctx)
		}
		res.Latency = time.Since(started)
		out = res
		if callErr == nil {
			return false, 0, nil
		}
		return true, retryAfter, callErr
	})
	if err != nil {
		out.Latency = time.Since(started)
		return out, err
	}
	return out, nil
}

func (a *HTTPAdapter) runWithRetry(ctx context.Context, fn func() (canRetry bool, retryAfter time.Duration, err error)) error {
	maxAttempts := a.cfg.MaxRetries + 1
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		canRetry, retryAfter, err := fn()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		lastErr = a.sanitizeErr(err)
		if !canRetry {
			return lastErr
		}
		var llmErr *Error
		if !errors.As(lastErr, &llmErr) || !llmErr.Retryable || attempt+1 >= maxAttempts {
			return lastErr
		}

		delay := a.cfg.RetryBaseDelay * time.Duration(1<<attempt)
		if retryAfter > 0 && retryAfter < 30*time.Second {
			delay = retryAfter
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return lastErr
}

// ── Error classification & secret redaction ──────────────────────────────────

var secretPattern = regexp.MustCompile(`(?i)(sk-[a-z0-9_\-]{6,}|AIza[0-9a-z_\-]{12,}|Bearer\s+[a-z0-9_\-\.]{6,}|x-api-key\s*[:=]\s*\S+|x-goog-api-key\s*[:=]\s*\S+|api[_-]?key\s*[:=]\s*["']?[a-z0-9_\-\.]{6,}["']?)`)

func (a *HTTPAdapter) sanitizeText(s string) string {
	if a.cfg.APIKey != "" {
		s = strings.ReplaceAll(s, a.cfg.APIKey, "[REDACTED]")
	}
	return secretPattern.ReplaceAllString(s, "[REDACTED]")
}

func (a *HTTPAdapter) sanitizeErr(err error) error {
	if err == nil {
		return nil
	}
	var llmErr *Error
	if errors.As(err, &llmErr) {
		return &Error{
			StatusCode: llmErr.StatusCode,
			Retryable:  llmErr.Retryable,
			Message:    a.sanitizeText(llmErr.Message),
		}
	}
	return errors.New(a.sanitizeText(err.Error()))
}

func (a *HTTPAdapter) classifyHTTPError(status int, body string) *Error {
	detail := a.sanitizeText(extractProviderErrorMessage(body))
	lower := strings.ToLower(detail)

	switch {
	case status == http.StatusUnauthorized:
		return &Error{
			StatusCode: status,
			Message:    "API key is invalid or expired. Please check your LLM API key in Settings.",
		}
	case status == http.StatusPaymentRequired ||
		strings.Contains(lower, "insufficient_quota") ||
		strings.Contains(lower, "insufficient balance") ||
		strings.Contains(lower, "exceeded your current quota"):
		return &Error{
			StatusCode: status,
			Message:    "LLM account quota or balance is exhausted. Please check your provider billing.",
		}
	case status == http.StatusForbidden:
		return &Error{
			StatusCode: status,
			Message:    "Access denied for this model or endpoint. Please check API key permissions.",
		}
	case status == http.StatusNotFound:
		return &Error{
			StatusCode: status,
			Message:    "Model or endpoint not found. Please verify Base URL and Model ID in Settings.",
		}
	case status == http.StatusTooManyRequests:
		return &Error{
			StatusCode: status,
			Retryable:  true,
			Message:    "LLM rate limit reached (HTTP 429). Please retry shortly.",
		}
	case status >= 500 && status <= 599:
		return &Error{
			StatusCode: status,
			Retryable:  true,
			Message:    fmt.Sprintf("LLM provider returned temporary error (HTTP %d).", status),
		}
	default:
		msg := fmt.Sprintf("LLM request failed (HTTP %d)", status)
		if detail != "" {
			msg += ": " + detail
		}
		return &Error{
			StatusCode: status,
			Message:    msg,
		}
	}
}

func extractProviderErrorMessage(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err == nil {
		if parsed.Error.Message != "" {
			return parsed.Error.Message
		}
		if parsed.Message != "" {
			return parsed.Message
		}
	}
	var arrParsed []struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &arrParsed); err == nil && len(arrParsed) > 0 {
		if arrParsed[0].Error.Message != "" {
			return arrParsed[0].Error.Message
		}
	}
	if len(body) > 300 {
		return body[:300] + "..."
	}
	return body
}

func parseRetryAfter(val string) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0
	}
	if secs, err := strconv.Atoi(val); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if f, err := strconv.ParseFloat(val, 64); err == nil && f > 0 {
		return time.Duration(f * float64(time.Second))
	}
	if t, err := http.ParseTime(val); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func normalizeArgs(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return "{}"
	}
	return raw
}

func parseFlexibleTimestamp(raw json.RawMessage) int64 {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		return normalizeUnixSeconds(n)
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil && f > 0 {
		return normalizeUnixSeconds(int64(f))
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0
		}
		if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
			return normalizeUnixSeconds(iv)
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC().Unix()
			}
		}
	}
	return 0
}
