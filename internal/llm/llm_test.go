package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

func TestRegistryProvidersDetectionAndSettingsNormalization(t *testing.T) {
	all := Providers()
	if len(all) != 11 {
		t.Fatalf("expected 11 built-in providers, got %d", len(all))
	}

	cn := ProvidersByRegion("cn")
	global := ProvidersByRegion("global")
	if len(cn) != 6 || len(global) != 5 {
		t.Fatalf("expected 6 cn + 5 global providers, got cn=%d global=%d", len(cn), len(global))
	}

	// Verify deep copy isolation.
	all[0].Models[0] = "mutated-model"
	fresh, ok := ProviderByID(all[0].ID)
	if !ok || fresh.Models[0] == "mutated-model" {
		t.Fatalf("Providers() did not return a deep clone: %+v", fresh)
	}

	// Verify every preset model across all 11 vendors passes the 2-year latest-generation filter on 2026-12-19.
	refNow := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	for _, p := range Providers() {
		if p.ID == "" || p.NameZH == "" || p.NameEN == "" || p.BaseURL == "" || p.DefaultModel == "" {
			t.Fatalf("provider %q has empty required metadata: %+v", p.ID, p)
		}
		if !IsPresetBaseURL(p.BaseURL) {
			t.Errorf("IsPresetBaseURL(%q) = false for provider %s", p.BaseURL, p.ID)
		}
		if !IsPresetModel(p.DefaultModel) {
			t.Errorf("IsPresetModel(%q) = false for provider %s", p.DefaultModel, p.ID)
		}

		inputs := make([]contracts.LLMModelInfo, 0, len(p.Models)+1)
		inputs = append(inputs, contracts.LLMModelInfo{ID: p.DefaultModel})
		for _, m := range p.Models {
			inputs = append(inputs, contracts.LLMModelInfo{ID: m})
			if !IsPresetModel(m) {
				t.Errorf("IsPresetModel(%q) = false", m)
			}
		}
		filtered := FilterLatestGenerationModels(p.ID, inputs, refNow)
		if len(filtered) != len(p.Models) {
			t.Fatalf("provider %s preset models failed latest-gen filter: in=%v out=%+v", p.ID, p.Models, filtered)
		}
	}

	if IsPresetBaseURL("https://my-private-gateway.internal/v1") {
		t.Errorf("custom gateway URL should not match IsPresetBaseURL")
	}
	if IsPresetModel("my-finetuned-llama-70b") {
		t.Errorf("custom model should not match IsPresetModel")
	}

	// DetectProviderID across official and regional hosts.
	detectCases := []struct {
		protocol string
		baseURL  string
		want     string
	}{
		{"openai", "https://api.deepseek.com/v1", "deepseek"},
		{"openai", "https://api.deepseek.com", "deepseek"},
		{"openai", "https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen"},
		{"openai", "https://dashscope-intl.aliyuncs.com/compatible-mode/v1", "qwen"},
		{"openai", "https://cn-beijing.maas.aliyuncs.com/v1", "qwen"},
		{"openai", "https://ark.cn-beijing.volces.com/api/v3", "doubao"},
		{"openai", "https://ark.cn-shanghai.volces.com/api/v3", "doubao"},
		{"openai", "https://open.bigmodel.cn/api/paas/v4", "zhipu"},
		{"openai", "https://api.moonshot.cn/v1", "kimi"},
		{"openai", "https://api.moonshot.ai/v1", "kimi"},
		{"openai", "https://api.minimaxi.com/v1", "minimax"},
		{"openai", "https://api.minimax.io/v1", "minimax"},
		{"openai", "https://api-us.minimax.io/v1", "minimax"},
		{"openai", "https://api.openai.com/v1", "openai"},
		{"anthropic", "https://api.anthropic.com", "anthropic"},
		{"gemini", "https://generativelanguage.googleapis.com/v1beta", "gemini"},
		{"openai", "https://api.x.ai/v1", "xai"},
		{"openai", "https://api.grok.com/v1", "xai"},
		{"openai", "https://api.mistral.ai/v1", "mistral"},
		{"gemini", "", "gemini"},
		{"anthropic", "", "anthropic"},
		{"openai", "", "openai"},
		{"openai", "https://gateway.company.example/v1", "custom"},
	}
	for _, tc := range detectCases {
		if got := DetectProviderID(tc.protocol, tc.baseURL); got != tc.want {
			t.Errorf("DetectProviderID(%q, %q) = %q, want %q", tc.protocol, tc.baseURL, got, tc.want)
		}
	}

	// NormalizeSettings fills protocol, baseURL, and default model from provider ID or URL inference.
	s1 := contracts.Settings{LLMProvider: "zhipu"}
	NormalizeSettings(&s1)
	if s1.LLMProtocol != "openai" || s1.LLMBaseURL != "https://open.bigmodel.cn/api/paas/v4" || s1.LLMModel != "glm-5.4" {
		t.Fatalf("NormalizeSettings(zhipu) unexpected: %+v", s1)
	}

	s2 := contracts.Settings{LLMBaseURL: "https://api.moonshot.ai/v1"}
	NormalizeSettings(&s2)
	if s2.LLMProvider != "kimi" || s2.LLMProtocol != "openai" || s2.LLMModel != "kimi-k3.1-pro" {
		t.Fatalf("NormalizeSettings(moonshot.ai) unexpected: %+v", s2)
	}

	s3 := contracts.Settings{LLMProtocol: "gemini"}
	NormalizeSettings(&s3)
	if s3.LLMProvider != "gemini" || s3.LLMBaseURL != "https://generativelanguage.googleapis.com/v1beta" || s3.LLMModel != "gemini-4-hydrogen" {
		t.Fatalf("NormalizeSettings(gemini protocol) unexpected: %+v", s3)
	}

	s4 := contracts.Settings{}
	NormalizeSettings(&s4)
	if s4.LLMProvider != "openai" || s4.LLMProtocol != "openai" || s4.LLMBaseURL != "https://api.openai.com/v1" || s4.LLMModel != "gpt-6.1-sol" {
		t.Fatalf("NormalizeSettings(empty) unexpected: %+v", s4)
	}
}

func TestFilterLatestGenerationModelsExcludesLegacyAndNonChat(t *testing.T) {
	refNow := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	ts2024 := time.Date(2024, 7, 15, 0, 0, 0, 0, time.UTC).Unix()
	ts2026Early := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC).Unix()
	ts2026Late := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC).Unix()

	mustDrop := []contracts.LLMModelInfo{
		// Non-chat modalities
		{ID: "text-embedding-3-large"},
		{ID: "rerank-v3.5"},
		{ID: "omni-moderation-latest"},
		{ID: "babbage-002"},
		{ID: "davinci-002"},
		{ID: "text-curie-001"},
		{ID: "text-ada-001"},
		{ID: "aqa"},
		{ID: "whisper-1"},
		{ID: "tts-1-hd"},
		{ID: "gpt-4o-mini-transcribe"},
		{ID: "gpt-realtime-preview"},
		{ID: "gpt-audio-preview"},
		{ID: "cosyvoice-v2"},
		{ID: "paraformer-v2"},
		{ID: "sensevoice-v1"},
		{ID: "sambert-zhichu-v1"},
		{ID: "dall-e-3"},
		{ID: "gpt-image-1"},
		{ID: "sora-2"},
		{ID: "imagen-4.0-generate"},
		{ID: "veo-3.0-generate"},
		{ID: "grok-imagine-v1"},
		{ID: "grok-voice-preview"},
		{ID: "wan2.6-t2v"},
		{ID: "wanx-v1"},
		{ID: "doubao-seedance-2-0"},
		{ID: "doubao-seedream-3-0"},
		{ID: "seed-tts-1.0"},
		{ID: "seed-asr-1.0"},
		{ID: "cogview-4"},
		{ID: "cogvideox-5b"},
		{ID: "qwen-image-edit"},
		{ID: "qwen-tts-v1"},
		{ID: "qwen-asr-turbo"},
		{ID: "qwen-mt-plus"},
		{ID: "pixtral-12b-2409"},
		{ID: "voxtral-small-latest"},

		// Legacy families across all 11 vendors
		{ID: "gpt-3.5-turbo"},
		{ID: "gpt-4"},
		{ID: "gpt-4-turbo"},
		{ID: "gpt-4o"},
		{ID: "gpt-4o-mini"},
		{ID: "gpt-4.1-mini"},
		{ID: "gpt-4.5-preview"},
		{ID: "chatgpt-4o-latest"},
		{ID: "o1"},
		{ID: "o1-preview"},
		{ID: "o3-mini"},
		{ID: "o4-mini"},
		{ID: "claude-instant-1.2"},
		{ID: "claude-1.3"},
		{ID: "claude-2.1"},
		{ID: "claude-3-opus-20240229"},
		{ID: "claude-3-5-sonnet-20241022"},
		{ID: "claude-3-7-sonnet-20250219"},
		{ID: "gemini-1.0-pro"},
		{ID: "gemini-1.5-pro"},
		{ID: "gemini-2.0-flash"},
		{ID: "gemini-pro"},
		{ID: "gemini-ultra"},
		{ID: "chat-bison-001"},
		{ID: "text-bison-001"},
		{ID: "codechat-bison-001"},
		{ID: "gemma-2-27b-it"},
		{ID: "gemma-7b-it"},
		{ID: "gemma-2b-it"},
		{ID: "grok-1"},
		{ID: "grok-2-1212"},
		{ID: "grok-3-beta"},
		{ID: "grok-beta"},
		{ID: "grok-vision-beta"},
		{ID: "mistral-tiny"},
		{ID: "mistral-7b-instruct"},
		{ID: "mixtral-8x7b-instruct"},
		{ID: "mixtral-8x22b-instruct"},
		{ID: "open-mistral-nemo"},
		{ID: "open-mixtral-8x7b"},
		{ID: "open-codestral-mamba"},
		{ID: "deepseek-coder"},
		{ID: "deepseek-v2.5"},
		{ID: "deepseek-llm-67b-chat"},
		{ID: "deepseek-chat"},
		{ID: "deepseek-reasoner"},
		{ID: "qwen-1.8b-chat"},
		{ID: "qwen1.5-72b-chat"},
		{ID: "qwen-2-72b"},
		{ID: "qwen2-72b-instruct"},
		{ID: "qwen2.5-72b-instruct"},
		{ID: "qwen-7b-chat"},
		{ID: "qwen-14b-chat"},
		{ID: "qwen-72b-chat"},
		{ID: "qwen-turbo"},
		{ID: "qwen-long"},
		{ID: "doubao-pro-32k"},
		{ID: "doubao-lite-128k"},
		{ID: "doubao-1-5-pro-32k"},
		{ID: "skylark-pro"},
		{ID: "chatglm3-6b"},
		{ID: "glm-3-turbo"},
		{ID: "glm-4"},
		{ID: "glm-4-0520"},
		{ID: "glm-4-air"},
		{ID: "glm-4-flash"},
		{ID: "glm-4-9b"},
		{ID: "glm-4v-plus"},
		{ID: "glm-4-long"},
		{ID: "glm-4-plus"},
		{ID: "glm-4.5"},
		{ID: "moonshot-v1-128k"},
		{ID: "kimi-k1.5"},
		{ID: "kimi-k2-0711"},
		{ID: "abab6.5s-chat"},
		{ID: "minimax-text-01"},
		{ID: "minimax-m1"},
		{ID: "minimax-m2"},

		// Explicit <=2024 date slugs and CreatedAt < cutoff
		{ID: "qwen-plus-2024-09-19"},
		{ID: "mistral-large-2407"},
		{ID: "custom-chat-240806"},
		{ID: "custom-chat-241120"},
		{ID: "custom-chat-241215"},
		{ID: "custom-chat-2023-12-01"},
		{ID: "unknown-old-model", CreatedAt: ts2024},
	}

	mustKeep := []contracts.LLMModelInfo{
		{ID: "gpt-6-luna", CreatedAt: ts2026Early},
		{ID: "gpt-6.1-sol", Name: "GPT-6.1 Sol", CreatedAt: ts2026Early},
		{ID: "gpt-6.1-sol", ContextWindow: 400000}, // duplicate enriches ContextWindow
		{ID: "gpt-6.4-experimental", CreatedAt: ts2026Late},
		{ID: "doubao-seed-2-2-turbo-261215", CreatedAt: ts2026Late},
		{ID: "doubao-seed-2-1-pro-260915", CreatedAt: ts2026Early},
		{ID: "grok-4.20-0309-reasoning", CreatedAt: ts2026Early},
		{ID: "glm-5.4", CreatedAt: ts2026Late},
		{ID: "kimi-k3.1-pro", CreatedAt: ts2026Late},
		{ID: "MiniMax-M4", CreatedAt: ts2026Late},
		{ID: "qwen-plus", CreatedAt: ts2024}, // rolling current-gen alias survives old alias-creation timestamp
	}

	combined := append([]contracts.LLMModelInfo{}, mustDrop...)
	combined = append(combined, mustKeep...)

	got := FilterLatestGenerationModels("openai", combined, refNow)
	gotMap := make(map[string]contracts.LLMModelInfo, len(got))
	for _, m := range got {
		gotMap[m.ID] = m
		if m.Provider != "openai" {
			t.Errorf("expected Provider=openai stamped on %s, got %q", m.ID, m.Provider)
		}
	}

	for _, bad := range mustDrop {
		if _, exists := gotMap[bad.ID]; exists {
			t.Errorf("expected legacy/non-chat model %q to be filtered out, but it survived", bad.ID)
		}
	}

	expectedIDs := []string{
		"gpt-6.1-sol",
		"gpt-6-luna",
		"gpt-6.4-experimental",
		"doubao-seed-2-2-turbo-261215",
		"doubao-seed-2-1-pro-260915",
		"grok-4.20-0309-reasoning",
		"glm-5.4",
		"kimi-k3.1-pro",
		"MiniMax-M4",
		"qwen-plus",
	}
	if len(got) != len(expectedIDs) {
		t.Fatalf("expected %d surviving models, got %d: %+v", len(expectedIDs), len(got), got)
	}
	for _, id := range expectedIDs {
		if _, ok := gotMap[id]; !ok {
			t.Errorf("expected current-gen model %q to survive filter", id)
		}
	}

	// Curated OpenAI models ("gpt-6.1-sol", then "gpt-6-luna") must rank first in preset order!
	if got[0].ID != "gpt-6.1-sol" || got[1].ID != "gpt-6-luna" {
		t.Fatalf("expected curated models ranked first [gpt-6.1-sol, gpt-6-luna], got [%s, %s]", got[0].ID, got[1].ID)
	}
	if got[0].Name != "GPT-6.1 Sol" || got[0].ContextWindow != 400000 {
		t.Fatalf("expected duplicate metadata merge on gpt-6.1-sol, got %+v", got[0])
	}
}

func TestOpenAIAdapterCustomPathsReasoningListModelsAndPingFallback(t *testing.T) {
	// Test Doubao Ark /api/v3 path preservation, reasoning_content skipping, ListModels, and Ping.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk-ark-secret-123456" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v3/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"data": [
					{"id": "doubao-pro-32k-240828", "created": 1724803200},
					{"id": "doubao-seedance-2-0", "created": 1780000000},
					{"id": "doubao-seed-2-2-turbo-261215", "created": 1797292800, "context_length": 256000},
					{"id": "doubao-seed-evolving", "created": 1795000000, "context_window": 256000}
				]
			}`))
		case "/api/v3/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			chunks := []string{
				`{"choices":[{"delta":{"reasoning_content":"Internal chain of thought that must not appear in output."}}]}`,
				`{"choices":[{"delta":{"content":"Hello from "}}]}`,
				`{"choices":[{"delta":{"content":"Doubao Ark!"}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_ark_1","type":"function","function":{"name":"probe_url","arguments":"{\"url\":\"https://bilibili.com/v/1\"}"}}]},"finish_reason":"tool_calls"}]}`,
			}
			for _, c := range chunks {
				fmt.Fprintf(w, "data: %s\n\n", c)
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
		default:
			t.Errorf("unexpected path on /api/v3 server: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	adapter := NewAdapter(Config{
		Provider: "doubao",
		Protocol: "openai",
		BaseURL:  srv.URL + "/api/v3",
		APIKey:   "sk-ark-secret-123456",
		Model:    "doubao-seed-evolving",
	})

	models, err := adapter.ListModels(context.Background())
	if err != nil {
		t.Fatalf("OpenAI ListModels(/api/v3) failed: %v", err)
	}
	if len(models) != 2 || models[0].ID != "doubao-seed-evolving" || models[1].ID != "doubao-seed-2-2-turbo-261215" {
		t.Fatalf("unexpected filtered Doubao models: %+v", models)
	}

	var deltas strings.Builder
	resp, err := adapter.StreamChat(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "Probe Bilibili"}},
	}, func(d string) {
		deltas.WriteString(d)
	})
	if err != nil {
		t.Fatalf("OpenAI StreamChat(/api/v3) failed: %v", err)
	}
	if resp.Content != "Hello from Doubao Ark!" || deltas.String() != "Hello from Doubao Ark!" {
		t.Fatalf("reasoning_content leaked or unexpected content: resp=%q deltas=%q", resp.Content, deltas.String())
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Name != "probe_url" {
		t.Fatalf("unexpected tool calls: %+v", resp.ToolCalls)
	}

	// Test Zhipu /api/paas/v4 Ping fallback when GET /models returns 404.
	var sawFallbackChat atomic.Bool
	zhipuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/paas/v4/models":
			http.NotFound(w, r)
		case "/api/paas/v4/chat/completions":
			sawFallbackChat.Store(true)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["model"] != "glm-5.4" {
				t.Errorf("expected fallback model glm-5.4, got %v", body["model"])
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"length"}]}`))
		default:
			t.Errorf("unexpected Zhipu path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer zhipuSrv.Close()

	zhipuAdapter := NewAdapter(Config{
		Provider: "zhipu",
		Protocol: "openai",
		BaseURL:  zhipuSrv.URL + "/api/paas/v4",
		APIKey:   "zhipu-key-123456",
	})
	pingRes, err := zhipuAdapter.Ping(context.Background())
	if err != nil {
		t.Fatalf("Zhipu Ping 404 fallback failed: %v", err)
	}
	if !sawFallbackChat.Load() || pingRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 404 /models -> 200 /chat/completions fallback, got %+v", pingRes)
	}

	// Bare host without path appends /v1 automatically.
	modelsURL, chatURL := resolveOpenAIEndpoints("http://127.0.0.1:8080", "custom")
	if modelsURL != "http://127.0.0.1:8080/v1/models" || chatURL != "http://127.0.0.1:8080/v1/chat/completions" {
		t.Fatalf("bare host did not resolve to /v1: models=%s chat=%s", modelsURL, chatURL)
	}
}

func TestAnthropicAdapterThinkingListModelsAndPingFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "sk-ant-live-key-12345" || r.Header.Get("anthropic-version") != "2023-06-01" {
			http.Error(w, "bad headers", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"data": [
					{"id": "claude-3-5-sonnet-20241022", "display_name": "Claude 3.5 Sonnet", "created_at": "2024-10-22T00:00:00Z"},
					{"id": "claude-opus-5-5", "display_name": "Claude Opus 5.5", "created_at": "2026-10-01T00:00:00Z"},
					{"id": "claude-sonnet-5-5", "display_name": "Claude Sonnet 5.5", "created_at": "2026-09-15T00:00:00Z"}
				]
			}`))
		case "/v1/messages":
			var reqBody struct {
				System   string             `json:"system"`
				Messages []anthropicMessage `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			if reqBody.System != "System instruction" {
				t.Errorf("expected extracted system prompt, got %q", reqBody.System)
			}
			// Verify two consecutive tool messages were merged into one user turn with 2 tool_result blocks.
			if len(reqBody.Messages) == 3 {
				blocks, ok := reqBody.Messages[2].Content.([]any)
				if !ok || len(blocks) != 2 {
					t.Errorf("expected 2 merged tool_result blocks in user turn, got %#v", reqBody.Messages[2].Content)
				}
			}

			w.Header().Set("Content-Type", "text/event-stream")
			events := []string{
				`event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}` + "\n\n",
				`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Secret thinking steps..."}}` + "\n\n",
				`event: content_block_stop` + "\n" + `data: {"type":"content_block_stop","index":0}` + "\n\n",
				`event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}` + "\n\n",
				`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Clean answer."}}` + "\n\n",
				`event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_55","name":"fetch_subtitles","input":{}}}` + "\n\n",
				`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"url\":\"https://youtu.be/1\"}"}}` + "\n\n",
				`event: message_delta` + "\n" + `data: {"type":"message_delta","delta":{"stop_reason":"tool_use"}}` + "\n\n",
				`event: message_stop` + "\n" + `data: {"type":"message_stop"}` + "\n\n",
			}
			for _, ev := range events {
				_, _ = w.Write([]byte(ev))
			}
		default:
			t.Errorf("unexpected Anthropic path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	adapter := NewAdapter(Config{
		Provider: "anthropic",
		Protocol: "anthropic",
		BaseURL:  srv.URL,
		APIKey:   "sk-ant-live-key-12345",
		Model:    "claude-sonnet-5-5",
	})

	models, err := adapter.ListModels(context.Background())
	if err != nil {
		t.Fatalf("Anthropic ListModels failed: %v", err)
	}
	if len(models) != 2 || models[0].ID != "claude-sonnet-5-5" || models[1].ID != "claude-opus-5-5" {
		t.Fatalf("expected filtered & sorted Anthropic 5.5 models, got %+v", models)
	}

	var streamed strings.Builder
	resp, err := adapter.StreamChat(context.Background(), ChatRequest{
		Messages: []Message{
			{Role: "system", Content: "System instruction"},
			{Role: "user", Content: "Inspect"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{
					{ID: "t1", Name: "probe_url", Arguments: `{"url":"a"}`},
					{ID: "t2", Name: "list_cookie_browsers", Arguments: `{}`},
				},
			},
			{Role: "tool", ToolCallID: "t1", Content: `{"ok":1}`},
			{Role: "tool", ToolCallID: "t2", Content: `{"browsers":["chrome"]}`},
		},
	}, func(d string) {
		streamed.WriteString(d)
	})
	if err != nil {
		t.Fatalf("Anthropic StreamChat failed: %v", err)
	}
	if resp.Content != "Clean answer." || streamed.String() != "Clean answer." {
		t.Fatalf("thinking delta leaked or wrong text: resp=%q streamed=%q", resp.Content, streamed.String())
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "toolu_55" || resp.ToolCalls[0].Name != "fetch_subtitles" {
		t.Fatalf("unexpected Anthropic tool calls: %+v", resp.ToolCalls)
	}

	// Verify /anthropic prefix and 405 Ping fallback to POST /anthropic/v1/messages.
	var sawFallbackMessages atomic.Bool
	compatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/anthropic/v1/models":
			w.WriteHeader(http.StatusMethodNotAllowed)
		case "/anthropic/v1/messages":
			sawFallbackMessages.Store(true)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"pong"}],"stop_reason":"end_turn"}`))
		default:
			t.Errorf("unexpected compat Anthropic path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer compatSrv.Close()

	compatAdapter := NewAdapter(Config{
		Protocol: "anthropic",
		BaseURL:  compatSrv.URL + "/anthropic",
		APIKey:   "sk-compat-key",
	})
	pingRes, err := compatAdapter.Ping(context.Background())
	if err != nil || !sawFallbackMessages.Load() || pingRes.StatusCode != http.StatusOK {
		t.Fatalf("expected Anthropic 405 -> /anthropic/v1/messages fallback, got res=%+v err=%v", pingRes, err)
	}
}

func TestGeminiAdapterStreamingThoughtSignatureToolsListModelsAndPing(t *testing.T) {
	var chatTurn int32
	geminiKey := "AIzaSyTestGeminiSecretKey123456"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Ensure API key is NEVER placed in query string.
		if strings.Contains(r.URL.RawQuery, geminiKey) || r.URL.Query().Get("key") != "" {
			t.Errorf("Gemini API key must never appear in URL query: %s", r.URL.String())
		}
		if got := r.Header.Get("x-goog-api-key"); got != geminiKey {
			http.Error(w, "invalid x-goog-api-key", http.StatusUnauthorized)
			return
		}

		switch r.URL.Path {
		case "/v1beta/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"models": [
					{
						"name": "models/text-embedding-004",
						"displayName": "Text Embedding 004",
						"supportedGenerationMethods": ["embedContent"]
					},
					{
						"name": "models/gemini-1.5-pro",
						"displayName": "Gemini 1.5 Pro",
						"inputTokenLimit": 2097152,
						"supportedGenerationMethods": ["generateContent"]
					},
					{
						"name": "models/gemini-2.0-flash",
						"displayName": "Gemini 2.0 Flash",
						"inputTokenLimit": 1048576,
						"supportedGenerationMethods": ["generateContent"]
					},
					{
						"name": "models/imagen-3.0-generate-002",
						"displayName": "Imagen 3",
						"supportedGenerationMethods": ["predict"]
					},
					{
						"name": "models/gemini-4-neon",
						"displayName": "Gemini 4 Neon",
						"inputTokenLimit": 2097152,
						"supportedGenerationMethods": ["generateContent", "countTokens"]
					},
					{
						"name": "models/gemini-4-hydrogen",
						"displayName": "Gemini 4 Hydrogen",
						"inputTokenLimit": 2097152,
						"supportedGenerationMethods": ["generateContent", "countTokens"]
					}
				]
			}`))

		case "/v1beta/models/gemini-4-hydrogen:streamGenerateContent":
			if r.URL.Query().Get("alt") != "sse" {
				t.Errorf("expected alt=sse query param, got %s", r.URL.RawQuery)
			}
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatalf("decode Gemini request: %v", err)
			}
			rawJSON, _ := json.Marshal(payload)
			if strings.Contains(string(rawJSON), "$schema") || strings.Contains(string(rawJSON), "additionalProperties") {
				t.Errorf("Gemini tool schema was not cleaned of $schema/additionalProperties: %s", string(rawJSON))
			}

			n := atomic.AddInt32(&chatTurn, 1)
			if n == 1 {
				w.Header().Set("Content-Type", "text/event-stream")
				chunks := []string{
					`{"candidates":[{"content":{"role":"model","parts":[{"text":"Internal Gemini thought...","thought":true}]}}]}`,
					`{"candidates":[{"content":{"role":"model","parts":[{"text":"Probing URL now."}]}}]}`,
					`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"probe_url","args":{"url":"https://youtube.com/watch?v=gem1"}},"thoughtSignature":"sig_opaque_token_42"}]},"finishReason":"STOP"}]}`,
				}
				for _, c := range chunks {
					fmt.Fprintf(w, "data: %s\n\n", c)
				}
				return
			}

			// Turn 2: verify thoughtSignature was preserved on model functionCall part
			// and consecutive tool results were correlated by ToolCallID -> functionResponse.name!
			if !strings.Contains(string(rawJSON), `"thoughtSignature":"sig_opaque_token_42"`) {
				t.Errorf("second turn missing preserved thoughtSignature: %s", string(rawJSON))
			}
			if !strings.Contains(string(rawJSON), `"functionResponse":{"name":"probe_url"`) {
				t.Errorf("second turn missing correlated functionResponse name probe_url: %s", string(rawJSON))
			}

			// Exercise application/json array fallback on Turn 2.
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"candidates":[{"content":{"role":"model","parts":[{"text":"Hidden thought 2","thought":true}]}}]},
				{"candidates":[{"content":{"role":"model","parts":[{"text":"Subtitles confirmed."}]},"finishReason":"STOP"}]}
			]`))

		default:
			t.Errorf("unexpected Gemini path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Use bare host URL to verify /v1beta auto-resolution.
	adapter := NewAdapter(Config{
		Provider: "gemini",
		Protocol: "gemini",
		BaseURL:  srv.URL,
		APIKey:   geminiKey,
		Model:    "models/gemini-4-hydrogen",
	})

	models, err := adapter.ListModels(context.Background())
	if err != nil {
		t.Fatalf("Gemini ListModels failed: %v", err)
	}
	if len(models) != 2 || models[0].ID != "gemini-4-hydrogen" || models[1].ID != "gemini-4-neon" {
		t.Fatalf("unexpected filtered Gemini models: %+v", models)
	}
	if models[0].ContextWindow != 2097152 {
		t.Fatalf("expected ContextWindow=2097152, got %d", models[0].ContextWindow)
	}

	pingRes, err := adapter.Ping(context.Background())
	if err != nil || pingRes.StatusCode != http.StatusOK || len(pingRes.Models) != 2 {
		t.Fatalf("Gemini Ping failed: res=%+v err=%v", pingRes, err)
	}

	toolSpecs := []ToolSpec{
		{
			Name:        "probe_url",
			Description: "Probe media URL",
			Parameters: map[string]any{
				"$schema":              "https://json-schema.org/draft/2020-12/schema",
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"url": map[string]any{
						"type":                 "string",
						"additionalProperties": false,
					},
				},
			},
		},
	}

	var deltas1 strings.Builder
	resp1, err := adapter.StreamChat(context.Background(), ChatRequest{
		Messages: []Message{
			{Role: "system", Content: "You are concise."},
			{Role: "user", Content: "Check https://youtube.com/watch?v=gem1"},
		},
		Tools: toolSpecs,
	}, func(d string) {
		deltas1.WriteString(d)
	})
	if err != nil {
		t.Fatalf("Gemini Turn 1 failed: %v", err)
	}
	if resp1.Content != "Probing URL now." || deltas1.String() != "Probing URL now." {
		t.Fatalf("thought part leaked or unexpected Gemini text: resp=%q deltas=%q", resp1.Content, deltas1.String())
	}
	if len(resp1.ToolCalls) != 1 || resp1.ToolCalls[0].Name != "probe_url" || resp1.ToolCalls[0].ThoughtSignature != "sig_opaque_token_42" {
		t.Fatalf("expected probe_url tool call with thoughtSignature, got %+v", resp1.ToolCalls)
	}

	// Turn 2: omit ToolName on tool message to prove correlation from preceding assistant ToolCalls by ToolCallID!
	resp2, err := adapter.StreamChat(context.Background(), ChatRequest{
		Messages: []Message{
			{Role: "system", Content: "You are concise."},
			{Role: "user", Content: "Check https://youtube.com/watch?v=gem1"},
			{Role: "assistant", Content: resp1.Content, ToolCalls: resp1.ToolCalls},
			{Role: "tool", ToolCallID: resp1.ToolCalls[0].ID, Content: `{"subtitle_langs":["en"]}`},
		},
		Tools: toolSpecs,
	}, nil)
	if err != nil {
		t.Fatalf("Gemini Turn 2 failed: %v", err)
	}
	if resp2.Content != "Subtitles confirmed." {
		t.Fatalf("unexpected Turn 2 content: %q", resp2.Content)
	}
}

func TestRetryAfterAndSecretRedactionAcrossKeyFormats(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&attempts, 1)
		switch n {
		case 1:
			w.Header().Set("Retry-After", "0.01")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit"}}`))
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`service temporarily unavailable`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-6.1-sol"}]}`))
		}
	}))
	defer srv.Close()

	adapter := NewAdapter(Config{
		Provider:       "openai",
		Protocol:       "openai",
		BaseURL:        srv.URL + "/v1",
		APIKey:         "sk-retry-key-12345678",
		MaxRetries:     2,
		RetryBaseDelay: 5 * time.Millisecond,
	})
	models, err := adapter.ListModels(context.Background())
	if err != nil || len(models) != 1 || atomic.LoadInt32(&attempts) != 3 {
		t.Fatalf("expected ListModels recovery after 429+503, got models=%+v attempts=%d err=%v", models, attempts, err)
	}

	// Verify secrets (literal key, sk-..., AIza..., Bearer, x-api-key, x-goog-api-key) never leak in errors.
	googleKey := "AIzaSySuperSecretGeminiToken998877"
	skKey := "sk-proj-UltraSecretOpenAIToken554433"
	customKey := "zhipu.custom.jwt.secret.token"

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		msg := fmt.Sprintf(
			`{"error":{"message":"leaked %s and %s and %s and Bearer tok_987654321 and x-goog-api-key=%s and x-api-key: %s"}}`,
			customKey, skKey, googleKey, googleKey, skKey,
		)
		_, _ = w.Write([]byte(msg))
	}))
	defer errSrv.Close()

	errAdapter := NewAdapter(Config{
		Protocol: "gemini",
		BaseURL:  errSrv.URL + "/v1beta",
		APIKey:   customKey,
		Model:    "gemini-4-hydrogen",
	})
	_, err = errAdapter.StreamChat(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	}, nil)
	if err == nil {
		t.Fatalf("expected HTTP 400 error")
	}
	var llmErr *Error
	if !errors.As(err, &llmErr) || llmErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected *llm.Error with status 400, got %T %v", err, err)
	}
	errText := err.Error()
	for _, secret := range []string{customKey, skKey, googleKey, "tok_987654321"} {
		if strings.Contains(errText, secret) {
			t.Fatalf("secret %q leaked into error message: %s", secret, errText)
		}
	}
}
