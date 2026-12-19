package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/asr"
	"github.com/EvilIrving/mediabrief/internal/contracts"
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
		LLMModel:    "gpt-5-mini",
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
		LLMModel:    "claude-sonnet-4-5",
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
