package llm

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

func TestCatalogSyncETag304GzipAndOfflineCacheReload(t *testing.T) {
	refNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	sampleJSON := `{
		"openai": {
			"id": "openai",
			"name": "OpenAI",
			"models": {
				"gpt-6.1-sol": {
					"id": "gpt-6.1-sol",
					"name": "GPT-6.1 Sol",
					"family": "gpt-sol",
					"attachment": true,
					"reasoning": true,
					"reasoning_options": [
						{"type": "effort", "values": ["low", "medium", "high", "max"]}
					],
					"tool_call": true,
					"interleaved": true,
					"structured_output": true,
					"temperature": false,
					"release_date": "2026-09-29",
					"modalities": {"input": ["text", "image"], "output": ["text"]},
					"limit": {"context": 1050000, "input": 922000, "output": 128000},
					"canonical_model_id": "openai/gpt-6.1-sol"
				},
				"gpt-4o-deprecated": {
					"id": "gpt-4o-deprecated",
					"name": "GPT-4o Deprecated",
					"tool_call": true,
					"status": "deprecated",
					"release_date": "2026-01-10",
					"modalities": {"input": ["text"], "output": ["text"]},
					"limit": {"context": 128000, "output": 16384}
				},
				"gpt-ancient-2023": {
					"id": "gpt-ancient-2023",
					"name": "GPT Ancient",
					"tool_call": true,
					"release_date": "2023-06-01",
					"modalities": {"input": ["text"], "output": ["text"]},
					"limit": {"context": 16384, "output": 4096}
				},
				"gpt-image-only": {
					"id": "gpt-image-only",
					"name": "GPT Image",
					"tool_call": false,
					"release_date": "2026-05-01",
					"modalities": {"input": ["text"], "output": ["image"]},
					"limit": {"context": 0, "output": 0}
				},
				"gpt-chat-notools": {
					"id": "gpt-chat-notools",
					"name": "GPT Chat No Tools",
					"tool_call": false,
					"temperature": true,
					"release_date": "2026-08-01",
					"modalities": {"input": ["text"], "output": ["text"]},
					"limit": {"context": 64000, "output": 4096}
				}
			}
		},
		"deepseek": {
			"id": "deepseek",
			"name": "DeepSeek",
			"models": {
				"deepseek-flash": {
					"id": "deepseek-flash",
					"name": "DeepSeek V4.1 Flash",
					"family": "deepseek-flash",
					"reasoning": true,
					"reasoning_options": [
						{"type": "toggle"},
						{"type": "effort", "values": ["low", "high", "max"]},
						{"type": "budget_tokens", "min": 1024, "max": 131072}
					],
					"tool_call": true,
					"interleaved": {"field": "reasoning_content"},
					"release_date": "2026-12-14",
					"modalities": {"input": ["text"], "output": ["text"]},
					"limit": {"context": 1048576, "output": 393216},
					"canonical_model_id": "deepseek/deepseek-v4.1-flash-1214"
				}
			}
		}
	}`

	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	if _, err := zw.Write([]byte(sampleJSON)); err != nil {
		t.Fatalf("gzip sample JSON: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close gzip writer: %v", err)
	}
	gzippedPayload := gzBuf.Bytes()

	var (
		hits       atomic.Int32
		saw304     atomic.Bool
		currentNow = refNow
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if gotUA := r.Header.Get("User-Agent"); gotUA != "MediaBrief/2.0" {
			t.Errorf("expected User-Agent MediaBrief/2.0, got %q", gotUA)
		}
		if r.Header.Get("If-None-Match") == `"etag-models-v1"` {
			saw304.Store(true)
			w.Header().Set("ETag", `"etag-models-v1"`)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"etag-models-v1"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(gzippedPayload)
	}))
	defer srv.Close()

	cacheDir := filepath.Join(t.TempDir(), "cache")
	cat := NewCatalog(CatalogOptions{
		Endpoint: srv.URL,
		CacheDir: cacheDir,
		Now: func() time.Time {
			return currentNow
		},
	})

	if err := cat.Sync(context.Background()); err != nil {
		t.Fatalf("first Catalog.Sync failed: %v", err)
	}
	if cat.ETag() != `"etag-models-v1"` {
		t.Fatalf("expected ETag %q, got %q", `"etag-models-v1"`, cat.ETag())
	}

	cacheFile := filepath.Join(cacheDir, "models_dev_cache.json")
	st, err := os.Stat(cacheFile)
	if err != nil {
		t.Fatalf("expected disk cache file %s: %v", cacheFile, err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("expected cache file mode 0600, got %o", st.Mode().Perm())
	}

	sol, ok := cat.ResolveModel("openai", "gpt-6.1-sol")
	if !ok {
		t.Fatalf("expected gpt-6.1-sol in synced catalog")
	}
	if sol.SupportsTemperature || !sol.ToolCall || sol.ContextWindow != 1050000 || sol.MaxInputTokens != 922000 || sol.MaxOutputTokens != 128000 {
		t.Fatalf("unexpected gpt-6.1-sol capabilities: %+v", sol)
	}
	if sol.ReasoningField != "" || !slices.Equal(sol.ReasoningEfforts, []string{"low", "medium", "high", "max"}) {
		t.Fatalf("unexpected gpt-6.1-sol reasoning fields: %+v", sol)
	}

	ds, ok := cat.ResolveModel("deepseek", "deepseek/deepseek-flash")
	if !ok {
		t.Fatalf("expected deepseek-flash via org/base fallback")
	}
	if !ds.SupportsTemperature || !ds.ReasoningToggle || ds.ReasoningField != "reasoning_content" || ds.ReasoningMinBudget != 1024 || ds.ReasoningMaxBudget != 131072 {
		t.Fatalf("unexpected deepseek-flash capabilities: %+v", ds)
	}

	noTools, ok := cat.ResolveModel("openai", "gpt-chat-notools")
	if !ok || noTools.ToolCall {
		t.Fatalf("expected gpt-chat-notools with ToolCall=false in ResolveModel, got ok=%v spec=%+v", ok, noTools)
	}
	oaiModels := cat.ProviderModels("openai")
	if len(oaiModels) != 1 || oaiModels[0].ID != "gpt-6.1-sol" {
		t.Fatalf("expected only active tool-capable gpt-6.1-sol in ProviderModels(openai), got %+v", oaiModels)
	}

	laterNow := refNow.Add(15 * time.Minute)
	currentNow = laterNow
	if err := cat.Sync(context.Background()); err != nil {
		t.Fatalf("second Catalog.Sync (304) failed: %v", err)
	}
	if !saw304.Load() || hits.Load() != 2 {
		t.Fatalf("expected second Sync to hit 304 Not Modified, saw304=%v hits=%d", saw304.Load(), hits.Load())
	}
	if !cat.FetchedAt().Equal(laterNow) {
		t.Fatalf("expected FetchedAt updated to %v on 304, got %v", laterNow, cat.FetchedAt())
	}

	offlineCat := NewCatalog(CatalogOptions{
		Endpoint: "http://127.0.0.1:1/offline",
		CacheDir: cacheDir,
	})
	if offlineCat.ETag() != `"etag-models-v1"` {
		t.Fatalf("offline catalog did not reload ETag from disk: %q", offlineCat.ETag())
	}
	if reloaded, ok := offlineCat.ResolveModel("deepseek", "deepseek-flash"); !ok || reloaded.ReasoningField != "reasoning_content" {
		t.Fatalf("offline catalog did not reload deepseek-flash capabilities: ok=%v %+v", ok, reloaded)
	}
}

func TestHTTPAdapterCapabilityShapingAndReasoningEffortAcrossProtocols(t *testing.T) {
	refNow := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	snap, err := ParseModelsDevJSON([]byte(`{
		"openai": {
			"models": {
				"gpt-6.1-sol": {
					"id": "gpt-6.1-sol",
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high", "max"]}],
					"tool_call": true,
					"temperature": false,
					"release_date": "2026-09-29",
					"modalities": {"input": ["text"], "output": ["text"]},
					"limit": {"context": 1050000, "output": 16384}
				},
				"gpt-notools": {
					"id": "gpt-notools",
					"reasoning": false,
					"tool_call": false,
					"temperature": true,
					"release_date": "2026-10-01",
					"modalities": {"input": ["text"], "output": ["text"]},
					"limit": {"context": 32000, "output": 2048}
				}
			}
		},
		"anthropic": {
			"models": {
				"claude-sonnet-5-5": {
					"id": "claude-sonnet-5-5",
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high", "xhigh", "max"]}],
					"tool_call": true,
					"temperature": false,
					"release_date": "2026-09-28",
					"modalities": {"input": ["text"], "output": ["text"]},
					"limit": {"context": 1000000, "output": 128000}
				}
			}
		},
		"google": {
			"models": {
				"gemini-4-hydrogen": {
					"id": "gemini-4-hydrogen",
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high", "xhigh"]}],
					"tool_call": true,
					"temperature": true,
					"release_date": "2026-11-12",
					"modalities": {"input": ["text"], "output": ["text"]},
					"limit": {"context": 1048576, "output": 65536}
				}
			}
		}
	}`), refNow)
	if err != nil {
		t.Fatalf("ParseModelsDevJSON failed: %v", err)
	}
	cat := NewCatalog(CatalogOptions{})
	cat.mu.Lock()
	cat.snap = *snap
	cat.mu.Unlock()

	var lastOpenAIBody map[string]any
	oaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastOpenAIBody = nil
		_ = json.NewDecoder(r.Body).Decode(&lastOpenAIBody)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer oaiSrv.Close()

	oaiAdapter := NewAdapter(Config{
		Provider:        "openai",
		Protocol:        "openai",
		BaseURL:         oaiSrv.URL + "/v1",
		APIKey:          "sk-test-oai-cap",
		Model:           "gpt-6.1-sol",
		ReasoningEffort: "HIGH",
		Catalog:         cat,
	})
	temp := 0.6
	if _, err := oaiAdapter.StreamChat(context.Background(), ChatRequest{
		Messages:    []Message{{Role: "user", Content: "hi"}},
		MaxTokens:   999999,
		Temperature: &temp,
	}, nil); err != nil {
		t.Fatalf("OpenAI StreamChat failed: %v", err)
	}
	if _, hasTemp := lastOpenAIBody["temperature"]; hasTemp {
		t.Fatalf("expected temperature stripped for temperature:false model, got %v", lastOpenAIBody)
	}
	if gotMax := int(lastOpenAIBody["max_tokens"].(float64)); gotMax != 16384 {
		t.Fatalf("expected max_tokens clamped to 16384, got %d", gotMax)
	}
	if lastOpenAIBody["reasoning_effort"] != "high" {
		t.Fatalf("expected reasoning_effort=high, got %v", lastOpenAIBody["reasoning_effort"])
	}

	if _, err := oaiAdapter.StreamChat(context.Background(), ChatRequest{
		Model:           "gpt-6.1-sol",
		Messages:        []Message{{Role: "user", Content: "hi"}},
		ReasoningEffort: "minimal",
	}, nil); err != nil {
		t.Fatalf("OpenAI StreamChat unsupported effort failed: %v", err)
	}
	if _, hasEffort := lastOpenAIBody["reasoning_effort"]; hasEffort {
		t.Fatalf("expected unsupported effort 'minimal' omitted, got %v", lastOpenAIBody["reasoning_effort"])
	}

	if _, err := oaiAdapter.StreamChat(context.Background(), ChatRequest{
		Model:    "gpt-notools",
		Messages: []Message{{Role: "user", Content: "hi"}},
		Tools:    []ToolSpec{{Name: "probe_url", Description: "probe"}},
	}, nil); err != nil {
		t.Fatalf("OpenAI StreamChat non-tool model failed: %v", err)
	}
	if _, hasTools := lastOpenAIBody["tools"]; hasTools {
		t.Fatalf("expected tools stripped for ToolCall:false model, got %v", lastOpenAIBody["tools"])
	}
	if gotMax := int(lastOpenAIBody["max_tokens"].(float64)); gotMax != 2048 {
		t.Fatalf("expected default max_tokens min(8192, 2048)=2048, got %d", gotMax)
	}

	var lastAnthropicBody map[string]any
	antSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAnthropicBody = nil
		_ = json.NewDecoder(r.Body).Decode(&lastAnthropicBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`))
	}))
	defer antSrv.Close()

	antAdapter := NewAdapter(Config{
		Provider: "anthropic",
		Protocol: "anthropic",
		BaseURL:  antSrv.URL,
		APIKey:   "sk-ant-cap-12345",
		Model:    "claude-sonnet-5-5",
		Catalog:  cat,
	})
	if _, err := antAdapter.StreamChat(context.Background(), ChatRequest{
		Messages:        []Message{{Role: "user", Content: "hi"}},
		Temperature:     &temp,
		ReasoningEffort: "max",
	}, nil); err != nil {
		t.Fatalf("Anthropic StreamChat failed: %v", err)
	}
	if _, hasTemp := lastAnthropicBody["temperature"]; hasTemp {
		t.Fatalf("expected Anthropic temperature stripped for claude-sonnet-5-5, got %v", lastAnthropicBody)
	}
	outCfg, ok := lastAnthropicBody["output_config"].(map[string]any)
	if !ok || outCfg["effort"] != "max" {
		t.Fatalf("expected Anthropic output_config={effort:max}, got %v", lastAnthropicBody["output_config"])
	}

	var lastGeminiBody map[string]any
	gemSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastGeminiBody = nil
		_ = json.NewDecoder(r.Body).Decode(&lastGeminiBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`))
	}))
	defer gemSrv.Close()

	gemAdapter := NewAdapter(Config{
		Provider: "gemini",
		Protocol: "gemini",
		BaseURL:  gemSrv.URL,
		APIKey:   "AIzaSyGeminiCapTestKey123456",
		Model:    "models/gemini-4-hydrogen",
		Catalog:  cat,
	})
	if _, err := gemAdapter.StreamChat(context.Background(), ChatRequest{
		Messages:        []Message{{Role: "user", Content: "hi"}},
		MaxTokens:       200000,
		Temperature:     &temp,
		ReasoningEffort: "high",
	}, nil); err != nil {
		t.Fatalf("Gemini StreamChat failed: %v", err)
	}
	genCfg, ok := lastGeminiBody["generationConfig"].(map[string]any)
	if !ok {
		t.Fatalf("expected Gemini generationConfig, got %v", lastGeminiBody)
	}
	if int(genCfg["maxOutputTokens"].(float64)) != 65536 {
		t.Fatalf("expected Gemini maxOutputTokens clamped to 65536, got %v", genCfg["maxOutputTokens"])
	}
	if genCfg["temperature"].(float64) != 0.6 {
		t.Fatalf("expected Gemini temperature=0.6 preserved, got %v", genCfg["temperature"])
	}
	thinkCfg, ok := genCfg["thinkingConfig"].(map[string]any)
	if !ok || thinkCfg["thinkingLevel"] != "HIGH" {
		t.Fatalf("expected Gemini thinkingConfig={thinkingLevel:HIGH}, got %v", genCfg["thinkingConfig"])
	}
}

func TestHTTPAdapterListModelsKeylessAnd404CatalogFallback(t *testing.T) {
	var catalogSyncHits atomic.Int32
	catalogSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		catalogSyncHits.Add(1)
		w.Header().Set("ETag", `"zhipu-etag-1"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"zhipuai": {
				"models": {
					"glm-5.4": {
						"id": "glm-5.4",
						"name": "GLM-5.4",
						"family": "glm",
						"reasoning": true,
						"reasoning_options": [{"type": "effort", "values": ["low", "high", "max"]}],
						"tool_call": true,
						"release_date": "2026-11-23",
						"modalities": {"input": ["text"], "output": ["text"]},
						"limit": {"context": 1000000, "output": 131072},
						"canonical_model_id": "zhipuai/glm-5.4"
					}
				}
			}
		}`))
	}))
	defer catalogSrv.Close()

	cat := NewCatalog(CatalogOptions{
		Endpoint: catalogSrv.URL,
		CacheDir: t.TempDir(),
		Now: func() time.Time {
			return time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
		},
	})

	keylessSettings := contracts.DefaultSettings()
	keylessSettings.LLMProvider = "zhipu"
	keylessSettings.LLMBaseURL = ""
	keylessSettings.LLMModel = ""
	keylessSettings.LLMAPIKey = ""
	keylessAdapter := NewAdapterFromSettingsWithCatalog(keylessSettings, cat)

	models, err := keylessAdapter.ListModels(context.Background())
	if err != nil {
		t.Fatalf("keyless ListModels via Catalog failed: %v", err)
	}
	if catalogSyncHits.Load() != 1 || len(models) != 1 || models[0].ID != "glm-5.4" || models[0].ContextWindow != 1000000 {
		t.Fatalf("unexpected keyless catalog models: hits=%d models=%+v", catalogSyncHits.Load(), models)
	}

	gateway404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer gateway404.Close()

	keyedSettings := keylessSettings
	keyedSettings.LLMBaseURL = gateway404.URL + "/api/paas/v4"
	keyedSettings.LLMAPIKey = "zhipu-live-key-12345"
	keyedAdapter := NewAdapterFromSettingsWithCatalog(keyedSettings, cat)

	fallbackModels, err := keyedAdapter.ListModels(context.Background())
	if err != nil {
		t.Fatalf("404 ListModels fallback via Catalog failed: %v", err)
	}
	if len(fallbackModels) != 1 || fallbackModels[0].ID != "glm-5.4" {
		t.Fatalf("expected glm-5.4 from 404 Catalog fallback, got %+v", fallbackModels)
	}
}

func TestCatalogProxyURLAndSetProxyURL(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.Header().Set("ETag", `"proxy-etag-1"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"deepseek": {
				"models": {
					"deepseek-flash": {
						"id": "deepseek-flash",
						"name": "DeepSeek Flash",
						"reasoning": true,
						"reasoning_options": [{"type": "effort", "values": ["low", "high", "max"]}],
						"tool_call": true,
						"release_date": "2026-12-14",
						"modalities": {"input": ["text"], "output": ["text"]},
						"limit": {"context": 1048576, "output": 393216},
						"canonical_model_id": "deepseek/deepseek-flash"
					}
				}
			}
		}`))
	}))
	defer proxySrv.Close()

	cat := NewCatalog(CatalogOptions{
		Endpoint: "http://models.dev.test.invalid/api.json",
		ProxyURL: proxySrv.URL,
		Now: func() time.Time {
			return time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
		},
	})
	if err := cat.Sync(context.Background()); err != nil {
		t.Fatalf("Sync via initial ProxyURL failed: %v", err)
	}
	if proxyHits.Load() != 1 || cat.ETag() != `"proxy-etag-1"` {
		t.Fatalf("expected 1 proxy hit and ETag, got hits=%d etag=%q", proxyHits.Load(), cat.ETag())
	}

	var secondProxyHits atomic.Int32
	secondProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondProxyHits.Add(1)
		w.Header().Set("ETag", `"proxy-etag-1"`)
		w.WriteHeader(http.StatusNotModified)
	}))
	defer secondProxy.Close()

	cat.SetProxyURL(secondProxy.URL)
	if err := cat.Sync(context.Background()); err != nil {
		t.Fatalf("Sync via SetProxyURL failed: %v", err)
	}
	if secondProxyHits.Load() != 1 {
		t.Fatalf("expected 1 hit on updated proxy, got %d", secondProxyHits.Load())
	}
}

