package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/asr"
	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/media"
	"github.com/EvilIrving/mediabrief/internal/mediamcp"
	"github.com/EvilIrving/mediabrief/internal/pipeline"
	"github.com/EvilIrving/mediabrief/internal/runtimekit"
	agio "github.com/nsgo-dev/nsgo-agio"
	"github.com/nsgo-dev/nsgo-agio/agent"
	"github.com/nsgo-dev/nsgo-agio/host"
)

func testAppDirs(tmp string) runtimekit.AppDirs {
	return runtimekit.AppDirs{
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
}

func TestRealBackendLocalFastPathAndBriefArtifacts(t *testing.T) {
	tmp := t.TempDir()
	dirs := testAppDirs(tmp)
	b, err := NewRealBackend(dirs)
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}
	defer b.Close()

	if _, err := os.Stat(filepath.Join(dirs.DataDir, "skills", "mediabrief", "SKILL.md")); err != nil {
		t.Fatalf("expected embedded SKILL.md written to skills dir: %v", err)
	}

	engines := b.ListASREngines(context.Background())
	if len(engines) == 0 {
		t.Fatal("expected at least one platform ASR engine")
	}

	samplePath := filepath.Join(tmp, "sample.srt")
	srt := "1\n00:00:01,000 --> 00:00:04,000\nMediaBrief extracts transcripts cleanly.\n\n2\n00:00:04,500 --> 00:00:08,000\nAgio hosts local coding agent CLIs.\n"
	if err := os.WriteFile(samplePath, []byte(srt), 0o644); err != nil {
		t.Fatal(err)
	}

	sess := &contracts.Session{
		ID:             "sess-fast-1",
		Title:          "sample.srt",
		LocalFile:      samplePath,
		Status:         contracts.StatusIdle,
		OutputLanguage: "zh",
		SummaryMode:    "standard",
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}

	var events []UIEvent
	b.RunLocalFastPath(context.Background(), sess, "", samplePath, func(ev UIEvent) {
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

	for _, name := range []string{"source.txt", "segments.json", "meta.json", "summary.md", "transcript.md"} {
		p := filepath.Join(artDir, name)
		data, err := os.ReadFile(p)
		if err != nil || strings.TrimSpace(string(data)) == "" {
			t.Fatalf("missing or empty artifact %s: err=%v", name, err)
		}
	}
	if _, err := os.Stat(b.diag.LogPath()); err != nil {
		t.Fatalf("expected diag journal at %s: %v", b.diag.LogPath(), err)
	}
}

func TestRealBackendAgioBuiltinAgentEndToEndWithMediaMCP(t *testing.T) {
	tmp := t.TempDir()
	dirs := testAppDirs(tmp)

	samplePath := filepath.Join(tmp, "talk.srt")
	srt := "1\n00:00:02,000 --> 00:00:06,000\n今天聊一下恩斯够框架和阿吉欧核心。\n"
	if err := os.WriteFile(samplePath, []byte(srt), 0o644); err != nil {
		t.Fatal(err)
	}

	// Mock AnySearch server for web_search tool verification.
	searchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"results":[{"title":"NSGo & Agio","url":"https://nsgo.dev/agio/","content":"NSGo and Agio power native desktop agent apps.","site_name":"nsgo.dev"}],"metadata":{"total_results":1,"search_time_ms":5}}}`))
	}))
	defer searchSrv.Close()

	// Mock OpenAI-compatible SSE server driving nsgo-agio/agent/builtin through MCP tool calls.
	var turnStep atomic.Int32
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reqBody struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&reqBody)

		findTool := func(suffix string) string {
			for _, td := range reqBody.Tools {
				if strings.HasSuffix(td.Function.Name, suffix) {
					return td.Function.Name
				}
			}
			return "mcp__mediabrief__" + suffix
		}

		step := turnStep.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		writeToolCall := func(callID, toolName, argsJSON string) {
			chunk1 := map[string]any{
				"id": "chatcmpl-test",
				"choices": []map[string]any{{
					"index": 0,
					"delta": map[string]any{
						"tool_calls": []map[string]any{{
							"index": 0,
							"id":    callID,
							"type":  "function",
							"function": map[string]any{
								"name":      toolName,
								"arguments": argsJSON,
							},
						}},
					},
				}},
			}
			chunk2 := map[string]any{
				"id": "chatcmpl-test",
				"choices": []map[string]any{{
					"index":         0,
					"delta":         map[string]any{},
					"finish_reason": "tool_calls",
				}},
			}
			b1, _ := json.Marshal(chunk1)
			b2, _ := json.Marshal(chunk2)
			_, _ = w.Write([]byte("data: " + string(b1) + "\n\ndata: " + string(b2) + "\n\ndata: [DONE]\n\n"))
		}

		switch step {
		case 1:
			args, _ := json.Marshal(map[string]any{"path": samplePath})
			writeToolCall("call_1", findTool("read_text_file"), string(args))
		case 2:
			writeToolCall("call_2", findTool("web_search"), `{"query":"NSGo Agio"}`)
		case 3:
			writeToolCall("call_3", findTool("apply_transcript_edits"), `{"replacements":[{"find":"恩斯够","replace":"NSGo"},{"find":"阿吉欧","replace":"Agio"}],"glossary":[{"term":"恩斯够","canonical":"NSGo","reference_url":"https://nsgo.dev/agio/"}]}`)
		case 4:
			writeToolCall("call_4", findTool("save_summary"), `{"summary_markdown":"## 核心结论\n\nNSGo 与 Agio 通过回环 MCP 完成校对与摘要归档。"}`)
		default:
			doneChunk := map[string]any{
				"id": "chatcmpl-done",
				"choices": []map[string]any{{
					"index":         0,
					"delta":         map[string]any{"content": "已完成术语校对与结构化摘要归档。"},
					"finish_reason": "stop",
				}},
			}
			bDone, _ := json.Marshal(doneChunk)
			_, _ = w.Write([]byte("data: " + string(bDone) + "\n\ndata: [DONE]\n\n"))
		}
	}))
	defer llmSrv.Close()

	b, err := NewRealBackend(dirs)
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}
	defer b.Close()

	cfg := contracts.DefaultSettings()
	cfg.LLMProvider = "deepseek"
	cfg.LLMProtocol = "openai-chat"
	cfg.LLMBaseURL = llmSrv.URL
	cfg.LLMAPIKey = "sk-test-agio-builtin"
	cfg.LLMModel = "deepseek-chat"
	cfg.AgioLastModel = "builtin:deepseek/deepseek-chat"
	cfg.SearchProvider = "anysearch"
	cfg.SearchBaseURL = searchSrv.URL
	if err := b.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	// Wait for Agio host discovery to register builtin:deepseek/deepseek-chat.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := b.Agio().State().Model("builtin:deepseek/deepseek-chat"); ok {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, ok := b.Agio().State().Model("builtin:deepseek/deepseek-chat"); !ok {
		t.Fatalf("expected builtin:deepseek/deepseek-chat in Agio catalog, got %+v", b.Agio().State().Tools)
	}

	var (
		mu         sync.Mutex
		summaryEvt *UIEvent
	)
	b.SetEventHook(func(ev UIEvent) {
		if ev.Kind == EventSummaryDone {
			mu.Lock()
			cp := ev
			summaryEvt = &cp
			mu.Unlock()
		}
	})

	sess := contracts.Session{
		ID:             "sess-agio-e2e",
		Title:          "talk.srt",
		LocalFile:      samplePath,
		Platform:       "local",
		Status:         contracts.StatusExploring,
		OutputLanguage: "zh",
		SummaryMode:    "standard",
		AgioModel:      "builtin:deepseek/deepseek-chat",
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}
	convID, err := b.EnsureSessionConversation(sess)
	if err != nil {
		t.Fatalf("EnsureSessionConversation: %v", err)
	}
	prompt, files := b.PrepareMediaPrompt(sess, "", samplePath)
	if err := b.Agio().Send(convID, agio.Message{Text: prompt, Files: files}); err != nil {
		t.Fatalf("Agio.Send: %v", err)
	}

	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := summaryEvt != nil
		mu.Unlock()
		c := b.Agio().State().Conversation(convID)
		if done && c != nil && !c.Running && !c.Starting {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	mu.Lock()
	gotEvt := summaryEvt
	mu.Unlock()
	if gotEvt == nil || gotEvt.Summary == nil || !strings.Contains(gotEvt.Summary.SummaryMarkdown, "核心结论") {
		t.Fatalf("expected EventSummaryDone from Agio builtin MCP run, got %+v (steps=%d)", gotEvt, turnStep.Load())
	}

	artDir := filepath.Join(dirs.DataDir, "artifacts", sess.ID)
	metaBytes, err := os.ReadFile(filepath.Join(artDir, "meta.json"))
	if err != nil {
		t.Fatalf("read meta.json: %v", err)
	}
	var meta pipeline.ArtifactMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatalf("decode meta.json: %v", err)
	}
	if len(meta.Glossary) != 1 || meta.Glossary[0].Canonical != "NSGo" {
		t.Fatalf("expected verified glossary persisted in meta.json, got %+v", meta)
	}
	trBytes, _ := os.ReadFile(filepath.Join(artDir, "transcript.md"))
	if !strings.Contains(string(trBytes), "NSGo") || !strings.Contains(string(trBytes), "Agio") {
		t.Fatalf("expected corrected terms in transcript.md, got %s", string(trBytes))
	}
}

func TestRealBackendTestLLMListModelsSearchAndDownloadASR(t *testing.T) {
	tmp := t.TempDir()
	b, err := NewRealBackend(testAppDirs(tmp))
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}
	defer b.Close()

	if got := b.DefaultCookiePath(); !strings.HasSuffix(got, filepath.Join("config", "cookies.txt")) {
		t.Fatalf("expected DefaultCookiePath under config dir, got %q", got)
	}

	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		if auth == "Bearer sk-bad-secret" {
			http.Error(w, "invalid key sk-bad-secret", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"deepseek-chat"},{"id":"deepseek-reasoner"},{"id":"deepseek-flash"},{"id":"deepseek-v4-pro"}]}`))
	}))
	defer openAISrv.Close()

	models, err := b.ListLLMModels(context.Background(), contracts.Settings{
		LLMProvider: "deepseek",
		LLMProtocol: "openai-chat",
		LLMBaseURL:  openAISrv.URL + "/v1",
		LLMAPIKey:   "sk-good",
	})
	if err != nil || len(models) != 2 || models[0] != "deepseek-flash" || models[1] != "deepseek-v4-pro" {
		t.Fatalf("unexpected ListLLMModels result: models=%v err=%v", models, err)
	}

	msg, err := b.TestLLMConnection(context.Background(), contracts.Settings{
		LLMProvider: "deepseek",
		LLMProtocol: "openai-chat",
		LLMBaseURL:  openAISrv.URL + "/v1",
		LLMAPIKey:   "sk-good",
		LLMModel:    "deepseek-flash",
	})
	if err != nil || !strings.Contains(msg, "连接正常") {
		t.Fatalf("expected TestLLMConnection success, got msg=%q err=%v", msg, err)
	}

	_, err = b.TestLLMConnection(context.Background(), contracts.Settings{
		LLMProvider: "deepseek",
		LLMProtocol: "openai-chat",
		LLMBaseURL:  openAISrv.URL + "/v1",
		LLMAPIKey:   "sk-bad-secret",
	})
	if err == nil || strings.Contains(err.Error(), "sk-bad-secret") {
		t.Fatalf("expected redacted auth error, got %v", err)
	}

	// Anthropic fallback to POST /v1/messages when GET /v1/models returns 404.
	anthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/messages" && r.Header.Get("x-api-key") == "sk-ant-ok" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"msg_1"}`))
			return
		}
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	defer anthSrv.Close()

	msg, err = b.TestLLMConnection(context.Background(), contracts.Settings{
		LLMProvider: "anthropic",
		LLMProtocol: "anthropic",
		LLMBaseURL:  anthSrv.URL,
		LLMAPIKey:   "sk-ant-ok",
		LLMModel:    "claude-sonnet-4-6",
	})
	if err != nil || !strings.Contains(msg, "claude-sonnet-4-6") {
		t.Fatalf("expected Anthropic TestLLMConnection success, got msg=%q err=%v", msg, err)
	}

	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("fake-ggml-model-payload"))
	}))
	defer modelSrv.Close()

	b.models.Catalog = []asr.ModelSpec{{
		ID:             "small-q5_0",
		Name:           "Small",
		Filename:       "ggml-small-q5_0.bin",
		ModelScopeURL:  modelSrv.URL + "/ggml-small-q5_0.bin",
		HuggingFaceURL: modelSrv.URL + "/ggml-small-q5_0.bin",
	}}
	savedPath, err := b.DownloadASRModel(context.Background(), "small-q5_0", "modelscope")
	if err != nil {
		t.Fatalf("DownloadASRModel: %v", err)
	}
	if data, err := os.ReadFile(savedPath); err != nil || string(data) != "fake-ggml-model-payload" {
		t.Fatalf("unexpected downloaded model file: err=%v data=%q", err, string(data))
	}
}

func TestPlanASREnsureAndPrewarmASR(t *testing.T) {
	cases := []struct {
		name      string
		req       string
		tr        asr.Transcriber
		info      contracts.ASREngineInfo
		err       error
		wantCrisp bool
		wantModel bool
	}{
		{name: "auto missing", req: "auto", err: errors.New("none"), wantCrisp: true, wantModel: true},
		{name: "auto cloud fallback", req: "auto", info: contracts.ASREngineInfo{ID: asr.EngineCloudOpenAI, Installed: true}, wantCrisp: true, wantModel: true},
		{name: "auto installed coreml", req: "auto", info: contracts.ASREngineInfo{ID: asr.EngineMacOSWhisperCoreML, Installed: true}, wantCrisp: false, wantModel: true},
		{name: "auto installed cuda", req: "auto", info: contracts.ASREngineInfo{ID: asr.EngineWindowsWhisperCUDA, Installed: true}, wantCrisp: false, wantModel: true},
		{name: "auto installed directml", req: "auto", info: contracts.ASREngineInfo{ID: asr.EngineWindowsONNXDirectML, Installed: true}, wantCrisp: false, wantModel: false},
		{name: "explicit cloud skips prewarm", req: asr.EngineCloudOpenAI, info: contracts.ASREngineInfo{ID: asr.EngineCloudOpenAI, Installed: true}, wantCrisp: false, wantModel: false},
		{name: "explicit cuda missing skips vulkan", req: asr.EngineWindowsWhisperCUDA, err: errors.New("missing"), wantCrisp: false, wantModel: false},
		{name: "explicit cuda installed ensures model", req: asr.EngineWindowsWhisperCUDA, info: contracts.ASREngineInfo{ID: asr.EngineWindowsWhisperCUDA, Installed: true}, wantCrisp: false, wantModel: true},
		{name: "explicit coreml missing installs", req: asr.EngineMacOSWhisperCoreML, err: errors.New("missing"), wantCrisp: true, wantModel: true},
	}
	for _, tc := range cases {
		gotCrisp, gotModel := planASREnsure(tc.req, tc.tr, tc.info, tc.err)
		if gotCrisp != tc.wantCrisp || gotModel != tc.wantModel {
			t.Errorf("%s: got (%v,%v), want (%v,%v)", tc.name, gotCrisp, gotModel, tc.wantCrisp, tc.wantModel)
		}
	}

	tmp := t.TempDir()
	b, err := NewRealBackend(testAppDirs(tmp))
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}
	defer b.Close()

	var toolHits, modelHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/crispasr":
			toolHits.Add(1)
			_, _ = w.Write([]byte("#!/bin/sh\necho version: v0.8.61\n"))
		case "/model":
			modelHits.Add(1)
			_, _ = w.Write([]byte("fake-model-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b.toolkit.DisableSystemLookup = true
	b.toolkit.HTTPClient = srv.Client()
	b.toolkit.Specs = map[string]media.DownloadSpec{
		media.ToolCrispASR: {
			URL:        srv.URL + "/crispasr",
			BinaryName: b.toolkit.PrivateBinaryPath(media.ToolCrispASR)[len(filepath.Dir(b.toolkit.PrivateBinaryPath(media.ToolCrispASR)))+1:],
		},
	}
	b.models.HTTPClient = srv.Client()
	b.models.Catalog = []asr.ModelSpec{{
		ID:             asr.ModelSenseVoiceSmallQ8,
		Name:           "SenseVoice",
		Filename:       "sensevoice-small-q8_0.gguf",
		HFMirrorURL:    srv.URL + "/model",
		HuggingFaceURL: srv.URL + "/model",
	}}
	// Pre-seed VAD so the test stays completely offline.
	vadPath := filepath.Join(b.dirs.ModelsDir, asr.DefaultVADSpec().Filename)
	if err := os.WriteFile(vadPath, []byte("vad"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Explicit cloud-openai skips local downloads completely.
	cfg, _ := b.LoadSettings()
	cfg.ASREngine = asr.EngineCloudOpenAI
	cfg.CloudASRURL = "https://example.invalid/v1"
	cfg.CloudASRKey = "sk-test"
	if err := b.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	if err := b.PrewarmASR(context.Background()); err != nil {
		t.Fatalf("PrewarmASR(cloud-openai): %v", err)
	}
	if toolHits.Load() != 0 || modelHits.Load() != 0 {
		t.Fatalf("expected zero downloads for cloud-openai, got tool=%d model=%d", toolHits.Load(), modelHits.Load())
	}

	// Explicit local engine downloads binary + model once, and second call is a cache hit.
	cfg.ASREngine = asr.EngineMacOSWhisperCoreML
	cfg.ASRModel = asr.ModelSenseVoiceSmallQ8
	if err := b.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	if err := b.PrewarmASR(context.Background()); err != nil {
		t.Fatalf("PrewarmASR(coreml): %v", err)
	}
	if toolHits.Load() != 1 || modelHits.Load() != 1 {
		t.Fatalf("expected 1 tool + 1 model download, got tool=%d model=%d", toolHits.Load(), modelHits.Load())
	}
	if err := b.PrewarmASR(context.Background()); err != nil {
		t.Fatalf("second PrewarmASR(coreml): %v", err)
	}
	if toolHits.Load() != 1 || modelHits.Load() != 1 {
		t.Fatalf("expected cached second PrewarmASR without extra downloads, got tool=%d model=%d", toolHits.Load(), modelHits.Load())
	}
}

func TestRealBackendApplyActionChoicePersistsCookiesAcrossAgioAndFastPath(t *testing.T) {
	tmp := t.TempDir()
	b, err := NewRealBackend(testAppDirs(tmp))
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}
	defer b.Close()

	cfg, _ := b.LoadSettings()
	cfg.CookieBrowser = "safari"
	if err := b.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	sess := contracts.Session{
		ID:        "sess-cookie-choice",
		Title:     "Cookie Choice Test",
		SourceURL: "https://www.bilibili.com/video/BV1test",
		PendingAction: &contracts.ActionRequest{
			ID:   "act-cookie-1",
			Kind: contracts.ActionNeedCookie,
		},
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}

	if _, err := b.EnsureSessionConversation(sess); err != nil {
		t.Fatalf("initial EnsureSessionConversation: %v", err)
	}
	b.mcpSrv.UpdateSession(sess.ID, func(st *mediamcp.SessionState) {
		st.LastMeta = contracts.MediaMeta{Title: "Preserved Meta Title", Platform: "bilibili"}
	})

	if _, err := b.ApplyActionChoice(&sess, "act-cookie-1", "chrome", ""); err != nil {
		t.Fatalf("ApplyActionChoice chrome: %v", err)
	}
	if _, err := b.EnsureSessionConversation(sess); err != nil {
		t.Fatalf("re-register EnsureSessionConversation: %v", err)
	}

	snap, ok := b.mcpSrv.SessionSnapshot(sess.ID)
	if !ok {
		t.Fatalf("expected mcp session snapshot for %s", sess.ID)
	}
	if snap.CookieBrowser != "chrome" || snap.CookieFile != "" {
		t.Fatalf("expected RegisterSession to preserve chosen chrome cookie, got browser=%q file=%q", snap.CookieBrowser, snap.CookieFile)
	}
	if snap.LastMeta.Title != "Preserved Meta Title" {
		t.Fatalf("expected RegisterSession to preserve LastMeta, got %+v", snap.LastMeta)
	}
	fastBrowser, fastFile := b.effectiveSessionCookies(sess.ID, b.currentSettings())
	if fastBrowser != "chrome" || fastFile != "" {
		t.Fatalf("expected fast-path effectiveSessionCookies to use chrome, got browser=%q file=%q", fastBrowser, fastFile)
	}

	sess.PendingAction = &contracts.ActionRequest{ID: "act-cookie-2", Kind: contracts.ActionNeedCookie}
	if _, err := b.ApplyActionChoice(&sess, "act-cookie-2", "skip", ""); err != nil {
		t.Fatalf("ApplyActionChoice skip: %v", err)
	}
	skipBrowser, skipFile := b.effectiveSessionCookies(sess.ID, b.currentSettings())
	if skipBrowser != "" || skipFile != "" {
		t.Fatalf("expected explicit skip to override global safari cookie, got browser=%q file=%q", skipBrowser, skipFile)
	}
}

func TestProxyEnvAndLoopbackBypass(t *testing.T) {
	env := envWithProxy([]string{"PATH=/usr/bin", "NO_PROXY=corp.internal"}, "http://127.0.0.1:7890")
	var gotHTTPS, gotNoProxy string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "HTTPS_PROXY="); ok {
			gotHTTPS = v
		}
		if v, ok := strings.CutPrefix(kv, "NO_PROXY="); ok {
			gotNoProxy = v
		}
	}
	if gotHTTPS != "http://127.0.0.1:7890" {
		t.Fatalf("expected HTTPS_PROXY propagated, got %q", gotHTTPS)
	}
	for _, required := range []string{"127.0.0.1", "localhost", "::1", "corp.internal"} {
		if !strings.Contains(gotNoProxy, required) {
			t.Fatalf("expected NO_PROXY to include %q, got %q", required, gotNoProxy)
		}
	}

	pf := proxyFuncForURL(func() string { return "http://127.0.0.1:7890" })
	loopReq, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:51234/mcp", nil)
	if u, err := pf(loopReq); err != nil || u != nil {
		t.Fatalf("expected loopback MCP request to bypass proxy, got url=%v err=%v", u, err)
	}
	extReq, _ := http.NewRequest(http.MethodPost, "https://api.openai.com/v1/responses", nil)
	if u, err := pf(extReq); err != nil || u == nil || u.Host != "127.0.0.1:7890" {
		t.Fatalf("expected external API request to use configured proxy, got url=%v err=%v", u, err)
	}

	for _, preset := range contracts.BuiltinProviderPresets() {
		cfg := contracts.DefaultSettings()
		cfg.LLMProvider = preset.ID
		cfg.LLMAPIKey = "sk-test-" + preset.ID
		if preset.ID == "custom" {
			cfg.LLMBaseURL = "https://gateway.example.com/v1"
			cfg.LLMModel = "custom-model-1"
		}
		models := builtinModelsFromSettings(cfg)
		if len(models) == 0 {
			t.Fatalf("expected builtinModelsFromSettings to emit models for preset %q", preset.ID)
		}
	}
}

type stubOpenCodeDriver struct {
	models []agent.Model
}

func (s *stubOpenCodeDriver) Tool() agent.Tool { return agent.OpenCode }

func (s *stubOpenCodeDriver) Catalog(context.Context, string) (agent.Catalog, error) {
	return agent.Catalog{
		Model:  "opencode/big-pickle",
		Effort: "high",
		Models: slices.Clone(s.models),
	}, nil
}

func (s *stubOpenCodeDriver) Start(agent.StartOptions, func(agent.Event), func(error)) (agent.Session, agent.Info, error) {
	return nil, agent.Info{}, errors.New("stub")
}

func (s *stubOpenCodeDriver) History(string, string) ([]agent.Event, error) {
	return nil, nil
}

func TestGeminiFetchAndAgioCLIFilteringEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	b, err := NewRealBackend(testAppDirs(tmp))
	if err != nil {
		t.Fatalf("NewRealBackend: %v", err)
	}
	defer b.Close()

	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/openai/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":[
			{"id":"models/gemini-2.5-flash-preview-tts"},
			{"id":"models/gemini-2.5-pro-preview-tts"},
			{"id":"models/gemma-4-26b-a4b-it"},
			{"id":"models/gemini-2.5-pro"},
			{"id":"models/gemini-2.5-flash-image"},
			{"id":"models/gemini-3-flash-preview"},
			{"id":"models/gemini-4-carbon"},
			{"id":"models/gemini-4-hydrogen"},
			{"id":"models/gemini-4-neon"},
			{"id":"models/gemini-helium"}
		]}`))
	}))
	defer geminiSrv.Close()

	gotModels, err := b.ListLLMModels(context.Background(), contracts.Settings{
		LLMProvider: "gemini",
		LLMProtocol: "openai-chat",
		LLMBaseURL:  geminiSrv.URL + "/v1beta/openai",
		LLMAPIKey:   "AIza-test-key",
	})
	if err != nil {
		t.Fatalf("Gemini ListLLMModels failed: %v", err)
	}
	wantGemini := []string{"gemini-helium", "gemini-4-neon", "gemini-4-hydrogen"}
	if !slices.Equal(gotModels, wantGemini) {
		t.Fatalf("expected newest 3 clean Gemini models %v, got %v", wantGemini, gotModels)
	}

	dirtyCfg := contracts.DefaultSettings()
	dirtyCfg.LLMProvider = "gemini"
	dirtyCfg.LLMAPIKey = "AIza-test-key"
	dirtyCfg.LLMModel = "models/gemini-4-hydrogen"
	dirtyCfg.LLMProviders = map[string]contracts.LLMProviderProfile{
		"gemini": {
			APIKey: "AIza-test-key",
			Model:  "models/gemini-4-hydrogen",
			Models: []string{
				"models/gemini-2.5-flash-preview-tts",
				"models/gemini-2.5-flash-image",
				"models/gemini-2.5-pro",
				"models/gemini-4-carbon",
				"models/gemini-4-hydrogen",
				"models/gemini-4-neon",
				"models/gemini-helium",
			},
		},
	}
	if err := b.SaveSettings(dirtyCfg); err != nil {
		t.Fatalf("SaveSettings dirtyCfg: %v", err)
	}
	reloaded, err := b.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if reloaded.LLMModel != "gemini-4-hydrogen" {
		t.Fatalf("expected models/ prefix stripped from LLMModel, got %q", reloaded.LLMModel)
	}
	if !slices.Equal(reloaded.LLMProviders["gemini"].Models, wantGemini) {
		t.Fatalf("expected dirty cached Gemini models cleaned to %v, got %v", wantGemini, reloaded.LLMProviders["gemini"].Models)
	}
	builtModels := builtinModelsFromSettings(reloaded)
	if len(builtModels) != 3 {
		t.Fatalf("expected builtinModelsFromSettings capped at 3, got %d: %+v", len(builtModels), builtModels)
	}

	stub := &stubOpenCodeDriver{
		models: []agent.Model{
			{Tool: agent.OpenCode, ID: "opencode/big-pickle", Name: "opencode/big-pickle", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "google-vertex/gemini-2.5-flash-tts", Name: "gemini-2.5-flash-tts", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/openai/gpt-5.4", Name: "gpt-5.4", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/openai/gpt-6-luna", Name: "gpt-6-luna", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/openai/gpt-6.1-sol", Name: "gpt-6.1-sol", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/openai/gpt-6.1-terra", Name: "gpt-6.1-terra", Provider: "OpenCode"},
		},
	}
	rawHost := host.New(host.Options{
		Dir:   tmp,
		Tools: []agent.Tool{agent.OpenCode},
		Drivers: map[agent.Tool]agent.Driver{
			agent.OpenCode: stub,
		},
	})
	fb := newFilteredAgioBackend(rawHost, b.catalog)
	defer fb.Close()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !fb.State().Discovering && len(fb.State().Models()) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	offered := fb.State().Models()
	if len(offered) != 3 {
		t.Fatalf("expected filtered OpenCode catalog capped to 3 newest OpenAI models, got %d: %+v", len(offered), offered)
	}
	convID, err := fb.Create(agio.Create{Dir: tmp})
	if err != nil {
		t.Fatalf("fb.Create: %v", err)
	}
	conv := fb.State().Conversation(convID)
	if conv == nil || strings.Contains(conv.Model, "big-pickle") || strings.Contains(conv.Model, "tts") || strings.Contains(conv.Model, "gpt-5.4") {
		t.Fatalf("expected default conversation model picked from newest 3, got %+v", conv)
	}
}
