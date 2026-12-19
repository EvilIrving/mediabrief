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
	"sort"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

const anthropicAPIVersion = "2023-06-01"

func resolveAnthropicEndpoints(baseURL string) (modelsURL, messagesURL string) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "https://api.anthropic.com"
	}
	lower := strings.ToLower(base)
	switch {
	case strings.HasSuffix(lower, "/v1/messages"):
		prefix := base[:len(base)-len("/messages")]
		return prefix + "/models", base
	case strings.HasSuffix(lower, "/messages"):
		prefix := base[:len(base)-len("/messages")]
		return prefix + "/models", base
	case strings.HasSuffix(lower, "/v1/models"):
		prefix := base[:len(base)-len("/models")]
		return base, prefix + "/messages"
	case strings.HasSuffix(lower, "/models"):
		prefix := base[:len(base)-len("/models")]
		return base, prefix + "/messages"
	case strings.HasSuffix(lower, "/v1"):
		return base + "/models", base + "/messages"
	default:
		return base + "/v1/models", base + "/v1/messages"
	}
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type anthropicToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

type anthropicOutputConfig struct {
	Effort string `json:"effort,omitempty"`
}

type anthropicRequest struct {
	Model        string                 `json:"model"`
	MaxTokens    int                    `json:"max_tokens"`
	System       string                 `json:"system,omitempty"`
	Messages     []anthropicMessage     `json:"messages"`
	Tools        []anthropicToolSpec    `json:"tools,omitempty"`
	Stream       bool                   `json:"stream"`
	Temperature  *float64               `json:"temperature,omitempty"`
	OutputConfig *anthropicOutputConfig `json:"output_config,omitempty"`
}

func (a *HTTPAdapter) setAnthropicHeaders(req *http.Request) {
	req.Header.Set("x-api-key", a.cfg.APIKey)
	req.Header.Set("anthropic-version", anthropicAPIVersion)
}

func (a *HTTPAdapter) doAnthropicStreamChat(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResponse, time.Duration, error) {
	var systemParts []string
	var msgs []anthropicMessage
	var pendingToolResults []map[string]any

	flushToolResults := func() {
		if len(pendingToolResults) == 0 {
			return
		}
		msgs = append(msgs, anthropicMessage{
			Role:    "user",
			Content: pendingToolResults,
		})
		pendingToolResults = nil
	}

	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if strings.TrimSpace(m.Content) != "" {
				systemParts = append(systemParts, m.Content)
			}
		case "tool":
			pendingToolResults = append(pendingToolResults, map[string]any{
				"type":        "tool_result",
				"tool_use_id": m.ToolCallID,
				"content":     m.Content,
			})
		case "assistant":
			flushToolResults()
			if len(m.ToolCalls) == 0 {
				msgs = append(msgs, anthropicMessage{
					Role:    "assistant",
					Content: m.Content,
				})
			} else {
				blocks := make([]map[string]any, 0, len(m.ToolCalls)+1)
				if m.Content != "" {
					blocks = append(blocks, map[string]any{
						"type": "text",
						"text": m.Content,
					})
				}
				for _, tc := range m.ToolCalls {
					var inputObj any = map[string]any{}
					if strings.TrimSpace(tc.Arguments) != "" {
						var parsed any
						if err := json.Unmarshal([]byte(tc.Arguments), &parsed); err == nil && parsed != nil {
							inputObj = parsed
						}
					}
					blocks = append(blocks, map[string]any{
						"type":  "tool_use",
						"id":    tc.ID,
						"name":  tc.Name,
						"input": inputObj,
					})
				}
				msgs = append(msgs, anthropicMessage{
					Role:    "assistant",
					Content: blocks,
				})
			}
		default:
			flushToolResults()
			msgs = append(msgs, anthropicMessage{
				Role:    "user",
				Content: m.Content,
			})
		}
	}
	flushToolResults()

	var tools []anthropicToolSpec
	if len(req.Tools) > 0 {
		tools = make([]anthropicToolSpec, 0, len(req.Tools))
		for _, t := range req.Tools {
			schema := t.Parameters
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tools = append(tools, anthropicToolSpec{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: schema,
			})
		}
	}

	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	payload := anthropicRequest{
		Model:       req.Model,
		MaxTokens:   maxTokens,
		System:      strings.Join(systemParts, "\n\n"),
		Messages:    msgs,
		Tools:       tools,
		Stream:      true,
		Temperature: req.Temperature,
	}
	if req.ReasoningEffort != "" {
		payload.OutputConfig = &anthropicOutputConfig{Effort: req.ReasoningEffort}
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return ChatResponse{}, 0, fmt.Errorf("encode Anthropic request: %w", err)
	}

	_, messagesURL := resolveAnthropicEndpoints(a.cfg.BaseURL)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, messagesURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return ChatResponse{}, 0, fmt.Errorf("build Anthropic request: %w", err)
	}
	a.setAnthropicHeaders(httpReq)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	httpResp, err := a.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return ChatResponse{}, 0, ctx.Err()
		}
		return ChatResponse{}, 0, &Error{
			Retryable: true,
			Message:   fmt.Sprintf("Unable to connect to Anthropic service: %s", a.sanitizeText(err.Error())),
		}
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(httpResp.Body, 16*1024))
		return ChatResponse{}, parseRetryAfter(httpResp.Header.Get("Retry-After")), a.classifyHTTPError(httpResp.StatusCode, string(errBody))
	}

	ct := strings.ToLower(httpResp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "text/event-stream") {
		resp, err := parseAnthropicNonStream(httpResp.Body, onDelta)
		return resp, 0, err
	}

	resp, err := parseAnthropicSSE(ctx, httpResp.Body, onDelta)
	return resp, 0, err
}

func parseAnthropicNonStream(r io.Reader, onDelta func(string)) (ChatResponse, error) {
	var parsed struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	}
	if err := json.NewDecoder(r).Decode(&parsed); err != nil {
		return ChatResponse{}, fmt.Errorf("decode Anthropic JSON response: %w", err)
	}
	var content strings.Builder
	var toolCalls []ToolCall
	for _, blk := range parsed.Content {
		switch blk.Type {
		case "text":
			if blk.Text != "" {
				content.WriteString(blk.Text)
				if onDelta != nil {
					onDelta(blk.Text)
				}
			}
		case "tool_use":
			toolCalls = append(toolCalls, ToolCall{
				ID:        blk.ID,
				Name:      blk.Name,
				Arguments: normalizeArgs(string(blk.Input)),
			})
		case "thinking", "redacted_thinking":
		}
	}
	return ChatResponse{
		Content:      content.String(),
		ToolCalls:    toolCalls,
		FinishReason: parsed.StopReason,
	}, nil
}

func parseAnthropicSSE(ctx context.Context, r io.Reader, onDelta func(string)) (ChatResponse, error) {
	type blockAcc struct {
		kind      string
		id        string
		name      string
		inputInit string
		args      strings.Builder
	}
	blocks := map[int]*blockAcc{}
	var content strings.Builder
	var stopReason string
	var currentEvent string

	br := bufio.NewReaderSize(r, 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			return ChatResponse{}, err
		}
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(trimmed, "event:"):
				currentEvent = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
			case strings.HasPrefix(trimmed, "data:"):
				data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if data == "" {
					break
				}
				var ev struct {
					Type         string `json:"type"`
					Index        int    `json:"index"`
					ContentBlock *struct {
						Type  string          `json:"type"`
						Text  string          `json:"text"`
						ID    string          `json:"id"`
						Name  string          `json:"name"`
						Input json.RawMessage `json:"input"`
					} `json:"content_block"`
					Delta *struct {
						Type        string `json:"type"`
						Text        string `json:"text"`
						Thinking    string `json:"thinking"`
						PartialJSON string `json:"partial_json"`
						StopReason  string `json:"stop_reason"`
					} `json:"delta"`
					Error *struct {
						Type    string `json:"type"`
						Message string `json:"message"`
					} `json:"error"`
				}
				if jErr := json.Unmarshal([]byte(data), &ev); jErr == nil {
					evType := ev.Type
					if evType == "" {
						evType = currentEvent
					}
					switch evType {
					case "error":
						msg := "Anthropic stream error"
						if ev.Error != nil && ev.Error.Message != "" {
							msg = ev.Error.Message
						}
						return ChatResponse{}, &Error{Message: msg}
					case "content_block_start":
						if ev.ContentBlock != nil {
							acc := &blockAcc{
								kind: ev.ContentBlock.Type,
								id:   ev.ContentBlock.ID,
								name: ev.ContentBlock.Name,
							}
							if ev.ContentBlock.Type == "text" && ev.ContentBlock.Text != "" {
								content.WriteString(ev.ContentBlock.Text)
								if onDelta != nil {
									onDelta(ev.ContentBlock.Text)
								}
							}
							if ev.ContentBlock.Type == "tool_use" && len(ev.ContentBlock.Input) > 0 {
								raw := strings.TrimSpace(string(ev.ContentBlock.Input))
								if raw != "" && raw != "{}" && raw != "null" {
									acc.inputInit = raw
								}
							}
							blocks[ev.Index] = acc
						}
					case "content_block_delta":
						if ev.Delta != nil {
							switch ev.Delta.Type {
							case "text_delta":
								if ev.Delta.Text != "" {
									content.WriteString(ev.Delta.Text)
									if onDelta != nil {
										onDelta(ev.Delta.Text)
									}
								}
							case "input_json_delta":
								acc, ok := blocks[ev.Index]
								if !ok {
									acc = &blockAcc{kind: "tool_use"}
									blocks[ev.Index] = acc
								}
								acc.args.WriteString(ev.Delta.PartialJSON)
							case "thinking_delta", "signature_delta":
							}
						}
					case "message_delta":
						if ev.Delta != nil && ev.Delta.StopReason != "" {
							stopReason = ev.Delta.StopReason
						}
					case "message_stop":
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
			return ChatResponse{}, fmt.Errorf("read Anthropic SSE stream: %w", err)
		}
	}

	indices := make([]int, 0, len(blocks))
	for idx := range blocks {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	var toolCalls []ToolCall
	for i, idx := range indices {
		acc := blocks[idx]
		if acc.kind != "tool_use" {
			continue
		}
		id := acc.id
		if id == "" {
			id = fmt.Sprintf("toolu_%d", i+1)
		}
		args := acc.args.String()
		if strings.TrimSpace(args) == "" && acc.inputInit != "" {
			args = acc.inputInit
		}
		toolCalls = append(toolCalls, ToolCall{
			ID:        id,
			Name:      acc.name,
			Arguments: normalizeArgs(args),
		})
	}

	return ChatResponse{
		Content:      content.String(),
		ToolCalls:    toolCalls,
		FinishReason: stopReason,
	}, nil
}

func (a *HTTPAdapter) doAnthropicListModels(ctx context.Context) ([]contracts.LLMModelInfo, time.Duration, error) {
	modelsURL, _ := resolveAnthropicEndpoints(a.cfg.BaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("build Anthropic models request: %w", err)
	}
	a.setAnthropicHeaders(req)
	req.Header.Set("Accept", "application/json")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, &Error{
			Retryable: true,
			Message:   fmt.Sprintf("Unable to connect to Anthropic service: %s", a.sanitizeText(err.Error())),
		}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseRetryAfter(resp.Header.Get("Retry-After")), a.classifyHTTPError(resp.StatusCode, string(body))
	}

	rawModels, err := decodeAnthropicModelList(body)
	if err != nil {
		return nil, 0, fmt.Errorf("decode Anthropic models response: %w", err)
	}
	return a.catalog().FilterAndEnrichModels(a.cfg.Provider, rawModels, a.nowTime()), 0, nil
}

func (a *HTTPAdapter) doAnthropicPing(ctx context.Context) (PingResult, time.Duration, error) {
	modelsURL, messagesURL := resolveAnthropicEndpoints(a.cfg.BaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return PingResult{}, 0, fmt.Errorf("build Anthropic ping request: %w", err)
	}
	a.setAnthropicHeaders(req)
	req.Header.Set("Accept", "application/json")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return PingResult{}, 0, ctx.Err()
		}
		return PingResult{}, 0, &Error{
			Retryable: true,
			Message:   fmt.Sprintf("Unable to connect to Anthropic service: %s", a.sanitizeText(err.Error())),
		}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	_ = resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var filtered []contracts.LLMModelInfo
		if rawModels, err := decodeAnthropicModelList(body); err == nil {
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

	model := a.cfg.Model
	if model == "" {
		model = "claude-sonnet-5-5"
	}
	probePayload := anthropicRequest{
		Model:     model,
		MaxTokens: 1,
		Messages:  []anthropicMessage{{Role: "user", Content: "ping"}},
		Stream:    false,
	}
	probeBytes, _ := json.Marshal(probePayload)
	msgReq, err := http.NewRequestWithContext(ctx, http.MethodPost, messagesURL, bytes.NewReader(probeBytes))
	if err != nil {
		return PingResult{}, 0, fmt.Errorf("build Anthropic fallback ping request: %w", err)
	}
	a.setAnthropicHeaders(msgReq)
	msgReq.Header.Set("Content-Type", "application/json")

	msgResp, err := a.httpClient.Do(msgReq)
	if err != nil {
		if ctx.Err() != nil {
			return PingResult{}, 0, ctx.Err()
		}
		return PingResult{}, 0, &Error{
			Retryable: true,
			Message:   fmt.Sprintf("Unable to connect to Anthropic service: %s", a.sanitizeText(err.Error())),
		}
	}
	defer msgResp.Body.Close()

	msgBody, _ := io.ReadAll(io.LimitReader(msgResp.Body, 16*1024))
	if msgResp.StatusCode >= 200 && msgResp.StatusCode < 300 {
		return PingResult{StatusCode: msgResp.StatusCode}, 0, nil
	}
	return PingResult{StatusCode: msgResp.StatusCode}, parseRetryAfter(msgResp.Header.Get("Retry-After")), a.classifyHTTPError(msgResp.StatusCode, string(msgBody))
}

func decodeAnthropicModelList(body []byte) ([]contracts.LLMModelInfo, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, nil
	}
	type anthropicModelEntry struct {
		ID             string          `json:"id"`
		DisplayName    string          `json:"display_name"`
		Name           string          `json:"name"`
		CreatedAt      json.RawMessage `json:"created_at"`
		ContextWindow  int             `json:"context_window"`
		MaxInputTokens int             `json:"max_input_tokens"`
	}
	var wrapped struct {
		Data   []anthropicModelEntry `json:"data"`
		Models []anthropicModelEntry `json:"models"`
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
		name := strings.TrimSpace(e.DisplayName)
		if name == "" {
			name = strings.TrimSpace(e.Name)
		}
		ctxWin := e.ContextWindow
		if ctxWin <= 0 {
			ctxWin = e.MaxInputTokens
		}
		out = append(out, contracts.LLMModelInfo{
			ID:            strings.TrimSpace(e.ID),
			Name:          name,
			ContextWindow: ctxWin,
			CreatedAt:     parseFlexibleTimestamp(e.CreatedAt),
		})
	}
	return out, nil
}
