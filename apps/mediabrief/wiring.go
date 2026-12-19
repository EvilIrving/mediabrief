package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/agentloop"
	"github.com/EvilIrving/mediabrief/internal/asr"
	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
	"github.com/EvilIrving/mediabrief/internal/media"
	"github.com/EvilIrving/mediabrief/internal/pipeline"
	"github.com/EvilIrving/mediabrief/internal/runtimekit"
	"github.com/EvilIrving/mediabrief/internal/store"
)

func init() {
	newRealBackend = func() Backend {
		b, err := NewRealBackend(runtimekit.AppDirs{})
		if err != nil {
			return NewDemoBackend()
		}
		return b
	}
}

// RealBackend wires the NSGo desktop UI to internal/runtimekit, internal/store,
// internal/media, internal/asr, internal/agentloop, and internal/pipeline.
type RealBackend struct {
	dirs    runtimekit.AppDirs
	store   *store.Store
	diag    *runtimekit.DiagJournal
	toolkit *media.Toolkit
	media   *media.Client
	models  *asr.ModelManager

	mu       sync.Mutex
	settings contracts.Settings
	agents   map[string]*agentloop.Agent // keyed by session ID for HITL resume
}

// NewRealBackend constructs a production Backend rooted at OS-native AppDirs.
// Passing zero AppDirs resolves platform-standard paths via runtimekit.ResolveDirs.
func NewRealBackend(dirs runtimekit.AppDirs) (*RealBackend, error) {
	if dirs.DataDir == "" {
		resolved, err := runtimekit.ResolveDirs(runtimekit.DefaultAppName)
		if err != nil {
			return nil, err
		}
		dirs = resolved
	}
	if err := dirs.EnsureAll(); err != nil {
		return nil, err
	}
	st, err := store.New(dirs.DataDir)
	if err != nil {
		return nil, err
	}
	diag, err := runtimekit.NewDiagJournal(dirs.LogsDir, runtimekit.DefaultDiagMaxBytes)
	if err != nil {
		return nil, err
	}
	diag.SetTracesDir(dirs.TracesDir)

	tk := media.NewToolkit(dirs.ToolsDir)
	mc := media.NewClient(tk)
	mm := asr.NewModelManager(dirs.ModelsDir)

	cfg, err := st.LoadSettings()
	if err != nil {
		cfg = contracts.DefaultSettings()
		_ = diag.Warn("store", "settings_load_fallback", "", map[string]any{"error": err.Error()})
	}

	b := &RealBackend{
		dirs:     dirs,
		store:    st,
		diag:     diag,
		toolkit:  tk,
		media:    mc,
		models:   mm,
		settings: cfg,
		agents:   make(map[string]*agentloop.Agent),
	}
	_ = diag.Info("app", "backend_initialized", "", map[string]any{
		"data_dir":   dirs.DataDir,
		"config_dir": dirs.ConfigDir,
		"asr_engine": cfg.ASREngine,
	})
	return b, nil
}

func (b *RealBackend) LoadSettings() (contracts.Settings, error) {
	cfg, err := b.store.LoadSettings()
	if err != nil {
		return contracts.DefaultSettings(), err
	}
	b.mu.Lock()
	b.settings = cfg
	b.mu.Unlock()
	return cfg, nil
}

func (b *RealBackend) SaveSettings(s contracts.Settings) error {
	if err := b.store.SaveSettings(s); err != nil {
		return err
	}
	b.mu.Lock()
	b.settings = s
	b.mu.Unlock()
	_ = b.diag.Info("settings", "saved", "", map[string]any{
		"agent_backend": s.AgentBackend,
		"asr_engine":    s.ASREngine,
		"asr_model":     s.ASRModel,
		"output_lang":   s.OutputLanguage,
		"theme":         s.Theme,
	})
	return nil
}

func (b *RealBackend) currentSettings() contracts.Settings {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.settings
}

func (b *RealBackend) ListSessions() ([]contracts.Session, error) {
	ptrs, err := b.store.ListSessions()
	if err != nil {
		return nil, err
	}
	out := make([]contracts.Session, 0, len(ptrs))
	for _, p := range ptrs {
		if p != nil {
			out = append(out, *p)
		}
	}
	return out, nil
}

func (b *RealBackend) SaveSession(s contracts.Session) error {
	return b.store.SaveSession(&s)
}

func (b *RealBackend) DeleteSession(id string) error {
	b.mu.Lock()
	delete(b.agents, id)
	b.mu.Unlock()
	_ = runtimekit.ClearCheckpoint(b.dirs.CheckpointsDir, id)
	return b.store.DeleteSession(id)
}

func (b *RealBackend) ListASREngines(ctx context.Context) []contracts.ASREngineInfo {
	cfg := b.currentSettings()
	reg := asr.NewRegistryFromSettings(cfg, b.dirs.ToolsDir, b.dirs.ModelsDir)
	return reg.List(ctx)
}

func (b *RealBackend) ListToolsStatus(ctx context.Context) []ToolStatusInfo {
	statuses := b.toolkit.StatusAll(ctx)
	out := make([]ToolStatusInfo, 0, len(statuses))
	for _, st := range statuses {
		detail := st.Source
		if !st.Installed {
			detail = "未安装（首次使用时自动按 SHA-256 下载）"
		} else if st.Path != "" {
			detail = st.Source + " · " + filepath.Base(st.Path)
		}
		out = append(out, ToolStatusInfo{
			Name:      st.ID,
			Installed: st.Installed,
			Version:   st.Version,
			Path:      st.Path,
			Detail:    detail,
			CanUpdate: st.ID == media.ToolYTDLP,
		})
	}
	return out
}

func (b *RealBackend) UpdateYTDLP(ctx context.Context) (string, error) {
	_ = b.diag.Info("media", "ytdlp_update_start", "", nil)
	out, err := b.toolkit.UpdateYTDLP(ctx)
	if err != nil {
		_ = b.diag.Error("media", "ytdlp_update_failed", "", map[string]any{"error": err.Error()})
		return out, err
	}
	_ = b.diag.Info("media", "ytdlp_update_ok", "", map[string]any{"output": out})
	return out, nil
}

func (b *RealBackend) DefaultCookiePath() string {
	return formatDefaultCookiePath(runtime.GOOS, b.dirs.ConfigDir)
}

func formatDefaultCookiePath(goos, configDir string) string {
	dir := strings.TrimSpace(configDir)
	if dir == "" {
		switch goos {
		case "windows":
			return `%APPDATA%\MediaBrief\cookies.txt`
		case "darwin":
			return "~/Library/Application Support/MediaBrief/cookies.txt"
		default:
			return "~/.config/mediabrief/cookies.txt"
		}
	}
	full := filepath.Join(dir, "cookies.txt")
	if goos == "windows" {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			cleanBase := strings.TrimRight(appData, `\/`)
			if len(full) > len(cleanBase) && strings.EqualFold(full[:len(cleanBase)], cleanBase) && (full[len(cleanBase)] == '\\' || full[len(cleanBase)] == '/') {
				return "%APPDATA%" + full[len(cleanBase):]
			}
		}
		return full
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleanHome := strings.TrimRight(home, "/")
		if strings.HasPrefix(full, cleanHome+"/") {
			return "~" + full[len(cleanHome):]
		}
	}
	return full
}

func (b *RealBackend) TestLLMConnection(ctx context.Context, s contracts.Settings) (string, error) {
	apiKey := strings.TrimSpace(s.LLMAPIKey)
	if apiKey == "" {
		return "", fmt.Errorf("请先填写 API Key")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	transport := http.DefaultTransport.(*http.Transport).Clone()
	if proxyStr := strings.TrimSpace(s.ProxyURL); proxyStr != "" {
		u, err := url.Parse(proxyStr)
		if err != nil {
			return "", fmt.Errorf("代理地址无效: %w", err)
		}
		transport.Proxy = http.ProxyURL(u)
	}
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}

	started := time.Now()
	protocol := strings.ToLower(strings.TrimSpace(s.LLMProtocol))
	if protocol == "anthropic" {
		status, err := pingAnthropic(ctx, client, s.LLMBaseURL, apiKey, s.LLMModel)
		if err != nil {
			return "", sanitizeSecret(err.Error(), apiKey)
		}
		return fmt.Sprintf("HTTP %d · %dms", status, time.Since(started).Milliseconds()), nil
	}

	endpoint := openAIModelsEndpoint(s.LLMBaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("无效的 Base URL: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := client.Do(req)
	if err != nil {
		return "", sanitizeSecret(fmt.Sprintf("连接失败: %v", err), apiKey)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return fmt.Sprintf("HTTP %d · %dms", resp.StatusCode, time.Since(started).Milliseconds()), nil
	}
	return "", sanitizeSecret(formatHTTPProbeError(resp.StatusCode, string(body)), apiKey)
}

func openAIModelsEndpoint(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return "https://api.openai.com/v1/models"
	}
	lower := strings.ToLower(base)
	if strings.HasSuffix(lower, "/chat/completions") {
		base = base[:len(base)-len("/chat/completions")]
	}
	if strings.HasSuffix(strings.ToLower(base), "/models") {
		return base
	}
	return base + "/models"
}

func anthropicEndpoints(baseURL string) (modelsURL, messagesURL string) {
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
	case strings.HasSuffix(lower, "/v1"):
		return base + "/models", base + "/messages"
	default:
		return base + "/v1/models", base + "/v1/messages"
	}
}

func pingAnthropic(ctx context.Context, client *http.Client, baseURL, apiKey, model string) (int, error) {
	modelsURL, messagesURL := anthropicEndpoints(baseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return 0, fmt.Errorf("无效的 Base URL: %w", err)
	}
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("连接失败: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.StatusCode, nil
	}
	if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
		return resp.StatusCode, errors.New(formatHTTPProbeError(resp.StatusCode, string(body)))
	}

	// Some Anthropic-compatible relays do not expose GET /v1/models; fall back to a minimal messages ping.
	if strings.TrimSpace(model) == "" {
		model = "claude-sonnet-4-5"
	}
	payload, _ := json.Marshal(map[string]any{
		"model":      model,
		"max_tokens": 1,
		"messages": []map[string]string{
			{"role": "user", "content": "ping"},
		},
	})
	postReq, err := http.NewRequestWithContext(ctx, http.MethodPost, messagesURL, bytes.NewReader(payload))
	if err != nil {
		return 0, fmt.Errorf("无效的 Base URL: %w", err)
	}
	postReq.Header.Set("x-api-key", apiKey)
	postReq.Header.Set("anthropic-version", "2023-06-01")
	postReq.Header.Set("Content-Type", "application/json")

	postResp, err := client.Do(postReq)
	if err != nil {
		return 0, fmt.Errorf("连接失败: %w", err)
	}
	postBody, _ := io.ReadAll(io.LimitReader(postResp.Body, 4096))
	postResp.Body.Close()
	if postResp.StatusCode >= 200 && postResp.StatusCode < 300 {
		return postResp.StatusCode, nil
	}
	return postResp.StatusCode, errors.New(formatHTTPProbeError(postResp.StatusCode, string(postBody)))
}

func formatHTTPProbeError(status int, body string) string {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Sprintf("鉴权失败 (HTTP %d)，请检查 API Key", status)
	default:
		snippet := strings.TrimSpace(body)
		if len(snippet) > 120 {
			snippet = snippet[:120] + "…"
		}
		if snippet != "" {
			return fmt.Sprintf("HTTP %d: %s", status, snippet)
		}
		return fmt.Sprintf("HTTP %d", status)
	}
}

func sanitizeSecret(msg, secret string) error {
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "[redacted]")
	}
	return errors.New(msg)
}

func (b *RealBackend) DownloadASRModel(ctx context.Context, modelID, mirror string) (string, error) {
	_ = b.diag.Info("asr", "model_download_start", "", map[string]any{"model": modelID, "mirror": mirror})
	path, err := b.models.Ensure(ctx, modelID, mirror, nil)
	if err != nil {
		_ = b.diag.Error("asr", "model_download_failed", "", map[string]any{"model": modelID, "error": err.Error()})
		return "", err
	}
	_ = b.diag.Info("asr", "model_download_ok", "", map[string]any{"model": modelID, "path": path})
	return path, nil
}

func (b *RealBackend) SendUserMessage(
	ctx context.Context,
	session *contracts.Session,
	text string,
	localFile string,
	emit func(UIEvent),
) {
	if session == nil {
		return
	}
	input := strings.TrimSpace(text)
	if localFile != "" {
		if input == "" {
			input = localFile
		} else if !strings.Contains(input, localFile) {
			input = input + "\n" + localFile
		}
	}
	b.runAgentCycle(ctx, session, false, "", "", input, emit)
}

func (b *RealBackend) ResolveAction(
	ctx context.Context,
	session *contracts.Session,
	actionID, chosenID, userInput string,
	emit func(UIEvent),
) {
	if session == nil {
		return
	}
	b.runAgentCycle(ctx, session, true, actionID, chosenID, userInput, emit)
}

func (b *RealBackend) runAgentCycle(
	ctx context.Context,
	session *contracts.Session,
	isResume bool,
	actionID, chosenID, input string,
	emit func(UIEvent),
) {
	cfg := b.currentSettings()
	runID := newRunID()
	started := time.Now().UTC()
	ledger := runtimekit.NewToolLedger()
	prefixHash := runtimekit.ComputeSystemPrefixHash(cfg.AgentBackend + ":" + cfg.LLMModel)

	llmClient := b.buildLLMClient(cfg)
	llmConfigured := strings.TrimSpace(cfg.LLMAPIKey) != ""

	ag := b.getOrCreateAgent(session.ID, llmClient, cfg, llmConfigured, !isResume)

	msgID := fmt.Sprintf("asst-%d", time.Now().UnixNano())
	var handedOff *contracts.TranscriptBundle

	cb := agentloop.Callbacks{
		OnTextDelta: func(delta string) {
			emit(UIEvent{
				Kind:      EventAssistantDelta,
				SessionID: session.ID,
				MessageID: msgID,
				Delta:     delta,
			})
		},
		OnToolUpdate: func(ev contracts.ToolEvent) {
			recordLedgerEvent(ledger, ev)
			emit(UIEvent{
				Kind:      EventToolUpdate,
				SessionID: session.ID,
				MessageID: msgID,
				Tool:      &ev,
			})
		},
		OnActionRequest: func(req contracts.ActionRequest) {
			cp := runtimekit.Checkpoint{
				SchemaVersion:    runtimekit.CheckpointSchemaVersion,
				SessionID:        session.ID,
				RunID:            runID,
				LeaseID:          runID,
				SystemPrefixHash: prefixHash,
				Tainted:          ledger.HasTaint(),
				PendingAction:    &req,
				Ledger:           ledger.Entries(),
				SavedAt:          time.Now().UTC(),
			}
			_ = runtimekit.SaveCheckpoint(b.dirs.CheckpointsDir, cp)
			emit(UIEvent{
				Kind:      EventActionRequest,
				SessionID: session.ID,
				MessageID: msgID,
				Status:    contracts.StatusWaitingUser,
				StageNote: req.Title,
				Action:    &req,
			})
		},
		OnStatusChange: func(status contracts.SessionStatus, note string) {
			emit(UIEvent{
				Kind:      EventSessionUpdated,
				SessionID: session.ID,
				Status:    status,
				StageNote: note,
			})
		},
		OnTranscriptReady: func(bundle *contracts.TranscriptBundle) {
			if bundle == nil {
				return
			}
			artDir, err := b.store.EnsureArtifactDir(session.ID)
			if err == nil {
				bundle.ArtifactDir = artDir
				_ = pipeline.WriteArtifacts(artDir, bundle, nil)
			}
			handedOff = bundle
			emit(UIEvent{
				Kind:      EventBundleReady,
				SessionID: session.ID,
				Status:    contracts.StatusSummarizing,
				StageNote: "文稿就绪，开始生成摘要",
				Title:     bundle.Meta.Title,
				Platform:  bundle.Meta.Platform,
				Bundle:    bundle,
			})
		},
	}

	var (
		res *agentloop.RunResult
		err error
	)
	if isResume {
		_ = runtimekit.ClearCheckpoint(b.dirs.CheckpointsDir, session.ID)
		res, err = ag.ResumeAction(ctx, session, actionID, chosenID, input, cb)
	} else {
		res, err = ag.RunSmartOrAgent(ctx, session, input, cb)
	}

	var errClass runtimekit.ErrorClass
	if err != nil {
		errClass = runtimekit.ClassifyError(0, err.Error(), err)
		_ = b.diag.Error("agent", "turn_failed", session.ID, map[string]any{
			"run_id":      runID,
			"error_class": string(errClass),
			"error":       err.Error(),
		})
		emit(UIEvent{
			Kind:      EventError,
			SessionID: session.ID,
			Status:    contracts.StatusFailed,
			StageNote: "执行失败",
			Err:       err.Error(),
		})
		b.saveTrace(runID, session.ID, cfg, started, prefixHash, "failed", ledger, errClass)
		emit(UIEvent{Kind: EventDone, SessionID: session.ID, Status: contracts.StatusFailed})
		return
	}

	if res != nil && res.PendingAction != nil {
		b.saveTrace(runID, session.ID, cfg, started, prefixHash, "waiting_user", ledger, "")
		emit(UIEvent{Kind: EventDone, SessionID: session.ID, Status: contracts.StatusWaitingUser})
		return
	}

	if handedOff == nil && res != nil && res.Bundle != nil {
		handedOff = res.Bundle
	}

	// Stage 2: Deterministic summary-first + parallel transcript cleanup.
	if handedOff != nil {
		b.runSummaryStage(ctx, session, handedOff, cfg, llmClient, llmConfigured, emit)
	}

	finalStatus := contracts.StatusReady
	if handedOff == nil && res != nil && res.Status != "" {
		finalStatus = res.Status
	}
	b.saveTrace(runID, session.ID, cfg, started, prefixHash, string(finalStatus), ledger, "")
	emit(UIEvent{Kind: EventDone, SessionID: session.ID, Status: finalStatus})
}

func (b *RealBackend) runSummaryStage(
	ctx context.Context,
	session *contracts.Session,
	bundle *contracts.TranscriptBundle,
	cfg contracts.Settings,
	llmClient llm.Client,
	llmConfigured bool,
	emit func(UIEvent),
) {
	artDir, err := b.store.EnsureArtifactDir(session.ID)
	if err == nil {
		bundle.ArtifactDir = artDir
	}

	if !llmConfigured || llmClient == nil {
		// Still write Brief-compatible source artifacts even without an LLM key!
		fallbackSummary := &contracts.SummaryResult{
			SessionID:       session.ID,
			ArtifactDir:     bundle.ArtifactDir,
			OutputLanguage:  cfg.OutputLanguage,
			Mode:            cfg.SummaryMode,
			SummaryMarkdown: "原始文稿与时间戳已提取并保存至产物目录。在「设置与引擎」填写 LLM API Key 后即可自动生成结构化 AI 摘要与清洗版逐字稿。",
			CleanTranscript: bundle.RawText,
			Model:           "local-extract-only",
			GeneratedAt:     time.Now().UTC(),
		}
		if bundle.ArtifactDir != "" {
			_ = pipeline.WriteArtifacts(bundle.ArtifactDir, bundle, fallbackSummary)
		}
		emit(UIEvent{
			Kind:      EventSummaryDone,
			SessionID: session.ID,
			Status:    contracts.StatusReady,
			StageNote: "原文已提取（待配置 LLM Key）",
			Summary:   fallbackSummary,
		})
		return
	}

	emit(UIEvent{
		Kind:      EventSessionUpdated,
		SessionID: session.ID,
		Status:    contracts.StatusSummarizing,
		StageNote: "正在流式生成摘要并清洗逐字稿",
	})

	p := pipeline.New(llmClient)
	sumRes, err := p.Run(ctx, session.ID, bundle, cfg, pipeline.Callbacks{
		OnSummaryDelta: func(delta string) {
			emit(UIEvent{
				Kind:      EventSummaryDelta,
				SessionID: session.ID,
				Delta:     delta,
			})
		},
		OnStageChange: func(stage string) {
			emit(UIEvent{
				Kind:      EventSessionUpdated,
				SessionID: session.ID,
				Status:    contracts.StatusSummarizing,
				StageNote: stage,
			})
		},
	})
	if err != nil {
		_ = b.diag.Error("pipeline", "summary_failed", session.ID, map[string]any{"error": err.Error()})
		emit(UIEvent{
			Kind:      EventError,
			SessionID: session.ID,
			Status:    contracts.StatusFailed,
			StageNote: "摘要生成失败",
			Err:       err.Error(),
		})
		return
	}
	if bundle.ArtifactDir != "" {
		sumRes.ArtifactDir = bundle.ArtifactDir
		if err := pipeline.WriteArtifacts(bundle.ArtifactDir, bundle, sumRes); err != nil {
			_ = b.diag.Warn("pipeline", "artifact_write_failed", session.ID, map[string]any{"error": err.Error()})
		}
	}
	emit(UIEvent{
		Kind:      EventSummaryDone,
		SessionID: session.ID,
		Status:    contracts.StatusReady,
		StageNote: "摘要与产物已归档",
		Summary:   sumRes,
	})
}

func (b *RealBackend) buildLLMClient(cfg contracts.Settings) llm.Client {
	if strings.TrimSpace(cfg.LLMAPIKey) == "" {
		return nil
	}
	return llm.NewAdapterFromSettings(cfg)
}

func (b *RealBackend) getOrCreateAgent(
	sessionID string,
	llmClient llm.Client,
	cfg contracts.Settings,
	llmConfigured bool,
	fresh bool,
) *agentloop.Agent {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !fresh {
		if existing, ok := b.agents[sessionID]; ok {
			return existing
		}
	}
	toolset := &realMediaToolset{
		backend:  b,
		settings: cfg,
	}
	ag := agentloop.NewAgent(llmClient, toolset, agentloop.AgentConfig{
		MaxTurns:      10,
		CookieBrowser: cfg.CookieBrowser,
		CookieFile:    cfg.CookieFile,
		ASREngine:     cfg.ASREngine,
		OutputLang:    cfg.OutputLanguage,
		LLMConfigured: llmConfigured,
	})
	b.agents[sessionID] = ag
	return ag
}

func (b *RealBackend) ExportArtifact(session contracts.Session, format string, destPath string) (string, error) {
	var content string
	ext := ".md"
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "txt", "text":
		content = pipeline.ExportPlainText(&session)
		ext = ".txt"
	default:
		content = pipeline.ExportMarkdown(&session)
	}
	if destPath == "" {
		dir, err := b.store.EnsureArtifactDir(session.ID)
		if err != nil {
			return "", err
		}
		destPath = filepath.Join(dir, "export"+ext)
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(destPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	return destPath, nil
}

func (b *RealBackend) OpenFolder(path string) error {
	if path == "" {
		path = b.dirs.ArtifactsDir
	}
	return openFolderNative(path)
}

func (b *RealBackend) saveTrace(
	runID, sessionID string,
	cfg contracts.Settings,
	started time.Time,
	prefixHash, status string,
	ledger *runtimekit.ToolLedger,
	errClass runtimekit.ErrorClass,
) {
	ended := time.Now().UTC()
	tr := runtimekit.RunTrace{
		SchemaVersion:    runtimekit.TraceSchemaVersion,
		RunID:            runID,
		SessionID:        sessionID,
		Backend:          cfg.AgentBackend,
		Model:            cfg.LLMModel,
		StartedAt:        started,
		EndedAt:          &ended,
		SystemPrefixHash: prefixHash,
		Status:           status,
		Ledger:           ledger.Entries(),
		ErrorClass:       errClass,
	}
	_, _ = runtimekit.SaveTrace(b.dirs.TracesDir, tr)
}

// realMediaToolset adapts internal/media and internal/asr to agentloop.MediaToolset.
type realMediaToolset struct {
	backend  *RealBackend
	settings contracts.Settings
}

func (t *realMediaToolset) ytdlpOpts(lang, cookieBrowser, cookieFile string) media.YTDLPOptions {
	if cookieBrowser == "" {
		cookieBrowser = t.settings.CookieBrowser
	}
	if cookieFile == "" {
		cookieFile = t.settings.CookieFile
	}
	var langs []string
	if lang != "" {
		langs = []string{lang}
	} else {
		langs = []string{"zh-Hans", "zh-CN", "zh", "en"}
	}
	return media.YTDLPOptions{
		CookieBrowser:  cookieBrowser,
		CookieFile:     cookieFile,
		ProxyURL:       t.settings.ProxyURL,
		PreferredLangs: langs,
	}
}

func (t *realMediaToolset) ProbeURL(ctx context.Context, rawURL, cookieBrowser, cookieFile string) (agentloop.ProbeSummary, error) {
	pr, err := t.backend.media.ProbeURL(ctx, rawURL, t.ytdlpOpts("", cookieBrowser, cookieFile))
	if err != nil {
		var me *media.MediaError
		if errors.As(err, &me) && me.Kind == media.ErrKindNeedCookie {
			return agentloop.ProbeSummary{
				URL:        rawURL,
				Platform:   me.Platform,
				NeedCookie: true,
				Note:       me.Message,
			}, err
		}
		return agentloop.ProbeSummary{URL: rawURL}, err
	}
	var manuals, autos []string
	for _, s := range pr.ManualSubtitles {
		manuals = append(manuals, s.Lang)
	}
	for _, s := range pr.AutoSubtitles {
		autos = append(autos, s.Lang)
	}
	return agentloop.ProbeSummary{
		URL:           pr.URL,
		Platform:      pr.Platform,
		Title:         pr.Title,
		Channel:       pr.Channel,
		DurationSec:   pr.DurationSec,
		SubtitleLangs: manuals,
		AutoSubLangs:  autos,
		HasAudio:      true,
	}, nil
}

func (t *realMediaToolset) FetchSubtitles(ctx context.Context, rawURL, lang, cookieBrowser, cookieFile string) (*contracts.TranscriptBundle, error) {
	return t.backend.media.FetchSubtitles(ctx, rawURL, t.ytdlpOpts(lang, cookieBrowser, cookieFile))
}

func (t *realMediaToolset) DownloadAudio(ctx context.Context, rawURL, cookieBrowser, cookieFile string) (string, contracts.MediaMeta, error) {
	tmpDir, err := os.MkdirTemp(t.backend.dirs.DataDir, "audio-*")
	if err != nil {
		return "", contracts.MediaMeta{}, err
	}
	return t.backend.media.DownloadAudio(ctx, rawURL, tmpDir, t.ytdlpOpts("", cookieBrowser, cookieFile))
}

func (t *realMediaToolset) TranscribeLocal(ctx context.Context, inputPath, langHint, engineID string) (*contracts.TranscriptBundle, error) {
	ext := strings.ToLower(filepath.Ext(inputPath))
	if ext == ".txt" || ext == ".md" || ext == ".vtt" || ext == ".srt" {
		return media.ExtractTextFile(inputPath)
	}

	tmpDir, err := os.MkdirTemp(t.backend.dirs.DataDir, "asr-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	wavPath := filepath.Join(tmpDir, "input_16k.wav")
	if err := t.backend.media.NormalizeToWAV16k(ctx, inputPath, wavPath); err != nil {
		return nil, fmt.Errorf("ffmpeg normalize: %w", err)
	}

	cfg := t.backend.currentSettings()
	if engineID == "" {
		engineID = cfg.ASREngine
	}
	reg := asr.NewRegistryFromSettings(cfg, t.backend.dirs.ToolsDir, t.backend.dirs.ModelsDir)
	tr, _, err := reg.Resolve(ctx, engineID)
	if err != nil {
		return nil, err
	}
	res, err := tr.Transcribe(ctx, wavPath, asr.TranscribeOptions{
		Model:    cfg.ASRModel,
		Language: langHint,
	}, nil)
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(res.RawText)
	if raw == "" {
		raw = asr.BuildRawText(res.Segments)
	}
	return &contracts.TranscriptBundle{
		Meta: contracts.MediaMeta{
			ID:           fmt.Sprintf("local-%d", time.Now().UnixNano()),
			LocalPath:    inputPath,
			Platform:     "local",
			Title:        strings.TrimSuffix(filepath.Base(inputPath), filepath.Ext(inputPath)),
			Language:     res.Language,
			SourceMethod: "asr:" + res.EngineID,
			CreatedAt:    time.Now().UTC(),
		},
		RawText:   raw,
		Segments:  res.Segments,
		AudioPath: inputPath,
	}, nil
}

func (t *realMediaToolset) UpdateYTDLP(ctx context.Context) (string, error) {
	return t.backend.UpdateYTDLP(ctx)
}

func (t *realMediaToolset) RunCustomYTDLP(ctx context.Context, args []string) (string, error) {
	res, err := t.backend.media.RunCustomYTDLP(ctx, args)
	if err != nil {
		return res.Stdout + "\n" + res.Stderr, err
	}
	return res.Stdout, nil
}

func (t *realMediaToolset) ListCookieBrowsers() []string {
	opts := media.DetectCookieBrowsers()
	names := make([]string, 0, len(opts))
	for _, o := range opts {
		names = append(names, o.ID)
	}
	return names
}

func (t *realMediaToolset) ReadTextFile(path string) (*contracts.TranscriptBundle, error) {
	return media.ExtractTextFile(path)
}

func recordLedgerEvent(ledger *runtimekit.ToolLedger, ev contracts.ToolEvent) {
	if ev.ID == "" {
		return
	}
	tainted := ev.Name == "probe_url" || ev.Name == "fetch_subtitles" || ev.Name == "run_ytdlp_custom"
	if _, ok := ledger.Get(ev.ID); !ok {
		_ = ledger.RecordPending(ev.ID, ev.Name, runtimekit.ClassifyToolAccess(ev.Name), tainted, ev.ArgsJSON)
		_ = ledger.MarkRunning(ev.ID)
	}
	switch ev.State {
	case contracts.ToolDone:
		_ = ledger.MarkDone(ev.ID, ev.Summary)
	case contracts.ToolFailed:
		_ = ledger.MarkFailed(ev.ID, ev.Error)
	}
}

func newRunID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("run-%d-%s", time.Now().Unix(), hex.EncodeToString(b[:]))
}
