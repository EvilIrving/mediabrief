package main

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/search"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

var desktopEnv = nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop})

func startTestApp(t *testing.T, backend Backend) (*AppState, *nsgotest.App) {
	t.Helper()
	t.Cleanup(func() { _ = backend.Close() })
	state := NewAppState(backend)
	app := nsgotest.Start(t, state.root, nsgotest.Size(1280, 820), desktopEnv)
	return state, app
}

func collectViewTexts(v *nsgotest.View) []string {
	if v == nil {
		return nil
	}
	var out []string
	if strings.TrimSpace(v.Text) != "" {
		out = append(out, v.Text)
	}
	for _, ch := range v.Children {
		out = append(out, collectViewTexts(ch)...)
	}
	return out
}

func assertNoStaleDotMediabriefInTree(t *testing.T, app *nsgotest.App, contextLabel string) {
	t.Helper()
	for _, txt := range app.Texts() {
		if strings.Contains(txt, "~/.mediabrief") {
			t.Fatalf("%s: stale ~/.mediabrief string rendered in UI: %q", contextLabel, txt)
		}
	}
	var walk func(v *nsgotest.View)
	walk = func(v *nsgotest.View) {
		if v == nil {
			return
		}
		if strings.Contains(v.Text, "~/.mediabrief") || strings.Contains(v.Input.Placeholder, "~/.mediabrief") {
			t.Fatalf("%s: stale ~/.mediabrief string found in view %q (text=%q placeholder=%q)", contextLabel, v.Props.TestID, v.Text, v.Input.Placeholder)
		}
		for _, ch := range v.Children {
			walk(ch)
		}
	}
	walk(app.Find("id:settings-dialog"))
}

func TestEmptyStartZeroClutterAgioModelPickerAndFileDrop(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	state, app := startTestApp(t, demo)

	for _, id := range []string{
		"empty-view",
		"empty-drop-zone",
		"empty-url-input",
		"pick-local-file-btn",
		"empty-model-picker",
		"mode-standard",
		"mode-two-step",
		"start-brief-btn",
		"new-session-btn",
		"open-settings-btn",
		"theme-toggle-btn",
		"sidebar",
		"sidebar-search-input",
		"sidebar-runtime-status",
	} {
		app.WaitFor("id:"+id, 3*time.Second)
	}

	for _, removed := range []string{
		"mode-brief-disabled",
		"hint-youtube",
		"hint-bilibili",
		"hint-xiaoyuzhou",
		"hint-local",
	} {
		if app.Exists("id:" + removed) {
			t.Fatalf("legacy clutter view %q must not exist", removed)
		}
	}
	for _, txt := range app.Texts() {
		if strings.Contains(txt, "MediaBrief · NSGo Agent") {
			t.Fatalf("legacy header text %q must not appear", txt)
		}
	}

	newBtn := app.Find("id:new-session-btn")
	if newBtn == nil || strings.Contains(strings.Join(collectViewTexts(newBtn), " "), "+") {
		t.Fatalf("new-session-btn must exist without duplicate '+' text")
	}

	// Verify Agio discovers demo Coding Agent CLIs and displays ready status in sidebar.
	app.WaitFor("text:已就绪", 3*time.Second)

	// Toggle summary mode to two_step and verify instant persistence.
	app.Press("id:mode-two-step")
	if state.settings.SummaryMode != "two_step" {
		t.Fatalf("expected summary mode two_step, got %q", state.settings.SummaryMode)
	}
	saved, err := demo.LoadSettings()
	if err != nil || saved.SummaryMode != "two_step" {
		t.Fatalf("expected two_step persisted immediately, got %+v err=%v", saved, err)
	}

	// Native file drag-and-drop onto empty-drop-zone.
	tmpFile := filepath.Join(t.TempDir(), "podcast-episode.mp3")
	if err := os.WriteFile(tmpFile, []byte("fake mp3 data"), 0o600); err != nil {
		t.Fatalf("write temp mp3: %v", err)
	}
	fileURI := (&url.URL{Scheme: "file", Path: filepath.ToSlash(tmpFile)}).String()
	app.DropFiles("id:empty-drop-zone", fileURI)
	app.WaitFor("id:empty-attached-file", 2*time.Second)
	app.WaitFor("text:podcast-episode.mp3", 2*time.Second)
	if state.composerFile != tmpFile {
		t.Fatalf("expected composerFile %q, got %q", tmpFile, state.composerFile)
	}

	app.Press("id:clear-local-file-btn")
	app.WaitForGone("id:empty-attached-file", 2*time.Second)
	if state.composerFile != "" {
		t.Fatalf("expected composerFile cleared, got %q", state.composerFile)
	}

	state.pickFiles = func(_ core.PickFilesOptions, done func([]core.File, error)) {
		done([]core.File{{Name: "lecture.mp3", Path: "/tmp/lecture.mp3"}}, nil)
	}
	app.Press("id:pick-local-file-btn")
	app.WaitFor("id:empty-attached-file", 2*time.Second)
	app.WaitFor("text:lecture.mp3", 2*time.Second)
	app.Press("id:clear-local-file-btn")
	app.WaitForGone("id:empty-attached-file", 2*time.Second)
}

func TestNativeMenuBarAndKeyboardShortcuts(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	state, app := startTestApp(t, demo)
	app.WaitFor("text:已就绪", 3*time.Second)

	app.Key("mod+,")
	app.WaitFor("id:settings-dialog", 2*time.Second)
	app.Key("escape")
	app.WaitForGone("id:settings-dialog", 2*time.Second)

	if !state.sidebarOpen.Get() {
		t.Fatal("expected sidebar open initially")
	}
	app.Key("mod+\\")
	app.WaitUntil(2*time.Second, func() bool { return !state.sidebarOpen.Get() })
	app.Key("mod+\\")
	app.WaitUntil(2*time.Second, func() bool { return state.sidebarOpen.Get() })

	pickCalls := 0
	state.pickFiles = func(_ core.PickFilesOptions, done func([]core.File, error)) {
		pickCalls++
		done([]core.File{{Name: "shortcut-audio.mp3", Path: "/tmp/shortcut-audio.mp3"}}, nil)
	}
	app.Key("mod+o")
	if pickCalls != 1 {
		t.Fatalf("expected mod+o to invoke pickFiles once, got %d", pickCalls)
	}
	app.WaitFor("id:empty-attached-file", 2*time.Second)
	app.Press("id:clear-local-file-btn")
	app.WaitForGone("id:empty-attached-file", 2*time.Second)

	// mod+f focuses sidebar search input on Empty Start.
	app.Key("mod+f")
	app.WaitUntil(2*time.Second, func() bool {
		v := app.Find("id:sidebar-search-input")
		return v != nil && v.Focused
	})

	// Create an active session with Reader open (Xiaoyuzhou skips cookie gate).
	app.Type("id:empty-url-input", "https://www.xiaoyuzhoufm.com/episode/shortcuts-demo")
	app.Press("id:start-brief-btn")
	app.WaitFor("id:reader-pane", 4*time.Second)
	app.WaitFor("id:reader-panel-summary", 4*time.Second)
	sessID := state.activeSessionID
	if sessID == "" {
		t.Fatal("expected active session ID")
	}

	// mod+2 switches to Transcript, and mod+f focuses transcript search input.
	app.Key("mod+2")
	app.WaitFor("id:reader-panel-transcript", 2*time.Second)
	app.Key("mod+f")
	app.WaitUntil(2*time.Second, func() bool {
		v := app.Find("id:transcript-search-input")
		return v != nil && v.Focused
	})

	app.Key("mod+3")
	app.WaitFor("id:reader-panel-artifacts", 2*time.Second)

	app.Key("mod+1")
	app.WaitFor("id:reader-panel-summary", 2*time.Second)

	app.Key("mod+shift+\\")
	app.WaitForGone("id:reader-pane", 2*time.Second)
	app.Key("mod+shift+\\")
	app.WaitFor("id:reader-pane", 2*time.Second)

	app.Key("mod+n")
	app.WaitFor("id:empty-view", 2*time.Second)
	app.WaitUntil(2*time.Second, func() bool {
		v := app.Find("id:empty-url-input")
		return v != nil && v.Focused
	})

	// Focusing sidebar search on Empty Start, then starting a new session refocuses empty-url-input.
	app.Key("mod+f")
	app.WaitUntil(2*time.Second, func() bool {
		v := app.Find("id:sidebar-search-input")
		return v != nil && v.Focused
	})
	app.Key("mod+n")
	app.WaitUntil(2*time.Second, func() bool {
		v := app.Find("id:empty-url-input")
		return v != nil && v.Focused
	})

	app.Press("id:session-item-" + sessID)
	app.WaitFor("id:reader-pane", 2*time.Second)
	app.ChooseMenu("文件", "新建会话")
	app.WaitFor("id:empty-view", 2*time.Second)
	app.WaitUntil(2*time.Second, func() bool {
		v := app.Find("id:empty-url-input")
		return v != nil && v.Focused
	})
}

func TestSidebarContextMenuInlineRenameAndConfirmedDelete(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	state, app := startTestApp(t, demo)
	app.WaitFor("text:已就绪", 3*time.Second)

	app.Type("id:empty-url-input", "https://www.xiaoyuzhoufm.com/episode/sidebar-demo")
	app.Press("id:start-brief-btn")
	app.WaitUntil(4*time.Second, func() bool {
		return len(state.sessions) == 1 && state.sessions[0].Status == contracts.StatusReady
	})
	firstID := state.sessions[0].ID

	app.Press("id:new-session-btn")
	app.WaitFor("id:empty-view", 2*time.Second)
	app.Type("id:empty-url-input", "本地会议纪要整理")
	app.Press("id:start-brief-btn")
	app.WaitUntil(4*time.Second, func() bool {
		return len(state.sessions) == 2 && state.sessions[0].Status == contracts.StatusReady
	})
	secondID := state.sessions[0].ID

	if app.Exists("id:delete-session-"+firstID) || app.Exists("id:delete-session-"+secondID) {
		t.Fatal("exposed delete-session-* button must not exist on sidebar rows")
	}

	app.Type("id:sidebar-search-input", "小宇宙")
	app.WaitFor("id:session-item-"+firstID, 2*time.Second)
	app.WaitForGone("id:session-item-"+secondID, 2*time.Second)
	app.Press("id:sidebar-search-clear")
	app.WaitFor("id:session-item-"+secondID, 2*time.Second)

	app.RightClick("id:session-item-" + firstID)
	app.ChoosePopup("重命名…")
	app.WaitFor("id:rename-session-input", 2*time.Second)
	app.Clear("id:rename-session-input")
	app.Type("id:rename-session-input", "播客精读笔记")
	app.Submit("id:rename-session-input")
	app.WaitForGone("id:rename-session-input", 2*time.Second)
	app.WaitFor("text:播客精读笔记", 2*time.Second)

	persisted, err := demo.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions failed: %v", err)
	}
	var foundRenamed bool
	for _, s := range persisted {
		if s.ID == firstID && s.Title == "播客精读笔记" {
			foundRenamed = true
		}
	}
	if !foundRenamed {
		t.Fatalf("expected persisted title 播客精读笔记 for %s, got %+v", firstID, persisted)
	}

	app.RightClick("id:session-item-" + firstID)
	app.ChoosePopup("删除会话…")
	app.WaitFor("id:delete-session-dialog", 2*time.Second)
	app.Press("text:取消")
	app.WaitForGone("id:delete-session-dialog", 2*time.Second)
	if len(state.sessions) != 2 {
		t.Fatalf("expected Cancel to preserve all 2 sessions, got %d", len(state.sessions))
	}

	app.RightClick("id:session-item-" + firstID)
	app.ChoosePopup("删除会话…")
	app.WaitFor("id:delete-session-dialog", 2*time.Second)
	app.Press("id:confirm-delete-session-btn")
	app.WaitForGone("id:delete-session-dialog", 2*time.Second)
	app.WaitUntil(2*time.Second, func() bool {
		return len(state.sessions) == 1 && state.findSession(firstID) == nil
	})
}

func TestSettingsAgioCLIsBuiltinPresetsAndAllCategories(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	demo.platformGOOS = "darwin"
	state, app := startTestApp(t, demo)
	app.WaitFor("text:已就绪", 3*time.Second)

	app.Press("id:open-settings-btn")
	app.WaitFor("id:settings-dialog", 2*time.Second)
	app.WaitFor("id:settings-view", 2*time.Second)

	if app.Exists("id:settings-save-btn") || app.Exists("id:settings-save-footer-btn") {
		t.Fatal("manual Save buttons must not exist in instant-save Settings dialog")
	}

	// Agio Local Coding Agent CLIs section shows discovered Claude Code & Codex rows with enable switches.
	app.WaitFor("id:settings-agio-cli-list", 2*time.Second)
	app.WaitFor("id:agio-cli-row-claude", 2*time.Second)
	app.WaitFor("id:agio-cli-row-codex", 2*time.Second)
	app.WaitFor("id:settings-refresh-agents-btn", 2*time.Second)

	// Toggle Claude Code off and back on via Agio switch.
	app.Press("id:agio-cli-switch-claude")
	app.WaitUntil(2*time.Second, func() bool {
		saved, _ := demo.LoadSettings()
		return len(saved.AgioDisabledAgents) == 1 && saved.AgioDisabledAgents[0] == "claude"
	})
	app.Press("id:agio-cli-switch-claude")
	app.WaitUntil(2*time.Second, func() bool {
		saved, _ := demo.LoadSettings()
		return len(saved.AgioDisabledAgents) == 0
	})

	// Built-in API presets hide wire-protocol tabs unless Custom is selected.
	if app.Exists("id:protocol-gateway") || app.Exists("id:protocol-anthropic") {
		t.Fatal("protocol tabs must be hidden for standard presets")
	}

	app.Press("id:provider-preset-anthropic")
	if got := state.draftBaseURL.Get(); got != "https://api.anthropic.com" {
		t.Fatalf("expected Anthropic Base URL, got %q", got)
	}
	if got := state.draftModel.Get(); got != "claude-sonnet-5-5" {
		t.Fatalf("expected Anthropic model claude-sonnet-5-5, got %q", got)
	}

	app.Press("id:provider-preset-openai")
	if got := state.draftBaseURL.Get(); got != "https://api.openai.com/v1" {
		t.Fatalf("expected OpenAI Base URL, got %q", got)
	}
	if got := state.draftModel.Get(); got != "gpt-6.3-astra" {
		t.Fatalf("expected OpenAI model gpt-6.3-astra, got %q", got)
	}

	// Custom reveals Agio builtin protocols: gateway, openai-chat, openai-responses, anthropic.
	app.Press("id:provider-preset-custom")
	app.WaitFor("id:protocol-gateway", 2*time.Second)
	app.WaitFor("id:protocol-openai-chat", 2*time.Second)
	app.WaitFor("id:protocol-openai-responses", 2*time.Second)
	app.WaitFor("id:protocol-anthropic", 2*time.Second)

	app.Press("id:settings-test-llm-btn")
	app.WaitFor("id:settings-test-llm-status", 2*time.Second)
	if state.llmTestOK {
		t.Fatal("expected Test Connection to fail when API key is empty")
	}

	app.Clear("id:settings-base-url")
	app.Type("id:settings-base-url", "https://proxy.example.com/v1")
	app.Press("id:protocol-anthropic")
	app.Clear("id:settings-model")
	app.Type("id:settings-model", "claude-custom-test")
	app.Type("id:settings-api-key", "sk-ant-instant-save")
	app.Submit("id:settings-api-key")

	saved, err := demo.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if saved.LLMProtocol != "anthropic" || saved.LLMBaseURL != "https://proxy.example.com/v1" || saved.LLMModel != "claude-custom-test" || saved.LLMAPIKey != "sk-ant-instant-save" {
		t.Fatalf("expected instant-save persistence, got %+v", saved)
	}

	// Online model discovery populates model chips.
	demo.mu.Lock()
	demo.listLLMModelsFn = func(_ context.Context, _ contracts.Settings) ([]string, error) {
		return []string{"claude-custom-v1", "claude-custom-v2"}, nil
	}
	demo.mu.Unlock()
	app.Press("id:settings-fetch-models-btn")
	app.WaitFor("id:llm-model-claude-custom-v1", 2*time.Second)
	app.WaitFor("id:llm-model-claude-custom-v2", 2*time.Second)

	app.Press("id:settings-test-llm-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.testingLLM && state.llmTestOK
	})
	assertNoStaleDotMediabriefInTree(t, app, "settings/model")

	// Category 2 (asr)
	app.Press("id:settings-nav-asr")
	app.WaitFor("id:asr-engine-macos-mlx", 2*time.Second)
	app.WaitFor("id:asr-engine-macos-whisper-coreml", 2*time.Second)
	app.WaitFor("id:asr-engine-cloud-openai", 2*time.Second)
	assertNoStaleDotMediabriefInTree(t, app, "settings/asr")

	app.Press("id:asr-engine-macos-whisper-coreml")
	app.WaitFor("id:settings-asr-mirror-section", 2*time.Second)
	app.WaitFor("id:settings-download-model-btn", 2*time.Second)
	app.Press("id:settings-download-model-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.downloadingModel && state.modelDownloadOK
	})

	app.Press("id:asr-engine-cloud-openai")
	app.WaitFor("id:settings-cloud-asr-fields", 2*time.Second)
	app.Type("id:settings-cloud-asr-key", "sk-cloud-asr-123")
	app.Focus("id:settings-cloud-asr-url")
	app.WaitUntil(2*time.Second, func() bool {
		v := app.Find("id:asr-engine-status-cloud-openai")
		return v != nil && strings.Join(collectViewTexts(v), "") == "已就绪"
	})

	// Category 4 (tools)
	app.Press("id:settings-nav-tools")
	app.WaitFor("id:tool-row-yt-dlp", 2*time.Second)
	app.WaitFor("id:tool-row-ffmpeg", 2*time.Second)
	app.WaitFor("id:tool-row-deno", 2*time.Second)
	assertNoStaleDotMediabriefInTree(t, app, "settings/tools")

	app.Press("id:update-ytdlp-btn")
	app.WaitUntil(3*time.Second, func() bool {
		for _, tool := range state.toolsStatus {
			if tool.Name == "yt-dlp" && tool.Version == "2026.12.20" {
				return true
			}
		}
		return false
	})

	app.Press("id:proxy-mode-custom")
	app.WaitFor("id:settings-proxy-url", 2*time.Second)
	app.Type("id:settings-proxy-url", "http://127.0.0.1:7890")
	app.Submit("id:settings-proxy-url")
	saved, _ = demo.LoadSettings()
	if saved.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("expected custom proxy URL persisted, got %q", saved.ProxyURL)
	}
	app.Press("id:proxy-mode-system")
	app.WaitForGone("id:settings-proxy-url", 2*time.Second)

	// Category 5 (general)
	app.Press("id:settings-nav-general")
	app.WaitFor("id:settings-theme-system", 2*time.Second)
	app.WaitFor("id:settings-theme-light", 2*time.Second)
	app.WaitFor("id:settings-theme-dark", 2*time.Second)
	app.Press("id:settings-uilang-en")
	app.WaitFor("text:Appearance & Language", 2*time.Second)
	app.Press("id:settings-uilang-zh")
	app.WaitFor("text:外观与语言", 2*time.Second)
	app.Key("escape")
	app.WaitForGone("id:settings-dialog", 2*time.Second)
}

func TestSidebarASRStatusTracksRecommendedAndPendingInstall(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	demo.platformGOOS = "darwin"
	demo.customASREngines = []contracts.ASREngineInfo{
		{
			ID:           "macos-mlx",
			Name:         "MLX Whisper (Apple Silicon)",
			Platform:     "darwin",
			Accelerator:  "Apple MLX",
			Available:    true,
			Installed:    false,
			Recommended:  false,
			Detail:       "Raw English detail paragraph that should not leak in zh UI.",
			DefaultModel: "mlx-community/whisper-large-v3-turbo",
			Models:       []string{"mlx-community/whisper-large-v3-turbo"},
		},
		{
			ID:           "macos-whisper-coreml",
			Name:         "whisper.cpp CoreML + Metal",
			Platform:     "darwin",
			Accelerator:  "CoreML+Metal",
			Available:    true,
			Installed:    false,
			Recommended:  true,
			Detail:       "Zero-Python native whisper.cpp with Apple Neural Engine CoreML + Metal GPU.",
			DefaultModel: "large-v3-turbo-q5_0",
			Models:       []string{"large-v3-turbo-q5_0", "medium-q5_0", "small-q5_0"},
		},
	}
	_, app := startTestApp(t, demo)

	app.WaitFor("text:转录待安装", 2*time.Second)
	dot := app.Find("id:sidebar-runtime-dot")
	theme := MediaBriefTheme()
	if dot == nil || dot.Style.Background != theme.Dark.Accent {
		t.Fatalf("expected amber dot next to 转录待安装, got %v", dot)
	}

	app.Press("id:open-settings-btn")
	app.WaitFor("id:settings-dialog", 2*time.Second)
	app.Press("id:settings-nav-asr")
	statusView := app.WaitFor("id:asr-engine-status-macos-whisper-coreml", 2*time.Second)
	if got := strings.Join(collectViewTexts(statusView), ""); got != "待安装" {
		t.Fatalf("expected 待安装 badge for available-but-uninstalled engine, got %q", got)
	}
}

func TestWindowsPlatformASREnginesRendered(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	demo.platformGOOS = "windows"
	_, app := startTestApp(t, demo)

	app.WaitFor("text:已就绪", 2*time.Second)
	app.Press("id:open-settings-btn")
	app.WaitFor("id:settings-dialog", 2*time.Second)
	app.Press("id:settings-nav-asr")
	app.WaitFor("id:asr-engine-windows-whisper-vulkan", 2*time.Second)
	app.WaitFor("id:asr-engine-windows-whisper-cuda", 2*time.Second)
	app.WaitFor("id:asr-engine-windows-onnx-directml", 2*time.Second)
	assertNoStaleDotMediabriefInTree(t, app, "windows-settings/asr")
}

func TestAgioChatFlowCookiePickerGlossaryAndResizableSplitReader(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 5 * time.Millisecond
	state, app := startTestApp(t, demo)
	app.WaitFor("text:已就绪", 3*time.Second)

	var copied string
	state.setClip = func(text string) { copied = text }

	// Submit a Bilibili URL -> runs through real Agio Host + demoAgioDriver -> pauses on Cookie Action card.
	app.Type("id:empty-url-input", "https://www.bilibili.com/video/BV1xx411c7mD")
	app.Press("id:start-brief-btn")

	app.WaitFor("id:workspace-header", 3*time.Second)
	app.WaitFor("id:session-header", 3*time.Second)
	app.WaitFor("id:stage-pill-probe", 3*time.Second)
	app.WaitFor("id:stage-pill-transcript", 3*time.Second)
	app.WaitFor("id:stage-pill-summary", 3*time.Second)
	app.WaitFor("id:stage-pill-archive", 3*time.Second)
	app.WaitFor("id:action-opt-chrome", 3*time.Second)

	sess := state.activeSession()
	if sess == nil || sess.Status != contracts.StatusWaitingUser || sess.PendingAction == nil {
		t.Fatalf("expected waiting_user with PendingAction, got %+v", sess)
	}
	cookieActionID := sess.PendingAction.ID

	// Browse cookies.txt via inline HITL file picker button and verify action-input populated.
	state.pickFiles = func(_ core.PickFilesOptions, done func([]core.File, error)) {
		done([]core.File{{Name: "bili-cookies.txt", Path: "/tmp/bili-cookies.txt"}}, nil)
	}
	app.Press("id:action-cookie-browse-" + cookieActionID)
	app.WaitUntil(2*time.Second, func() bool {
		v := app.Find("id:action-input-" + cookieActionID)
		return v != nil && v.Text == "/tmp/bili-cookies.txt"
	})

	// Resolve cookie flow -> Agio conversation resumes and publishes structured summary + glossary.
	app.Press("id:action-opt-cookie_file")

	app.WaitFor("id:reader-pane", 5*time.Second)
	app.WaitFor("id:reader-panel-summary", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool {
		s := state.activeSession()
		return s != nil && s.Status == contracts.StatusReady && s.Summary != nil && strings.Contains(s.Summary.SummaryMarkdown, "核心结论")
	})
	app.WaitFor("text:核心结论", 2*time.Second)
	app.WaitFor("id:reader-glossary-card", 2*time.Second)
	app.WaitFor("id:chat-composer", 2*time.Second)
	app.WaitFor("id:chat-model-picker", 2*time.Second)

	// Completed session auto-collapses the 4-step progress strip.
	app.WaitForGone("id:session-header", 2*time.Second)

	// Copy, Export MD, and Open Folder actions.
	app.Press("id:reader-copy-btn")
	if !strings.Contains(copied, "核心结论") {
		t.Fatalf("expected summary copied to clipboard, got %q", copied)
	}
	app.Press("id:reader-export-btn")
	demo.mu.Lock()
	exportedCount := len(demo.exportedPaths)
	var exportedPath string
	if exportedCount > 0 {
		exportedPath = demo.exportedPaths[0]
	}
	demo.mu.Unlock()
	if exportedCount != 1 {
		t.Fatalf("expected 1 exported file, got %d", exportedCount)
	}
	data, err := os.ReadFile(exportedPath)
	if err != nil || !strings.Contains(string(data), "核心结论") {
		t.Fatalf("exported markdown unreadable or missing content: %v", err)
	}
	_ = os.Remove(exportedPath)

	app.Press("id:reader-open-dir-btn")
	demo.mu.Lock()
	openedCount := len(demo.openedFolders)
	demo.mu.Unlock()
	if openedCount != 1 {
		t.Fatalf("expected OpenFolder called once, got %d", openedCount)
	}

	// Switch to Transcript tab, test search filtering and clear button.
	app.Press("id:reader-tab-transcript")
	app.WaitFor("id:reader-panel-transcript", 2*time.Second)
	app.WaitFor("text:[00:12]", 2*time.Second)
	app.Type("id:transcript-search-input", "MLX")
	app.WaitFor("id:transcript-match-count", 2*time.Second)
	app.WaitFor("text:匹配到 1 条片段", 2*time.Second)
	app.Press("id:transcript-search-clear-btn")
	app.WaitForGone("id:transcript-match-count", 2*time.Second)

	// Switch to Artifacts tab and verify all 5 Brief-compatible artifact rows.
	app.Press("id:reader-tab-artifacts")
	app.WaitFor("id:reader-panel-artifacts", 2*time.Second)
	app.WaitForGone("id:reader-copy-btn", 2*time.Second)
	for _, name := range []string{"source.txt", "segments.json", "summary.md", "transcript.md", "meta.json"} {
		app.WaitFor("id:artifact-pill-"+name, 2*time.Second)
	}

	app.Press("id:reader-tab-summary")
	app.WaitFor("id:reader-panel-summary", 2*time.Second)

	// Verify resizable split drag on workspace-split-handle-0 updates chat panel width.
	handle := app.WaitFor("id:workspace-split-handle-0", 2*time.Second)
	chatPanelBefore := app.Find("id:workspace-chat-panel")
	if chatPanelBefore == nil {
		t.Fatal("expected workspace-chat-panel")
	}
	beforeW := chatPanelBefore.Frame.Size.Width
	handleFrame := handle.WindowFrame()
	startPt := core.Point{
		X: handleFrame.Origin.X + handleFrame.Size.Width/2,
		Y: handleFrame.Origin.Y + handleFrame.Size.Height/2,
	}
	app.Drag("id:workspace-split-handle-0",
		core.Point{X: startPt.X + 40, Y: startPt.Y},
		core.Point{X: startPt.X + 80, Y: startPt.Y},
	)
	app.WaitUntil(2*time.Second, func() bool {
		after := app.Find("id:workspace-chat-panel")
		return after != nil && after.Frame.Size.Width > beforeW+40
	})
}

func TestErrorRecoveryUpdateYTDLPAndRetry(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	demo.simulateError = "yt-dlp extractor outdated (HTTP 403)"
	state, app := startTestApp(t, demo)
	app.WaitFor("text:已就绪", 3*time.Second)

	app.Type("id:empty-url-input", "https://www.xiaoyuzhoufm.com/episode/retry-case")
	app.Press("id:start-brief-btn")

	app.WaitFor("id:error-recovery-card", 3*time.Second)
	app.WaitFor("id:recover-update-retry-btn", 3*time.Second)

	demo.mu.Lock()
	demo.simulateError = ""
	demo.mu.Unlock()

	app.Press("id:recover-update-retry-btn")
	app.WaitUntil(4*time.Second, func() bool {
		s := state.activeSession()
		return s != nil && s.Status == contracts.StatusReady && s.Summary != nil
	})
	app.WaitFor("id:reader-pane", 2*time.Second)
}

func TestSettingsWebSearchDefaultAnySearchSwitchAndTestConnection(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	state, app := startTestApp(t, demo)

	app.Press("id:open-settings-btn")
	app.WaitFor("id:settings-dialog", 2*time.Second)
	app.Press("id:settings-nav-search")

	for _, p := range search.Providers() {
		app.WaitFor("id:search-provider-"+p.ID, 2*time.Second)
	}
	app.WaitFor("id:settings-search-base-url", 2*time.Second)
	app.WaitFor("id:settings-search-api-key", 2*time.Second)
	app.WaitFor("id:settings-test-search-btn", 2*time.Second)
	assertNoStaleDotMediabriefInTree(t, app, "settings/search")

	if state.draftSettings.SearchProvider != "anysearch" {
		t.Fatalf("expected default SearchProvider anysearch, got %q", state.draftSettings.SearchProvider)
	}
	app.Press("id:settings-test-search-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.testingSearch && state.searchTestOK && strings.Contains(state.searchTestStatus, "AnySearch 连接正常 · 免密钥模式")
	})

	app.Press("id:search-provider-bocha")
	app.Type("id:settings-search-api-key", "bocha-live-key-2026")
	app.Press("id:settings-test-search-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.testingSearch && state.searchTestOK && strings.Contains(state.searchTestStatus, "Bocha 连接正常")
	})

	app.Press("id:search-provider-tavily")
	if got := state.draftSearchAPIKey.Get(); got != "" {
		t.Fatalf("expected empty Tavily search API key, got %q", got)
	}
	app.Press("id:search-provider-bocha")
	if got := state.draftSearchAPIKey.Get(); got != "bocha-live-key-2026" {
		t.Fatalf("expected Bocha search API key restored, got %q", got)
	}
}

func TestSettingsPerProviderLLMAPIKeyIsolation(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	cfg := contracts.DefaultSettings()
	cfg.LLMProvider = "gemini"
	cfg.LLMProtocol = "openai-chat"
	cfg.LLMBaseURL = "https://generativelanguage.googleapis.com/v1beta/openai"
	cfg.LLMModel = "gemini-2.5-pro"
	cfg.LLMReasoningEffort = "low"
	cfg.LLMAPIKey = "gemini-only-key-123"
	_ = demo.SaveSettings(cfg)

	state, app := startTestApp(t, demo)
	app.Press("id:open-settings-btn")
	app.WaitFor("id:settings-dialog", 2*time.Second)

	if got := state.draftAPIKey.Get(); got != "gemini-only-key-123" {
		t.Fatalf("expected Gemini key loaded on initial Gemini view, got %q", got)
	}

	for _, pid := range []string{"deepseek", "openai", "anthropic", "custom"} {
		app.Press("id:provider-preset-" + pid)
		if got := state.draftAPIKey.Get(); got != "" {
			t.Fatalf("provider %s must NOT inherit Gemini's API key, got %q", pid, got)
		}
	}

	app.Press("id:provider-preset-deepseek")
	app.Type("id:settings-api-key", "sk-deepseek-own-key")
	app.Submit("id:settings-api-key")

	app.Press("id:provider-preset-gemini")
	if got := state.draftAPIKey.Get(); got != "gemini-only-key-123" {
		t.Fatalf("expected Gemini key restored, got %q", got)
	}
	app.Press("id:provider-preset-deepseek")
	if got := state.draftAPIKey.Get(); got != "sk-deepseek-own-key" {
		t.Fatalf("expected DeepSeek key restored, got %q", got)
	}
}

func TestConcurrentSessionsDoNotCancelBackgroundRun(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 35 * time.Millisecond
	state, app := startTestApp(t, demo)
	app.WaitFor("text:已就绪", 3*time.Second)

	app.Type("id:empty-url-input", "https://www.xiaoyuzhoufm.com/episode/bg-run-1")
	app.Press("id:start-brief-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return len(state.sessions) == 1 && state.isSessionRunning(state.sessions[0].ID)
	})
	firstID := state.sessions[0].ID

	app.Press("id:new-session-btn")
	app.WaitFor("id:empty-view", 2*time.Second)
	app.Type("id:empty-url-input", "https://www.xiaoyuzhoufm.com/episode/bg-run-2")
	app.Press("id:start-brief-btn")

	app.WaitUntil(5*time.Second, func() bool {
		s1 := state.findSession(firstID)
		s2 := state.activeSession()
		return s1 != nil && s2 != nil && s1.ID != s2.ID &&
			s1.Status == contracts.StatusReady && s1.Summary != nil &&
			s2.Status == contracts.StatusReady && s2.Summary != nil &&
			!state.isSessionRunning(s1.ID) && !state.isSessionRunning(s2.ID)
	})
}

func TestStartupReconcilesInterruptedSummarizingSessions(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	now := time.Now().UTC()
	_ = demo.SaveSession(contracts.Session{
		ID:        "stale-with-completed-summary",
		Title:     "Completed Summary Followup Interrupted",
		Platform:  "bilibili",
		Status:    contracts.StatusSummarizing,
		StageNote: "summarizing",
		Summary: &contracts.SummaryResult{
			SessionID:       "stale-with-completed-summary",
			SummaryMarkdown: "## 核心结论\n已完成摘要正文",
			Model:           "claude:claude-sonnet-4-6",
			GeneratedAt:     now.Add(-5 * time.Minute),
		},
		CreatedAt: now.Add(-10 * time.Minute),
		UpdatedAt: now.Add(-1 * time.Minute),
	})
	_ = demo.SaveSession(contracts.Session{
		ID:        "stale-partial-stream",
		Title:     "Partial Stream Interrupted",
		Platform:  "bilibili",
		Status:    contracts.StatusSummarizing,
		StageNote: "summarizing",
		Summary: &contracts.SummaryResult{
			SessionID:       "stale-partial-stream",
			SummaryMarkdown: "partial...",
		},
		CreatedAt: now.Add(-8 * time.Minute),
		UpdatedAt: now.Add(-2 * time.Minute),
	})

	state, _ := startTestApp(t, demo)
	s1 := state.findSession("stale-with-completed-summary")
	if s1 == nil || s1.Status != contracts.StatusReady {
		t.Fatalf("expected completed summary reconciled to StatusReady, got %+v", s1)
	}
	s2 := state.findSession("stale-partial-stream")
	if s2 == nil || s2.Status != contracts.StatusIdle {
		t.Fatalf("expected partial summary reconciled to StatusIdle, got %+v", s2)
	}
}
