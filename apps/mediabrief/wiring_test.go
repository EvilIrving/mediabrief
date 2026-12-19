package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/asr"
	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
	"github.com/EvilIrving/mediabrief/internal/pipeline"
	"github.com/EvilIrving/mediabrief/internal/runtimekit"
)

func TestRealBackendEndToEndLocalTextAndArtifacts(t *testing.T) {
	tmp := t.TempDir()
	dirs := runtimekit.AppDirs{
		ConfigDir:      filepath.Join(tmp, "config"),
		DataDir:        filepath.Join(tmp, "data"),
		SessionsDir:    filepath.Join(tmp, "data", "sessions"),
		ArtifactsDir:   filepath.Join(tmp, "data", "artifacts"),
		ToolsDir:       filepath.Join(tmp, "data", "tools"),
		ModelsDir:      filepath.Join(tmp, "data", "models"),
		LogsDir:        filepath.Join(tmp, "data", "logs"),
		TracesDir:      filepath.Join(tmp, "data", "traces"),
		CheckpointsDir: filepath.Join(tmp, "data", "checkpoints"),
	}
	b, err := NewRealBackend(dirs)
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}

	// Verify platform ASR engine discovery works cleanly.
	engines := b.ListASREngines(context.Background())
	if len(engines) == 0 {
		t.Fatal("expected at least one platform ASR engine")
	}

	// Verify local subtitle/text file flows through deterministic fast-path and
	// writes Brief-compatible artifacts + RunTrace + DiagJournal.
	samplePath := filepath.Join(tmp, "sample.srt")
	srt := "1\n00:00:01,000 --> 00:00:04,000\nMediaBrief Agent extracts transcripts cleanly.\n\n2\n00:00:04,500 --> 00:00:08,000\nThen hands off to the summary pipeline.\n"
	if err := os.WriteFile(samplePath, []byte(srt), 0o644); err != nil {
		t.Fatal(err)
	}

	sess := &contracts.Session{
		ID:             "sess-e2e-1",
		Title:          "sample.srt",
		Status:         contracts.StatusIdle,
		OutputLanguage: "zh",
		SummaryMode:    "standard",
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}

	var events []UIEvent
	b.SendUserMessage(context.Background(), sess, "", samplePath, func(ev UIEvent) {
		events = append(events, ev)
	})

	var sawBundle, sawSummaryDone bool
	var artDir string
	for _, ev := range events {
		if ev.Kind == EventBundleReady && ev.Bundle != nil {
			sawBundle = true
			artDir = ev.Bundle.ArtifactDir
		}
		if ev.Kind == EventSummaryDone {
			sawSummaryDone = true
		}
	}
	if !sawBundle || !sawSummaryDone {
		t.Fatalf("expected bundle + summary done events, got %+v", events)
	}

	// Verify Brief-compatible artifact files exist on disk.
	for _, name := range []string{"source.txt", "segments.json", "meta.json", "summary.md", "transcript.md"} {
		p := filepath.Join(artDir, name)
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("missing artifact %s: %v", name, err)
		}
		if strings.TrimSpace(string(data)) == "" {
			t.Fatalf("empty artifact %s", name)
		}
	}

	// Verify RunTrace and DiagJournal were persisted.
	traces, err := os.ReadDir(dirs.TracesDir)
	if err != nil || len(traces) == 0 {
		t.Fatalf("expected run trace file in %s, err=%v", dirs.TracesDir, err)
	}
	if _, err := os.Stat(b.diag.LogPath()); err != nil {
		t.Fatalf("expected diag journal at %s: %v", b.diag.LogPath(), err)
	}
}

func TestRealBackendDefaultCookiePathTestLLMAndDownloadModel(t *testing.T) {
	if got := formatDefaultCookiePath("darwin", ""); got != "~/Library/Application Support/MediaBrief/cookies.txt" {
		t.Fatalf("unexpected darwin default cookie path: %q", got)
	}
	if got := formatDefaultCookiePath("windows", ""); got != `%APPDATA%\MediaBrief\cookies.txt` {
		t.Fatalf("unexpected windows default cookie path: %q", got)
	}

	tmp := t.TempDir()
	dirs := runtimekit.AppDirs{
		ConfigDir:      filepath.Join(tmp, "config"),
		DataDir:        filepath.Join(tmp, "data"),
		SessionsDir:    filepath.Join(tmp, "data", "sessions"),
		ArtifactsDir:   filepath.Join(tmp, "data", "artifacts"),
		ToolsDir:       filepath.Join(tmp, "data", "tools"),
		ModelsDir:      filepath.Join(tmp, "data", "models"),
		LogsDir:        filepath.Join(tmp, "data", "logs"),
		TracesDir:      filepath.Join(tmp, "data", "traces"),
		CheckpointsDir: filepath.Join(tmp, "data", "checkpoints"),
	}
	b, err := NewRealBackend(dirs)
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}
	if got := b.DefaultCookiePath(); !strings.HasSuffix(got, filepath.Join("config", "cookies.txt")) {
		t.Fatalf("expected DefaultCookiePath under config dir, got %q", got)
	}

	// OpenAI-compatible /models test server.
	var sawOpenAIAuth string
	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		sawOpenAIAuth = r.Header.Get("Authorization")
		if sawOpenAIAuth == "Bearer sk-bad-secret" {
			http.Error(w, "invalid key sk-bad-secret", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer openAISrv.Close()

	msg, err := b.TestLLMConnection(context.Background(), contracts.Settings{
		LLMProtocol: "openai",
		LLMBaseURL:  openAISrv.URL + "/v1",
		LLMAPIKey:   "sk-good",
		LLMModel:    "gpt-6.1-sol",
	})
	if err != nil || !strings.Contains(msg, "HTTP 200") || sawOpenAIAuth != "Bearer sk-good" {
		t.Fatalf("expected OpenAI connection success, msg=%q err=%v auth=%q", msg, err, sawOpenAIAuth)
	}

	_, err = b.TestLLMConnection(context.Background(), contracts.Settings{
		LLMProtocol: "openai",
		LLMBaseURL:  openAISrv.URL + "/v1",
		LLMAPIKey:   "sk-bad-secret",
	})
	if err == nil || strings.Contains(err.Error(), "sk-bad-secret") {
		t.Fatalf("expected sanitized auth error without secret leak, got %v", err)
	}

	// Anthropic /v1/models 404 fallback to POST /v1/messages.
	var sawAnthropicKey, sawAnthropicVer string
	anthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAnthropicKey = r.Header.Get("x-api-key")
		sawAnthropicVer = r.Header.Get("anthropic-version")
		if r.URL.Path == "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/messages" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"msg_1"}`))
			return
		}
		http.Error(w, "unexpected", http.StatusBadRequest)
	}))
	defer anthSrv.Close()

	msg, err = b.TestLLMConnection(context.Background(), contracts.Settings{
		LLMProtocol: "anthropic",
		LLMBaseURL:  anthSrv.URL,
		LLMAPIKey:   "sk-ant-ok",
		LLMModel:    "claude-sonnet-5-5",
	})
	if err != nil || !strings.Contains(msg, "HTTP 200") || sawAnthropicKey != "sk-ant-ok" || sawAnthropicVer != "2023-06-01" {
		t.Fatalf("expected Anthropic connection success, msg=%q err=%v key=%q ver=%q", msg, err, sawAnthropicKey, sawAnthropicVer)
	}

	// RealBackend.DownloadASRModel downloads via ModelManager into ModelsDir.
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("fake-ggml-model-payload"))
	}))
	defer modelSrv.Close()

	b.models.Catalog = []asr.ModelSpec{
		{
			ID:             "small-q5_0",
			Name:           "Small",
			Filename:       "ggml-small-q5_0.bin",
			ModelScopeURL:  modelSrv.URL + "/ggml-small-q5_0.bin",
			HuggingFaceURL: modelSrv.URL + "/ggml-small-q5_0.bin",
		},
	}
	savedPath, err := b.DownloadASRModel(context.Background(), "small-q5_0", "modelscope")
	if err != nil {
		t.Fatalf("DownloadASRModel: %v", err)
	}
	data, err := os.ReadFile(savedPath)
	if err != nil || string(data) != "fake-ggml-model-payload" {
		t.Fatalf("unexpected downloaded model file %s: err=%v data=%q", savedPath, err, string(data))
	}
}

func TestRealBackendListLLMModelsAndGeminiNativeProtocol(t *testing.T) {
	tmp := t.TempDir()
	dirs := runtimekit.AppDirs{
		ConfigDir:      filepath.Join(tmp, "config"),
		DataDir:        filepath.Join(tmp, "data"),
		SessionsDir:    filepath.Join(tmp, "data", "sessions"),
		ArtifactsDir:   filepath.Join(tmp, "data", "artifacts"),
		ToolsDir:       filepath.Join(tmp, "data", "tools"),
		ModelsDir:      filepath.Join(tmp, "data", "models"),
		LogsDir:        filepath.Join(tmp, "data", "logs"),
		TracesDir:      filepath.Join(tmp, "data", "traces"),
		CheckpointsDir: filepath.Join(tmp, "data", "checkpoints"),
	}
	b, err := NewRealBackend(dirs)
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}
	b.catalog = llm.DefaultCatalog()

	if _, err := b.ListLLMModels(context.Background(), contracts.Settings{
		LLMProvider: "custom",
		LLMProtocol: "openai",
	}); err == nil {
		t.Fatal("expected custom ListLLMModels without Base URL to fail")
	}
	if _, err := b.ListLLMModels(context.Background(), contracts.Settings{
		LLMProvider: "custom",
		LLMProtocol: "openai",
		LLMBaseURL:  "https://my-private.gateway/v1",
	}); err == nil {
		t.Fatal("expected custom ListLLMModels without API key to fail")
	}
	if builtInKeyless, err := b.ListLLMModels(context.Background(), contracts.Settings{
		LLMProvider: "openai",
		LLMProtocol: "openai",
	}); err != nil || len(builtInKeyless) == 0 {
		t.Fatalf("expected built-in keyless ListLLMModels to succeed via catalog, len=%d err=%v", len(builtInKeyless), err)
	}

	// 1. OpenAI-compatible ListLLMModels filters legacy 2024 & non-chat models.
	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-openai-2026" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[
			{"id":"gpt-4o","created":1715367049},
			{"id":"text-embedding-3-large","created":1705953180},
			{"id":"gpt-6.3-astra","created":1792000000}
		]}`))
	}))
	defer openAISrv.Close()

	oaiModels, err := b.ListLLMModels(context.Background(), contracts.Settings{
		LLMProvider: "openai",
		LLMProtocol: "openai",
		LLMBaseURL:  openAISrv.URL + "/v1",
		LLMAPIKey:   "sk-openai-2026",
	})
	if err != nil {
		t.Fatalf("OpenAI ListLLMModels: %v", err)
	}
	if len(oaiModels) != 1 || oaiModels[0].ID != "gpt-6.3-astra" {
		t.Fatalf("expected only gpt-6.3-astra after filtering gpt-4o & embedding, got %+v", oaiModels)
	}

	// 2. Anthropic ListLLMModels filters legacy claude-3-5-sonnet-20241022 and keeps claude-sonnet-5-5.
	anthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("x-api-key") != "sk-ant-2026" || r.Header.Get("anthropic-version") == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[
			{"id":"claude-3-5-sonnet-20241022","created_at":"2024-10-22T00:00:00Z"},
			{"id":"claude-sonnet-5-5","created_at":"2026-08-15T00:00:00Z"}
		]}`))
	}))
	defer anthSrv.Close()

	anthModels, err := b.ListLLMModels(context.Background(), contracts.Settings{
		LLMProvider: "anthropic",
		LLMProtocol: "anthropic",
		LLMBaseURL:  anthSrv.URL,
		LLMAPIKey:   "sk-ant-2026",
	})
	if err != nil {
		t.Fatalf("Anthropic ListLLMModels: %v", err)
	}
	if len(anthModels) != 1 || anthModels[0].ID != "claude-sonnet-5-5" {
		t.Fatalf("expected only claude-sonnet-5-5 after filtering 2024 model, got %+v", anthModels)
	}

	// 3. Native Google Gemini /v1beta/models with x-goog-api-key (Ping + ListLLMModels + secret redaction).
	var sawGoogKey string
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models" {
			http.NotFound(w, r)
			return
		}
		sawGoogKey = r.Header.Get("x-goog-api-key")
		if sawGoogKey != "AIzaSyGoodGeminiKey2026" {
			http.Error(w, `{"error":{"message":"bad key `+sawGoogKey+`"}}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[
			{"name":"models/gemini-1.5-pro","displayName":"Gemini 1.5 Pro","supportedGenerationMethods":["generateContent"]},
			{"name":"models/text-embedding-004","displayName":"Embedding","supportedGenerationMethods":["embedContent"]},
			{"name":"models/gemini-4-carbon","displayName":"Gemini 4 Carbon","inputTokenLimit":2097152,"supportedGenerationMethods":["generateContent"]}
		]}`))
	}))
	defer geminiSrv.Close()

	pingMsg, err := b.TestLLMConnection(context.Background(), contracts.Settings{
		LLMProvider: "gemini",
		LLMProtocol: "gemini",
		LLMBaseURL:  geminiSrv.URL + "/v1beta",
		LLMAPIKey:   "AIzaSyGoodGeminiKey2026",
		LLMModel:    "gemini-4-hydrogen",
	})
	if err != nil || !strings.Contains(pingMsg, "HTTP 200") || sawGoogKey != "AIzaSyGoodGeminiKey2026" {
		t.Fatalf("expected Gemini TestLLMConnection success, msg=%q err=%v key=%q", pingMsg, err, sawGoogKey)
	}

	if _, err := b.TestLLMConnection(context.Background(), contracts.Settings{
		LLMProvider: "gemini",
		LLMProtocol: "gemini",
		LLMBaseURL:  geminiSrv.URL + "/v1beta",
		LLMAPIKey:   "AIzaSyBadGeminiSecret9999",
	}); err == nil || strings.Contains(err.Error(), "AIzaSyBadGeminiSecret9999") {
		t.Fatalf("expected sanitized Gemini auth error, got %v", err)
	}

	gemModels, err := b.ListLLMModels(context.Background(), contracts.Settings{
		LLMProvider: "gemini",
		LLMProtocol: "gemini",
		LLMBaseURL:  geminiSrv.URL + "/v1beta",
		LLMAPIKey:   "AIzaSyGoodGeminiKey2026",
	})
	if err != nil {
		t.Fatalf("Gemini ListLLMModels: %v", err)
	}
	if len(gemModels) != 1 || gemModels[0].ID != "gemini-4-carbon" {
		t.Fatalf("expected only gemini-4-carbon after filtering gemini-1.5-pro & embedding, got %+v", gemModels)
	}
}

func TestRealBackendTestSearchConnectionAndSettingsNormalization(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("ANYSEARCH_API_KEY", "")
	t.Setenv("ANYSEARCH_API_BASE_URL", "")
	t.Setenv("TAVILY_API_KEY", "")
	t.Setenv("BOCHA_API_KEY", "")

	dirs := runtimekit.AppDirs{
		ConfigDir:      filepath.Join(tmp, "config"),
		DataDir:        filepath.Join(tmp, "data"),
		SessionsDir:    filepath.Join(tmp, "data", "sessions"),
		ArtifactsDir:   filepath.Join(tmp, "data", "artifacts"),
		ToolsDir:       filepath.Join(tmp, "data", "tools"),
		ModelsDir:      filepath.Join(tmp, "data", "models"),
		LogsDir:        filepath.Join(tmp, "data", "logs"),
		TracesDir:      filepath.Join(tmp, "data", "traces"),
		CheckpointsDir: filepath.Join(tmp, "data", "checkpoints"),
	}
	b, err := NewRealBackend(dirs)
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}

	// Default settings normalize to AnySearch.
	if err := b.SaveSettings(contracts.Settings{
		SearchAPIKey: "as-secret-never-logged-123",
	}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	loaded, err := b.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if loaded.SearchProvider != "anysearch" || loaded.SearchBaseURL != "https://api.anysearch.com" {
		t.Fatalf("expected normalized AnySearch defaults, got provider=%q url=%q", loaded.SearchProvider, loaded.SearchBaseURL)
	}
	diagBytes, err := os.ReadFile(b.diag.LogPath())
	if err != nil {
		t.Fatalf("read diag log: %v", err)
	}
	if !strings.Contains(string(diagBytes), `"search_provider":"anysearch"`) {
		t.Fatalf("expected search_provider in diag journal, got %s", string(diagBytes))
	}
	if strings.Contains(string(diagBytes), "as-secret-never-logged-123") {
		t.Fatalf("SearchAPIKey must never be logged to diag journal")
	}

	var (
		reqCount        atomic.Int32
		sawClientHeader string
		sawAuthHeader   string
		mu              sync.Mutex
	)
	anySearchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/search" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		sawClientHeader = r.Header.Get("X-Anysearch-Client")
		sawAuthHeader = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"code": 0,
			"message": "ok",
			"data": {
				"results": [
					{"title": "MediaBrief", "url": "https://example.com/mediabrief", "content": "Native desktop media agent"}
				],
				"metadata": {"total_results": 1, "search_time_ms": 14}
			}
		}`))
	}))
	defer anySearchSrv.Close()

	// Default AnySearch anonymous ping succeeds without an API key.
	msg, err := b.TestSearchConnection(context.Background(), contracts.Settings{
		SearchProvider: "anysearch",
		SearchBaseURL:  anySearchSrv.URL,
	})
	if err != nil {
		t.Fatalf("expected anonymous AnySearch TestSearchConnection to succeed, got %v", err)
	}
	mu.Lock()
	gotClient := sawClientHeader
	gotAuth := sawAuthHeader
	mu.Unlock()
	if !strings.Contains(msg, "AnySearch OK (Anonymous") || gotClient == "" || gotAuth != "" {
		t.Fatalf("unexpected AnySearch ping msg=%q client=%q auth=%q", msg, gotClient, gotAuth)
	}

	// Keyed provider without an API key fails cleanly before hitting network.
	beforeCount := reqCount.Load()
	if _, err := b.TestSearchConnection(context.Background(), contracts.Settings{
		SearchProvider: "tavily",
		SearchBaseURL:  anySearchSrv.URL,
		SearchAPIKey:   "",
	}); err == nil {
		t.Fatal("expected keyed provider missing API key to return error")
	}
	if reqCount.Load() != beforeCount {
		t.Fatalf("expected missing-key check not to issue HTTP request, count=%d->%d", beforeCount, reqCount.Load())
	}
}

func TestRealBackendSearchAssistedCorrectionAndFollowUpProofreading(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("ANYSEARCH_API_KEY", "")
	t.Setenv("ANYSEARCH_API_BASE_URL", "")

	dirs := runtimekit.AppDirs{
		ConfigDir:      filepath.Join(tmp, "config"),
		DataDir:        filepath.Join(tmp, "data"),
		SessionsDir:    filepath.Join(tmp, "data", "sessions"),
		ArtifactsDir:   filepath.Join(tmp, "data", "artifacts"),
		ToolsDir:       filepath.Join(tmp, "data", "tools"),
		ModelsDir:      filepath.Join(tmp, "data", "models"),
		LogsDir:        filepath.Join(tmp, "data", "logs"),
		TracesDir:      filepath.Join(tmp, "data", "traces"),
		CheckpointsDir: filepath.Join(tmp, "data", "checkpoints"),
	}
	b, err := NewRealBackend(dirs)
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}

	samplePath := filepath.Join(tmp, "asr-homophones.srt")
	srt := "1\n00:00:01,000 --> 00:00:04,000\nWelcome to N S Go native desktop framework.\n\n2\n00:00:05,000 --> 00:00:09,000\nOffline speech uses Parakeet M L X on Apple Silicon.\n"
	if err := os.WriteFile(samplePath, []byte(srt), 0o644); err != nil {
		t.Fatalf("write sample srt: %v", err)
	}

	var (
		searchMu      sync.Mutex
		searchQueries []string
	)
	anySearchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/search" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		searchMu.Lock()
		searchQueries = append(searchQueries, body.Query)
		searchMu.Unlock()

		title := "NSGo — Native Cross-Platform Go Desktop UI Framework"
		hitURL := "https://github.com/nsgo-dev/nsgo"
		snippet := "NSGo builds native macOS and Windows desktop interfaces in Go."
		qLower := strings.ToLower(body.Query)
		switch {
		case strings.Contains(qLower, "parakeet"):
			title = "Parakeet MLX on Apple Silicon"
			hitURL = "https://huggingface.co/mlx-community/parakeet-mlx"
			snippet = "Parakeet MLX runs speech recognition on Apple Silicon."
		case strings.Contains(qLower, "unified memory") || strings.Contains(body.Query, "统一内存"):
			title = "Apple Silicon Unified Memory (统一内存)"
			hitURL = "https://developer.apple.com/documentation"
			snippet = "Apple 官方中文术语将 Unified Memory 译为「统一内存」。"
		}
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"code":    0,
			"message": "ok",
			"data": map[string]any{
				"results": []map[string]any{
					{
						"title":     title,
						"url":       hitURL,
						"content":   snippet,
						"site_name": "docs",
					},
				},
				"metadata": map[string]any{
					"total_results":  1,
					"search_time_ms": 9,
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer anySearchSrv.Close()

	var (
		agentStep         atomic.Int32
		summaryCalls      atomic.Int32
		promptMu          sync.Mutex
		lastSummaryPrompt string
	)
	const expectedSummary = "# 核心结论\n\n介绍 NSGo 原生桌面框架与 Parakeet MLX 本地语音转录架构。"

	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
			Tools []json.RawMessage `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		writeAssistant := func(content string, toolID, toolName string, toolArgs any) {
			w.Header().Set("Content-Type", "application/json")
			msg := map[string]any{
				"role":    "assistant",
				"content": content,
			}
			finish := "stop"
			if toolName != "" {
				argsBytes, _ := json.Marshal(toolArgs)
				msg["tool_calls"] = []map[string]any{
					{
						"id":   toolID,
						"type": "function",
						"function": map[string]any{
							"name":      toolName,
							"arguments": string(argsBytes),
						},
					},
				}
				finish = "tool_calls"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"finish_reason": finish,
						"message":       msg,
					},
				},
			})
		}

		// Stage 2 deterministic pipeline requests carry no tool definitions.
		if len(req.Tools) == 0 {
			var combined strings.Builder
			for _, m := range req.Messages {
				combined.WriteString(m.Content)
				combined.WriteByte('\n')
			}
			allText := combined.String()
			if strings.Contains(allText, "<summary>") {
				summaryCalls.Add(1)
				promptMu.Lock()
				lastSummaryPrompt = allText
				promptMu.Unlock()
				writeAssistant("<summary>"+expectedSummary+"</summary>", "", "", nil)
				return
			}
			writeAssistant("[00:01] Welcome to NSGo native desktop framework.\n\n[00:05] Offline speech uses Parakeet MLX on Apple Silicon.", "", "", nil)
			return
		}

		step := agentStep.Add(1)
		switch step {
		case 1:
			writeAssistant("", "call_1", "read_text_file", map[string]any{
				"path": samplePath,
			})
		case 2:
			writeAssistant("", "call_2", "read_transcript", map[string]any{
				"offset": 0,
				"limit":  20,
			})
		case 3:
			writeAssistant("", "call_3", "web_batch_search", map[string]any{
				"queries": []string{
					"NSGo native Go desktop UI framework",
					"Parakeet MLX Apple Silicon speech recognition",
				},
			})
		case 4:
			writeAssistant("", "call_4", "apply_transcript_edits", map[string]any{
				"replacements": []map[string]any{
					{"find": "N S Go", "replace": "NSGo", "reason": "Verified via AnySearch GitHub result"},
					{"find": "Parakeet M L X", "replace": "Parakeet MLX", "reason": "Verified via AnySearch HuggingFace result"},
				},
				"glossary": []map[string]any{
					{
						"term":          "N S Go",
						"canonical":     "NSGo",
						"translation":   "NSGo 原生桌面框架",
						"reference_url": "https://github.com/nsgo-dev/nsgo",
					},
					{
						"term":          "Parakeet M L X",
						"canonical":     "Parakeet MLX",
						"translation":   "Parakeet MLX 语音模型",
						"reference_url": "https://huggingface.co/mlx-community/parakeet-mlx",
					},
				},
				"note": "Corrected ASR homophones NSGo and Parakeet MLX",
			})
		case 5:
			writeAssistant("已完成专有名词纠偏并移交摘要流水线。", "call_5", "handoff_transcript", map[string]any{
				"title":    "NSGo & Parakeet MLX Architecture",
				"language": "en",
				"note":     "专有名词纠偏完成",
			})
		case 6:
			writeAssistant("", "call_6", "read_transcript", map[string]any{})
		case 7:
			writeAssistant("", "call_7", "web_search", map[string]any{
				"query": "Apple Silicon Unified Memory 官方中文译名 统一内存",
			})
		case 8:
			writeAssistant("", "call_8", "apply_transcript_edits", map[string]any{
				"segment_updates": []map[string]any{
					{"index": 0, "text": "欢迎了解 NSGo 原生桌面框架。"},
					{"index": 1, "text": "离线语音采用 Apple Silicon 统一内存运行 Parakeet MLX。"},
				},
				"glossary": []map[string]any{
					{
						"term":          "Unified Memory",
						"canonical":     "Unified Memory",
						"translation":   "统一内存",
						"reference_url": "https://developer.apple.com/documentation",
					},
				},
				"language": "zh",
				"note":     "Translated and proofread segments into Chinese",
			})
		case 9:
			writeAssistant("已完成逐字稿中文翻译与术语校对，原有摘要保持不变。", "", "", nil)
		default:
			http.Error(w, fmt.Sprintf("unexpected agent step %d", step), http.StatusInternalServerError)
		}
	}))
	defer llmSrv.Close()

	cfg := contracts.DefaultSettings()
	cfg.LLMProvider = "openai"
	cfg.LLMProtocol = "openai"
	cfg.LLMBaseURL = llmSrv.URL + "/v1"
	cfg.LLMAPIKey = "sk-test-e2e-search"
	cfg.LLMModel = "gpt-6.1-sol"
	cfg.SearchProvider = "anysearch"
	cfg.SearchBaseURL = anySearchSrv.URL
	cfg.SearchAPIKey = ""
	if err := b.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	sess := &contracts.Session{
		ID:             "sess-search-proofread-1",
		Title:          "asr-homophones.srt",
		Status:         contracts.StatusIdle,
		OutputLanguage: "zh",
		SummaryMode:    "standard",
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}

	// Turn 1: Extract -> web_batch_search -> apply_transcript_edits -> handoff_transcript -> Stage 2 Summary.
	var turn1Events []UIEvent
	b.SendUserMessage(context.Background(), sess, "读取字幕并联网纠正 ASR 同音错词后生成摘要", samplePath, func(ev UIEvent) {
		turn1Events = append(turn1Events, ev)
	})

	if sess.Bundle == nil || len(sess.Bundle.Segments) != 2 {
		t.Fatalf("expected 2 segments in sess.Bundle after Turn 1, got %+v", sess.Bundle)
	}
	if sess.Bundle.Segments[0].Text != "Welcome to NSGo native desktop framework." ||
		sess.Bundle.Segments[1].Text != "Offline speech uses Parakeet MLX on Apple Silicon." {
		t.Fatalf("expected corrected segments in Turn 1, got %+v", sess.Bundle.Segments)
	}
	if sess.Summary == nil || sess.Summary.SummaryMarkdown != expectedSummary {
		t.Fatalf("expected Turn 1 summary %q, got %+v", expectedSummary, sess.Summary)
	}
	if summaryCalls.Load() != 1 {
		t.Fatalf("expected Stage 2 summary LLM called once in Turn 1, got %d", summaryCalls.Load())
	}

	promptMu.Lock()
	gotPrompt := lastSummaryPrompt
	promptMu.Unlock()
	if !strings.Contains(gotPrompt, "Welcome to NSGo native desktop framework.") ||
		!strings.Contains(gotPrompt, "Offline speech uses Parakeet MLX on Apple Silicon.") ||
		!strings.Contains(gotPrompt, "NSGo 原生桌面框架") ||
		strings.Contains(gotPrompt, "Welcome to N S Go") {
		t.Fatalf("expected Stage 2 summary prompt to receive corrected transcript + glossary, got %s", gotPrompt)
	}

	artDir := sess.Bundle.ArtifactDir
	metaBytes, err := os.ReadFile(filepath.Join(artDir, "meta.json"))
	if err != nil {
		t.Fatalf("read Turn 1 meta.json: %v", err)
	}
	var meta1 pipeline.ArtifactMeta
	if err := json.Unmarshal(metaBytes, &meta1); err != nil {
		t.Fatalf("decode Turn 1 meta.json: %v", err)
	}
	if len(meta1.Glossary) != 2 || meta1.Glossary[0].Canonical != "NSGo" || meta1.Glossary[1].Canonical != "Parakeet MLX" {
		t.Fatalf("expected 2 persisted glossary entries in Turn 1 meta.json, got %+v", meta1.Glossary)
	}

	// Verify RunTrace ToolLedger recorded tainted=true for web_batch_search.
	traceEntries, err := os.ReadDir(dirs.TracesDir)
	if err != nil || len(traceEntries) != 1 {
		t.Fatalf("expected 1 run trace after Turn 1, got %d err=%v", len(traceEntries), err)
	}
	trace1Bytes, err := os.ReadFile(filepath.Join(dirs.TracesDir, traceEntries[0].Name()))
	if err != nil {
		t.Fatalf("read Turn 1 trace: %v", err)
	}
	var trace1 runtimekit.RunTrace
	if err := json.Unmarshal(trace1Bytes, &trace1); err != nil {
		t.Fatalf("decode Turn 1 trace: %v", err)
	}
	var sawBatchTaint, sawEditWrite bool
	for _, entry := range trace1.Ledger {
		if entry.Tool == "web_batch_search" && entry.TaintedInput && entry.State == runtimekit.LedgerDone {
			sawBatchTaint = true
		}
		if entry.Tool == "apply_transcript_edits" && entry.Access == runtimekit.ToolAccessWrite && entry.State == runtimekit.LedgerDone {
			sawEditWrite = true
		}
	}
	if !sawBatchTaint || !sawEditWrite {
		t.Fatalf("expected tainted web_batch_search and write apply_transcript_edits in Turn 1 ledger, got %+v", trace1.Ledger)
	}

	// Turn 2: Follow-up search-backed translation proofreading without handoff_transcript.
	// Must update segments, source.txt, and meta.json glossary while preserving existing summary!
	var turn2Events []UIEvent
	b.SendUserMessage(context.Background(), sess, "请结合搜索核验官方译名，把逐字稿翻译校对为中文，保留现有摘要", "", func(ev UIEvent) {
		turn2Events = append(turn2Events, ev)
	})

	if summaryCalls.Load() != 1 {
		t.Fatalf("expected follow-up proofreading turn NOT to re-run summary stage, summaryCalls=%d", summaryCalls.Load())
	}
	var sawUpdatedBundleEvent bool
	for _, ev := range turn2Events {
		if ev.Kind == EventSummaryDelta || ev.Kind == EventSummaryDone {
			t.Fatalf("follow-up proofreading turn must not emit summary overwrite event: %+v", ev)
		}
		if ev.Kind == EventBundleReady && ev.Status == contracts.StatusReady && ev.StageNote == "文稿纠偏与术语校对已更新" {
			sawUpdatedBundleEvent = true
		}
	}
	if !sawUpdatedBundleEvent {
		t.Fatalf("expected EventBundleReady with StatusReady and update note in Turn 2, got %+v", turn2Events)
	}
	if sess.Summary == nil || sess.Summary.SummaryMarkdown != expectedSummary {
		t.Fatalf("expected existing summary preserved after Turn 2, got %+v", sess.Summary)
	}

	// Verify persisted artifacts after Turn 2.
	segBytes, err := os.ReadFile(filepath.Join(artDir, "segments.json"))
	if err != nil {
		t.Fatalf("read Turn 2 segments.json: %v", err)
	}
	var diskSegs []contracts.Segment
	if err := json.Unmarshal(segBytes, &diskSegs); err != nil {
		t.Fatalf("decode Turn 2 segments.json: %v", err)
	}
	if len(diskSegs) != 2 ||
		diskSegs[0].Start != 1 || diskSegs[0].End != 4 || diskSegs[0].Text != "欢迎了解 NSGo 原生桌面框架。" ||
		diskSegs[1].Start != 5 || diskSegs[1].End != 9 || diskSegs[1].Text != "离线语音采用 Apple Silicon 统一内存运行 Parakeet MLX。" {
		t.Fatalf("unexpected Turn 2 proofread segments on disk: %+v", diskSegs)
	}

	summaryMDBytes, err := os.ReadFile(filepath.Join(artDir, "summary.md"))
	if err != nil || !strings.Contains(string(summaryMDBytes), expectedSummary) {
		t.Fatalf("expected Turn 2 summary.md on disk to preserve original summary, err=%v content=%q", err, string(summaryMDBytes))
	}

	meta2Bytes, err := os.ReadFile(filepath.Join(artDir, "meta.json"))
	if err != nil {
		t.Fatalf("read Turn 2 meta.json: %v", err)
	}
	var meta2 pipeline.ArtifactMeta
	if err := json.Unmarshal(meta2Bytes, &meta2); err != nil {
		t.Fatalf("decode Turn 2 meta.json: %v", err)
	}
	if len(meta2.Glossary) != 3 || meta2.Glossary[2].Translation != "统一内存" {
		t.Fatalf("expected 3 glossary entries with 统一内存 in Turn 2 meta.json, got %+v", meta2.Glossary)
	}

	searchMu.Lock()
	totalSearches := len(searchQueries)
	searchMu.Unlock()
	if totalSearches != 3 {
		t.Fatalf("expected 3 AnySearch queries (2 batch + 1 single), got %d", totalSearches)
	}

	// Verify second RunTrace recorded tainted=true for web_search.
	traceEntries2, err := os.ReadDir(dirs.TracesDir)
	if err != nil || len(traceEntries2) != 2 {
		t.Fatalf("expected 2 run traces after Turn 2, got %d err=%v", len(traceEntries2), err)
	}
	var sawSingleSearchTaint bool
	for _, te := range traceEntries2 {
		raw, err := os.ReadFile(filepath.Join(dirs.TracesDir, te.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var tr runtimekit.RunTrace
		if err := json.Unmarshal(raw, &tr); err != nil {
			t.Fatal(err)
		}
		for _, entry := range tr.Ledger {
			if entry.Tool == "web_search" && entry.TaintedInput && entry.State == runtimekit.LedgerDone {
				sawSingleSearchTaint = true
			}
		}
	}
	if !sawSingleSearchTaint {
		t.Fatal("expected Turn 2 RunTrace ledger to mark web_search as tainted")
	}
}

func TestRealBackendModelsDevCatalogAndAgentReasoningEffort(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	dirs := runtimekit.AppDirs{
		ConfigDir:      filepath.Join(tmp, "config"),
		DataDir:        filepath.Join(tmp, "data"),
		SessionsDir:    filepath.Join(tmp, "data", "sessions"),
		ArtifactsDir:   filepath.Join(tmp, "data", "artifacts"),
		ToolsDir:       filepath.Join(tmp, "data", "tools"),
		ModelsDir:      filepath.Join(tmp, "data", "models"),
		LogsDir:        filepath.Join(tmp, "data", "logs"),
		TracesDir:      filepath.Join(tmp, "data", "traces"),
		CheckpointsDir: filepath.Join(tmp, "data", "checkpoints"),
	}
	b, err := NewRealBackend(dirs)
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}

	var (
		catalogHits atomic.Int32
		sawETag304  atomic.Bool
	)
	modelsDevSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		catalogHits.Add(1)
		if r.Header.Get("If-None-Match") == `"etag-wiring-v1"` {
			sawETag304.Store(true)
			w.Header().Set("ETag", `"etag-wiring-v1"`)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"etag-wiring-v1"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"openai": {
				"id": "openai",
				"name": "OpenAI",
				"models": {
					"gpt-6.1-sol": {
						"id": "gpt-6.1-sol",
						"name": "GPT-6.1 Sol",
						"family": "gpt-sol",
						"reasoning": true,
						"reasoning_options": [{"type": "effort", "values": ["low", "medium", "high", "max"]}],
						"tool_call": true,
						"temperature": false,
						"release_date": "2026-09-29",
						"modalities": {"input": ["text"], "output": ["text"]},
						"limit": {"context": 1050000, "input": 922000, "output": 128000},
						"canonical_model_id": "openai/gpt-6.1-sol"
					}
				}
			},
			"deepseek": {
				"id": "deepseek",
				"name": "DeepSeek",
				"models": {
					"deepseek-flash": {
						"id": "deepseek-flash",
						"name": "DeepSeek Flash",
						"family": "deepseek-flash",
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
	defer modelsDevSrv.Close()

	b.catalog = llm.NewCatalog(llm.CatalogOptions{
		Endpoint: modelsDevSrv.URL,
		CacheDir: dirs.ModelsDir,
		Now: func() time.Time {
			return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
		},
	})

	// 1. Keyless ListLLMModels syncs models.dev, writes ETag disk cache in dirs.ModelsDir, and revalidates via 304.
	dsModels, err := b.ListLLMModels(context.Background(), contracts.Settings{
		LLMProvider: "deepseek",
	})
	if err != nil {
		t.Fatalf("keyless DeepSeek ListLLMModels failed: %v", err)
	}
	if len(dsModels) != 1 || dsModels[0].ID != "deepseek-flash" || dsModels[0].ContextWindow != 1048576 {
		t.Fatalf("unexpected keyless DeepSeek models: %+v", dsModels)
	}
	cachePath := filepath.Join(dirs.ModelsDir, "models_dev_cache.json")
	cacheBytes, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("expected ETag disk cache at %s: %v", cachePath, err)
	}
	var diskSnap llm.CatalogSnapshot
	if err := json.Unmarshal(cacheBytes, &diskSnap); err != nil || diskSnap.ETag != `"etag-wiring-v1"` {
		t.Fatalf("expected ETag \"etag-wiring-v1\" in disk cache, got etag=%q err=%v", diskSnap.ETag, err)
	}

	if _, err := b.ListLLMModels(context.Background(), contracts.Settings{LLMProvider: "deepseek"}); err != nil {
		t.Fatalf("second keyless ListLLMModels failed: %v", err)
	}
	if !sawETag304.Load() || catalogHits.Load() != 2 {
		t.Fatalf("expected 304 ETag revalidation on second ListLLMModels, saw304=%v hits=%d", sawETag304.Load(), catalogHits.Load())
	}

	// 2. ResolveLLMModel returns synced capability specs.
	resolved, ok := b.ResolveLLMModel("openai", "gpt-6.1-sol")
	if !ok || resolved.ContextWindow != 1050000 || resolved.MaxOutputTokens != 128000 {
		t.Fatalf("unexpected ResolveLLMModel(openai, gpt-6.1-sol): ok=%v info=%+v", ok, resolved)
	}

	// 3. Agent & Summary Pipeline receive Model + ReasoningEffort and catalog-shaped MaxTokens.
	samplePath := filepath.Join(tmp, "reasoning-agent.srt")
	if err := os.WriteFile(samplePath, []byte("1\n00:00:01,000 --> 00:00:03,000\nCatalog reasoning effort wiring check.\n"), 0o644); err != nil {
		t.Fatalf("write sample srt: %v", err)
	}

	var (
		mu              sync.Mutex
		agentModel      string
		agentEffort     string
		agentMaxTokens  int
		summaryModel    string
		summaryEffort   string
		agentTurnNumber atomic.Int32
	)
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model           string            `json:"model"`
			ReasoningEffort string            `json:"reasoning_effort"`
			MaxTokens       int               `json:"max_tokens"`
			Tools           []json.RawMessage `json:"tools"`
			Messages        []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(body.Tools) > 0 {
			turn := agentTurnNumber.Add(1)
			mu.Lock()
			agentModel = body.Model
			agentEffort = body.ReasoningEffort
			agentMaxTokens = body.MaxTokens
			mu.Unlock()
			if turn == 1 {
				args, _ := json.Marshal(map[string]any{"path": samplePath})
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []map[string]any{{
						"finish_reason": "tool_calls",
						"message": map[string]any{
							"role": "assistant",
							"tool_calls": []map[string]any{{
								"id":   "call_read_1",
								"type": "function",
								"function": map[string]any{
									"name":      "read_text_file",
									"arguments": string(args),
								},
							}},
						},
					}},
				})
				return
			}
			args, _ := json.Marshal(map[string]any{"title": "Catalog Effort Test", "language": "zh"})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role":    "assistant",
						"content": "文稿提取完成。",
						"tool_calls": []map[string]any{{
							"id":   "call_handoff_1",
							"type": "function",
							"function": map[string]any{
								"name":      "handoff_transcript",
								"arguments": string(args),
							},
						}},
					},
				}},
			})
			return
		}

		var combined strings.Builder
		for _, m := range body.Messages {
			combined.WriteString(m.Content)
		}
		if strings.Contains(combined.String(), "<summary>") {
			mu.Lock()
			summaryModel = body.Model
			summaryEffort = body.ReasoningEffort
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"finish_reason": "stop",
					"message": map[string]any{
						"role":    "assistant",
						"content": "<summary># 核心结论\n\nCatalog reasoning effort verified.</summary>",
					},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "<transcript>[00:01] Catalog reasoning effort wiring check.</transcript>",
				},
			}},
		})
	}))
	defer llmSrv.Close()

	cfg := contracts.DefaultSettings()
	cfg.LLMProvider = "openai"
	cfg.LLMProtocol = "openai"
	cfg.LLMBaseURL = llmSrv.URL + "/v1"
	cfg.LLMAPIKey = "sk-catalog-agent-test"
	cfg.LLMModel = "gpt-6.1-sol"
	cfg.LLMReasoningEffort = "high"
	if err := b.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	diagData, err := os.ReadFile(b.diag.LogPath())
	if err != nil || !strings.Contains(string(diagData), `"llm_reasoning_effort":"high"`) {
		t.Fatalf("expected llm_reasoning_effort in diag journal, err=%v log=%s", err, string(diagData))
	}

	sess := &contracts.Session{
		ID:             "sess-catalog-effort-1",
		Title:          "reasoning-agent.srt",
		Status:         contracts.StatusIdle,
		OutputLanguage: "zh",
		SummaryMode:    "standard",
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}
	b.SendUserMessage(context.Background(), sess, "读取字幕并生成摘要", samplePath, func(UIEvent) {})

	mu.Lock()
	gotAgentModel := agentModel
	gotAgentEffort := agentEffort
	gotAgentMaxTokens := agentMaxTokens
	gotSummaryModel := summaryModel
	gotSummaryEffort := summaryEffort
	mu.Unlock()

	if gotAgentModel != "gpt-6.1-sol" || gotAgentEffort != "high" || gotAgentMaxTokens != 16384 {
		t.Fatalf("expected Agent request model=gpt-6.1-sol effort=high max_tokens=16384, got model=%q effort=%q max_tokens=%d",
			gotAgentModel, gotAgentEffort, gotAgentMaxTokens)
	}
	if gotSummaryModel != "gpt-6.1-sol" || gotSummaryEffort != "high" {
		t.Fatalf("expected Summary request model=gpt-6.1-sol effort=high, got model=%q effort=%q",
			gotSummaryModel, gotSummaryEffort)
	}
}

