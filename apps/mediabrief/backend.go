package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/pipeline"
	"github.com/EvilIrving/mediabrief/internal/search"
	agio "github.com/nsgo-dev/nsgo-agio"
	"github.com/nsgo-dev/nsgo-agio/agent"
	"github.com/nsgo-dev/nsgo-agio/host"
)

type ToolStatusInfo struct {
	Name      string
	Installed bool
	Version   string
	Path      string
	Detail    string
	CanUpdate bool
}

type UIEventKind string

const (
	EventSessionUpdated UIEventKind = "session_updated"
	EventActionRequest  UIEventKind = "action_request"
	EventBundleReady    UIEventKind = "bundle_ready"
	EventSummaryDone    UIEventKind = "summary_done"
	EventError          UIEventKind = "error"
)

type UIEvent struct {
	Kind      UIEventKind
	SessionID string
	Status    contracts.SessionStatus
	StageNote string
	Action    *contracts.ActionRequest
	Bundle    *contracts.TranscriptBundle
	Summary   *contracts.SummaryResult
	Title     string
	Platform  string
	Err       string
}

type Backend interface {
	Agio() agio.Backend
	SetEventHook(fn func(UIEvent))
	EnsureSessionConversation(sess contracts.Session) (convID string, err error)
	SessionConvID(sessionID string) string
	PrepareMediaPrompt(sess contracts.Session, userText string, localFile string) (prompt string, files []string)
	ApplyActionChoice(sess *contracts.Session, actionID, chosenID, userInput string) (resumePrompt string, err error)
	RunLocalFastPath(ctx context.Context, session *contracts.Session, text string, localFile string, emit func(UIEvent))
	SuggestSessionTitle(ctx context.Context, prompt string, uiLang string) (string, error)

	LoadSettings() (contracts.Settings, error)
	SaveSettings(s contracts.Settings) error
	ListSessions() ([]contracts.Session, error)
	SaveSession(s contracts.Session) error
	DeleteSession(id string) error
	ListASREngines(ctx context.Context) []contracts.ASREngineInfo
	ListToolsStatus(ctx context.Context) []ToolStatusInfo
	UpdateYTDLP(ctx context.Context) (string, error)
	DefaultCookiePath() string
	TestLLMConnection(ctx context.Context, s contracts.Settings) (string, error)
	ListLLMModels(ctx context.Context, s contracts.Settings) ([]string, error)
	TestSearchConnection(ctx context.Context, s contracts.Settings) (string, error)
	PrewarmASR(ctx context.Context) error
	DownloadASRModel(ctx context.Context, modelID, mirror string) (string, error)
	ExportArtifact(session contracts.Session, format string, destPath string) (string, error)
	OpenFolder(path string) error
	Close() error
}

var newRealBackend func() Backend

func createBackend() Backend {
	if newRealBackend != nil {
		if b := newRealBackend(); b != nil {
			return b
		}
	}
	return NewDemoBackend()
}

type DemoBackend struct {
	mu               sync.Mutex
	baseDir          string
	host             *host.Host
	eventHook        func(UIEvent)
	convBySession    map[string]string
	sessionCookies   map[string]string
	settings         contracts.Settings
	sessions         map[string]contracts.Session
	ytdlpVersion     string
	openedFolders    []string
	exportedPaths    []string
	stepDelay        time.Duration
	simulateError    string
	platformGOOS     string
	actionCounter    int
	downloadedModels map[string]bool
	testLLMConnFn    func(ctx context.Context, s contracts.Settings) (string, error)
	listLLMModelsFn  func(ctx context.Context, s contracts.Settings) ([]string, error)
	testSearchConnFn func(ctx context.Context, s contracts.Settings) (string, error)
	downloadModelErr error
	customASREngines []contracts.ASREngineInfo
	localFastOnly    bool
}

func NewDemoBackend() *DemoBackend {
	dir, _ := os.MkdirTemp("", "mediabrief-demo-*")
	cfg := contracts.DefaultSettings()
	contracts.NormalizeLLMSettings(&cfg)
	search.NormalizeSettings(&cfg)
	cfg.SyncActiveProfiles()

	d := &DemoBackend{
		baseDir:          dir,
		convBySession:    map[string]string{},
		sessionCookies:   map[string]string{},
		settings:         cfg,
		sessions:         map[string]contracts.Session{},
		ytdlpVersion:     "2026.12.19",
		stepDelay:        10 * time.Millisecond,
		platformGOOS:     runtime.GOOS,
		downloadedModels: map[string]bool{},
	}

	d.host = host.New(host.Options{
		Dir:   dir,
		Tools: []agent.Tool{agent.Claude, agent.Codex, agent.Builtin},
		Drivers: map[agent.Tool]agent.Driver{
			agent.Claude:  &demoAgioDriver{demo: d, tool: agent.Claude},
			agent.Codex:   &demoAgioDriver{demo: d, tool: agent.Codex},
			agent.Builtin: &demoAgioDriver{demo: d, tool: agent.Builtin},
		},
	})
	return d
}

func (d *DemoBackend) Close() error {
	if d.host != nil {
		_ = d.host.Close()
	}
	if d.baseDir != "" {
		_ = os.RemoveAll(d.baseDir)
	}
	return nil
}

func (d *DemoBackend) Agio() agio.Backend {
	return d.host
}

func (d *DemoBackend) SetEventHook(fn func(UIEvent)) {
	d.mu.Lock()
	d.eventHook = fn
	d.mu.Unlock()
}

func (d *DemoBackend) emitEvent(ev UIEvent) {
	d.mu.Lock()
	hook := d.eventHook
	d.mu.Unlock()
	if hook != nil {
		hook(ev)
	}
}

func (d *DemoBackend) sessionArtifactDir(sessionID string) string {
	dir := filepath.Join(d.baseDir, "artifacts", sessionID)
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func (d *DemoBackend) EnsureSessionConversation(sess contracts.Session) (string, error) {
	d.mu.Lock()
	existing := d.convBySession[sess.ID]
	d.sessions[sess.ID] = sess
	d.mu.Unlock()
	if existing != "" && d.host.State().Conversation(existing) != nil {
		return existing, nil
	}
	artDir := d.sessionArtifactDir(sess.ID)
	convID, err := d.host.Create(agio.Create{
		Dir:     artDir,
		Title:   sess.Title,
		Model:   sess.AgioModel,
		Effort:  sess.AgioEffort,
		Tier:    sess.AgioTier,
		Created: sess.CreatedAt,
		Updated: sess.UpdatedAt,
	})
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	d.convBySession[sess.ID] = convID
	d.mu.Unlock()
	return convID, nil
}

func (d *DemoBackend) SessionConvID(sessionID string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.convBySession[sessionID]
}

func (d *DemoBackend) PrepareMediaPrompt(sess contracts.Session, userText, localFile string) (string, []string) {
	if strings.TrimSpace(userText) != "" {
		return strings.TrimSpace(userText), nil
	}
	if localFile != "" {
		return "整理本地文件：" + filepath.Base(localFile), nil
	}
	return sess.Title, nil
}

func (d *DemoBackend) ApplyActionChoice(sess *contracts.Session, actionID, chosenID, userInput string) (string, error) {
	if sess == nil {
		return "", errors.New("session is nil")
	}
	d.mu.Lock()
	if chosenID == "cookie_file" && strings.TrimSpace(userInput) != "" {
		d.sessionCookies[sess.ID] = "file:" + strings.TrimSpace(userInput)
	} else {
		d.sessionCookies[sess.ID] = chosenID
	}
	if sess.PendingAction != nil && (actionID == "" || sess.PendingAction.ID == actionID) {
		sess.PendingAction.Resolved = true
		sess.PendingAction.ChosenID = chosenID
		sess.PendingAction.UserInput = userInput
	}
	d.sessions[sess.ID] = *sess
	d.mu.Unlock()

	if chosenID == "cookie_file" {
		return fmt.Sprintf("已选择 cookies.txt（%s），继续提取并生成摘要。", userInput), nil
	}
	return fmt.Sprintf("已授权使用 %s Cookie，继续提取并生成摘要。", chosenID), nil
}

func (d *DemoBackend) RunLocalFastPath(ctx context.Context, session *contracts.Session, _, localFile string, emit func(UIEvent)) {
	if session == nil {
		return
	}
	if err := d.waitStep(ctx); err != nil {
		return
	}
	artDir := d.sessionArtifactDir(session.ID)
	bundle, summary := d.buildDemoArtifacts(session.ID, session.Title, session.SourceURL, localFile, session.Platform, session.OutputLanguage, session.SummaryMode, artDir)
	summary.Model = "local-direct"
	_ = pipeline.WriteArtifacts(artDir, bundle, summary)
	emit(UIEvent{Kind: EventBundleReady, SessionID: session.ID, Bundle: bundle, Title: bundle.Meta.Title, Platform: bundle.Meta.Platform})
	emit(UIEvent{Kind: EventSummaryDone, SessionID: session.ID, Status: contracts.StatusReady, Bundle: bundle, Summary: summary, Title: bundle.Meta.Title, Platform: bundle.Meta.Platform})
}

func (d *DemoBackend) SuggestSessionTitle(_ context.Context, prompt, _ string) (string, error) {
	return inferSessionTitle(prompt, "", detectPlatform(prompt, "")), nil
}

func (d *DemoBackend) LoadSettings() (contracts.Settings, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.settings.Clone(), nil
}

func (d *DemoBackend) SaveSettings(s contracts.Settings) error {
	d.mu.Lock()
	contracts.NormalizeLLMSettings(&s)
	search.NormalizeSettings(&s)
	s.SyncActiveProfiles()
	prev := d.settings.Clone()
	d.settings = s.Clone()
	d.mu.Unlock()
	if d.host != nil && settingsAffectAgentHost(prev, s) {
		disabledSet := map[agent.Tool]bool{}
		for _, t := range disabledToolsFromSettings(s) {
			disabledSet[t] = true
		}
		for _, t := range []agent.Tool{agent.Claude, agent.Codex, agent.Builtin} {
			_ = d.host.Enable(t, !disabledSet[t])
		}
		d.host.Discover()
	}
	return nil
}

func (d *DemoBackend) ListSessions() ([]contracts.Session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]contracts.Session, 0, len(d.sessions))
	for _, s := range d.sessions {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b contracts.Session) int {
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	return out, nil
}

func (d *DemoBackend) SaveSession(s contracts.Session) error {
	d.mu.Lock()
	d.sessions[s.ID] = s
	d.mu.Unlock()
	return nil
}

func (d *DemoBackend) DeleteSession(id string) error {
	d.mu.Lock()
	convID := d.convBySession[id]
	delete(d.convBySession, id)
	delete(d.sessions, id)
	delete(d.sessionCookies, id)
	d.mu.Unlock()
	if convID != "" && d.host != nil {
		_ = d.host.Remove(convID)
	}
	return nil
}

func (d *DemoBackend) ListASREngines(_ context.Context) []contracts.ASREngineInfo {
	d.mu.Lock()
	custom := slices.Clone(d.customASREngines)
	goos := d.platformGOOS
	downloaded := map[string]bool{}
	for k, v := range d.downloadedModels {
		downloaded[k] = v
	}
	cloudKey := strings.TrimSpace(d.settings.CloudASRKey)
	d.mu.Unlock()

	if len(custom) > 0 {
		return custom
	}
	if goos == "windows" {
		return []contracts.ASREngineInfo{
			{
				ID:           "windows-whisper-vulkan",
				Name:         "CrispASR Vulkan GPU / AVX2",
				Platform:     "windows",
				Accelerator:  "Vulkan GPU",
				QualityTier:  "tier1",
				Available:    true,
				Installed:    true,
				Recommended:  true,
				DefaultModel: "sensevoice-small-q8_0",
				Models:       []string{"sensevoice-small-q8_0", "qwen3-asr-0.6b-q4_k", "large-v3-turbo-q5_0", "small-q5_1"},
			},
			{
				ID:           "windows-whisper-cuda",
				Name:         "whisper.cpp NVIDIA CUDA",
				Platform:     "windows",
				Accelerator:  "CUDA GPU",
				QualityTier:  "tier1",
				Available:    true,
				Installed:    downloaded["large-v3-turbo-q5_0"],
				Recommended:  false,
				DefaultModel: "large-v3-turbo-q5_0",
				Models:       []string{"large-v3-turbo-q5_0", "small-q5_1"},
			},
			{
				ID:           "windows-onnx-directml",
				Name:         "SenseVoice DirectML ONNX",
				Platform:     "windows",
				Accelerator:  "DirectML",
				QualityTier:  "tier2",
				Available:    true,
				Installed:    false,
				Recommended:  false,
				DefaultModel: "sensevoice-small-onnx",
				Models:       []string{"sensevoice-small-onnx"},
			},
			{
				ID:           "cloud-openai",
				Name:         "OpenAI Cloud ASR",
				Platform:     "any",
				Accelerator:  "Cloud API",
				QualityTier:  "cloud",
				Available:    cloudKey != "",
				Installed:    cloudKey != "",
				Recommended:  false,
				DefaultModel: "whisper-1",
				Models:       []string{"whisper-1", "gpt-4o-mini-transcribe", "gpt-4o-transcribe"},
			},
		}
	}
	return []contracts.ASREngineInfo{
		{
			ID:           "macos-whisper-coreml",
			Name:         "CrispASR Metal + Accelerate",
			Platform:     "darwin",
			Accelerator:  "Metal GPU",
			QualityTier:  "tier1",
			Available:    true,
			Installed:    true,
			Recommended:  true,
			DefaultModel: "sensevoice-small-q8_0",
			Models:       []string{"sensevoice-small-q8_0", "qwen3-asr-0.6b-q4_k", "x-asr-zh-en-q8_0", "large-v3-turbo-q5_0", "small-q5_1"},
		},
		{
			ID:           "macos-mlx",
			Name:         "MLX Whisper (Apple Silicon)",
			Platform:     "darwin",
			Accelerator:  "Apple MLX",
			QualityTier:  "tier1",
			Available:    true,
			Installed:    false,
			Recommended:  false,
			DefaultModel: "mlx-community/whisper-large-v3-turbo",
			Models:       []string{"mlx-community/whisper-large-v3-turbo"},
		},
		{
			ID:           "cloud-openai",
			Name:         "OpenAI Cloud ASR",
			Platform:     "any",
			Accelerator:  "Cloud API",
			QualityTier:  "cloud",
			Available:    cloudKey != "",
			Installed:    cloudKey != "",
			Recommended:  false,
			DefaultModel: "whisper-1",
			Models:       []string{"whisper-1", "gpt-4o-mini-transcribe", "gpt-4o-transcribe"},
		},
	}
}

func (d *DemoBackend) ListToolsStatus(_ context.Context) []ToolStatusInfo {
	d.mu.Lock()
	ver := d.ytdlpVersion
	d.mu.Unlock()
	return []ToolStatusInfo{
		{Name: "yt-dlp", Installed: true, Version: ver, Path: "/usr/local/bin/yt-dlp", Detail: "managed", CanUpdate: true},
		{Name: "ffmpeg", Installed: true, Version: "7.1", Path: "/usr/local/bin/ffmpeg", Detail: "managed"},
		{Name: "deno", Installed: true, Version: "2.2.0", Path: "/usr/local/bin/deno", Detail: "managed"},
		{Name: "crispasr", Installed: true, Version: "0.4.0", Path: "/usr/local/bin/crispasr", Detail: "managed"},
	}
}

func (d *DemoBackend) UpdateYTDLP(ctx context.Context) (string, error) {
	if err := d.waitStep(ctx); err != nil {
		return "", err
	}
	d.mu.Lock()
	d.ytdlpVersion = "2026.12.20"
	ver := d.ytdlpVersion
	d.mu.Unlock()
	return ver, nil
}

func (d *DemoBackend) DefaultCookiePath() string {
	d.mu.Lock()
	goos := d.platformGOOS
	d.mu.Unlock()
	return formatDefaultCookiePath(goos, "")
}

func (d *DemoBackend) TestLLMConnection(ctx context.Context, s contracts.Settings) (string, error) {
	d.mu.Lock()
	fn := d.testLLMConnFn
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, s)
	}
	if strings.TrimSpace(s.LLMAPIKey) == "" {
		return "", errors.New("请先填写 API Key")
	}
	return fmt.Sprintf("连接正常 · %s", firstNonEmptyStr(s.LLMModel, "deepseek-flash")), nil
}

func (d *DemoBackend) ListLLMModels(ctx context.Context, s contracts.Settings) ([]string, error) {
	d.mu.Lock()
	fn := d.listLLMModelsFn
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, s)
	}
	if spec, ok := contracts.BuiltinPresetByID(s.LLMProvider); ok && len(spec.Models) > 0 {
		return slices.Clone(spec.Models), nil
	}
	return []string{"deepseek-flash", "deepseek-v4-pro"}, nil
}

func (d *DemoBackend) TestSearchConnection(ctx context.Context, s contracts.Settings) (string, error) {
	d.mu.Lock()
	fn := d.testSearchConnFn
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, s)
	}
	search.NormalizeSettings(&s)
	spec, ok := search.ProviderByID(s.SearchProvider)
	if !ok {
		return "", fmt.Errorf("未知搜索服务: %s", s.SearchProvider)
	}
	key := strings.TrimSpace(s.SearchAPIKey)
	if spec.RequiresAPIKey && key == "" {
		return "", fmt.Errorf("请先填写 %s API Key", spec.NameEN)
	}
	if spec.ID == "anysearch" && key == "" {
		return "AnySearch 连接正常 · 免密钥模式", nil
	}
	return fmt.Sprintf("%s 连接正常", spec.NameEN), nil
}

func (d *DemoBackend) PrewarmASR(context.Context) error { return nil }

func (d *DemoBackend) DownloadASRModel(ctx context.Context, modelID, _ string) (string, error) {
	if err := d.waitStep(ctx); err != nil {
		return "", err
	}
	d.mu.Lock()
	err := d.downloadModelErr
	if err == nil {
		d.downloadedModels[modelID] = true
	}
	base := d.baseDir
	d.mu.Unlock()
	if err != nil {
		return "", err
	}
	outPath := filepath.Join(base, "models", modelID+".gguf")
	_ = os.MkdirAll(filepath.Dir(outPath), 0o755)
	_ = os.WriteFile(outPath, []byte("gguf"), 0o644)
	return outPath, nil
}

func (d *DemoBackend) ExportArtifact(session contracts.Session, format, destPath string) (string, error) {
	if destPath == "" {
		dir, err := os.MkdirTemp("", "mediabrief-export-*")
		if err != nil {
			return "", err
		}
		ext := ".md"
		if format == "txt" {
			ext = ".txt"
		}
		destPath = filepath.Join(dir, fmt.Sprintf("%s%s", sanitizeFilename(session.Title), ext))
	}
	var content string
	if format == "txt" {
		content = pipeline.ExportPlainText(&session)
	} else {
		content = pipeline.ExportMarkdown(&session)
	}
	if err := atomicWriteFile(destPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	d.mu.Lock()
	d.exportedPaths = append(d.exportedPaths, destPath)
	d.mu.Unlock()
	return destPath, nil
}

func (d *DemoBackend) OpenFolder(path string) error {
	d.mu.Lock()
	d.openedFolders = append(d.openedFolders, path)
	d.mu.Unlock()
	return nil
}

func (d *DemoBackend) waitStep(ctx context.Context) error {
	d.mu.Lock()
	delay := d.stepDelay
	d.mu.Unlock()
	if delay <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (d *DemoBackend) buildDemoArtifacts(sessionID, title, sourceURL, localFile, platform, outLang, mode, artDir string) (*contracts.TranscriptBundle, *contracts.SummaryResult) {
	if title == "" {
		title = inferSessionTitle(sourceURL, localFile, platform)
	}
	if platform == "" {
		platform = detectPlatform(sourceURL, localFile)
	}
	if outLang == "" {
		outLang = "zh"
	}
	if mode == "" {
		mode = "standard"
	}
	now := time.Now().UTC()
	bundle := &contracts.TranscriptBundle{
		Meta: contracts.MediaMeta{
			ID:           sessionID,
			URL:          sourceURL,
			LocalPath:    localFile,
			Platform:     platform,
			Title:        title,
			Channel:      "MediaBrief Channel",
			DurationSec:  186,
			Language:     "zh",
			SourceMethod: "subtitles",
			CreatedAt:    now,
		},
		Segments: []contracts.Segment{
			{Start: 4, End: 11, Text: "欢迎来到本期节目，今天拆解跨端桌面应用与本地语音转录引擎架构。"},
			{Start: 12, End: 26, Text: "在 Apple Silicon 上结合 CoreML、Metal 与 MLX 可以显著降低长音频转录延迟。"},
			{Start: 27, End: 45, Text: "接入 NSGo 与 Agio 后，应用可以直接复用本机已登录的 Coding Agent CLI 完成联网术语考证与摘要整理。"},
		},
		Glossary: []contracts.GlossaryEntry{
			{Term: "NSGo", Canonical: "NSGo", Translation: "NSGo 跨端原生引擎", ReferenceURL: "https://nsgo.dev"},
			{Term: "Agio", Canonical: "Agio", Translation: "Agio Agent 运行时核心", ReferenceURL: "https://nsgo.dev/agio/"},
		},
		ArtifactDir: artDir,
	}
	var rawLines []string
	for _, seg := range bundle.Segments {
		rawLines = append(rawLines, seg.Text)
	}
	bundle.RawText = strings.Join(rawLines, "\n")

	sumMD := "## 核心结论\n\n本期内容围绕跨平台原生桌面架构展开：通过 NSGo 与 Agio 统一托管本机已登录的 Coding Agent CLI，并结合本地 GPU 语音转录引擎与联网同音词考证，直接产出可归档的结构化摘要与时间轴文稿。\n\n## 章节脉络\n\n- [00:04] 跨端桌面应用与本地转录总体架构\n- [00:12] Apple Silicon 上 CoreML、Metal 与 MLX 的延迟优化表现\n- [00:27] Agio 回环 MCP 复用本机已登录 CLI 完成术语校对与归档\n\n## 关键论据与要点\n\n- 优先提取原生字幕轨，无字幕时自动回退至 16kHz 本地语音转录。\n- 通过 AnySearch 考证专有名词拼写并同步写入 `meta.json` 术语表。"
	summary := &contracts.SummaryResult{
		SessionID:       sessionID,
		ArtifactDir:     artDir,
		OutputLanguage:  outLang,
		Mode:            mode,
		SummaryMarkdown: sumMD,
		CleanTranscript: pipeline.FormatTimestampedTranscript(bundle),
		Model:           "claude:claude-sonnet-4-6",
		GeneratedAt:     now,
	}
	return bundle, summary
}

type demoAgioDriver struct {
	demo *DemoBackend
	tool agent.Tool
}

func (dr *demoAgioDriver) Tool() agent.Tool { return dr.tool }

func (dr *demoAgioDriver) Catalog(context.Context, string) (agent.Catalog, error) {
	dr.demo.mu.Lock()
	fastOnly := dr.demo.localFastOnly
	cfg := dr.demo.settings.Clone()
	dr.demo.mu.Unlock()
	if fastOnly {
		return agent.Catalog{}, errors.New("not installed")
	}

	switch dr.tool {
	case agent.Claude:
		return agent.Catalog{
			Model:  "claude-sonnet-4-6",
			Effort: "medium",
			Models: []agent.Model{
				{
					Tool:          agent.Claude,
					ID:            "claude-sonnet-4-6",
					Name:          "Claude Sonnet 4.6",
					Efforts:       []string{"low", "medium", "high"},
					DefaultEffort: "medium",
					ContextWindow: 200_000,
					Images:        true,
					Default:       true,
				},
				{
					Tool:          agent.Claude,
					ID:            "claude-opus-4-6",
					Name:          "Claude Opus 4.6",
					Efforts:       []string{"low", "medium", "high"},
					DefaultEffort: "high",
					ContextWindow: 200_000,
					Images:        true,
				},
			},
		}, nil
	case agent.Codex:
		return agent.Catalog{
			Model:  "gpt-5.3-codex",
			Effort: "medium",
			Models: []agent.Model{
				{
					Tool:          agent.Codex,
					ID:            "gpt-5.3-codex",
					Name:          "GPT-5.3 Codex",
					Efforts:       []string{"low", "medium", "high"},
					DefaultEffort: "medium",
					ContextWindow: 272_000,
					Images:        true,
					Default:       true,
				},
			},
		}, nil
	case agent.Builtin:
		mcs := builtinModelsFromSettings(cfg)
		if len(mcs) == 0 {
			return agent.Catalog{}, nil
		}
		models := make([]agent.Model, 0, len(mcs))
		for i, mc := range mcs {
			models = append(models, agent.Model{
				Tool:          agent.Builtin,
				ID:            mc.ID,
				Name:          mc.Name,
				Provider:      mc.Provider,
				Efforts:       mc.Efforts,
				DefaultEffort: firstNonEmptyStr(mc.DefaultEffort, "medium"),
				ContextWindow: 128_000,
				Images:        true,
				Default:       i == 0,
			})
		}
		return agent.Catalog{
			Model:  models[0].ID,
			Effort: models[0].DefaultEffort,
			Models: models,
		}, nil
	}
	return agent.Catalog{}, nil
}

func (dr *demoAgioDriver) Start(o agent.StartOptions, onEvent func(agent.Event), onExit func(error)) (agent.Session, agent.Info, error) {
	cursor := fmt.Sprintf("demo-%s-%d", dr.tool, time.Now().UnixNano())
	sess := &demoAgioSession{
		demo:     dr.demo,
		tool:     dr.tool,
		dir:      o.Dir,
		settings: o.Settings,
		onEvent:  onEvent,
		onExit:   onExit,
	}
	return sess, agent.Info{
		Cursor:        cursor,
		Settings:      o.Settings,
		ContextWindow: 200_000,
	}, nil
}

func (dr *demoAgioDriver) History(string, string) ([]agent.Event, error) {
	return nil, nil
}

type demoAgioSession struct {
	demo     *DemoBackend
	tool     agent.Tool
	dir      string
	settings agent.Settings
	onEvent  func(agent.Event)
	onExit   func(error)

	mu     sync.Mutex
	cancel context.CancelFunc
	closed bool
}

func (s *demoAgioSession) Prompt(_ context.Context, p agent.Prompt) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("session closed")
	}
	if s.cancel != nil {
		s.cancel()
	}
	runCtx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.mu.Unlock()

	go s.runTurn(runCtx, p)
	return nil
}

func (s *demoAgioSession) runTurn(ctx context.Context, p agent.Prompt) {
	sessID := filepath.Base(s.dir)
	s.onEvent(agent.Event{Type: agent.Started, Time: time.Now()})

	s.demo.mu.Lock()
	simErr := s.demo.simulateError
	sessSnap := s.demo.sessions[sessID]
	hasCookie := s.demo.sessionCookies[sessID] != "" || s.demo.settings.CookieBrowser != "" || s.demo.settings.CookieFile != ""
	s.demo.mu.Unlock()

	targetURL := sessSnap.SourceURL
	if targetURL == "" && (strings.HasPrefix(p.Text, "http://") || strings.HasPrefix(p.Text, "https://")) {
		targetURL = strings.Fields(p.Text)[0]
	}
	platform := firstNonEmptyStr(sessSnap.Platform, detectPlatform(firstNonEmptyStr(targetURL, p.Text), sessSnap.LocalFile))

	if err := s.demo.waitStep(ctx); err != nil {
		s.onEvent(agent.Event{Type: agent.Cancelled, Time: time.Now()})
		s.onEvent(agent.Event{Type: agent.Settled, Aborted: true, Time: time.Now()})
		return
	}

	if simErr != "" {
		s.onEvent(agent.Event{Type: agent.ToolStart, Segment: "tool-probe", Tool: "mcp__mediabrief__probe_url", Preview: firstNonEmptyStr(targetURL, p.Text), Time: time.Now()})
		s.onEvent(agent.Event{Type: agent.ToolEnd, Segment: "tool-probe", Tool: "mcp__mediabrief__probe_url", Text: simErr, Failed: true, Time: time.Now()})
		s.onEvent(agent.Event{Type: agent.Error, Text: simErr, Time: time.Now()})
		s.onEvent(agent.Event{Type: agent.Settled, Time: time.Now()})
		s.demo.emitEvent(UIEvent{Kind: EventError, SessionID: sessID, Status: contracts.StatusFailed, StageNote: simErr, Err: simErr})
		return
	}

	if requiresDemoCookie(firstNonEmptyStr(targetURL, p.Text), platform) && !hasCookie {
		s.onEvent(agent.Event{Type: agent.ToolStart, Segment: "tool-probe", Tool: "mcp__mediabrief__probe_url", Preview: targetURL, Time: time.Now()})
		if err := s.demo.waitStep(ctx); err != nil {
			s.onEvent(agent.Event{Type: agent.Cancelled, Time: time.Now()})
			s.onEvent(agent.Event{Type: agent.Settled, Aborted: true, Time: time.Now()})
			return
		}
		s.onEvent(agent.Event{Type: agent.ToolEnd, Segment: "tool-probe", Tool: "mcp__mediabrief__probe_url", Text: fmt.Sprintf("{\"platform\":%q,\"need_cookie\":true}", platform), Time: time.Now()})

		s.demo.mu.Lock()
		s.demo.actionCounter++
		actID := fmt.Sprintf("act_demo_%d", s.demo.actionCounter)
		s.demo.mu.Unlock()

		req := contracts.ActionRequest{
			ID:       actID,
			Kind:     contracts.ActionNeedCookie,
			Title:    "需要站点登录 Cookie",
			Detail:   "当前视频的高清字幕或音轨接口需要浏览器登录凭证，请选择本机浏览器或指定 cookies.txt。",
			Platform: platform,
			Options: []contracts.ActionOption{
				{ID: "chrome", Label: "使用 Chrome Cookie", Primary: true},
				{ID: "safari", Label: "使用 Safari Cookie"},
				{ID: "cookie_file", Label: "使用 cookies.txt"},
				{ID: "skip", Label: "无 Cookie 重试"},
			},
		}
		s.onEvent(agent.Event{Type: agent.ToolStart, Segment: "tool-act", Tool: "mcp__mediabrief__request_user_action", Preview: req.Title, Time: time.Now()})
		s.onEvent(agent.Event{Type: agent.ToolEnd, Segment: "tool-act", Tool: "mcp__mediabrief__request_user_action", Text: "Waiting for user cookie selection.", Time: time.Now()})
		s.demo.emitEvent(UIEvent{
			Kind:      EventActionRequest,
			SessionID: sessID,
			Status:    contracts.StatusWaitingUser,
			StageNote: req.Title,
			Action:    &req,
			Platform:  platform,
		})
		msg := "检测到站点需要登录态 Cookie，请在下方授权卡片中选择浏览器或本地 `cookies.txt` 后继续。"
		s.onEvent(agent.Event{Type: agent.TextDelta, Segment: "txt-wait", Text: msg, Time: time.Now()})
		s.onEvent(agent.Event{Type: agent.TextDone, Segment: "txt-wait", Text: msg, Time: time.Now()})
		s.onEvent(agent.Event{Type: agent.Settled, Time: time.Now()})
		return
	}

	s.onEvent(agent.Event{Type: agent.ThinkingDelta, Segment: "think-1", Text: "正在获取媒体字幕轨并核对专有名词拼写…", Time: time.Now()})
	s.onEvent(agent.Event{Type: agent.ThinkingDone, Segment: "think-1", Text: "正在获取媒体字幕轨并核对专有名词拼写…", Time: time.Now()})

	acqTool := "mcp__mediabrief__fetch_subtitles"
	acqPreview := firstNonEmptyStr(targetURL, sessSnap.LocalFile, sessSnap.Title)
	if sessSnap.LocalFile != "" {
		acqTool = "mcp__mediabrief__transcribe_local"
	}
	s.onEvent(agent.Event{Type: agent.ToolStart, Segment: "tool-acq", Tool: acqTool, Preview: acqPreview, Time: time.Now()})
	if err := s.demo.waitStep(ctx); err != nil {
		s.onEvent(agent.Event{Type: agent.Cancelled, Time: time.Now()})
		s.onEvent(agent.Event{Type: agent.Settled, Aborted: true, Time: time.Now()})
		return
	}

	bundle, summary := s.demo.buildDemoArtifacts(
		sessID,
		sessSnap.Title,
		targetURL,
		sessSnap.LocalFile,
		platform,
		sessSnap.OutputLanguage,
		sessSnap.SummaryMode,
		s.dir,
	)
	_ = pipeline.WriteArtifacts(s.dir, bundle, nil)
	s.onEvent(agent.Event{Type: agent.ToolEnd, Segment: "tool-acq", Tool: acqTool, Text: "已获取 3 条时间轴片段（03:06）", Time: time.Now()})
	s.demo.emitEvent(UIEvent{
		Kind:      EventBundleReady,
		SessionID: sessID,
		Status:    contracts.StatusSummarizing,
		StageNote: "正在联网校对术语并生成结构化摘要",
		Bundle:    bundle,
		Title:     bundle.Meta.Title,
		Platform:  bundle.Meta.Platform,
	})

	s.onEvent(agent.Event{Type: agent.ToolStart, Segment: "tool-search", Tool: "mcp__mediabrief__web_batch_search", Preview: "NSGo, Agio, Apple MLX", Time: time.Now()})
	if err := s.demo.waitStep(ctx); err != nil {
		s.onEvent(agent.Event{Type: agent.Cancelled, Time: time.Now()})
		s.onEvent(agent.Event{Type: agent.Settled, Aborted: true, Time: time.Now()})
		return
	}
	s.onEvent(agent.Event{Type: agent.ToolEnd, Segment: "tool-search", Tool: "mcp__mediabrief__web_batch_search", Text: "已通过 AnySearch 核实 NSGo、Agio 与 MLX 官方拼写。", Time: time.Now()})

	s.onEvent(agent.Event{Type: agent.ToolStart, Segment: "tool-edit", Tool: "mcp__mediabrief__apply_transcript_edits", Preview: "2 条术语写入 Glossary", Time: time.Now()})
	s.onEvent(agent.Event{Type: agent.ToolEnd, Segment: "tool-edit", Tool: "mcp__mediabrief__apply_transcript_edits", Text: `{"status":"transcript_updated","glossary_count":2}`, Time: time.Now()})

	s.onEvent(agent.Event{Type: agent.ToolStart, Segment: "tool-sum", Tool: "mcp__mediabrief__save_summary", Preview: bundle.Meta.Title, Time: time.Now()})
	if err := s.demo.waitStep(ctx); err != nil {
		s.onEvent(agent.Event{Type: agent.Cancelled, Time: time.Now()})
		s.onEvent(agent.Event{Type: agent.Settled, Aborted: true, Time: time.Now()})
		return
	}
	_ = pipeline.WriteArtifacts(s.dir, bundle, summary)
	s.onEvent(agent.Event{Type: agent.ToolEnd, Segment: "tool-sum", Tool: "mcp__mediabrief__save_summary", Text: `{"status":"saved","files":5}`, Time: time.Now()})

	s.demo.emitEvent(UIEvent{
		Kind:      EventSummaryDone,
		SessionID: sessID,
		Status:    contracts.StatusReady,
		StageNote: "整理完成",
		Bundle:    bundle,
		Summary:   summary,
		Title:     bundle.Meta.Title,
		Platform:  bundle.Meta.Platform,
	})

	reply := "已完成字幕提取、专有名词联网校对（`NSGo`、`Agio`、`MLX`）与结构化摘要归档，右侧阅读分栏已自动打开，你可以直接查看时间轴逐字稿或继续追问细节。"
	s.onEvent(agent.Event{Type: agent.TextDelta, Segment: "txt-final", Text: reply, Time: time.Now()})
	s.onEvent(agent.Event{Type: agent.TextDone, Segment: "txt-final", Text: reply, Time: time.Now()})
	s.onEvent(agent.Event{Type: agent.Usage, Tokens: 3420, Window: 200_000, Input: 2800, Output: 620, Generating: 800 * time.Millisecond, Time: time.Now()})
	s.onEvent(agent.Event{Type: agent.Settled, Time: time.Now()})
}

func (s *demoAgioSession) Abort(context.Context) error {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (s *demoAgioSession) Configure(_ context.Context, st agent.Settings) error {
	s.mu.Lock()
	s.settings = st
	s.mu.Unlock()
	return nil
}

func (s *demoAgioSession) Close(time.Duration) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if s.onExit != nil {
		s.onExit(nil)
	}
}

func detectPlatform(text, localFile string) string {
	if localFile != "" {
		return "local"
	}
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "youtube.com") || strings.Contains(lower, "youtu.be"):
		return "youtube"
	case strings.Contains(lower, "bilibili.com") || strings.Contains(lower, "b23.tv"):
		return "bilibili"
	case strings.Contains(lower, "xiaoyuzhoufm.com") || strings.Contains(lower, "小宇宙"):
		return "xiaoyuzhou"
	default:
		return "generic"
	}
}

func requiresDemoCookie(text, platform string) bool {
	lower := strings.ToLower(text)
	return platform == "bilibili" || platform == "youtube" || strings.Contains(lower, "cookie")
}

func inferSessionTitle(text, localFile, platform string) string {
	if localFile != "" {
		return filepath.Base(localFile)
	}
	trimmed := strings.TrimSpace(text)
	switch platform {
	case "youtube":
		return "YouTube 技术访谈整理"
	case "bilibili":
		return "Bilibili 跨平台本地语音转录架构"
	case "xiaoyuzhou":
		return "小宇宙播客：桌面端工程实践"
	}
	if len([]rune(trimmed)) > 36 {
		return string([]rune(trimmed)[:36]) + "…"
	}
	if trimmed == "" {
		return "新建整理会话"
	}
	return trimmed
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func sanitizeFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "mediabrief-export"
	}
	replacer := strings.NewReplacer("/", "-", "\\", "-", ":", "-", "*", "", "?", "", "\"", "", "<", "", ">", "", "|", "")
	out := replacer.Replace(name)
	if len([]rune(out)) > 48 {
		out = string([]rune(out)[:48])
	}
	return out
}

func formatTimestamp(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	total := int(sec)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}
