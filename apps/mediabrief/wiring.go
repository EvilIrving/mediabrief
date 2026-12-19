package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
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
	"github.com/EvilIrving/mediabrief/internal/search"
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

type RealBackend struct {
	dirs    runtimekit.AppDirs
	store   *store.Store
	diag    *runtimekit.DiagJournal
	toolkit *media.Toolkit
	media   *media.Client
	models  *asr.ModelManager
	catalog *llm.Catalog

	mu       sync.Mutex
	settings contracts.Settings
	agents   map[string]*agentloop.Agent
}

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
	search.NormalizeSettings(&cfg)
	tk.SetProxyURL(cfg.ProxyURL)
	mm.SetProxyURL(cfg.ProxyURL)
	cat := llm.NewCatalog(llm.CatalogOptions{
		CacheDir: dirs.ModelsDir,
		ProxyURL: cfg.ProxyURL,
	})

	b := &RealBackend{
		dirs:     dirs,
		store:    st,
		diag:     diag,
		toolkit:  tk,
		media:    mc,
		models:   mm,
		catalog:  cat,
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
		def := contracts.DefaultSettings()
		search.NormalizeSettings(&def)
		def.SyncActiveProfiles()
		return def, err
	}
	search.NormalizeSettings(&cfg)
	cfg.SyncActiveProfiles()
	b.mu.Lock()
	b.settings = cfg.Clone()
	b.mu.Unlock()
	return cfg.Clone(), nil
}

func (b *RealBackend) SaveSettings(s contracts.Settings) error {
	search.NormalizeSettings(&s)
	s.SyncActiveProfiles()
	if err := b.store.SaveSettings(s); err != nil {
		return err
	}
	b.mu.Lock()
	b.settings = s.Clone()
	b.mu.Unlock()
	b.toolkit.SetProxyURL(s.ProxyURL)
	b.models.SetProxyURL(s.ProxyURL)
	if b.catalog != nil {
		b.catalog.SetProxyURL(s.ProxyURL)
	}
	_ = b.diag.Info("settings", "saved", "", map[string]any{
		"agent_backend":        s.AgentBackend,
		"llm_provider":         s.LLMProvider,
		"llm_protocol":         s.LLMProtocol,
		"llm_reasoning_effort": s.LLMReasoningEffort,
		"asr_engine":           s.ASREngine,
		"asr_model":            s.ASRModel,
		"search_provider":      s.SearchProvider,
		"output_lang":          s.OutputLanguage,
		"theme":                s.Theme,
	})
	return nil
}

func (b *RealBackend) currentSettings() contracts.Settings {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.settings.Clone()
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

	llm.NormalizeSettings(&s)
	adapter := llm.NewAdapter(llm.Config{
		Provider:       s.LLMProvider,
		Protocol:       s.LLMProtocol,
		BaseURL:        s.LLMBaseURL,
		APIKey:         apiKey,
		Model:          s.LLMModel,
		ProxyURL:       s.ProxyURL,
		DisableRetries: true,
	})
	res, err := adapter.Ping(ctx)
	if err != nil {
		return "", sanitizeSecret(err.Error(), apiKey)
	}
	return fmt.Sprintf("HTTP %d · %dms", res.StatusCode, res.Latency.Milliseconds()), nil
}

func (b *RealBackend) ResolveLLMModel(providerID, modelID string) (contracts.LLMModelInfo, bool) {
	if b != nil && b.catalog != nil {
		return b.catalog.ResolveModel(providerID, modelID)
	}
	return llm.DefaultCatalog().ResolveModel(providerID, modelID)
}

func (b *RealBackend) ListLLMModels(ctx context.Context, s contracts.Settings) ([]contracts.LLMModelInfo, error) {
	rawURL := strings.TrimSpace(s.LLMBaseURL)
	apiKey := strings.TrimSpace(s.LLMAPIKey)
	llm.NormalizeSettings(&s)
	if s.LLMProvider == "custom" {
		if rawURL == "" {
			return nil, fmt.Errorf("请先填写 Base URL")
		}
		if apiKey == "" {
			return nil, fmt.Errorf("请先填写 API Key")
		}
	}
	if b.catalog != nil {
		b.catalog.SetProxyURL(s.ProxyURL)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	adapter := llm.NewAdapter(llm.Config{
		Provider:        s.LLMProvider,
		Protocol:        s.LLMProtocol,
		BaseURL:         s.LLMBaseURL,
		APIKey:          apiKey,
		Model:           s.LLMModel,
		ReasoningEffort: s.LLMReasoningEffort,
		ProxyURL:        s.ProxyURL,
		Catalog:         b.catalog,
		MaxRetries:      1,
		RetryBaseDelay:  250 * time.Millisecond,
	})
	models, err := adapter.ListModels(ctx)
	if err != nil {
		return nil, sanitizeSecret(err.Error(), apiKey)
	}
	return models, nil
}

func (b *RealBackend) TestSearchConnection(ctx context.Context, s contracts.Settings) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	client := search.NewClientFromSettings(s)
	return client.Ping(ctx)
}

func sanitizeSecret(msg, secret string) error {
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "[redacted]")
	}
	return errors.New(msg)
}

func (b *RealBackend) DownloadASRModel(ctx context.Context, modelID, mirror string) (string, error) {
	cfg := b.currentSettings()
	b.toolkit.SetProxyURL(cfg.ProxyURL)
	b.models.SetProxyURL(cfg.ProxyURL)

	_ = b.diag.Info("asr", "model_download_start", "", map[string]any{"model": modelID, "mirror": mirror})
	path, err := b.models.Ensure(ctx, modelID, mirror, nil)
	if err != nil {
		_ = b.diag.Error("asr", "model_download_failed", "", map[string]any{"model": modelID, "error": err.Error()})
		return "", err
	}
	if spec, ok := b.models.LookupSpec(modelID); ok && strings.TrimSpace(spec.SHA256) != "" {
		if _, vadErr := b.models.EnsureVAD(ctx, mirror, nil); vadErr != nil {
			_ = b.diag.Warn("asr", "vad_download_failed", "", map[string]any{"error": vadErr.Error()})
		}
		if _, toolErr := b.toolkit.Ensure(ctx, media.ToolCrispASR, nil); toolErr != nil {
			_ = b.diag.Warn("asr", "crispasr_download_failed", "", map[string]any{"error": toolErr.Error()})
		}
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
	hadSummaryBefore := session.Summary != nil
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
		OnTranscriptUpdated: func(bundle *contracts.TranscriptBundle) {
			if bundle == nil {
				return
			}
			artDir, err := b.store.EnsureArtifactDir(session.ID)
			if err == nil {
				bundle.ArtifactDir = artDir
				_ = pipeline.WriteArtifacts(artDir, bundle, session.Summary)
			}
			if handedOff != nil {
				handedOff = bundle
			}
			nextStatus := session.Status
			if hadSummaryBefore {
				nextStatus = contracts.StatusReady
			}
			emit(UIEvent{
				Kind:      EventBundleReady,
				SessionID: session.ID,
				Status:    nextStatus,
				StageNote: "文稿纠偏与术语校对已更新",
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

	var summaryBundle *contracts.TranscriptBundle
	if res != nil && res.StoppedReason == "handoff" && res.Bundle != nil {
		summaryBundle = res.Bundle
	} else if !hadSummaryBefore {
		if handedOff != nil {
			summaryBundle = handedOff
		} else if res != nil && res.Bundle != nil {
			summaryBundle = res.Bundle
		}
	}

	if summaryBundle != nil {
		b.runSummaryStage(ctx, session, summaryBundle, cfg, llmClient, llmConfigured, emit)
	}

	finalStatus := contracts.StatusReady
	if summaryBundle == nil && res != nil && res.Status != "" {
		finalStatus = res.Status
	} else if session.Status == contracts.StatusFailed {
		finalStatus = contracts.StatusFailed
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
		session.Summary = fallbackSummary
		session.Status = contracts.StatusReady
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
		session.Status = contracts.StatusFailed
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
	session.Summary = sumRes
	session.Status = contracts.StatusReady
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
	if b.catalog != nil {
		b.catalog.SetProxyURL(cfg.ProxyURL)
	}
	return llm.NewAdapterFromSettingsWithCatalog(cfg, b.catalog)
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
	searchClient := search.NewClientFromSettings(cfg)
	ag := agentloop.NewAgent(llmClient, toolset, agentloop.AgentConfig{
		MaxTurns:        10,
		CookieBrowser:   cfg.CookieBrowser,
		CookieFile:      cfg.CookieFile,
		ASREngine:       cfg.ASREngine,
		OutputLang:      cfg.OutputLanguage,
		Model:           cfg.LLMModel,
		ReasoningEffort: cfg.LLMReasoningEffort,
		LLMConfigured:   llmConfigured,
		Search:          searchClient,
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
	t.backend.toolkit.SetProxyURL(cfg.ProxyURL)
	t.backend.models.SetProxyURL(cfg.ProxyURL)
	if engineID == "" {
		engineID = cfg.ASREngine
	}

	if shouldAutoEnsureCrispASR(cfg, engineID, t.backend.dirs.ToolsDir, t.backend.dirs.ModelsDir) {
		if _, err := t.backend.toolkit.Ensure(ctx, media.ToolCrispASR, nil); err != nil {
			_ = t.backend.diag.Warn("asr", "auto_install_crispasr_failed", "", map[string]any{"error": err.Error()})
		}
	}

	reg := asr.NewRegistryFromSettings(cfg, t.backend.dirs.ToolsDir, t.backend.dirs.ModelsDir)
	tr, info, err := reg.Resolve(ctx, engineID)
	if err != nil {
		return nil, err
	}

	modelID := strings.TrimSpace(cfg.ASRModel)
	if modelID == "" {
		modelID = asr.DefaultPrimaryModel
	}
	if isNativeModelManagedEngine(info.ID) {
		spec, known := t.backend.models.LookupSpec(modelID)
		if !known {
			if info.DefaultModel != "" {
				modelID = info.DefaultModel
			} else {
				modelID = asr.DefaultPrimaryModel
			}
			spec, _ = t.backend.models.LookupSpec(modelID)
		}
		if _, err := t.backend.models.Ensure(ctx, modelID, cfg.ModelMirror, nil); err != nil {
			if ctx.Err() == nil && spec.ModelScopeURL == "" && modelID != asr.ModelLargeV3TurboQ5 {
				if _, fbErr := t.backend.models.Ensure(ctx, asr.ModelLargeV3TurboQ5, cfg.ModelMirror, nil); fbErr == nil {
					_ = t.backend.diag.Warn("asr", "model_mirror_fallback_to_turbo", "", map[string]any{
						"requested_model": modelID,
						"fallback_model":  asr.ModelLargeV3TurboQ5,
						"error":           err.Error(),
					})
					modelID = asr.ModelLargeV3TurboQ5
				} else {
					return nil, err
				}
			} else {
				return nil, err
			}
		}
		_, _ = t.backend.models.EnsureVAD(ctx, cfg.ModelMirror, nil)
	}

	res, err := tr.Transcribe(ctx, wavPath, asr.TranscribeOptions{
		Model:    modelID,
		Language: langHint,
		Mirror:   cfg.ModelMirror,
	}, nil)
	if err != nil && runtime.GOOS == "windows" && info.ID == asr.EngineWindowsWhisperVulkan && strings.Contains(strings.ToLower(err.Error()), "vulkan") {
		if _, cpuErr := t.backend.toolkit.Ensure(ctx, media.ToolCrispASRCPU, nil); cpuErr == nil {
			res, err = tr.Transcribe(ctx, wavPath, asr.TranscribeOptions{
				Model:    modelID,
				Language: langHint,
				Mirror:   cfg.ModelMirror,
			}, nil)
		}
	}
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(res.RawText)
	if raw == "" {
		raw = asr.BuildRawText(res.Segments)
	}
	meta := contracts.MediaMeta{
		ID:           fmt.Sprintf("local-%d", time.Now().UnixNano()),
		LocalPath:    inputPath,
		Platform:     "local",
		Title:        strings.TrimSuffix(filepath.Base(inputPath), filepath.Ext(inputPath)),
		Language:     res.Language,
		SourceMethod: "asr:" + res.EngineID,
		CreatedAt:    time.Now().UTC(),
	}
	if len(res.Segments) > 0 {
		meta.DurationSec = res.Segments[len(res.Segments)-1].End
	}
	if sidecar, ok := media.LoadAudioSidecarMeta(inputPath); ok {
		if sidecar.ID != "" {
			meta.ID = sidecar.ID
		}
		if sidecar.URL != "" {
			meta.URL = sidecar.URL
		}
		if sidecar.Platform != "" {
			meta.Platform = sidecar.Platform
		}
		if sidecar.Title != "" {
			meta.Title = sidecar.Title
		}
		if sidecar.Channel != "" {
			meta.Channel = sidecar.Channel
		}
		if sidecar.DurationSec > 0 {
			meta.DurationSec = sidecar.DurationSec
		}
		if meta.Language == "" && sidecar.Language != "" {
			meta.Language = sidecar.Language
		}
	}
	return &contracts.TranscriptBundle{
		Meta:      meta,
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
		if o.Detected {
			names = append(names, o.ID)
		}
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
	tainted := ev.Name == "probe_url" ||
		ev.Name == "fetch_subtitles" ||
		ev.Name == "run_ytdlp_custom" ||
		ev.Name == "run_custom_ytdlp" ||
		ev.Name == "web_search" ||
		ev.Name == "web_batch_search" ||
		ev.Name == "web_extract"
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

func isNativeModelManagedEngine(engineID string) bool {
	switch engineID {
	case asr.EngineMacOSWhisperCoreML, asr.EngineWindowsWhisperVulkan, asr.EngineWindowsWhisperCUDA:
		return true
	default:
		return false
	}
}

func shouldAutoEnsureCrispASR(cfg contracts.Settings, engineID, toolsDir, modelsDir string) bool {
	req := strings.TrimSpace(engineID)
	if isNativeModelManagedEngine(req) {
		return true
	}
	if req != "" && !strings.EqualFold(req, "auto") {
		return false
	}
	reg := asr.NewRegistryFromSettings(cfg, toolsDir, modelsDir)
	tr, info, err := reg.Resolve(context.Background(), "auto")
	if err != nil || info.ID == asr.EngineCloudOpenAI {
		return true
	}
	if info.ID == asr.EngineMacOSMLX {
		if mlx, ok := tr.(*asr.MacOSMLXBackend); ok && !mlx.HasDirectRunner() {
			return true
		}
	}
	return false
}

func newRunID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("run-%d-%s", time.Now().Unix(), hex.EncodeToString(b[:]))
}
