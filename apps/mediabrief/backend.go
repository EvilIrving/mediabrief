package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
	"github.com/EvilIrving/mediabrief/internal/search"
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
	EventToolUpdate     UIEventKind = "tool_update"
	EventAssistantDelta UIEventKind = "assistant_delta"
	EventActionRequest  UIEventKind = "action_request"
	EventBundleReady    UIEventKind = "bundle_ready"
	EventSummaryDelta   UIEventKind = "summary_delta"
	EventSummaryDone    UIEventKind = "summary_done"
	EventError          UIEventKind = "error"
	EventDone           UIEventKind = "done"
)

type UIEvent struct {
	Kind      UIEventKind
	SessionID string
	Status    contracts.SessionStatus
	StageNote string
	MessageID string
	Delta     string
	Tool      *contracts.ToolEvent
	Action    *contracts.ActionRequest
	Bundle    *contracts.TranscriptBundle
	Summary   *contracts.SummaryResult
	Title     string
	Platform  string
	Err       string
}

type Backend interface {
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
	ListLLMModels(ctx context.Context, s contracts.Settings) ([]contracts.LLMModelInfo, error)
	ResolveLLMModel(providerID, modelID string) (contracts.LLMModelInfo, bool)
	TestSearchConnection(ctx context.Context, s contracts.Settings) (string, error)
	DownloadASRModel(ctx context.Context, modelID, mirror string) (string, error)
	SendUserMessage(ctx context.Context, session *contracts.Session, text string, localFile string, emit func(UIEvent))
	ResolveAction(ctx context.Context, session *contracts.Session, actionID, chosenID, userInput string, emit func(UIEvent))
	ExportArtifact(session contracts.Session, format string, destPath string) (string, error)
	OpenFolder(path string) error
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
	mu             sync.Mutex
	settings       contracts.Settings
	sessions       map[string]contracts.Session
	ytdlpVersion   string
	openedFolders  []string
	exportedPaths  []string
	stepDelay      time.Duration
	simulateError  string
	platformGOOS      string
	actionCounter     int
	messageCounter    int
	downloadedModels map[string]bool
	lastDiscovered   map[string]contracts.LLMModelInfo
	testLLMConnFn    func(ctx context.Context, s contracts.Settings) (string, error)
	listLLMModelsFn  func(ctx context.Context, s contracts.Settings) ([]contracts.LLMModelInfo, error)
	testSearchConnFn func(ctx context.Context, s contracts.Settings) (string, error)
	downloadModelErr error
	customASREngines []contracts.ASREngineInfo
}

func NewDemoBackend() *DemoBackend {
	return &DemoBackend{
		settings:         contracts.DefaultSettings(),
		sessions:         map[string]contracts.Session{},
		ytdlpVersion:     "2026.12.14",
		stepDelay:        10 * time.Millisecond,
		platformGOOS:     runtime.GOOS,
		downloadedModels: map[string]bool{},
		lastDiscovered:   map[string]contracts.LLMModelInfo{},
	}
}

func (d *DemoBackend) LoadSettings() (contracts.Settings, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.settings.Clone(), nil
}

func (d *DemoBackend) SaveSettings(s contracts.Settings) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	cp := s.Clone()
	cp.SyncActiveProfiles()
	d.settings = cp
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
		if a.UpdatedAt.After(b.UpdatedAt) {
			return -1
		}
		if a.UpdatedAt.Before(b.UpdatedAt) {
			return 1
		}
		return strings.Compare(b.ID, a.ID)
	})
	return out, nil
}

func (d *DemoBackend) SaveSession(s contracts.Session) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sessions[s.ID] = s
	return nil
}

func (d *DemoBackend) DeleteSession(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.sessions, id)
	return nil
}

func (d *DemoBackend) ListASREngines(_ context.Context) []contracts.ASREngineInfo {
	d.mu.Lock()
	goos := d.platformGOOS
	cloudConfigured := strings.TrimSpace(d.settings.CloudASRKey) != ""
	custom := slices.Clone(d.customASREngines)
	d.mu.Unlock()

	if len(custom) > 0 {
		return custom
	}

	nativeModels := []string{"sensevoice-small-q8_0", "qwen3-asr-0.6b-q4_k", "x-asr-zh-en-q8_0", "large-v3-turbo-q5_0", "small-q5_1"}
	cloudModels := []string{"whisper-1", "gpt-4o-mini-transcribe", "whisper-large-v3-turbo"}

	if goos == "windows" {
		return []contracts.ASREngineInfo{
			{
				ID:           "windows-whisper-vulkan",
				Name:         "CrispASR / Whisper.cpp (Vulkan GPU)",
				Platform:     "windows",
				Accelerator:  "Vulkan GPU",
				QualityTier:  "Best (Windows GPU)",
				Available:    true,
				Installed:    true,
				Recommended:  true,
				Detail:       "AMD / Intel / NVIDIA 通用 GPU 加速，本地离线高精度转录",
				DefaultModel: "sensevoice-small-q8_0",
				Models:       nativeModels,
			},
			{
				ID:           "windows-whisper-cuda",
				Name:         "CrispASR / Whisper.cpp (CUDA)",
				Platform:     "windows",
				Accelerator:  "NVIDIA CUDA",
				QualityTier:  "Best (NVIDIA)",
				Available:    true,
				Installed:    false,
				Detail:       "NVIDIA 独显原生加速，适合长视频批处理",
				DefaultModel: "sensevoice-small-q8_0",
				Models:       nativeModels,
			},
			{
				ID:           "windows-onnx-directml",
				Name:         "SenseVoice DirectML",
				Platform:     "windows",
				Accelerator:  "DirectML",
				QualityTier:  "Fast Bilingual",
				Available:    true,
				Installed:    true,
				Detail:       "中英双语低延迟推理，兼容集成显卡",
				DefaultModel: "sensevoice-small-onnx",
				Models:       []string{"sensevoice-small-onnx", "paraformer-zh-onnx"},
			},
			{
				ID:           "cloud-openai",
				Name:         "Cloud ASR (OpenAI Compatible)",
				Platform:     "all",
				Accelerator:  "Cloud API",
				QualityTier:  "Cloud Fallback",
				Available:    cloudConfigured,
				Installed:    true,
				Detail:       "云端语音接口，需填写密钥",
				DefaultModel: "whisper-1",
				Models:       cloudModels,
			},
		}
	}

	return []contracts.ASREngineInfo{
		{
			ID:           "macos-mlx",
			Name:         "MLX Whisper (Apple Silicon)",
			Platform:     "darwin",
			Accelerator:  "Apple MLX",
			QualityTier:  "Best (Apple Silicon)",
			Available:    true,
			Installed:    true,
			Recommended:  true,
			Detail:       "Apple Silicon 统一内存加速，兼顾最高中文标点质量与速度",
			DefaultModel: "mlx-community/whisper-large-v3-turbo",
			Models:       []string{"mlx-community/whisper-large-v3-turbo", "mlx-community/whisper-medium-mlx", "mlx-community/whisper-small-mlx"},
		},
		{
			ID:           "macos-whisper-coreml",
			Name:         "CrispASR / Whisper.cpp (Metal)",
			Platform:     "darwin",
			Accelerator:  "CoreML+Metal",
			QualityTier:  "Zero-Python Native",
			Available:    true,
			Installed:    true,
			Detail:       "零 Python 依赖的原生二进制，支持 SenseVoice / Qwen3-ASR / X-ASR / Whisper",
			DefaultModel: "sensevoice-small-q8_0",
			Models:       nativeModels,
		},
		{
			ID:           "cloud-openai",
			Name:         "Cloud ASR (OpenAI Compatible)",
			Platform:     "all",
			Accelerator:  "Cloud API",
			QualityTier:  "Cloud Fallback",
			Available:    cloudConfigured,
			Installed:    true,
			Detail:       "云端语音接口，需填写密钥",
			DefaultModel: "whisper-1",
			Models:       cloudModels,
		},
	}
}

func (d *DemoBackend) ListToolsStatus(_ context.Context) []ToolStatusInfo {
	d.mu.Lock()
	ver := d.ytdlpVersion
	d.mu.Unlock()
	return []ToolStatusInfo{
		{
			Name:      "yt-dlp",
			Installed: true,
			Version:   ver,
			Path:      "~/Library/Application Support/MediaBrief/tools/yt-dlp/yt-dlp",
			Detail:    "音视频元数据探测、字幕提取与音频下载",
			CanUpdate: true,
		},
		{
			Name:      "ffmpeg",
			Installed: true,
			Version:   "7.1.1",
			Path:      "~/Library/Application Support/MediaBrief/tools/ffmpeg/ffmpeg",
			Detail:    "音频重采样 16kHz 单声道与分片处理",
		},
		{
			Name:      "deno",
			Installed: true,
			Version:   "2.2.4",
			Path:      "~/Library/Application Support/MediaBrief/tools/deno/deno",
			Detail:    "YouTube JS 签名挑战运行时",
		},
		{
			Name:      "crispasr",
			Installed: true,
			Version:   "0.8.61",
			Path:      "~/Library/Application Support/MediaBrief/tools/crispasr/crispasr",
			Detail:    "多模型本地语音转录引擎（SenseVoice / Qwen3-ASR / X-ASR / Whisper）",
		},
	}
}

func (d *DemoBackend) UpdateYTDLP(ctx context.Context) (string, error) {
	if err := d.waitStep(ctx); err != nil {
		return "", err
	}
	d.mu.Lock()
	d.ytdlpVersion = "2026.12.18"
	ver := d.ytdlpVersion
	d.mu.Unlock()
	return ver, nil
}

func (d *DemoBackend) DefaultCookiePath() string {
	d.mu.Lock()
	goos := d.platformGOOS
	d.mu.Unlock()
	switch goos {
	case "windows":
		return `%APPDATA%\MediaBrief\cookies.txt`
	case "darwin":
		return "~/Library/Application Support/MediaBrief/cookies.txt"
	default:
		return "~/.config/mediabrief/cookies.txt"
	}
}

func (d *DemoBackend) TestLLMConnection(ctx context.Context, s contracts.Settings) (string, error) {
	d.mu.Lock()
	fn := d.testLLMConnFn
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, s)
	}
	if err := d.waitStep(ctx); err != nil {
		return "", err
	}
	if strings.TrimSpace(s.LLMAPIKey) == "" {
		return "", fmt.Errorf("请先填写 API Key")
	}
	if strings.TrimSpace(s.LLMBaseURL) == "" {
		return "", fmt.Errorf("请先填写 Base URL")
	}
	model := strings.TrimSpace(s.LLMModel)
	if model == "" {
		model = s.LLMProtocol
	}
	return fmt.Sprintf("连接正常 · %s", model), nil
}

func hasNonZeroModelSpecs(m contracts.LLMModelInfo) bool {
	return m.ContextWindow > 0 || m.MaxOutputTokens > 0 || m.Reasoning || len(m.ReasoningEfforts) > 0
}

func (d *DemoBackend) ResolveLLMModel(providerID, modelID string) (contracts.LLMModelInfo, bool) {
	pid := strings.ToLower(strings.TrimSpace(providerID))
	mid := strings.ToLower(strings.TrimSpace(modelID))
	if mid == "" {
		return contracts.LLMModelInfo{}, false
	}
	d.mu.Lock()
	if len(d.lastDiscovered) > 0 {
		if pid != "" {
			if info, ok := d.lastDiscovered[pid+"|"+mid]; ok {
				d.mu.Unlock()
				return info, true
			}
		}
		if info, ok := d.lastDiscovered[mid]; ok {
			d.mu.Unlock()
			return info, true
		}
	}
	d.mu.Unlock()
	return llm.DefaultCatalog().ResolveModel(providerID, modelID)
}

func (d *DemoBackend) ListLLMModels(ctx context.Context, s contracts.Settings) ([]contracts.LLMModelInfo, error) {
	d.mu.Lock()
	fn := d.listLLMModelsFn
	d.mu.Unlock()
	if fn != nil {
		models, err := fn(ctx, s)
		if err == nil && len(models) > 0 {
			provID := strings.ToLower(strings.TrimSpace(s.LLMProvider))
			d.mu.Lock()
			if d.lastDiscovered == nil {
				d.lastDiscovered = make(map[string]contracts.LLMModelInfo)
			}
			for _, m := range models {
				if !hasNonZeroModelSpecs(m) {
					continue
				}
				mid := strings.ToLower(strings.TrimSpace(m.ID))
				if mid == "" {
					continue
				}
				d.lastDiscovered[mid] = m
				mp := strings.ToLower(strings.TrimSpace(m.Provider))
				if mp != "" {
					d.lastDiscovered[mp+"|"+mid] = m
				}
				if provID != "" {
					d.lastDiscovered[provID+"|"+mid] = m
				}
			}
			d.mu.Unlock()
		}
		return models, err
	}
	if err := d.waitStep(ctx); err != nil {
		return nil, err
	}
	provID := strings.ToLower(strings.TrimSpace(s.LLMProvider))
	if provID == "" {
		provID = llm.DetectProviderID(s.LLMProtocol, s.LLMBaseURL)
	}
	if spec, ok := llm.ProviderByID(provID); ok {
		if models := llm.DefaultCatalog().ProviderModels(spec.ID); len(models) > 0 {
			return models, nil
		}
		raw := make([]contracts.LLMModelInfo, 0, len(spec.Models))
		for _, m := range spec.Models {
			if info, found := llm.DefaultCatalog().ResolveModel(spec.ID, m); found {
				raw = append(raw, info)
			} else {
				raw = append(raw, contracts.LLMModelInfo{
					ID:       m,
					Provider: spec.ID,
				})
			}
		}
		return raw, nil
	}
	if strings.TrimSpace(s.LLMBaseURL) == "" {
		return nil, fmt.Errorf("请先填写 Base URL")
	}
	if strings.TrimSpace(s.LLMAPIKey) == "" {
		return nil, fmt.Errorf("请先填写 API Key")
	}
	defModel := llm.DefaultModelForProtocol(s.LLMProtocol)
	if info, found := llm.DefaultCatalog().ResolveModel("", defModel); found {
		info.Provider = "custom"
		return []contracts.LLMModelInfo{info}, nil
	}
	return []contracts.LLMModelInfo{{
		ID:       defModel,
		Provider: "custom",
	}}, nil
}

func (d *DemoBackend) TestSearchConnection(ctx context.Context, s contracts.Settings) (string, error) {
	d.mu.Lock()
	fn := d.testSearchConnFn
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, s)
	}
	if err := d.waitStep(ctx); err != nil {
		return "", err
	}
	search.NormalizeSettings(&s)
	spec, _ := search.ProviderByID(s.SearchProvider)
	if spec.RequiresAPIKey && strings.TrimSpace(s.SearchAPIKey) == "" {
		return "", fmt.Errorf("请先填写 %s API Key", spec.NameEN)
	}
	if strings.TrimSpace(s.SearchBaseURL) == "" {
		return "", fmt.Errorf("请先填写 Base URL")
	}
	if spec.ID == "anysearch" && strings.TrimSpace(s.SearchAPIKey) == "" {
		return "AnySearch 连接正常 · 免密钥模式", nil
	}
	return fmt.Sprintf("%s 连接正常", spec.NameEN), nil
}

func (d *DemoBackend) DownloadASRModel(ctx context.Context, modelID, mirror string) (string, error) {
	if err := d.waitStep(ctx); err != nil {
		return "", err
	}
	d.mu.Lock()
	if d.downloadModelErr != nil {
		err := d.downloadModelErr
		d.mu.Unlock()
		return "", err
	}
	if modelID == "" {
		modelID = "sensevoice-small-q8_0"
	}
	d.downloadedModels[modelID] = true
	d.mu.Unlock()
	return filepath.Join(filepath.Dir(d.DefaultCookiePath()), "models", "ggml-"+modelID+".bin"), nil
}

func (d *DemoBackend) SendUserMessage(ctx context.Context, session *contracts.Session, text string, localFile string, emit func(UIEvent)) {
	if session == nil || emit == nil {
		return
	}
	d.mu.Lock()
	simErr := d.simulateError
	d.messageCounter++
	msgID := fmt.Sprintf("msg-asst-%d", d.messageCounter)
	d.mu.Unlock()

	if simErr != "" {
		emit(UIEvent{
			Kind:      EventError,
			SessionID: session.ID,
			Status:    contracts.StatusFailed,
			Err:       simErr,
		})
		emit(UIEvent{Kind: EventDone, SessionID: session.ID})
		return
	}

	platform := detectPlatform(text, localFile)
	title := inferSessionTitle(text, localFile, platform)
	emit(UIEvent{
		Kind:      EventSessionUpdated,
		SessionID: session.ID,
		Status:    contracts.StatusExploring,
		StageNote: "正在探测媒体源信息",
		Title:     title,
		Platform:  platform,
	})

	now := time.Now()
	probeID := fmt.Sprintf("tool-probe-%d", now.UnixNano())
	targetArg := strings.TrimSpace(text)
	if localFile != "" {
		targetArg = localFile
	}
	emit(UIEvent{
		Kind:      EventToolUpdate,
		SessionID: session.ID,
		MessageID: msgID,
		Tool: &contracts.ToolEvent{
			ID:        probeID,
			Name:      "probe_url",
			Summary:   "探测来源平台、字幕轨道与时长",
			ArgsJSON:  fmt.Sprintf(`{"target": %q}`, targetArg),
			State:     contracts.ToolRunning,
			StartedAt: now,
		},
	})
	if err := d.waitStep(ctx); err != nil {
		return
	}

	doneAt := time.Now()
	if requiresDemoCookie(text, platform) {
		emit(UIEvent{
			Kind:      EventToolUpdate,
			SessionID: session.ID,
			MessageID: msgID,
			Tool: &contracts.ToolEvent{
				ID:        probeID,
				Name:      "probe_url",
				Summary:   "检测到平台需要登录态或 Cookie 才可拉取高清字幕与音频",
				ArgsJSON:  fmt.Sprintf(`{"target": %q}`, targetArg),
				Output:    "HTTP 403 / Login required for subtitles & audio stream on " + platform,
				State:     contracts.ToolDone,
				StartedAt: now,
				EndedAt:   &doneAt,
			},
		})
		emit(UIEvent{
			Kind:      EventAssistantDelta,
			SessionID: session.ID,
			MessageID: msgID,
			Delta:     "已定位到媒体信息，但当前来源要求附带浏览器 Cookie 才能读取字幕或下载音频。请选择授权方式，或填入本地 `cookies.txt` 路径继续：",
		})
		d.mu.Lock()
		d.actionCounter++
		actID := fmt.Sprintf("action-cookie-%d", d.actionCounter)
		d.mu.Unlock()
		emit(UIEvent{
			Kind:      EventActionRequest,
			SessionID: session.ID,
			MessageID: msgID,
			Status:    contracts.StatusWaitingUser,
			StageNote: "等待提供 Cookie 授权",
			Action: &contracts.ActionRequest{
				ID:       actID,
				Kind:     contracts.ActionNeedCookie,
				Title:    "需要浏览器 Cookie 才能继续提取",
				Detail:   "将仅在本机调用 yt-dlp 读取目标字幕与音频流，不会上传任何凭据。",
				Platform: platform,
				Options: []contracts.ActionOption{
					{ID: "chrome", Label: "使用 Chrome Cookie", Description: "自动读取本机 Chrome 登录态", Primary: true},
					{ID: "safari", Label: "使用 Safari Cookie", Description: "读取 Safari 登录态"},
					{ID: "cookie_file", Label: "使用 cookies.txt", Description: "使用上方填写的文件路径"},
					{ID: "skip_audio", Label: "尝试公开音频转录", Description: "跳过字幕，直接本地 ASR"},
				},
			},
		})
		emit(UIEvent{Kind: EventDone, SessionID: session.ID})
		return
	}

	emit(UIEvent{
		Kind:      EventToolUpdate,
		SessionID: session.ID,
		MessageID: msgID,
		Tool: &contracts.ToolEvent{
			ID:        probeID,
			Name:      "probe_url",
			Summary:   "来源探测完成，准备提取文本与音频",
			ArgsJSON:  fmt.Sprintf(`{"target": %q}`, targetArg),
			Output:    fmt.Sprintf("platform=%s title=%q duration=14m22s", platform, title),
			State:     contracts.ToolDone,
			StartedAt: now,
			EndedAt:   &doneAt,
		},
	})
	d.finishPipeline(ctx, session, msgID, title, platform, "subtitles", emit)
}

func (d *DemoBackend) ResolveAction(ctx context.Context, session *contracts.Session, actionID, chosenID, userInput string, emit func(UIEvent)) {
	if session == nil || emit == nil {
		return
	}
	d.mu.Lock()
	d.messageCounter++
	msgID := fmt.Sprintf("msg-asst-%d", d.messageCounter)
	d.mu.Unlock()

	method := "subtitles"
	note := "已收到授权，正在提取字幕"
	if chosenID == "skip_audio" {
		method = "asr:macos-mlx"
		note = "正在通过本地 ASR 引擎转录音频"
	}
	if chosenID == "cookie_file" && strings.TrimSpace(userInput) != "" {
		note = "已加载 cookies.txt，正在提取字幕"
	}

	emit(UIEvent{
		Kind:      EventSessionUpdated,
		SessionID: session.ID,
		Status:    contracts.StatusTranscribing,
		StageNote: note,
	})
	emit(UIEvent{
		Kind:      EventAssistantDelta,
		SessionID: session.ID,
		MessageID: msgID,
		Delta:     fmt.Sprintf("已采用「%s」，正在完成提取并生成结构化摘要。", chosenID),
	})

	platform := session.Platform
	if platform == "" {
		platform = "bilibili"
	}
	title := session.Title
	if title == "" {
		title = "媒体内容整理"
	}
	d.finishPipeline(ctx, session, msgID, title, platform, method, emit)
}

func (d *DemoBackend) finishPipeline(ctx context.Context, session *contracts.Session, msgID, title, platform, sourceMethod string, emit func(UIEvent)) {
	now := time.Now()
	toolName := "fetch_subtitles"
	toolSummary := "拉取时间轴字幕并规范化分段"
	if strings.HasPrefix(sourceMethod, "asr:") {
		toolName = "transcribe_audio"
		toolSummary = "使用本地最优 ASR 引擎执行离线转录"
	}
	stepID := fmt.Sprintf("tool-extract-%d", now.UnixNano())
	emit(UIEvent{
		Kind:      EventToolUpdate,
		SessionID: session.ID,
		MessageID: msgID,
		Status:    contracts.StatusTranscribing,
		StageNote: toolSummary,
		Tool: &contracts.ToolEvent{
			ID:        stepID,
			Name:      toolName,
			Summary:   toolSummary,
			State:     contracts.ToolRunning,
			StartedAt: now,
		},
	})
	if err := d.waitStep(ctx); err != nil {
		return
	}
	ended := time.Now()
	emit(UIEvent{
		Kind:      EventToolUpdate,
		SessionID: session.ID,
		MessageID: msgID,
		Tool: &contracts.ToolEvent{
			ID:        stepID,
			Name:      toolName,
			Summary:   "已获取 4 段带时间戳文本并归档 source.txt / segments.json",
			Output:    "segments=4 chars=268 source_method=" + sourceMethod,
			State:     contracts.ToolDone,
			StartedAt: now,
			EndedAt:   &ended,
		},
	})

	artifactDir := filepath.Join("~", ".mediabrief", "artifacts", session.ID)
	segments := []contracts.Segment{
		{Start: 12, End: 78, Text: "开场先讲清楚为什么传统音视频整理流程在多平台链接上容易失败：字幕接口变动频繁，而且不同平台的登录态要求各不相同。"},
		{Start: 78, End: 194, Text: "把探测来源、回退本地语音转录和请求 Cookie 交给 Agent 工具循环后，系统遇到阻断不会直接报错退出，而是暂停并向用户请求协助。"},
		{Start: 194, End: 286, Text: "拿到统一的 source.txt 和 segments.json 之后，再交给确定性的摘要与清洗流水线，既稳定又兼容后续精读审稿扩展。"},
		{Start: 286, End: 360, Text: "最后在 macOS 上优先调用 Apple Silicon MLX，在 Windows 上自动启用 Vulkan 或 CUDA，实现完全离线的本地高质量转录。"},
	}
	var rawBuilder strings.Builder
	for i, seg := range segments {
		if i > 0 {
			rawBuilder.WriteString("\n")
		}
		rawBuilder.WriteString(seg.Text)
	}
	bundle := &contracts.TranscriptBundle{
		Meta: contracts.MediaMeta{
			ID:           session.ID,
			URL:          session.SourceURL,
			LocalPath:    session.LocalFile,
			Platform:     platform,
			Title:        title,
			Channel:      "MediaBrief Lab",
			DurationSec:  360,
			Language:     "zh",
			SourceMethod: sourceMethod,
			CreatedAt:    time.Now(),
		},
		RawText:     rawBuilder.String(),
		Segments:    segments,
		ArtifactDir: artifactDir,
	}
	emit(UIEvent{
		Kind:      EventBundleReady,
		SessionID: session.ID,
		Status:    contracts.StatusSummarizing,
		StageNote: "正在流式生成结构化摘要",
		Bundle:    bundle,
	})

	chunks := []string{
		"# 核心结论\n\nMediaBrief 将脆弱的媒体探测与授权交互交给 Agent 工具循环，再把标准化文本交给确定性摘要流水线，兼顾灵活性与稳定归档。\n\n",
		"## 关键要点\n\n- **弹性探源与人机协同**：遇到需要登录态的平台（如 Bilibili、YouTube）时，在对话流中直接弹出 Cookie 授权卡片，授权后无缝续跑。\n",
		"- **平台最优本地 ASR**：macOS 优先使用 Apple Silicon MLX / CoreML+Metal，Windows 优先使用 Vulkan GPU / CUDA / DirectML，离线也可高速转录。\n",
		"- **Brief 兼容产物归档**：统一输出 `source.txt`、`segments.json`、`summary.md`、`transcript.md` 与 `meta.json`，可直接用于后续精读审稿。\n",
	}
	var fullSummary strings.Builder
	for _, chunk := range chunks {
		if err := d.waitStep(ctx); err != nil {
			return
		}
		fullSummary.WriteString(chunk)
		emit(UIEvent{
			Kind:      EventSummaryDelta,
			SessionID: session.ID,
			Status:    contracts.StatusSummarizing,
			Delta:     chunk,
		})
	}

	outLang := session.OutputLanguage
	if outLang == "" {
		outLang = "zh"
	}
	mode := session.SummaryMode
	if mode == "" {
		mode = "standard"
	}
	d.mu.Lock()
	modelName := strings.TrimSpace(d.settings.LLMModel)
	d.mu.Unlock()
	if modelName == "" {
		modelName = "gpt-6.1-sol"
	}
	result := &contracts.SummaryResult{
		SessionID:       session.ID,
		ArtifactDir:     artifactDir,
		OutputLanguage:  outLang,
		Mode:            mode,
		SummaryMarkdown: fullSummary.String(),
		CleanTranscript: bundle.RawText,
		Model:           modelName,
		GeneratedAt:     time.Now(),
	}
	emit(UIEvent{
		Kind:      EventSummaryDone,
		SessionID: session.ID,
		Status:    contracts.StatusReady,
		StageNote: "整理完成并已归档产物",
		Summary:   result,
	})
	emit(UIEvent{Kind: EventDone, SessionID: session.ID})
}

func (d *DemoBackend) ExportArtifact(session contracts.Session, format string, destPath string) (string, error) {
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
	content := buildExportMarkdown(session)
	if err := atomicWriteFile(destPath, []byte(content), 0644); err != nil {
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
		return "YouTube 技术分享：构建本地优先的 Agent 工作流"
	case "bilibili":
		return "Bilibili 深度拆解：跨平台本地语音转录架构"
	case "xiaoyuzhou":
		return "小宇宙播客：独立开发者的桌面端工程实践"
	}
	if len([]rune(trimmed)) > 36 {
		return string([]rune(trimmed)[:36]) + "…"
	}
	if trimmed == "" {
		return "新建整理会话"
	}
	return trimmed
}

func buildExportMarkdown(session contracts.Session) string {
	var b strings.Builder
	title := session.Title
	if title == "" {
		title = "MediaBrief"
	}
	b.WriteString("# " + title + "\n\n")
	if session.SourceURL != "" {
		b.WriteString("- Source: " + session.SourceURL + "\n")
	}
	if session.Platform != "" {
		b.WriteString("- Platform: " + session.Platform + "\n")
	}
	b.WriteString("\n")
	if session.Summary != nil && session.Summary.SummaryMarkdown != "" {
		b.WriteString(session.Summary.SummaryMarkdown)
		b.WriteString("\n\n")
	}
	if session.Bundle != nil && len(session.Bundle.Segments) > 0 {
		b.WriteString("## 逐字稿\n\n")
		for _, seg := range session.Bundle.Segments {
			b.WriteString(fmt.Sprintf("- [%s] %s\n", formatTimestamp(seg.Start), seg.Text))
		}
	}
	return b.String()
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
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
