package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

func resolveOpenAIEndpoints(baseURL, providerID string) (modelsURL, chatURL string) {
	base := strings.TrimSpace(baseURL)
	if base == "" {
		if spec, ok := ProviderByID(providerID); ok && spec.Protocol == "openai" && spec.BaseURL != "" {
			base = spec.BaseURL
		} else {
			base = "https://api.openai.com/v1"
		}
	}
	base = strings.TrimRight(base, "/")
	lower := strings.ToLower(base)

	switch {
	case strings.HasSuffix(lower, "/chat/completions"):
		prefix := strings.TrimRight(base[:len(base)-len("/chat/completions")], "/")
		prefix = ensureOpenAIBasePath(prefix)
		return prefix + "/models", base
	case strings.HasSuffix(lower, "/models"):
		prefix := strings.TrimRight(base[:len(base)-len("/models")], "/")
		prefix = ensureOpenAIBasePath(prefix)
		return base, prefix + "/chat/completions"
	default:
		resolved := ensureOpenAIBasePath(base)
		return resolved + "/models", resolved + "/chat/completions"
	}
}

func ensureOpenAIBasePath(base string) string {
	u, err := url.Parse(base)
	if err == nil && (u.Path == "" || u.Path == "/") {
		return strings.TrimRight(base, "/") + "/v1"
	}
	return strings.TrimRight(base, "/")
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    any              `json:"content,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	Name       string           `json:"name,omitempty"`
}

type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIFunctionCall `json:"function"`
}

type openAIFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAIToolSpec struct {
	Type     string             `json:"type"`
	Function openAIFunctionSpec `json:"function"`
}

type openAIFunctionSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type openAIRequest struct {
	Model           string           `json:"model"`
	Messages        []openAIMessage  `json:"messages"`
	Tools           []openAIToolSpec `json:"tools,omitempty"`
	Stream          bool             `json:"stream"`
	MaxTokens       int              `json:"max_tokens,omitempty"`
	Temperature     *float64         `json:"temperature,omitempty"`
	ReasoningEffort string           `json:"reasoning_effort,omitempty"`
}

func (a *HTTPAdapter) doOpenAIStreamChat(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResponse, time.Duration, error) {
	msgs := make([]openAIMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		om := openAIMessage{
			Role:       m.Role,
			ToolCallID: m.ToolCallID,
			Name:       m.ToolName,
		}
		if m.Content != "" || len(m.ToolCalls) == 0 {
			om.Content = m.Content
		}
		if len(m.ToolCalls) > 0 {
			om.ToolCalls = make([]openAIToolCall, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				om.ToolCalls = append(om.ToolCalls, openAIToolCall{
					ID:   tc.ID,
					Type: "function",
					Function: openAIFunctionCall{
						Name:      tc.Name,
						Arguments: normalizeArgs(tc.Arguments),
					},
				})
			}
		}
		msgs = append(msgs, om)
	}

	var tools []openAIToolSpec
	if len(req.Tools) > 0 {
		tools = make([]openAIToolSpec, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, openAIToolSpec{
				Type: "function",
				Function: openAIFunctionSpec{
					Name:        t.Name,
					Description: t.Description,
					Parameters:  t.Parameters,
				},
			})
		}
	}

	payload := openAIRequest{
		Model:           req.Model,
		Messages:        msgs,
		Tools:           tools,
		Stream:          true,
		MaxTokens:       req.MaxTokens,
		Temperature:     req.Temperature,
		ReasoningEffort: req.ReasoningEffort,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return ChatResponse{}, 0, fmt.Errorf("encode OpenAI request: %w", err)
	}

	_, chatURL := resolveOpenAIEndpoints(a.cfg.BaseURL, a.cfg.Provider)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, chatURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return ChatResponse{}, 0, fmt.Errorf("build OpenAI request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	httpResp, err := a.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return ChatResponse{}, 0, ctx.Err()
		}
		return ChatResponse{}, 0, &Error{
			Retryable: true,
			Message:   fmt.Sprintf("Unable to connect to LLM service: %s", a.sanitizeText(err.Error())),
		}
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(httpResp.Body, 16*1024))
		return ChatResponse{}, parseRetryAfter(httpResp.Header.Get("Retry-After")), a.classifyHTTPError(httpResp.StatusCode, string(errBody))
	}

	ct := strings.ToLower(httpResp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "text/event-stream") {
		resp, err := parseOpenAINonStream(httpResp.Body, onDelta)
		return resp, 0, err
	}

	resp, err := parseOpenAISSE(ctx, httpResp.Body, onDelta)
	return resp, 0, err
}

func parseOpenAINonStream(r io.Reader, onDelta func(string)) (ChatResponse, error) {
	var parsed struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          string           `json:"content"`
				ReasoningContent string           `json:"reasoning_content"`
				ToolCalls        []openAIToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(r).Decode(&parsed); err != nil {
		return ChatResponse{}, fmt.Errorf("decode OpenAI JSON response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return ChatResponse{}, nil
	}
	ch := parsed.Choices[0]
	if ch.Message.Content != "" && onDelta != nil {
		onDelta(ch.Message.Content)
	}
	out := ChatResponse{
		Content:      ch.Message.Content,
		FinishReason: ch.FinishReason,
	}
	for _, tc := range ch.Message.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, ToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: normalizeArgs(tc.Function.Arguments),
		})
	}
	return out, nil
}

func parseOpenAISSE(ctx context.Context, r io.Reader, onDelta func(string)) (ChatResponse, error) {
	type toolAcc struct {
		id   string
		name string
		args strings.Builder
	}
	accMap := map[int]*toolAcc{}
	var content strings.Builder
	var finishReason string

	br := bufio.NewReaderSize(r, 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			return ChatResponse{}, err
		}
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "data:") {
				data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if data == "[DONE]" {
					break
				}
				if data != "" {
					var chunk struct {
						Error *struct {
							Message string `json:"message"`
						} `json:"error"`
						Choices []struct {
							FinishReason *string `json:"finish_reason"`
							Delta        struct {
								Content          *string `json:"content"`
								ReasoningContent *string `json:"reasoning_content"`
								ToolCalls        []struct {
									Index    int    `json:"index"`
									ID       string `json:"id"`
									Function struct {
										Name      string `json:"name"`
										Arguments string `json:"arguments"`
									} `json:"function"`
								} `json:"tool_calls"`
							} `json:"delta"`
						} `json:"choices"`
					}
					if jErr := json.Unmarshal([]byte(data), &chunk); jErr == nil {
						if chunk.Error != nil && chunk.Error.Message != "" {
							return ChatResponse{}, &Error{Message: chunk.Error.Message}
						}
						if len(chunk.Choices) > 0 {
							ch := chunk.Choices[0]
							if ch.FinishReason != nil && *ch.FinishReason != "" {
								finishReason = *ch.FinishReason
							}
							if ch.Delta.Content != nil && *ch.Delta.Content != "" {
								content.WriteString(*ch.Delta.Content)
								if onDelta != nil {
									onDelta(*ch.Delta.Content)
								}
							}
							for _, tc := range ch.Delta.ToolCalls {
								acc, ok := accMap[tc.Index]
								if !ok {
									acc = &toolAcc{}
									accMap[tc.Index] = acc
								}
								if tc.ID != "" {
									acc.id = tc.ID
								}
								if tc.Function.Name != "" {
									acc.name += tc.Function.Name
								}
								if tc.Function.Arguments != "" {
									acc.args.WriteString(tc.Function.Arguments)
								}
							}
						}
					}
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			if ctx.Err() != nil {
				return ChatResponse{}, ctx.Err()
			}
			return ChatResponse{}, fmt.Errorf("read OpenAI SSE stream: %w", err)
		}
	}

	indices := make([]int, 0, len(accMap))
	for idx := range accMap {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	toolCalls := make([]ToolCall, 0, len(indices))
	for i, idx := range indices {
		acc := accMap[idx]
		id := acc.id
		if id == "" {
			id = fmt.Sprintf("call_%d", i+1)
		}
		toolCalls = append(toolCalls, ToolCall{
			ID:        id,
			Name:      acc.name,
			Arguments: normalizeArgs(acc.args.String()),
		})
	}

	return ChatResponse{
		Content:      content.String(),
		ToolCalls:    toolCalls,
		FinishReason: finishReason,
	}, nil
}

func (a *HTTPAdapter) doOpenAIListModels(ctx context.Context) ([]contracts.LLMModelInfo, time.Duration, error) {
	modelsURL, _ := resolveOpenAIEndpoints(a.cfg.BaseURL, a.cfg.Provider)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("build OpenAI models request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, &Error{
			Retryable: true,
			Message:   fmt.Sprintf("Unable to connect to LLM service: %s", a.sanitizeText(err.Error())),
		}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseRetryAfter(resp.Header.Get("Retry-After")), a.classifyHTTPError(resp.StatusCode, string(body))
	}

	rawModels, err := decodeOpenAIModelList(body)
	if err != nil {
		return nil, 0, fmt.Errorf("decode OpenAI models response: %w", err)
	}
	return a.catalog().FilterAndEnrichModels(a.cfg.Provider, rawModels, a.nowTime()), 0, nil
}

func (a *HTTPAdapter) doOpenAIPing(ctx context.Context) (PingResult, time.Duration, error) {
	modelsURL, chatURL := resolveOpenAIEndpoints(a.cfg.BaseURL, a.cfg.Provider)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return PingResult{}, 0, fmt.Errorf("build OpenAI ping request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return PingResult{}, 0, ctx.Err()
		}
		return PingResult{}, 0, &Error{
			Retryable: true,
			Message:   fmt.Sprintf("Unable to connect to LLM service: %s", a.sanitizeText(err.Error())),
		}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	_ = resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var filtered []contracts.LLMModelInfo
		if rawModels, err := decodeOpenAIModelList(body); err == nil {
			filtered = a.catalog().FilterAndEnrichModels(a.cfg.Provider, rawModels, a.nowTime())
		}
		return PingResult{
			StatusCode: resp.StatusCode,
			Models:     filtered,
		}, 0, nil
	}

	if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
		return PingResult{StatusCode: resp.StatusCode}, parseRetryAfter(resp.Header.Get("Retry-After")), a.classifyHTTPError(resp.StatusCode, string(body))
	}

	// Fallback for OpenAI-compatible gateways that omit GET /models (e.g. Zhipu / MiniMax / Ark deployments).
	probePayload := openAIRequest{
		Model:     a.fallbackModel(),
		Messages:  []openAIMessage{{Role: "user", Content: "ping"}},
		Stream:    false,
		MaxTokens: 1,
	}
	probeBytes, _ := json.Marshal(probePayload)
	chatReq, err := http.NewRequestWithContext(ctx, http.MethodPost, chatURL, bytes.NewReader(probeBytes))
	if err != nil {
		return PingResult{}, 0, fmt.Errorf("build OpenAI fallback ping request: %w", err)
	}
	chatReq.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	chatReq.Header.Set("Content-Type", "application/json")

	chatResp, err := a.httpClient.Do(chatReq)
	if err != nil {
		if ctx.Err() != nil {
			return PingResult{}, 0, ctx.Err()
		}
		return PingResult{}, 0, &Error{
			Retryable: true,
			Message:   fmt.Sprintf("Unable to connect to LLM service: %s", a.sanitizeText(err.Error())),
		}
	}
	defer chatResp.Body.Close()

	chatBody, _ := io.ReadAll(io.LimitReader(chatResp.Body, 16*1024))
	if chatResp.StatusCode >= 200 && chatResp.StatusCode < 300 {
		return PingResult{StatusCode: chatResp.StatusCode}, 0, nil
	}
	return PingResult{StatusCode: chatResp.StatusCode}, parseRetryAfter(chatResp.Header.Get("Retry-After")), a.classifyHTTPError(chatResp.StatusCode, string(chatBody))
}

type openAIRawModelEntry struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	DisplayName      string          `json:"display_name"`
	Created          json.RawMessage `json:"created"`
	CreatedAt        json.RawMessage `json:"created_at"`
	ContextWindow    int             `json:"context_window"`
	ContextLength    int             `json:"context_length"`
	MaxContextLength int             `json:"max_context_length"`
}

func (e openAIRawModelEntry) toModelInfo() contracts.LLMModelInfo {
	id := strings.TrimSpace(e.ID)
	if id == "" {
		id = strings.TrimSpace(e.Name)
	}
	name := strings.TrimSpace(e.DisplayName)
	if name == "" {
		name = strings.TrimSpace(e.Name)
	}
	ctxWin := e.ContextWindow
	if ctxWin <= 0 {
		ctxWin = e.ContextLength
	}
	if ctxWin <= 0 {
		ctxWin = e.MaxContextLength
	}
	created := parseFlexibleTimestamp(e.Created)
	if created <= 0 {
		created = parseFlexibleTimestamp(e.CreatedAt)
	}
	return contracts.LLMModelInfo{
		ID:            id,
		Name:          name,
		ContextWindow: ctxWin,
		CreatedAt:     created,
	}
}

func decodeOpenAIModelList(body []byte) ([]contracts.LLMModelInfo, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var entries []openAIRawModelEntry
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return nil, err
		}
		out := make([]contracts.LLMModelInfo, 0, len(entries))
		for _, e := range entries {
			out = append(out, e.toModelInfo())
		}
		return out, nil
	}

	var wrapped struct {
		Data   []openAIRawModelEntry `json:"data"`
		Models []openAIRawModelEntry `json:"models"`
	}
	if err := json.Unmarshal(trimmed, &wrapped); err != nil {
		return nil, err
	}
	entries := wrapped.Data
	if len(entries) == 0 {
		entries = wrapped.Models
	}
	out := make([]contracts.LLMModelInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.toModelInfo())
	}
	return out, nil
}
