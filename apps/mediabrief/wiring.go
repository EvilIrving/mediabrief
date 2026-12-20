package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/asr"
	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/media"
	"github.com/EvilIrving/mediabrief/internal/mediamcp"
	"github.com/EvilIrving/mediabrief/internal/modelcatalog"
	"github.com/EvilIrving/mediabrief/internal/pipeline"
	"github.com/EvilIrving/mediabrief/internal/runtimekit"
	"github.com/EvilIrving/mediabrief/internal/search"
	"github.com/EvilIrving/mediabrief/internal/store"
	agio "github.com/nsgo-dev/nsgo-agio"
	"github.com/nsgo-dev/nsgo-agio/agent"
	"github.com/nsgo-dev/nsgo-agio/agent/builtin"
	"github.com/nsgo-dev/nsgo-agio/host"
	"github.com/nsgo-dev/nsgo-agio/shellenv"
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

type sessionCookieOverride struct {
	browser string
	file    string
	skipped bool
}

type RealBackend struct {
	dirs          runtimekit.AppDirs
	store         *store.Store
	diag          *runtimekit.DiagJournal
	toolkit       *media.Toolkit
	media         *media.Client
	models        *asr.ModelManager
	mcpSrv        *mediamcp.Server
	catalog       *modelcatalog.Catalog
	builtinDriver *builtin.Driver
	host          *host.Host
	agio          *filteredAgioBackend
	skillDir      string
	baseEnv       []string
	prewarmCtx    context.Context
	prewarmCancel context.CancelFunc

	mu             sync.Mutex
	settings       contracts.Settings
	eventHook      func(UIEvent)
	convBySession  map[string]string
	sessionCookies map[string]sessionCookieOverride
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
	cat := modelcatalog.New(modelcatalog.Options{
		CacheDir: dirs.DataDir,
		ProxyURL: cfg.ProxyURL,
	})
	contracts.NormalizeLLMSettings(&cfg)
	sanitizeSettingsModels(&cfg, cat)
	search.NormalizeSettings(&cfg)
	cfg.SyncActiveProfiles()
	tk.SetProxyURL(cfg.ProxyURL)
	tk.SetPreferredMirror(cfg.ModelMirror)
	mm.SetProxyURL(cfg.ProxyURL)

	skillDir, err := mediamcp.EnsureSkillDir(filepath.Join(dirs.DataDir, "skills"))
	if err != nil {
		return nil, err
	}

	prewarmCtx, prewarmCancel := context.WithCancel(context.Background())
	b := &RealBackend{
		dirs:           dirs,
		store:          st,
		diag:           diag,
		toolkit:        tk,
		media:          mc,
		models:         mm,
		catalog:        cat,
		skillDir:       skillDir,
		prewarmCtx:     prewarmCtx,
		prewarmCancel:  prewarmCancel,
		settings:       cfg,
		convBySession:  make(map[string]string),
		sessionCookies: make(map[string]sessionCookieOverride),
	}

	mcpSrv, err := mediamcp.Listen(mediamcp.ServerOptions{
		Tools:         &realMediaToolset{backend: b},
		Search:        b.buildSearchClient(cfg),
		CookieBrowser: cfg.CookieBrowser,
		CookieFile:    cfg.CookieFile,
		ASREngine:     cfg.ASREngine,
		Hooks: mediamcp.Hooks{
			OnStatus: func(sessionID string, status contracts.SessionStatus, note, title, platform string) {
				b.emitEvent(UIEvent{
					Kind:      EventSessionUpdated,
					SessionID: sessionID,
					Status:    status,
					StageNote: note,
					Title:     title,
					Platform:  platform,
				})
			},
			OnBundle: func(sessionID string, bundle *contracts.TranscriptBundle, _ bool) {
				b.emitEvent(UIEvent{
					Kind:      EventBundleReady,
					SessionID: sessionID,
					Bundle:    bundle,
					Title:     bundle.Meta.Title,
					Platform:  bundle.Meta.Platform,
				})
			},
			OnAction: func(sessionID string, action contracts.ActionRequest) {
				actCopy := action
				b.emitEvent(UIEvent{
					Kind:      EventActionRequest,
					SessionID: sessionID,
					Status:    contracts.StatusWaitingUser,
					StageNote: action.Title,
					Action:    &actCopy,
					Platform:  action.Platform,
				})
			},
			OnSummary: func(sessionID string, bundle *contracts.TranscriptBundle, summary *contracts.SummaryResult) {
				b.emitEvent(UIEvent{
					Kind:      EventSummaryDone,
					SessionID: sessionID,
					Status:    contracts.StatusReady,
					StageNote: "整理完成",
					Bundle:    bundle,
					Summary:   summary,
					Title:     bundle.Meta.Title,
					Platform:  bundle.Meta.Platform,
				})
			},
		},
	})
	if err != nil {
		return nil, err
	}
	b.mcpSrv = mcpSrv

	baseEnv := shellenv.Load()
	b.baseEnv = baseEnv
	runtimeEnv := envWithProxy(baseEnv, cfg.ProxyURL)
	builtinDriver := &builtin.Driver{
		SessionsDir: filepath.Join(dirs.DataDir, "agio-builtin"),
		Env:         runtimeEnv,
		Client:      dynamicStreamingHTTPClient(func() string { return b.currentSettings().ProxyURL }),
		Models: func() []builtin.ModelConfig {
			return builtinModelsFromSettingsWithCatalog(b.currentSettings(), b.catalog)
		},
	}
	b.builtinDriver = builtinDriver

	b.host = host.New(host.Options{
		Dir:            st.ArtifactsRoot(),
		StateDir:       filepath.Join(dirs.DataDir, "agio-proc"),
		Env:            runtimeEnv,
		Skills:         []string{skillDir},
		Disabled:       disabledToolsFromSettings(cfg),
		DisabledModels: slices.Clone(cfg.AgioDisabledModels),
		LastModel:      cfg.AgioLastModel,
		Drivers: map[agent.Tool]agent.Driver{
			agent.Builtin: builtinDriver,
		},
	})
	b.agio = newFilteredAgioBackend(b.host, cat)

	_ = diag.Info("app", "backend_initialized", "", map[string]any{
		"data_dir":   dirs.DataDir,
		"config_dir": dirs.ConfigDir,
		"asr_engine": cfg.ASREngine,
	})
	return b, nil
}

func (b *RealBackend) Close() error {
	if b.prewarmCancel != nil {
		b.prewarmCancel()
	}
	var firstErr error
	if b.agio != nil {
		if err := b.agio.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	} else if b.host != nil {
		if err := b.host.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if b.mcpSrv != nil {
		if err := b.mcpSrv.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (b *RealBackend) Agio() agio.Backend {
	if b.agio != nil {
		return b.agio
	}
	return b.host
}

func (b *RealBackend) SetEventHook(fn func(UIEvent)) {
	b.mu.Lock()
	b.eventHook = fn
	b.mu.Unlock()
}

func (b *RealBackend) emitEvent(ev UIEvent) {
	b.mu.Lock()
	hook := b.eventHook
	b.mu.Unlock()
	if hook != nil {
		hook(ev)
	}
}

func (b *RealBackend) buildSearchClient(cfg contracts.Settings) search.Client {
	return search.NewClient(search.Config{
		Provider:         cfg.SearchProvider,
		BaseURL:          cfg.SearchBaseURL,
		APIKey:           cfg.SearchAPIKey,
		ProxyURL:         cfg.ProxyURL,
		AnySearchEnvPath: filepath.Join(b.dirs.DataDir, "anysearch.env"),
	})
}

func (b *RealBackend) effectiveSessionCookies(sessionID string, cfg contracts.Settings) (string, string) {
	b.mu.Lock()
	ov, hasOverride := b.sessionCookies[sessionID]
	b.mu.Unlock()
	if hasOverride {
		if ov.skipped {
			return "", ""
		}
		return ov.browser, ov.file
	}
	return cfg.CookieBrowser, cfg.CookieFile
}

func (b *RealBackend) EnsureSessionConversation(sess contracts.Session) (string, error) {
	artDir, err := b.store.EnsureArtifactDir(sess.ID)
	if err != nil {
		return "", err
	}
	cfg := b.currentSettings()
	cookieBrowser, cookieFile := b.effectiveSessionCookies(sess.ID, cfg)
	mcpAgent := b.mcpSrv.RegisterSession(mediamcp.SessionState{
		SessionID:      sess.ID,
		Title:          sess.Title,
		SourceURL:      sess.SourceURL,
		LocalFile:      sess.LocalFile,
		Platform:       sess.Platform,
		OutputLanguage: firstNonEmptyStr(sess.OutputLanguage, cfg.OutputLanguage, "zh"),
		SummaryMode:    firstNonEmptyStr(sess.SummaryMode, cfg.SummaryMode, "standard"),
		CookieBrowser:  cookieBrowser,
		CookieFile:     cookieFile,
		ASREngine:      cfg.ASREngine,
		ArtifactDir:    artDir,
		Model:          firstNonEmptyStr(sess.AgioModel, cfg.AgioLastModel),
		Bundle:         sess.Bundle,
		Summary:        sess.Summary,
	})

	b.mu.Lock()
	existingID := b.convBySession[sess.ID]
	b.mu.Unlock()
	if existingID != "" && b.host.State().Conversation(existingID) != nil {
		return existingID, nil
	}

	convID, err := b.host.Create(agio.Create{
		Dir:        artDir,
		Title:      sess.Title,
		Skills:     []string{b.skillDir},
		MCPServers: []agent.MCPServer{mcpAgent},
		Model:      sess.AgioModel,
		Effort:     sess.AgioEffort,
		Tier:       sess.AgioTier,
		Cursor:     sess.AgioCursor,
		Earlier:    toAgioEarlier(sess.AgioEarlier),
		Created:    sess.CreatedAt,
		Updated:    sess.UpdatedAt,
	})
	if err != nil {
		return "", err
	}
	if c := b.host.State().Conversation(convID); c != nil && c.Model != "" {
		b.mcpSrv.UpdateSession(sess.ID, func(st *mediamcp.SessionState) {
			st.Model = c.Model
		})
	}
	b.mu.Lock()
	b.convBySession[sess.ID] = convID
	b.mu.Unlock()
	return convID, nil
}

func (b *RealBackend) SessionConvID(sessionID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.convBySession[sessionID]
}

func (b *RealBackend) PrepareMediaPrompt(sess contracts.Session, userText, localFile string) (string, []string) {
	return formatMediaInitialPrompt(sess, userText, localFile)
}

func (b *RealBackend) ApplyActionChoice(sess *contracts.Session, actionID, chosenID, userInput string) (string, error) {
	if sess == nil {
		return "", errors.New("session is nil")
	}
	var (
		ov         sessionCookieOverride
		choiceNote string
	)
	switch chosenID {
	case "cookie_file":
		ov.file = firstNonEmptyStr(userInput, b.currentSettings().CookieFile)
		choiceNote = fmt.Sprintf("已提供本地 cookies.txt 文件（%s），请使用该凭证继续提取字幕或音轨并完成校对与摘要整理。", ov.file)
	case "skip":
		ov.skipped = true
		choiceNote = "已选择跳过浏览器 Cookie，请尝试无 Cookie 提取或改用音频下载加本地语音转录完成整理。"
	default:
		ov.browser = chosenID
		choiceNote = fmt.Sprintf("已授权读取 %s 浏览器 Cookie，请继续提取字幕或音轨并完成校对与摘要整理。", chosenID)
	}

	b.mu.Lock()
	b.sessionCookies[sess.ID] = ov
	b.mu.Unlock()

	b.mcpSrv.UpdateSession(sess.ID, func(st *mediamcp.SessionState) {
		st.CookieBrowser = ov.browser
		st.CookieFile = ov.file
	})
	if sess.PendingAction != nil && (actionID == "" || sess.PendingAction.ID == actionID) {
		sess.PendingAction.Resolved = true
		sess.PendingAction.ChosenID = chosenID
		sess.PendingAction.UserInput = userInput
	}
	return choiceNote, nil
}

func (b *RealBackend) SuggestSessionTitle(ctx context.Context, prompt, uiLang string) (string, error) {
	cfg := b.currentSettings()
	if uiLang != "" {
		cfg.UILanguage = uiLang
	}
	np, ok := namingProviderFromSettings(cfg)
	if !ok {
		return "", errors.New("no naming model configured")
	}
	return np.Suggest(ctx, prompt)
}

func (b *RealBackend) RunLocalFastPath(ctx context.Context, session *contracts.Session, text, localFile string, emit func(UIEvent)) {
	if session == nil {
		return
	}
	artDir, err := b.store.EnsureArtifactDir(session.ID)
	if err != nil {
		emit(UIEvent{Kind: EventError, SessionID: session.ID, Err: err.Error()})
		return
	}
	cfg := b.currentSettings()
	toolset := &realMediaToolset{backend: b}

	var (
		bundle *contracts.TranscriptBundle
		runErr error
	)

	if localFile != "" {
		ext := strings.ToLower(filepath.Ext(localFile))
		if ext == ".txt" || ext == ".md" || ext == ".srt" || ext == ".vtt" {
			emit(UIEvent{Kind: EventSessionUpdated, SessionID: session.ID, Status: contracts.StatusExploring, StageNote: "读取本地文稿"})
			bundle, runErr = toolset.ReadTextFile(localFile)
		} else {
			emit(UIEvent{Kind: EventSessionUpdated, SessionID: session.ID, Status: contracts.StatusTranscribing, StageNote: "执行本地语音转录"})
			bundle, runErr = toolset.TranscribeLocal(ctx, localFile, cfg.OutputLanguage, cfg.ASREngine)
		}
	} else if session.SourceURL != "" {
		cookieBrowser, cookieFile := b.effectiveSessionCookies(session.ID, cfg)
		emit(UIEvent{Kind: EventSessionUpdated, SessionID: session.ID, Status: contracts.StatusExploring, StageNote: "探查媒体源"})
		probe, pErr := toolset.ProbeURL(ctx, session.SourceURL, cookieBrowser, cookieFile)
		if pErr != nil && probe.NeedCookie {
			req := contracts.ActionRequest{
				ID:       fmt.Sprintf("act_%d", time.Now().UnixMilli()),
				Kind:     contracts.ActionNeedCookie,
				Title:    "需要站点登录 Cookie",
				Detail:   firstNonEmptyStr(probe.Note, "当前站点要求浏览器登录态才能获取高清字幕或音轨。"),
				Platform: probe.Platform,
				Options:  fastPathCookieOptions(toolset.ListCookieBrowsers()),
			}
			emit(UIEvent{Kind: EventActionRequest, SessionID: session.ID, Status: contracts.StatusWaitingUser, Action: &req, Platform: probe.Platform})
			return
		}
		if pErr != nil {
			emit(UIEvent{Kind: EventError, SessionID: session.ID, Err: pErr.Error()})
			return
		}
		if len(probe.SubtitleLangs) > 0 || len(probe.AutoSubLangs) > 0 {
			bundle, runErr = toolset.FetchSubtitles(ctx, session.SourceURL, cfg.OutputLanguage, cookieBrowser, cookieFile)
		}
		if bundle == nil {
			emit(UIEvent{Kind: EventSessionUpdated, SessionID: session.ID, Status: contracts.StatusTranscribing, StageNote: "下载音频并执行本地转录"})
			audioPath, meta, dErr := toolset.DownloadAudio(ctx, session.SourceURL, cookieBrowser, cookieFile)
			if dErr != nil {
				runErr = dErr
			} else {
				bundle, runErr = toolset.TranscribeLocal(ctx, audioPath, cfg.OutputLanguage, cfg.ASREngine)
				if bundle != nil {
					if meta.Title != "" {
						bundle.Meta.Title = meta.Title
					}
					if meta.Platform != "" {
						bundle.Meta.Platform = meta.Platform
					}
					bundle.Meta.URL = session.SourceURL
				}
			}
		}
	} else {
		bundle = &contracts.TranscriptBundle{
			Meta: contracts.MediaMeta{
				ID:           session.ID,
				Platform:     "local",
				Title:        session.Title,
				SourceMethod: "text",
				CreatedAt:    time.Now().UTC(),
			},
			RawText: strings.TrimSpace(text),
		}
	}

	if runErr != nil || bundle == nil {
		errMsg := "未能提取可用文稿"
		if runErr != nil {
			errMsg = runErr.Error()
		}
		emit(UIEvent{Kind: EventError, SessionID: session.ID, Err: errMsg})
		return
	}

	bundle.ArtifactDir = artDir
	if bundle.Meta.ID == "" {
		bundle.Meta.ID = session.ID
	}
	if bundle.Meta.CreatedAt.IsZero() {
		bundle.Meta.CreatedAt = time.Now().UTC()
	}
	cleanMD := pipeline.FormatTimestampedTranscript(bundle)
	sum := &contracts.SummaryResult{
		SessionID:       session.ID,
		ArtifactDir:     artDir,
		OutputLanguage:  firstNonEmptyStr(session.OutputLanguage, cfg.OutputLanguage, "zh"),
		Mode:            firstNonEmptyStr(session.SummaryMode, cfg.SummaryMode, "standard"),
		SummaryMarkdown: "## 本地直通文稿已就绪\n\n已通过本地工具提取原始字幕或语音转录稿，可在「转录稿」与「产物文件」标签页查看或导出。\n\n若需自动生成结构化摘要与专有名词联网校对，可直接使用本机已登录的 Claude Code、Codex、pi、OpenCode 等 CLI，或在「设置 → Agent 与模型」中填入任意内置 API Key。",
		CleanTranscript: cleanMD,
		Model:           "local-direct",
		GeneratedAt:     time.Now().UTC(),
	}
	_ = pipeline.WriteArtifacts(artDir, bundle, sum)
	emit(UIEvent{Kind: EventBundleReady, SessionID: session.ID, Bundle: bundle, Title: bundle.Meta.Title, Platform: bundle.Meta.Platform})
	emit(UIEvent{Kind: EventSummaryDone, SessionID: session.ID, Status: contracts.StatusReady, Bundle: bundle, Summary: sum, Title: bundle.Meta.Title, Platform: bundle.Meta.Platform})
}

func fastPathCookieOptions(browsers []string) []contracts.ActionOption {
	if len(browsers) == 0 {
		browsers = []string{"chrome", "safari", "edge", "firefox"}
	}
	opts := make([]contracts.ActionOption, 0, len(browsers)+2)
	for i, br := range browsers {
		opts = append(opts, contracts.ActionOption{
			ID:      br,
			Label:   "使用 " + strings.ToUpper(br[:1]) + br[1:] + " Cookie",
			Primary: i == 0,
		})
	}
	opts = append(opts,
		contracts.ActionOption{ID: "cookie_file", Label: "使用 cookies.txt"},
		contracts.ActionOption{ID: "skip", Label: "无 Cookie 重试"},
	)
	return opts
}

func (b *RealBackend) LoadSettings() (contracts.Settings, error) {
	cfg, err := b.store.LoadSettings()
	if err != nil {
		def := contracts.DefaultSettings()
		contracts.NormalizeLLMSettings(&def)
		sanitizeSettingsModels(&def, b.catalog)
		search.NormalizeSettings(&def)
		def.SyncActiveProfiles()
		return def, err
	}
	contracts.NormalizeLLMSettings(&cfg)
	sanitizeSettingsModels(&cfg, b.catalog)
	search.NormalizeSettings(&cfg)
	cfg.SyncActiveProfiles()
	b.mu.Lock()
	b.settings = cfg.Clone()
	b.mu.Unlock()
	return cfg, nil
}

func (b *RealBackend) SaveSettings(s contracts.Settings) error {
	contracts.NormalizeLLMSettings(&s)
	sanitizeSettingsModels(&s, b.catalog)
	search.NormalizeSettings(&s)
	s.SyncActiveProfiles()
	if err := b.store.SaveSettings(s); err != nil {
		return err
	}
	b.mu.Lock()
	prev := b.settings.Clone()
	b.settings = s.Clone()
	b.mu.Unlock()

	if prev.ProxyURL != s.ProxyURL || prev.ModelMirror != s.ModelMirror {
		b.syncDownloadClients(s)
		if prev.ProxyURL != s.ProxyURL {
			if b.catalog != nil {
				b.catalog.SetProxyURL(s.ProxyURL)
			}
			if b.builtinDriver != nil {
				b.builtinDriver.SetEnv(envWithProxy(b.baseEnv, s.ProxyURL))
			}
		}
	}
	if b.mcpSrv != nil {
		b.mcpSrv.SetDefaults(s.CookieBrowser, s.CookieFile, s.ASREngine, b.buildSearchClient(s))
	}
	if b.host != nil && !slices.Equal(prev.AgioDisabledModels, s.AgioDisabledModels) {
		nextSet := make(map[string]bool, len(s.AgioDisabledModels))
		for _, k := range s.AgioDisabledModels {
			nextSet[k] = true
		}
		var turnOff, turnOn []string
		for _, k := range s.AgioDisabledModels {
			if !slices.Contains(prev.AgioDisabledModels, k) {
				turnOff = append(turnOff, k)
			}
		}
		for _, k := range prev.AgioDisabledModels {
			if !nextSet[k] {
				turnOn = append(turnOn, k)
			}
		}
		if len(turnOff) > 0 {
			_ = b.host.EnableModels(turnOff, false)
		}
		if len(turnOn) > 0 {
			_ = b.host.EnableModels(turnOn, true)
		}
	}
	if b.host != nil && settingsAffectAgentHost(prev, s) {
		disabledSet := map[agent.Tool]bool{}
		for _, t := range disabledToolsFromSettings(s) {
			disabledSet[t] = true
		}
		for _, t := range agent.Tools {
			_ = b.host.Enable(t, !disabledSet[t])
		}
		if b.agio != nil {
			b.agio.Discover()
		} else {
			b.host.Discover()
		}
	}
	return nil
}

func settingsAffectAgentHost(prev, next contracts.Settings) bool {
	if prev.ProxyURL != next.ProxyURL ||
		prev.AgentBackend != next.AgentBackend ||
		prev.LLMProvider != next.LLMProvider ||
		prev.LLMProtocol != next.LLMProtocol ||
		prev.LLMBaseURL != next.LLMBaseURL ||
		prev.LLMAPIKey != next.LLMAPIKey ||
		prev.LLMModel != next.LLMModel ||
		prev.LLMReasoningEffort != next.LLMReasoningEffort ||
		!slices.Equal(prev.AgioDisabledAgents, next.AgioDisabledAgents) {
		return true
	}
	return !reflect.DeepEqual(prev.LLMProviders, next.LLMProviders)
}

func (b *RealBackend) currentSettings() contracts.Settings {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.settings.Clone()
}

func (b *RealBackend) ListSessions() ([]contracts.Session, error) {
	list, err := b.store.ListSessions()
	if err != nil {
		return nil, err
	}
	out := make([]contracts.Session, len(list))
	for i, s := range list {
		out[i] = *s
	}
	return out, nil
}

func (b *RealBackend) SaveSession(s contracts.Session) error {
	if b.mcpSrv != nil {
		b.mcpSrv.UpdateSession(s.ID, func(st *mediamcp.SessionState) {
			if s.Title != "" {
				st.Title = s.Title
			}
			if s.OutputLanguage != "" {
				st.OutputLanguage = s.OutputLanguage
			}
			if s.SummaryMode != "" {
				st.SummaryMode = s.SummaryMode
			}
			if s.AgioModel != "" {
				st.Model = s.AgioModel
			}
		})
	}
	return b.store.SaveSession(&s)
}

func (b *RealBackend) DeleteSession(id string) error {
	b.mu.Lock()
	convID := b.convBySession[id]
	delete(b.convBySession, id)
	delete(b.sessionCookies, id)
	b.mu.Unlock()
	if convID != "" && b.host != nil {
		_ = b.host.Remove(convID)
	}
	if b.mcpSrv != nil {
		b.mcpSrv.ForgetSession(id)
	}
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
		detail := "未安装（首次使用时将自动下载）"
		if st.Installed {
			detail = st.Source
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

func (b *RealBackend) syncDownloadClients(cfg contracts.Settings) {
	if b.toolkit != nil {
		b.toolkit.SetProxyURL(cfg.ProxyURL)
		b.toolkit.SetPreferredMirror(cfg.ModelMirror)
	}
	if b.models != nil {
		b.models.SetProxyURL(cfg.ProxyURL)
	}
}

func (b *RealBackend) UpdateYTDLP(ctx context.Context) (string, error) {
	b.syncDownloadClients(b.currentSettings())
	ver, err := b.toolkit.UpdateYTDLP(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(ver), nil
}

func (b *RealBackend) DefaultCookiePath() string {
	return formatDefaultCookiePath(runtime.GOOS, b.dirs.ConfigDir)
}

func formatDefaultCookiePath(goos, configDir string) string {
	if configDir != "" {
		return filepath.Join(configDir, "cookies.txt")
	}
	if resolved, err := runtimekit.ResolveDirs(runtimekit.DefaultAppName); err == nil && resolved.ConfigDir != "" {
		return filepath.Join(resolved.ConfigDir, "cookies.txt")
	}
	if goos == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, runtimekit.DefaultAppName, "cookies.txt")
		}
		return filepath.Join("AppData", "Roaming", runtimekit.DefaultAppName, "cookies.txt")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if goos == "darwin" {
			return filepath.Join(home, "Library", "Application Support", runtimekit.DefaultAppName, "cookies.txt")
		}
		return filepath.Join(home, ".config", "mediabrief", "cookies.txt")
	}
	return "cookies.txt"
}

func (b *RealBackend) TestLLMConnection(ctx context.Context, s contracts.Settings) (string, error) {
	contracts.NormalizeLLMSettings(&s)
	sanitizeSettingsModels(&s, b.catalog)
	key := strings.TrimSpace(s.LLMAPIKey)
	if key == "" {
		return "", errors.New("请先填写 API Key")
	}
	if models, err := listRemoteModelsWithCatalog(ctx, s, b.catalog, false); err == nil && len(models) > 0 {
		cur := strings.TrimSpace(s.LLMModel)
		if cur != "" && slices.Contains(models, cur) {
			return fmt.Sprintf("连接正常 · %s（共 %d 个最新模型）", cur, len(models)), nil
		}
		return fmt.Sprintf("连接正常 · 可用 %d 个最新模型", len(models)), nil
	}
	return probeModelCompletion(ctx, s, key)
}

func (b *RealBackend) ListLLMModels(ctx context.Context, s contracts.Settings) ([]string, error) {
	return listRemoteModelsWithCatalog(ctx, s, b.catalog, true)
}

func (b *RealBackend) TestSearchConnection(ctx context.Context, s contracts.Settings) (string, error) {
	search.NormalizeSettings(&s)
	sc := b.buildSearchClient(s)
	detail, err := sc.Ping(ctx)
	if err != nil {
		return "", sanitizeErrSecret(err, s.SearchAPIKey)
	}
	return detail, nil
}

func (b *RealBackend) PrewarmASR(ctx context.Context) error {
	if b == nil {
		return nil
	}
	baseCtx := b.prewarmCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	runCtx, cancel := context.WithCancel(baseCtx)
	defer cancel()
	if ctx != nil {
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
	}

	cfg := b.currentSettings()
	_ = b.diag.Info("asr", "prewarm_started", "", map[string]any{
		"engine": cfg.ASREngine,
		"model":  cfg.ASRModel,
		"mirror": cfg.ModelMirror,
	})
	_, info, modelID, err := b.ensureNativeEngineAndModel(runCtx, cfg, cfg.ASREngine, true)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			_ = b.diag.Warn("asr", "prewarm_failed", "", map[string]any{"error": err.Error()})
		}
		return err
	}
	_ = b.diag.Info("asr", "prewarm_done", "", map[string]any{
		"engine": info.ID,
		"model":  modelID,
	})
	return nil
}

func (b *RealBackend) DownloadASRModel(ctx context.Context, modelID, mirror string) (string, error) {
	cfg := b.currentSettings()
	cfg.ModelMirror = firstNonEmptyStr(mirror, cfg.ModelMirror)
	b.syncDownloadClients(cfg)

	if _, err := b.toolkit.Ensure(ctx, media.ToolCrispASR, nil); err != nil {
		_ = b.diag.Warn("asr", "ensure_crispasr_on_model_download_failed", "", map[string]any{"error": err.Error()})
	}
	path, err := b.models.Ensure(ctx, modelID, cfg.ModelMirror, nil)
	if err != nil {
		return "", err
	}
	if _, vadErr := b.models.EnsureVAD(ctx, cfg.ModelMirror, nil); vadErr != nil {
		_ = b.diag.Warn("asr", "ensure_vad_on_model_download_failed", "", map[string]any{"error": vadErr.Error()})
	}
	return path, nil
}

func (b *RealBackend) ExportArtifact(session contracts.Session, format, destPath string) (string, error) {
	var content, ext string
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "txt", "text":
		content = pipeline.ExportPlainText(&session)
		ext = ".txt"
	default:
		content = pipeline.ExportMarkdown(&session)
		ext = ".md"
	}
	if destPath == "" {
		baseDir := ""
		if b.dirs.DataDir != "" {
			baseDir = filepath.Join(b.dirs.DataDir, "exports")
		} else {
			baseDir = os.TempDir()
		}
		_ = os.MkdirAll(baseDir, 0o700)
		destPath = filepath.Join(baseDir, fmt.Sprintf("%s%s", sanitizeFilename(session.Title), ext))
	}
	if err := store.WriteFileAtomic(destPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	return destPath, nil
}

func (b *RealBackend) OpenFolder(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("folder path is empty")
	}
	return openFolderNative(path)
}

type realMediaToolset struct {
	backend *RealBackend
}

func (t *realMediaToolset) ytdlpOpts(lang, cookieBrowser, cookieFile string) media.YTDLPOptions {
	cfg := t.backend.currentSettings()
	if cookieBrowser == "" {
		cookieBrowser = cfg.CookieBrowser
	}
	if cookieFile == "" {
		cookieFile = cfg.CookieFile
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
		ProxyURL:       cfg.ProxyURL,
		PreferredLangs: langs,
	}
}

func (t *realMediaToolset) ProbeURL(ctx context.Context, rawURL, cookieBrowser, cookieFile string) (mediamcp.ProbeSummary, error) {
	pr, err := t.backend.media.ProbeURL(ctx, rawURL, t.ytdlpOpts("", cookieBrowser, cookieFile))
	if err != nil {
		var me *media.MediaError
		if errors.As(err, &me) && me.Kind == media.ErrKindNeedCookie {
			return mediamcp.ProbeSummary{
				URL:        rawURL,
				Platform:   me.Platform,
				NeedCookie: true,
				Note:       me.Message,
			}, nil
		}
		return mediamcp.ProbeSummary{URL: rawURL}, err
	}
	var manuals, autos []string
	for _, s := range pr.ManualSubtitles {
		manuals = append(manuals, s.Lang)
	}
	for _, s := range pr.AutoSubtitles {
		autos = append(autos, s.Lang)
	}
	return mediamcp.ProbeSummary{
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

	tr, info, modelID, err := t.backend.ensureNativeEngineAndModel(ctx, cfg, engineID, false)
	if err != nil {
		return nil, err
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

func isNativeModelManagedEngine(engineID string) bool {
	switch engineID {
	case asr.EngineMacOSWhisperCoreML, asr.EngineWindowsWhisperVulkan, asr.EngineWindowsWhisperCUDA:
		return true
	default:
		return false
	}
}

func (b *RealBackend) ensureNativeEngineAndModel(
	ctx context.Context,
	cfg contracts.Settings,
	engineID string,
	strictToolErr bool,
) (asr.Transcriber, contracts.ASREngineInfo, string, error) {
	b.syncDownloadClients(cfg)
	req := strings.TrimSpace(engineID)
	if req == "" {
		req = strings.TrimSpace(cfg.ASREngine)
	}
	if req == "" {
		req = "auto"
	}

	reg := asr.NewRegistryFromSettings(cfg, b.dirs.ToolsDir, b.dirs.ModelsDir)
	tr, info, resolveErr := reg.Resolve(ctx, req)
	needCrispASR, needModel := planASREnsure(req, tr, info, resolveErr)

	if needCrispASR {
		if _, err := b.toolkit.Ensure(ctx, media.ToolCrispASR, nil); err != nil {
			_ = b.diag.Warn("asr", "auto_install_crispasr_failed", "", map[string]any{"error": err.Error()})
			if strictToolErr {
				return nil, info, "", err
			}
		}
		reg = asr.NewRegistryFromSettings(cfg, b.dirs.ToolsDir, b.dirs.ModelsDir)
		tr, info, resolveErr = reg.Resolve(ctx, req)
	}

	if resolveErr != nil {
		return nil, info, "", resolveErr
	}

	modelID := strings.TrimSpace(cfg.ASRModel)
	if modelID == "" {
		modelID = asr.DefaultPrimaryModel
	}
	if needModel && isNativeModelManagedEngine(info.ID) {
		if _, known := b.models.LookupSpec(modelID); !known {
			if info.DefaultModel != "" {
				modelID = info.DefaultModel
			} else {
				modelID = asr.DefaultPrimaryModel
			}
		}
		if _, err := b.models.Ensure(ctx, modelID, cfg.ModelMirror, nil); err != nil {
			if ctx.Err() == nil && modelID != asr.ModelLargeV3TurboQ5 {
				if _, fbErr := b.models.Ensure(ctx, asr.ModelLargeV3TurboQ5, cfg.ModelMirror, nil); fbErr == nil {
					modelID = asr.ModelLargeV3TurboQ5
				} else {
					return nil, info, "", err
				}
			} else {
				return nil, info, "", err
			}
		}
		if _, vadErr := b.models.EnsureVAD(ctx, cfg.ModelMirror, nil); vadErr != nil {
			_ = b.diag.Warn("asr", "auto_install_vad_failed", "", map[string]any{"error": vadErr.Error()})
		}
	}
	return tr, info, modelID, nil
}

func planASREnsure(req string, tr asr.Transcriber, info contracts.ASREngineInfo, resolveErr error) (needCrispASR, needModel bool) {
	req = strings.TrimSpace(req)
	if req == "" || strings.EqualFold(req, "auto") {
		if resolveErr == nil && info.Installed && info.ID != asr.EngineCloudOpenAI {
			if info.ID == asr.EngineMacOSMLX {
				if mlx, ok := tr.(*asr.MacOSMLXBackend); ok && mlx.HasDirectRunner() {
					return false, false
				}
				return true, true
			}
			return false, isNativeModelManagedEngine(info.ID)
		}
		return true, true
	}
	if isNativeModelManagedEngine(req) {
		if resolveErr == nil && info.Installed {
			return false, true
		}
		if req == asr.EngineWindowsWhisperCUDA {
			return false, false
		}
		return true, true
	}
	return false, false
}
