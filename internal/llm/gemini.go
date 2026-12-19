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
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

func resolveGeminiBaseURL(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return "https://generativelanguage.googleapis.com/v1beta"
	}
	lower := strings.ToLower(base)
	if strings.HasSuffix(lower, "/models") {
		base = strings.TrimRight(base[:len(base)-len("/models")], "/")
	}
	if u, err := url.Parse(base); err == nil && (u.Path == "" || u.Path == "/") {
		return strings.TrimRight(base, "/") + "/v1beta"
	}
	return base
}

type geminiRequest struct {
	SystemInstruction *geminiContent           `json:"systemInstruction,omitempty"`
	Contents          []geminiContent          `json:"contents"`
	Tools             []geminiToolDeclarations `json:"tools,omitempty"`
	GenerationConfig  *geminiGenerationConfig  `json:"generationConfig,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text             string                  `json:"text,omitempty"`
	FunctionCall     *geminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`
	ThoughtSignature string                  `json:"thoughtSignature,omitempty"`
}

type geminiFunctionCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

type geminiFunctionResponse struct {
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}

type geminiToolDeclarations struct {
	FunctionDeclarations []geminiFunctionDecl `json:"functionDeclarations"`
}

type geminiFunctionDecl struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parameters,omitempty"`
}

type geminiThinkingConfig struct {
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
}

type geminiGenerationConfig struct {
	MaxOutputTokens int                   `json:"maxOutputTokens,omitempty"`
	Temperature     *float64              `json:"temperature,omitempty"`
	ThinkingConfig  *geminiThinkingConfig `json:"thinkingConfig,omitempty"`
}

func cleanGeminiSchema(v any) any {
	switch val := v.(type) {
	case map[string]any:
		cleaned := make(map[string]any, len(val))
		for k, elem := range val {
			if k == "$schema" || k == "additionalProperties" {
				continue
			}
			cleaned[k] = cleanGeminiSchema(elem)
		}
		return cleaned
	case []any:
		cleaned := make([]any, len(val))
		for i, elem := range val {
			cleaned[i] = cleanGeminiSchema(elem)
		}
		return cleaned
	default:
		return v
	}
}

func (a *HTTPAdapter) doGeminiStreamChat(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResponse, time.Duration, error) {
	var systemParts []string
	var contents []geminiContent
	var pendingResponses []geminiPart
	toolIDToName := make(map[string]string)

	flushResponses := func() {
		if len(pendingResponses) == 0 {
			return
		}
		contents = append(contents, geminiContent{
			Role:  "user",
			Parts: pendingResponses,
		})
		pendingResponses = nil
	}

	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if strings.TrimSpace(m.Content) != "" {
				systemParts = append(systemParts, m.Content)
			}
		case "tool":
			toolName := strings.TrimSpace(m.ToolName)
			if toolName == "" && m.ToolCallID != "" {
				toolName = toolIDToName[m.ToolCallID]
			}
			if toolName == "" {
				toolName = "tool"
			}
			pendingResponses = append(pendingResponses, geminiPart{
				FunctionResponse: &geminiFunctionResponse{
					Name:     toolName,
					Response: map[string]any{"result": m.Content},
				},
			})
		case "assistant":
			flushResponses()
			var parts []geminiPart
			if m.Content != "" || len(m.ToolCalls) == 0 {
				parts = append(parts, geminiPart{Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				if tc.ID != "" && tc.Name != "" {
					toolIDToName[tc.ID] = tc.Name
				}
				argsObj := map[string]any{}
				if strings.TrimSpace(tc.Arguments) != "" {
					var parsed map[string]any
					if err := json.Unmarshal([]byte(tc.Arguments), &parsed); err == nil && parsed != nil {
						argsObj = parsed
					}
				}
				parts = append(parts, geminiPart{
					FunctionCall: &geminiFunctionCall{
						Name: tc.Name,
						Args: argsObj,
					},
					ThoughtSignature: tc.ThoughtSignature,
				})
			}
			contents = append(contents, geminiContent{
				Role:  "model",
				Parts: parts,
			})
		default:
			flushResponses()
			contents = append(contents, geminiContent{
				Role:  "user",
				Parts: []geminiPart{{Text: m.Content}},
			})
		}
	}
	flushResponses()

	payload := geminiRequest{
		Contents: contents,
	}
	if len(systemParts) > 0 {
		payload.SystemInstruction = &geminiContent{
			Parts: []geminiPart{{Text: strings.Join(systemParts, "\n\n")}},
		}
	}
	if len(req.Tools) > 0 {
		decls := make([]geminiFunctionDecl, 0, len(req.Tools))
		for _, t := range req.Tools {
			var params any
			if len(t.Parameters) > 0 {
				params = cleanGeminiSchema(t.Parameters)
			}
			decls = append(decls, geminiFunctionDecl{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  params,
			})
		}
		payload.Tools = []geminiToolDeclarations{{FunctionDeclarations: decls}}
	}
	if req.MaxTokens > 0 || req.Temperature != nil || req.ReasoningEffort != "" {
		payload.GenerationConfig = &geminiGenerationConfig{
			MaxOutputTokens: req.MaxTokens,
			Temperature:     req.Temperature,
		}
		if req.ReasoningEffort != "" {
			payload.GenerationConfig.ThinkingConfig = &geminiThinkingConfig{
				ThinkingLevel: strings.ToUpper(req.ReasoningEffort),
			}
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return ChatResponse{}, 0, fmt.Errorf("encode Gemini request: %w", err)
	}

	modelID := strings.TrimPrefix(strings.TrimSpace(req.Model), "models/")
	base := resolveGeminiBaseURL(a.cfg.BaseURL)
	endpoint := fmt.Sprintf("%s/models/%s:streamGenerateContent?alt=sse", base, url.PathEscape(modelID))

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return ChatResponse{}, 0, fmt.Errorf("build Gemini request: %w", err)
	}
	httpReq.Header.Set("x-goog-api-key", a.cfg.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	httpResp, err := a.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return ChatResponse{}, 0, ctx.Err()
		}
		return ChatResponse{}, 0, &Error{
			Retryable: true,
			Message:   fmt.Sprintf("Unable to connect to Gemini service: %s", a.sanitizeText(err.Error())),
		}
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(httpResp.Body, 16*1024))
		return ChatResponse{}, parseRetryAfter(httpResp.Header.Get("Retry-After")), a.classifyHTTPError(httpResp.StatusCode, string(errBody))
	}

	ct := strings.ToLower(httpResp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "text/event-stream") {
		resp, err := parseGeminiNonStream(httpResp.Body, onDelta)
		return resp, 0, err
	}

	resp, err := parseGeminiSSE(ctx, httpResp.Body, onDelta)
	return resp, 0, err
}

type geminiResponseChunk struct {
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
	Candidates []struct {
		FinishReason string `json:"finishReason"`
		Content      struct {
			Role  string `json:"role"`
			Parts []struct {
				Text             string `json:"text"`
				Thought          bool   `json:"thought"`
				ThoughtSignature string `json:"thoughtSignature"`
				FunctionCall     *struct {
					ID   string          `json:"id"`
					Name string          `json:"name"`
					Args json.RawMessage `json:"args"`
				} `json:"functionCall"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
}

type geminiStreamAccumulator struct {
	content      strings.Builder
	toolCalls    []ToolCall
	finishReason string
}

func (acc *geminiStreamAccumulator) consume(chunk geminiResponseChunk, onDelta func(string)) error {
	if chunk.Error != nil && chunk.Error.Message != "" {
		return &Error{
			StatusCode: chunk.Error.Code,
			Message:    chunk.Error.Message,
		}
	}
	if len(chunk.Candidates) == 0 {
		return nil
	}
	cand := chunk.Candidates[0]
	if cand.FinishReason != "" {
		acc.finishReason = cand.FinishReason
	}
	for _, part := range cand.Content.Parts {
		if !part.Thought && part.Text != "" {
			acc.content.WriteString(part.Text)
			if onDelta != nil {
				onDelta(part.Text)
			}
		}
		if part.FunctionCall != nil {
			id := strings.TrimSpace(part.FunctionCall.ID)
			if id == "" {
				id = fmt.Sprintf("gemini_call_%d", len(acc.toolCalls)+1)
			}
			acc.toolCalls = append(acc.toolCalls, ToolCall{
				ID:               id,
				Name:             part.FunctionCall.Name,
				Arguments:        normalizeArgs(string(part.FunctionCall.Args)),
				ThoughtSignature: part.ThoughtSignature,
			})
		}
	}
	return nil
}

func (acc *geminiStreamAccumulator) response() ChatResponse {
	return ChatResponse{
		Content:      acc.content.String(),
		ToolCalls:    acc.toolCalls,
		FinishReason: acc.finishReason,
	}
}

func parseGeminiNonStream(r io.Reader, onDelta func(string)) (ChatResponse, error) {
	body, err := io.ReadAll(io.LimitReader(r, 8*1024*1024))
	if err != nil {
		return ChatResponse{}, fmt.Errorf("read Gemini JSON response: %w", err)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ChatResponse{}, nil
	}

	var acc geminiStreamAccumulator
	if trimmed[0] == '[' {
		var chunks []geminiResponseChunk
		if err := json.Unmarshal(trimmed, &chunks); err != nil {
			return ChatResponse{}, fmt.Errorf("decode Gemini JSON array response: %w", err)
		}
		for _, ch := range chunks {
			if err := acc.consume(ch, onDelta); err != nil {
				return ChatResponse{}, err
			}
		}
		return acc.response(), nil
	}

	var single geminiResponseChunk
	if err := json.Unmarshal(trimmed, &single); err != nil {
		return ChatResponse{}, fmt.Errorf("decode Gemini JSON response: %w", err)
	}
	if err := acc.consume(single, onDelta); err != nil {
		return ChatResponse{}, err
	}
	return acc.response(), nil
}

func parseGeminiSSE(ctx context.Context, r io.Reader, onDelta func(string)) (ChatResponse, error) {
	var acc geminiStreamAccumulator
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
					var chunk geminiResponseChunk
					if jErr := json.Unmarshal([]byte(data), &chunk); jErr == nil {
						if cErr := acc.consume(chunk, onDelta); cErr != nil {
							return ChatResponse{}, cErr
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
			return ChatResponse{}, fmt.Errorf("read Gemini SSE stream: %w", err)
		}
	}
	return acc.response(), nil
}

func (a *HTTPAdapter) doGeminiListModels(ctx context.Context) ([]contracts.LLMModelInfo, time.Duration, error) {
	return a.fetchGeminiModels(ctx, 100)
}

func (a *HTTPAdapter) doGeminiPing(ctx context.Context) (PingResult, time.Duration, error) {
	base := resolveGeminiBaseURL(a.cfg.BaseURL)
	endpoint := fmt.Sprintf("%s/models?pageSize=10", base)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return PingResult{}, 0, fmt.Errorf("build Gemini ping request: %w", err)
	}
	req.Header.Set("x-goog-api-key", a.cfg.APIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return PingResult{}, 0, ctx.Err()
		}
		return PingResult{}, 0, &Error{
			Retryable: true,
			Message:   fmt.Sprintf("Unable to connect to Gemini service: %s", a.sanitizeText(err.Error())),
		}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return PingResult{StatusCode: resp.StatusCode}, parseRetryAfter(resp.Header.Get("Retry-After")), a.classifyHTTPError(resp.StatusCode, string(body))
	}

	var filtered []contracts.LLMModelInfo
	if rawModels, err := decodeGeminiModelList(body); err == nil {
		filtered = a.catalog().FilterAndEnrichModels(a.cfg.Provider, rawModels, a.nowTime())
	}
	return PingResult{
		StatusCode: resp.StatusCode,
		Models:     filtered,
	}, 0, nil
}

func (a *HTTPAdapter) fetchGeminiModels(ctx context.Context, pageSize int) ([]contracts.LLMModelInfo, time.Duration, error) {
	base := resolveGeminiBaseURL(a.cfg.BaseURL)
	endpoint := fmt.Sprintf("%s/models?pageSize=%d", base, pageSize)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("build Gemini models request: %w", err)
	}
	req.Header.Set("x-goog-api-key", a.cfg.APIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, &Error{
			Retryable: true,
			Message:   fmt.Sprintf("Unable to connect to Gemini service: %s", a.sanitizeText(err.Error())),
		}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseRetryAfter(resp.Header.Get("Retry-After")), a.classifyHTTPError(resp.StatusCode, string(body))
	}

	rawModels, err := decodeGeminiModelList(body)
	if err != nil {
		return nil, 0, fmt.Errorf("decode Gemini models response: %w", err)
	}
	return a.catalog().FilterAndEnrichModels(a.cfg.Provider, rawModels, a.nowTime()), 0, nil
}

func decodeGeminiModelList(body []byte) ([]contracts.LLMModelInfo, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var payload struct {
		Models []struct {
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName"`
			InputTokenLimit            int      `json:"inputTokenLimit"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return nil, err
	}
	out := make([]contracts.LLMModelInfo, 0, len(payload.Models))
	for _, m := range payload.Models {
		if len(m.SupportedGenerationMethods) > 0 && !containsMethod(m.SupportedGenerationMethods, "generateContent") {
			continue
		}
		id := strings.TrimPrefix(strings.TrimSpace(m.Name), "models/")
		out = append(out, contracts.LLMModelInfo{
			ID:            id,
			Name:          strings.TrimSpace(m.DisplayName),
			ContextWindow: m.InputTokenLimit,
		})
	}
	return out, nil
}

func containsMethod(methods []string, want string) bool {
	for _, m := range methods {
		if m == want {
			return true
		}
	}
	return false
}
