package main

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
	"github.com/EvilIrving/mediabrief/internal/search"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

var desktopEnv = nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop})

func startTestApp(t *testing.T, backend Backend) (*AppState, *nsgotest.App) {
	t.Helper()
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

func TestEmptyStartZeroClutterAndFileDrop(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	state, app := startTestApp(t, demo)

	for _, id := range []string{
		"empty-view",
		"empty-drop-zone",
		"empty-url-input",
		"pick-local-file-btn",
		"mode-standard",
		"mode-two-step",
		"start-brief-btn",
		"new-session-btn",
		"open-settings-btn",
		"theme-toggle-btn",
		"sidebar",
		"sidebar-search-input",
		"sidebar-asr-status",
	} {
		app.WaitFor("id:"+id, 2*time.Second)
	}

	// Assert legacy clutter is completely gone.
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

	// Sidebar New Session icon button must not carry a duplicate '+' text glyph.
	newBtn := app.Find("id:new-session-btn")
	if newBtn == nil {
		t.Fatal("expected new-session-btn")
	}
	if strings.Contains(strings.Join(collectViewTexts(newBtn), " "), "+") {
		t.Fatalf("new-session-btn must not contain duplicate '+' text")
	}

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

	// Local file picker button also attaches and clears cleanly.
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

	// mod+, opens Settings dialog; Escape closes it.
	app.Key("mod+,")
	app.WaitFor("id:settings-dialog", 2*time.Second)
	app.Key("escape")
	app.WaitForGone("id:settings-dialog", 2*time.Second)

	// mod+\ toggles sidebar closed and open again.
	if !state.sidebarOpen.Get() {
		t.Fatal("expected sidebar open initially")
	}
	app.Key("mod+\\")
	app.WaitUntil(2*time.Second, func() bool { return !state.sidebarOpen.Get() })
	app.Key("mod+\\")
	app.WaitUntil(2*time.Second, func() bool { return state.sidebarOpen.Get() })

	// mod+o triggers state.pickFiles.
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
	app.WaitFor("id:reader-pane", 3*time.Second)
	app.WaitFor("id:reader-panel-summary", 3*time.Second)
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

	// mod+3 switches to Artifacts.
	app.Key("mod+3")
	app.WaitFor("id:reader-panel-artifacts", 2*time.Second)

	// mod+1 switches back to Summary.
	app.Key("mod+1")
	app.WaitFor("id:reader-panel-summary", 2*time.Second)

	// mod+shift+\ toggles reader pane visibility off and on.
	app.Key("mod+shift+\\")
	app.WaitForGone("id:reader-pane", 2*time.Second)
	app.Key("mod+shift+\\")
	app.WaitFor("id:reader-pane", 2*time.Second)

	// mod+n returns to Empty Start.
	app.Key("mod+n")
	app.WaitFor("id:empty-view", 2*time.Second)

	// Re-select session, then use native menu bar 文件 -> 新建会话 to return to Empty Start.
	app.Press("id:session-item-" + sessID)
	app.WaitFor("id:reader-pane", 2*time.Second)
	app.ChooseMenu("文件", "新建会话")
	app.WaitFor("id:empty-view", 2*time.Second)
}

func TestSidebarContextMenuInlineRenameAndConfirmedDelete(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	state, app := startTestApp(t, demo)

	// Create first session.
	app.Type("id:empty-url-input", "https://www.xiaoyuzhoufm.com/episode/sidebar-demo")
	app.Press("id:start-brief-btn")
	app.WaitUntil(3*time.Second, func() bool {
		return len(state.sessions) == 1 && state.sessions[0].Status == contracts.StatusReady
	})
	firstID := state.sessions[0].ID

	// Create second session via New Session icon button.
	app.Press("id:new-session-btn")
	app.WaitFor("id:empty-view", 2*time.Second)
	app.Type("id:empty-url-input", "本地会议纪要整理")
	app.Press("id:start-brief-btn")
	app.WaitUntil(3*time.Second, func() bool {
		return len(state.sessions) == 2 && state.sessions[0].Status == contracts.StatusReady
	})
	secondID := state.sessions[0].ID

	// No exposed delete-session-* button on any sidebar row.
	if app.Exists("id:delete-session-" + firstID) {
		t.Fatalf("exposed delete-session-%s button must not exist", firstID)
	}
	if app.Exists("id:delete-session-" + secondID) {
		t.Fatalf("exposed delete-session-%s button must not exist", secondID)
	}

	// Sidebar archive search filter and clear button.
	app.Type("id:sidebar-search-input", "小宇宙")
	app.WaitFor("id:session-item-"+firstID, 2*time.Second)
	app.WaitForGone("id:session-item-"+secondID, 2*time.Second)
	app.Press("id:sidebar-search-clear")
	app.WaitFor("id:session-item-"+secondID, 2*time.Second)

	// Right-click session row -> Rename -> type new name & submit -> verify persisted title.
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

	// Right-click session row -> Delete -> Cancel preserves session.
	app.RightClick("id:session-item-" + firstID)
	app.ChoosePopup("删除会话…")
	app.WaitFor("id:delete-session-dialog", 2*time.Second)
	app.Press("text:取消")
	app.WaitForGone("id:delete-session-dialog", 2*time.Second)
	if len(state.sessions) != 2 {
		t.Fatalf("expected Cancel to preserve all 2 sessions, got %d", len(state.sessions))
	}

	// Repeat Delete -> press confirm-delete-session-btn deletes session.
	app.RightClick("id:session-item-" + firstID)
	app.ChoosePopup("删除会话…")
	app.WaitFor("id:delete-session-dialog", 2*time.Second)
	app.Press("id:confirm-delete-session-btn")
	app.WaitForGone("id:delete-session-dialog", 2*time.Second)
	app.WaitUntil(2*time.Second, func() bool {
		return len(state.sessions) == 1 && state.findSession(firstID) == nil
	})
	remaining, err := demo.ListSessions()
	if err != nil || len(remaining) != 1 || remaining[0].ID != secondID {
		t.Fatalf("expected only %s persisted after delete, got %+v err=%v", secondID, remaining, err)
	}
}

func TestSettingsDialogProgressiveDisclosureInstantSaveAndCategories(t *testing.T) {
	if got := contracts.DefaultSettings().LLMModel; got == "" || got == "gpt-4.1-mini" {
		t.Fatalf("unexpected default LLM model: %q", got)
	}

	demo := NewDemoBackend()
	demo.stepDelay = 0
	demo.platformGOOS = "darwin"
	state, app := startTestApp(t, demo)

	// Open Settings dialog from sidebar footer.
	app.Press("id:open-settings-btn")
	app.WaitFor("id:settings-dialog", 2*time.Second)
	app.WaitFor("id:settings-view", 2*time.Second)

	// Instant-save: no manual Save buttons exist.
	if app.Exists("id:settings-save-btn") {
		t.Fatal("settings-save-btn must not exist in instant-save Settings dialog")
	}
	if app.Exists("id:settings-save-footer-btn") {
		t.Fatal("settings-save-footer-btn must not exist")
	}
	for _, removed := range []string{"agent-backend-builtin", "agent-backend-claude", "agent-backend-codex", "agent-backend-pi", "agent-backend-opencode"} {
		if app.Exists("id:" + removed) {
			t.Fatalf("removed agent backend button %q should not exist", removed)
		}
	}

	// Category 1 (model): protocol tabs HIDDEN for OpenAI, DeepSeek, Anthropic presets.
	if app.Exists("id:protocol-openai") || app.Exists("id:protocol-anthropic") || app.Exists("id:protocol-gemini") {
		t.Fatal("API protocol tabs must be hidden for OpenAI preset")
	}

	app.Press("id:provider-preset-deepseek")
	if app.Exists("id:protocol-openai") || app.Exists("id:protocol-anthropic") || app.Exists("id:protocol-gemini") {
		t.Fatal("API protocol tabs must stay hidden for DeepSeek preset")
	}
	if got := state.draftBaseURL.Get(); got != "https://api.deepseek.com/v1" {
		t.Fatalf("expected DeepSeek Base URL, got %q", got)
	}
	if got := state.draftModel.Get(); got != "deepseek-flash" {
		t.Fatalf("expected DeepSeek model deepseek-flash, got %q", got)
	}

	app.Press("id:provider-preset-anthropic")
	if app.Exists("id:protocol-openai") || app.Exists("id:protocol-anthropic") || app.Exists("id:protocol-gemini") {
		t.Fatal("API protocol tabs must stay hidden for Anthropic preset")
	}
	if got := state.draftBaseURL.Get(); got != "https://api.anthropic.com" {
		t.Fatalf("expected Anthropic Base URL, got %q", got)
	}
	if got := state.draftModel.Get(); got != "claude-sonnet-5-5" {
		t.Fatalf("expected Anthropic model claude-sonnet-5-5, got %q", got)
	}

	app.Press("id:provider-preset-openai")
	if app.Exists("id:protocol-openai") || app.Exists("id:protocol-anthropic") || app.Exists("id:protocol-gemini") {
		t.Fatal("API protocol tabs must stay hidden for OpenAI preset")
	}
	if got := state.draftBaseURL.Get(); got != "https://api.openai.com/v1" {
		t.Fatalf("expected OpenAI Base URL, got %q", got)
	}
	if got := state.draftModel.Get(); got != "gpt-6.1-sol" {
		t.Fatalf("expected OpenAI model gpt-6.1-sol, got %q", got)
	}

	// Selecting Custom reveals protocol-openai, protocol-anthropic & protocol-gemini.
	app.Press("id:provider-preset-custom")
	app.WaitFor("id:protocol-openai", 2*time.Second)
	app.WaitFor("id:protocol-anthropic", 2*time.Second)
	app.WaitFor("id:protocol-gemini", 2*time.Second)

	// Test Connection fails without API key.
	app.Press("id:settings-test-llm-btn")
	app.WaitFor("id:settings-test-llm-status", 2*time.Second)
	if state.llmTestOK {
		t.Fatal("expected Test Connection to fail when API key is empty")
	}

	// Edit custom Base URL, model, and API key, then blur/submit to trigger instant-save without any Save button.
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

	// Test Connection succeeds with filled key.
	app.Press("id:settings-test-llm-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.testingLLM && state.llmTestOK && strings.Contains(state.llmTestStatus, "claude-custom-test")
	})

	// Closing Settings via Escape after editing a text field must also auto-commit without any Save button.
	app.Clear("id:settings-model")
	app.Type("id:settings-model", "claude-close-commit")
	app.Key("escape")
	app.WaitForGone("id:settings-dialog", 2*time.Second)
	saved, err = demo.LoadSettings()
	if err != nil || saved.LLMModel != "claude-close-commit" {
		t.Fatalf("expected closeSettings to auto-commit edited model, got %+v err=%v", saved, err)
	}
	app.Key("mod+,")
	app.WaitFor("id:settings-dialog", 2*time.Second)
	assertNoStaleDotMediabriefInTree(t, app, "settings/model")

	// Category 2 (asr): local engines + model download + Cloud ASR truthful status & sidebar dot sync.
	app.Press("id:settings-nav-asr")
	app.WaitFor("id:asr-engine-macos-mlx", 2*time.Second)
	app.WaitFor("id:asr-engine-macos-whisper-coreml", 2*time.Second)
	app.WaitFor("id:asr-engine-cloud-openai", 2*time.Second)
	assertNoStaleDotMediabriefInTree(t, app, "settings/asr")

	// Selecting CoreML reveals mirror & Download Model button.
	app.Press("id:asr-engine-macos-whisper-coreml")
	app.WaitFor("id:settings-asr-mirror-section", 2*time.Second)
	app.WaitFor("id:settings-download-model-btn", 2*time.Second)
	app.Press("id:settings-download-model-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.downloadingModel && state.modelDownloadOK
	})

	// Unconfigured Cloud ASR must show 待配置 and keep credential fields hidden until selected.
	cloudStatus := app.WaitFor("id:asr-engine-status-cloud-openai", 2*time.Second)
	if got := strings.Join(collectViewTexts(cloudStatus), ""); got != "待配置" {
		t.Fatalf("expected unconfigured Cloud ASR badge 待配置, got %q", got)
	}
	if app.Exists("id:settings-cloud-asr-fields") {
		t.Fatal("Cloud ASR credential inputs should stay hidden until Cloud ASR is selected")
	}

	app.Press("id:asr-engine-cloud-openai")
	app.WaitFor("id:settings-cloud-asr-fields", 2*time.Second)
	app.WaitFor("id:settings-cloud-asr-url", 2*time.Second)
	app.WaitFor("id:settings-cloud-asr-key", 2*time.Second)
	app.WaitFor("id:asr-model-whisper-1", 2*time.Second)
	app.WaitFor("id:asr-model-gpt-4o-mini-transcribe", 2*time.Second)
	if app.Exists("id:settings-asr-mirror-section") {
		t.Fatal("local Whisper mirror section must not appear for Cloud ASR")
	}

	// Close Settings to inspect sidebar amber dot + Cloud API · 待配置.
	app.Key("escape")
	app.WaitForGone("id:settings-dialog", 2*time.Second)
	app.WaitFor("text:Cloud API · 待配置", 2*time.Second)
	theme := MediaBriefTheme()
	dot := app.Find("id:sidebar-asr-dot")
	if dot == nil || dot.Style.Background != theme.Dark.Accent {
		t.Fatalf("expected amber Accent dot when Cloud ASR unconfigured, got %v", dot)
	}

	// Reopen Settings via sidebar ASR status pill -> lands on asr category -> fill key + blur -> 已就绪 + green sidebar dot.
	app.Press("id:sidebar-asr-status")
	app.WaitFor("id:settings-dialog", 2*time.Second)
	app.WaitFor("id:settings-cloud-asr-key", 2*time.Second)
	app.Type("id:settings-cloud-asr-key", "sk-cloud-asr-123")
	app.Focus("id:settings-cloud-asr-url") // blur key field to trigger instant-save + platform refresh
	app.WaitUntil(2*time.Second, func() bool {
		v := app.Find("id:asr-engine-status-cloud-openai")
		return v != nil && strings.Join(collectViewTexts(v), "") == "已就绪"
	})

	// Category 3 (tools): toolchain update, DefaultCookiePath, cookie file browse, proxy disclosure.
	app.Press("id:settings-nav-tools")
	app.WaitFor("id:tool-row-yt-dlp", 2*time.Second)
	app.WaitFor("id:tool-row-ffmpeg", 2*time.Second)
	app.WaitFor("id:tool-row-deno", 2*time.Second)
	assertNoStaleDotMediabriefInTree(t, app, "settings/tools")

	app.Press("id:update-ytdlp-btn")
	app.WaitUntil(3*time.Second, func() bool {
		for _, tool := range state.toolsStatus {
			if tool.Name == "yt-dlp" && tool.Version == "2026.12.18" {
				return true
			}
		}
		return false
	})

	cookieField := app.Find("id:settings-cookie-file")
	if cookieField == nil {
		t.Fatal("expected settings-cookie-file input")
	}
	if cookieField.Input.Placeholder != demo.DefaultCookiePath() {
		t.Fatalf("expected cookie placeholder %q, got %q", demo.DefaultCookiePath(), cookieField.Input.Placeholder)
	}
	state.pickFiles = func(_ core.PickFilesOptions, done func([]core.File, error)) {
		done([]core.File{{Name: "cookies.txt", Path: "/Users/tester/cookies.txt"}}, nil)
	}
	app.Press("id:settings-cookie-browse-btn")
	if got := state.draftCookieFile.Get(); got != "/Users/tester/cookies.txt" {
		t.Fatalf("expected picked cookie path, got %q", got)
	}

	if app.Exists("id:settings-proxy-url") {
		t.Fatal("settings-proxy-url must be hidden in system proxy mode")
	}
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
	saved, _ = demo.LoadSettings()
	if saved.ProxyURL != "" {
		t.Fatalf("expected proxy URL cleared in system mode, got %q", saved.ProxyURL)
	}

	// Category 4 (general): appearance (system/light/dark) and UI language (zh/en).
	app.Press("id:settings-nav-general")
	app.WaitFor("id:settings-theme-system", 2*time.Second)
	app.WaitFor("id:settings-theme-light", 2*time.Second)
	app.WaitFor("id:settings-theme-dark", 2*time.Second)
	app.WaitFor("id:settings-uilang-zh", 2*time.Second)
	app.WaitFor("id:settings-uilang-en", 2*time.Second)
	assertNoStaleDotMediabriefInTree(t, app, "settings/general")

	app.Press("id:settings-theme-system")
	if state.settings.Theme != "system" {
		t.Fatalf("expected theme system, got %q", state.settings.Theme)
	}
	app.Press("id:settings-theme-light")
	if state.settings.Theme != "light" {
		t.Fatalf("expected theme light, got %q", state.settings.Theme)
	}
	app.Press("id:settings-theme-dark")
	if state.settings.Theme != "dark" {
		t.Fatalf("expected theme dark, got %q", state.settings.Theme)
	}

	app.Press("id:settings-uilang-en")
	app.WaitFor("text:Appearance & Language", 2*time.Second)
	saved, _ = demo.LoadSettings()
	if saved.UILanguage != "en" {
		t.Fatalf("expected UILanguage en persisted, got %q", saved.UILanguage)
	}
	app.Press("id:settings-uilang-zh")
	app.WaitFor("text:外观与语言", 2*time.Second)
	saved, _ = demo.LoadSettings()
	if saved.UILanguage != "zh" {
		t.Fatalf("expected UILanguage zh persisted, got %q", saved.UILanguage)
	}

	// Close Settings via Escape -> verify green sidebar ASR dot for Cloud API · 就绪 and quick theme toggle.
	app.Key("escape")
	app.WaitForGone("id:settings-dialog", 2*time.Second)
	app.WaitFor("text:Cloud API · 就绪", 2*time.Second)
	dotReady := app.Find("id:sidebar-asr-dot")
	if dotReady == nil || dotReady.Style.Background != theme.Dark.Success {
		t.Fatalf("expected green Success dot when Cloud ASR ready, got %v", dotReady)
	}

	app.Press("id:theme-toggle-btn")
	if state.settings.Theme != "light" {
		t.Fatalf("expected sidebar theme toggle dark -> light, got %q", state.settings.Theme)
	}
	app.Press("id:theme-toggle-btn")
	if state.settings.Theme != "dark" {
		t.Fatalf("expected sidebar theme toggle light -> dark, got %q", state.settings.Theme)
	}
}

func TestSettingsAllProvidersGeminiProtocolAndOnlineModelDiscovery(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	state, app := startTestApp(t, demo)

	app.Press("id:open-settings-btn")
	app.WaitFor("id:settings-dialog", 2*time.Second)

	expectedProviders := []struct {
		id       string
		protocol string
		baseURL  string
		model    string
	}{
		{id: "deepseek", protocol: "openai", baseURL: "https://api.deepseek.com/v1", model: "deepseek-flash"},
		{id: "qwen", protocol: "openai", baseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", model: "qwen4-max"},
		{id: "doubao", protocol: "openai", baseURL: "https://ark.cn-beijing.volces.com/api/v3", model: "doubao-seed-evolving"},
		{id: "zhipu", protocol: "openai", baseURL: "https://open.bigmodel.cn/api/paas/v4", model: "glm-5.4"},
		{id: "kimi", protocol: "openai", baseURL: "https://api.moonshot.cn/v1", model: "kimi-k3.1-pro"},
		{id: "minimax", protocol: "openai", baseURL: "https://api.minimaxi.com/v1", model: "MiniMax-M4"},
		{id: "openai", protocol: "openai", baseURL: "https://api.openai.com/v1", model: "gpt-6.1-sol"},
		{id: "anthropic", protocol: "anthropic", baseURL: "https://api.anthropic.com", model: "claude-sonnet-5-5"},
		{id: "gemini", protocol: "gemini", baseURL: "https://generativelanguage.googleapis.com/v1beta", model: "gemini-4-hydrogen"},
		{id: "xai", protocol: "openai", baseURL: "https://api.x.ai/v1", model: "grok-4.7"},
		{id: "mistral", protocol: "openai", baseURL: "https://api.mistral.ai/v1", model: "mistral-large-latest"},
	}

	if gotCount := len(llm.Providers()); gotCount != len(expectedProviders) {
		t.Fatalf("expected %d built-in providers, got %d", len(expectedProviders), gotCount)
	}

	for _, exp := range expectedProviders {
		chipID := "id:provider-preset-" + exp.id
		app.WaitFor(chipID, 2*time.Second)
		app.Press(chipID)
		if state.draftSettings.LLMProvider != exp.id {
			t.Fatalf("provider %s: expected LLMProvider %q, got %q", exp.id, exp.id, state.draftSettings.LLMProvider)
		}
		if state.draftSettings.LLMProtocol != exp.protocol {
			t.Fatalf("provider %s: expected LLMProtocol %q, got %q", exp.id, exp.protocol, state.draftSettings.LLMProtocol)
		}
		if got := state.draftBaseURL.Get(); got != exp.baseURL {
			t.Fatalf("provider %s: expected BaseURL %q, got %q", exp.id, exp.baseURL, got)
		}
		if got := state.draftModel.Get(); got != exp.model {
			t.Fatalf("provider %s: expected default model %q, got %q", exp.id, exp.model, got)
		}
		app.WaitFor("id:settings-llm-models-section", 2*time.Second)
		app.WaitFor("id:llm-model-"+exp.model, 2*time.Second)
		app.WaitFor("id:settings-llm-model-meta", 2*time.Second)
	}

	// Verify live models.dev specs, dynamic ReasoningEfforts chips, persistence, and automatic incompatible effort reset.
	app.Press("id:provider-preset-gemini")
	app.WaitFor("id:llm-model-gemini-4-carbon", 2*time.Second)
	app.Press("id:llm-model-gemini-4-carbon")
	if got := state.draftModel.Get(); got != "gemini-4-carbon" {
		t.Fatalf("expected gemini-4-carbon after clicking model chip, got %q", got)
	}
	app.Press("id:llm-model-gemini-3.5-flash-lite")
	metaView := app.WaitFor("id:settings-llm-model-meta", 2*time.Second)
	if gotMeta := strings.Join(collectViewTexts(metaView), ""); gotMeta != "上下文 1M · 最大输出 64K · 支持思考 · 工具调用" {
		t.Fatalf("unexpected gemini-3.5-flash-lite model meta: %q", gotMeta)
	}
	app.WaitFor("id:settings-llm-effort-row", 2*time.Second)
	for _, effID := range []string{"llm-effort-auto", "llm-effort-minimal", "llm-effort-low", "llm-effort-medium", "llm-effort-high"} {
		app.WaitFor("id:"+effID, 2*time.Second)
	}
	if app.Exists("id:llm-effort-max") {
		t.Fatal("gemini-3.5-flash-lite does not support max effort; chip must not render")
	}
	app.Press("id:llm-effort-minimal")
	if state.draftSettings.LLMReasoningEffort != "minimal" {
		t.Fatalf("expected draft LLMReasoningEffort minimal, got %q", state.draftSettings.LLMReasoningEffort)
	}
	if persisted, err := demo.LoadSettings(); err != nil || persisted.LLMReasoningEffort != "minimal" {
		t.Fatalf("expected LLMReasoningEffort minimal persisted, got %+v err=%v", persisted, err)
	}

	// Switching to deepseek-flash (ReasoningEfforts: low, high, max) must auto-reset incompatible "minimal" effort to "".
	app.Press("id:provider-preset-deepseek")
	if state.draftSettings.LLMReasoningEffort != "" {
		t.Fatalf("expected incompatible effort 'minimal' reset to empty on deepseek-flash, got %q", state.draftSettings.LLMReasoningEffort)
	}
	if persisted, err := demo.LoadSettings(); err != nil || persisted.LLMReasoningEffort != "" {
		t.Fatalf("expected reset LLMReasoningEffort persisted on model switch, got %+v err=%v", persisted, err)
	}
	dsMeta := app.WaitFor("id:settings-llm-model-meta", 2*time.Second)
	if gotMeta := strings.Join(collectViewTexts(dsMeta), ""); gotMeta != "上下文 1M · 最大输出 384K · 支持思考 · 工具调用" {
		t.Fatalf("unexpected deepseek-flash model meta: %q", gotMeta)
	}
	for _, effID := range []string{"llm-effort-auto", "llm-effort-low", "llm-effort-high", "llm-effort-max"} {
		app.WaitFor("id:"+effID, 2*time.Second)
	}
	if app.Exists("id:llm-effort-minimal") {
		t.Fatal("deepseek-flash must not render llm-effort-minimal")
	}

	// Verify qwen keyless catalog discovery caps displayed quick-pick chips to 12 while keeping active model > index 11 visible.
	app.Press("id:provider-preset-qwen")
	app.Press("id:settings-fetch-models-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.fetchingModels && state.modelsFetchOK
	})
	qwenChips, fromOnline := state.availableDraftModels()
	if !fromOnline || len(qwenChips) != maxDisplayedModelChips {
		t.Fatalf("expected %d capped online chips for qwen, got fromOnline=%v len=%d", maxDisplayedModelChips, fromOnline, len(qwenChips))
	}
	fullQwen := state.discoveredModels[state.draftModelsCacheKey()]
	if len(fullQwen) > maxDisplayedModelChips {
		tailModel := fullQwen[len(fullQwen)-1].ID
		state.selectDraftLLMModel(tailModel)
		cappedWithTail, _ := state.availableDraftModels()
		if len(cappedWithTail) != maxDisplayedModelChips || cappedWithTail[maxDisplayedModelChips-1] != tailModel {
			t.Fatalf("expected active model %q beyond index 11 placed in slot 11, got %+v", tailModel, cappedWithTail)
		}
		app.WaitFor("id:llm-model-"+tailModel, 2*time.Second)
	}

	// Verify Custom preset + native Google Gemini protocol tab, and verify keyless Fetch Latest Models fails on custom gateway.
	app.WaitFor("id:provider-preset-custom", 2*time.Second)
	app.Press("id:provider-preset-custom")
	app.WaitFor("id:protocol-gemini", 2*time.Second)
	app.Press("id:protocol-openai")
	app.Press("id:protocol-gemini")
	if state.draftSettings.LLMProtocol != "gemini" {
		t.Fatalf("expected custom protocol gemini, got %q", state.draftSettings.LLMProtocol)
	}
	if got := state.draftBaseURL.Get(); got != "https://generativelanguage.googleapis.com/v1beta" {
		t.Fatalf("expected default Gemini BaseURL, got %q", got)
	}
	if got := state.draftModel.Get(); got != "gemini-4-hydrogen" {
		t.Fatalf("expected default Gemini model gemini-4-hydrogen, got %q", got)
	}
	app.Press("id:protocol-openai")
	app.Clear("id:settings-base-url")
	app.Type("id:settings-base-url", "https://my-private.gateway/v1")
	app.Submit("id:settings-base-url")
	app.Press("id:settings-fetch-models-btn")
	app.WaitFor("id:settings-fetch-models-status", 2*time.Second)
	if state.modelsFetchOK {
		t.Fatal("expected custom gateway model fetch without API key to fail")
	}

	// Switch to built-in DeepSeek WITHOUT an API key: Fetch Latest Models SUCCEEDS via models.dev catalog!
	app.Press("id:provider-preset-deepseek")
	app.WaitFor("id:llm-model-deepseek-v4-pro", 2*time.Second)
	app.Press("id:llm-model-deepseek-v4-pro")
	if got := state.draftModel.Get(); got != "deepseek-v4-pro" {
		t.Fatalf("expected deepseek-v4-pro, got %q", got)
	}
	app.Press("id:settings-fetch-models-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.fetchingModels && state.modelsFetchOK
	})

	// Inject online latest-model discovery hook with custom capability specs, fill API key, fetch live models, and select chip + effort.
	var capturedSnap contracts.Settings
	demo.mu.Lock()
	demo.listLLMModelsFn = func(_ context.Context, s contracts.Settings) ([]contracts.LLMModelInfo, error) {
		capturedSnap = s
		return []contracts.LLMModelInfo{
			{
				ID:               "deepseek-v4.2-max",
				Provider:         "deepseek",
				ContextWindow:    2000000,
				MaxOutputTokens:  262144,
				Reasoning:        true,
				ReasoningEfforts: []string{"low", "high"},
				ToolCall:         true,
			},
			{ID: "deepseek-flash", Provider: "deepseek"},
		}, nil
	}
	demo.mu.Unlock()

	app.Type("id:settings-api-key", "sk-deepseek-online-test")
	app.Submit("id:settings-api-key")
	app.Press("id:settings-fetch-models-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.fetchingModels && state.modelsFetchOK
	})
	if capturedSnap.LLMProvider != "deepseek" || capturedSnap.LLMAPIKey != "sk-deepseek-online-test" {
		t.Fatalf("unexpected settings snapshot sent to ListLLMModels: %+v", capturedSnap)
	}

	app.WaitFor("text:最新代际模型（在线获取）", 2*time.Second)
	app.WaitFor("id:llm-model-deepseek-v4.2-max", 2*time.Second)
	app.WaitFor("id:llm-model-deepseek-flash", 2*time.Second)

	// Because deepseek-v4-pro was a preset model not in the live response, it auto-upgraded to deepseek-v4.2-max;
	// verify live specs and reasoning effort chips render and persist cleanly.
	app.Press("id:llm-model-deepseek-flash")
	if got := state.draftModel.Get(); got != "deepseek-flash" {
		t.Fatalf("expected deepseek-flash, got %q", got)
	}
	app.Press("id:llm-model-deepseek-v4.2-max")
	if got := state.draftModel.Get(); got != "deepseek-v4.2-max" {
		t.Fatalf("expected deepseek-v4.2-max, got %q", got)
	}
	customMeta := app.WaitFor("id:settings-llm-model-meta", 2*time.Second)
	if gotMeta := strings.Join(collectViewTexts(customMeta), ""); gotMeta != "上下文 2M · 最大输出 256K · 支持思考 · 工具调用" {
		t.Fatalf("expected discovered model meta for deepseek-v4.2-max, got %q", gotMeta)
	}
	app.WaitFor("id:llm-effort-high", 2*time.Second)
	app.Press("id:llm-effort-high")

	app.Key("escape")
	app.WaitForGone("id:settings-dialog", 2*time.Second)

	saved, err := demo.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if saved.LLMProvider != "deepseek" ||
		saved.LLMProtocol != "openai" ||
		saved.LLMBaseURL != "https://api.deepseek.com/v1" ||
		saved.LLMModel != "deepseek-v4.2-max" ||
		saved.LLMReasoningEffort != "high" ||
		saved.LLMAPIKey != "sk-deepseek-online-test" {
		t.Fatalf("unexpected persisted LLM settings: %+v", saved)
	}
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

	app.WaitFor("text:CoreML+Metal · 待安装", 2*time.Second)
	dot := app.Find("id:sidebar-asr-dot")
	theme := MediaBriefTheme()
	if dot == nil || dot.Style.Background != theme.Dark.Accent {
		t.Fatalf("expected amber dot next to 待安装, got %v", dot)
	}

	app.Press("id:open-settings-btn")
	app.WaitFor("id:settings-dialog", 2*time.Second)
	app.Press("id:settings-nav-asr")
	statusView := app.WaitFor("id:asr-engine-status-macos-whisper-coreml", 2*time.Second)
	if got := strings.Join(collectViewTexts(statusView), ""); got != "待安装" {
		t.Fatalf("expected 待安装 badge for available-but-uninstalled engine, got %q", got)
	}
	for _, txt := range app.Texts() {
		if strings.Contains(txt, "Raw English detail") || strings.Contains(txt, "Zero-Python native whisper.cpp") {
			t.Fatalf("raw English engine detail leaked into Chinese UI: %q", txt)
		}
	}
}

func TestWindowsPlatformASREnginesRendered(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	demo.platformGOOS = "windows"
	_, app := startTestApp(t, demo)

	app.WaitFor("text:Vulkan GPU · 就绪", 2*time.Second)
	app.Press("id:open-settings-btn")
	app.WaitFor("id:settings-dialog", 2*time.Second)
	app.Press("id:settings-nav-asr")
	app.WaitFor("id:asr-engine-windows-whisper-vulkan", 2*time.Second)
	app.WaitFor("id:asr-engine-windows-whisper-cuda", 2*time.Second)
	app.WaitFor("id:asr-engine-windows-onnx-directml", 2*time.Second)
	assertNoStaleDotMediabriefInTree(t, app, "windows-settings/asr")
}

func TestAgentFlowCookiePickerAndResizableSplitReader(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 5 * time.Millisecond
	state, app := startTestApp(t, demo)

	var copied string
	state.setClip = func(text string) { copied = text }

	// Submit a Bilibili URL to trigger Agent Exploring + inline Cookie Action card.
	app.Type("id:empty-url-input", "https://www.bilibili.com/video/BV1xx411c7mD")
	app.Press("id:start-brief-btn")

	// Verify S02: workspace header, 4 pipeline stage pills, tool call card, inline cookie action card.
	app.WaitFor("id:workspace-header", 3*time.Second)
	app.WaitFor("id:session-header", 3*time.Second)
	app.WaitFor("id:stage-pill-probe", 3*time.Second)
	app.WaitFor("id:stage-pill-transcript", 3*time.Second)
	app.WaitFor("id:stage-pill-summary", 3*time.Second)
	app.WaitFor("id:stage-pill-archive", 3*time.Second)
	app.WaitFor("id:tool-card-probe_url", 3*time.Second)
	app.WaitFor("id:action-opt-chrome", 3*time.Second)

	sess := state.activeSession()
	if sess == nil {
		t.Fatal("expected active session")
	}
	if sess.Status != contracts.StatusWaitingUser {
		t.Fatalf("expected status waiting_user, got %q", sess.Status)
	}
	var probeToolID, cookieActionID string
	for _, m := range sess.Messages {
		for _, tool := range m.Tools {
			if tool.Name == "probe_url" {
				probeToolID = tool.ID
			}
		}
		if m.Action != nil && m.Action.Kind == contracts.ActionNeedCookie {
			cookieActionID = m.Action.ID
		}
	}
	if probeToolID == "" || cookieActionID == "" {
		t.Fatalf("expected probe_url tool (%q) and cookie action (%q)", probeToolID, cookieActionID)
	}

	// Expand probe_url tool call card.
	app.Press("id:tool-toggle-" + probeToolID)
	app.WaitFor("id:tool-detail-"+probeToolID, 2*time.Second)

	// Browse cookies.txt via inline HITL file picker button and verify action-input populated.
	state.pickFiles = func(_ core.PickFilesOptions, done func([]core.File, error)) {
		done([]core.File{{Name: "bili-cookies.txt", Path: "/tmp/bili-cookies.txt"}}, nil)
	}
	app.Press("id:action-cookie-browse-" + cookieActionID)
	app.WaitUntil(2*time.Second, func() bool {
		v := app.Find("id:action-input-" + cookieActionID)
		return v != nil && v.Text == "/tmp/bili-cookies.txt"
	})

	// Resolve cookie flow using cookies.txt option.
	app.Press("id:action-opt-cookie_file")

	// Wait for S03: Resizable Split Reader Pane with streaming/completed Summary.
	app.WaitFor("id:reader-pane", 5*time.Second)
	app.WaitFor("id:reader-panel-summary", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool {
		s := state.activeSession()
		return s != nil && s.Status == contracts.StatusReady && s.Summary != nil && strings.Contains(s.Summary.SummaryMarkdown, "核心结论")
	})
	app.WaitFor("text:核心结论", 2*time.Second)

	// Completed session must auto-collapse the 4-step progress strip and use the single-tier unified toolbar.
	app.WaitForGone("id:session-header", 2*time.Second)
	if app.Exists("id:reader-topbar") {
		t.Fatal("redundant second-row reader-topbar must not exist")
	}

	// Verify Copy, Export MD, and Open Folder actions.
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
		t.Fatalf("expected OpenFolder to be called once, got %d", openedCount)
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
	app.WaitFor("text:[00:12]", 2*time.Second)

	// Switch to Artifacts tab and verify all 5 Brief-compatible artifact rows and hidden copy action.
	app.Press("id:reader-tab-artifacts")
	app.WaitFor("id:reader-panel-artifacts", 2*time.Second)
	app.WaitForGone("id:reader-copy-btn", 2*time.Second)
	for _, name := range []string{"source.txt", "segments.json", "summary.md", "transcript.md", "meta.json"} {
		app.WaitFor("id:artifact-pill-"+name, 2*time.Second)
	}

	// Switch back to Summary tab.
	app.Press("id:reader-tab-summary")
	app.WaitFor("id:reader-panel-summary", 2*time.Second)
	app.WaitFor("id:reader-copy-btn", 2*time.Second)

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
	if state.chatSplitWidth <= beforeW+40 {
		t.Fatalf("expected chatSplitWidth to increase past %v, got %v", beforeW+40, state.chatSplitWidth)
	}
}

func TestErrorRecoveryUpdateYTDLPAndRetry(t *testing.T) {
	demo := NewDemoBackend()
	demo.stepDelay = 0
	demo.simulateError = "yt-dlp extractor outdated (HTTP 403)"
	state, app := startTestApp(t, demo)

	app.Type("id:empty-url-input", "https://www.xiaoyuzhoufm.com/episode/retry-case")
	app.Press("id:start-brief-btn")

	app.WaitFor("id:error-recovery-card", 3*time.Second)
	app.WaitFor("id:recover-update-retry-btn", 3*time.Second)

	demo.mu.Lock()
	demo.simulateError = ""
	demo.mu.Unlock()

	app.Press("id:recover-update-retry-btn")
	app.WaitUntil(3*time.Second, func() bool {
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

	// Default is AnySearch (anonymous zero-config works out of the box).
	if state.draftSettings.SearchProvider != "anysearch" {
		t.Fatalf("expected default SearchProvider anysearch, got %q", state.draftSettings.SearchProvider)
	}
	if got := state.draftSearchBaseURL.Get(); got != "https://api.anysearch.com" {
		t.Fatalf("expected default AnySearch Base URL, got %q", got)
	}
	keyInput := app.Find("id:settings-search-api-key")
	if keyInput == nil || keyInput.Input.Placeholder != "可选（免密钥可用）" {
		t.Fatalf("expected optional key placeholder for AnySearch, got %+v", keyInput)
	}

	app.Press("id:settings-test-search-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.testingSearch && state.searchTestOK && strings.Contains(state.searchTestStatus, "AnySearch 连接正常 · 免密钥模式")
	})
	app.WaitFor("id:settings-test-search-status", 2*time.Second)

	// Switch to Tavily -> Base URL auto-syncs, placeholder becomes 必填, and Test Search requires API key.
	app.Press("id:search-provider-tavily")
	if state.draftSettings.SearchProvider != "tavily" {
		t.Fatalf("expected SearchProvider tavily, got %q", state.draftSettings.SearchProvider)
	}
	if got := state.draftSearchBaseURL.Get(); got != "https://api.tavily.com" {
		t.Fatalf("expected Tavily Base URL auto-sync, got %q", got)
	}
	keyInput = app.Find("id:settings-search-api-key")
	if keyInput == nil || keyInput.Input.Placeholder != "必填" {
		t.Fatalf("expected required key placeholder for Tavily, got %+v", keyInput)
	}

	app.Press("id:settings-test-search-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.testingSearch && !state.searchTestOK && strings.Contains(state.searchTestStatus, "Tavily API Key")
	})

	// Switch to Bocha -> Base URL auto-syncs, fails without key, then succeeds after typing key and persists to settings.
	app.Press("id:search-provider-bocha")
	if state.draftSettings.SearchProvider != "bocha" {
		t.Fatalf("expected SearchProvider bocha, got %q", state.draftSettings.SearchProvider)
	}
	if got := state.draftSearchBaseURL.Get(); got != "https://api.bocha.cn" {
		t.Fatalf("expected Bocha Base URL auto-sync, got %q", got)
	}

	app.Press("id:settings-test-search-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.testingSearch && !state.searchTestOK && strings.Contains(state.searchTestStatus, "Bocha API Key")
	})

	app.Type("id:settings-search-api-key", "bocha-live-key-2026")
	app.Press("id:settings-test-search-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return !state.testingSearch && state.searchTestOK && strings.Contains(state.searchTestStatus, "Bocha 连接正常")
	})

	saved, err := demo.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if saved.SearchProvider != "bocha" || saved.SearchBaseURL != "https://api.bocha.cn" || saved.SearchAPIKey != "bocha-live-key-2026" {
		t.Fatalf("expected Bocha search settings persisted immediately, got %+v", saved)
	}

	// Switching search provider to Tavily must NOT leak Bocha's API key, and switching back restores Bocha's key.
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
	// Pre-configure only Gemini with an API key (the exact user scenario).
	cfg := contracts.DefaultSettings()
	cfg.LLMProvider = "gemini"
	cfg.LLMProtocol = "gemini"
	cfg.LLMBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	cfg.LLMModel = "gemini-4-hydrogen"
	cfg.LLMReasoningEffort = "low"
	cfg.LLMAPIKey = "gemini-only-key-123"
	_ = demo.SaveSettings(cfg)

	state, app := startTestApp(t, demo)
	app.Press("id:open-settings-btn")
	app.WaitFor("id:settings-dialog", 2*time.Second)

	if got := state.draftAPIKey.Get(); got != "gemini-only-key-123" {
		t.Fatalf("expected Gemini key loaded on initial Gemini view, got %q", got)
	}

	// Every other built-in provider and Custom must show an empty API key input.
	for _, pid := range []string{"deepseek", "openai", "anthropic", "qwen", "custom"} {
		app.Press("id:provider-preset-" + pid)
		if got := state.draftAPIKey.Get(); got != "" {
			t.Fatalf("provider %s must NOT inherit Gemini's API key, got %q", pid, got)
		}
		saved, _ := demo.LoadSettings()
		if saved.LLMAPIKey != "" {
			t.Fatalf("persisted active LLMAPIKey on unconfigured provider %s must be empty, got %q", pid, saved.LLMAPIKey)
		}
	}

	// Configure DeepSeek with its own key, then switch back to Gemini -> each keeps its own key and model.
	app.Press("id:provider-preset-deepseek")
	app.Type("id:settings-api-key", "sk-deepseek-own-key")
	app.Submit("id:settings-api-key")

	app.Press("id:provider-preset-openai")
	if got := state.draftAPIKey.Get(); got != "" {
		t.Fatalf("OpenAI must still have empty API key, got %q", got)
	}

	app.Press("id:provider-preset-gemini")
	if got := state.draftAPIKey.Get(); got != "gemini-only-key-123" {
		t.Fatalf("expected Gemini key restored, got %q", got)
	}
	if got := state.draftModel.Get(); got != "gemini-4-hydrogen" || state.draftSettings.LLMReasoningEffort != "low" {
		t.Fatalf("expected Gemini model & effort restored, got model=%q effort=%q", got, state.draftSettings.LLMReasoningEffort)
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

	// Start Session 1 (runs in background for ~200ms).
	app.Type("id:empty-url-input", "https://www.xiaoyuzhoufm.com/episode/bg-run-1")
	app.Press("id:start-brief-btn")
	app.WaitUntil(2*time.Second, func() bool {
		return len(state.sessions) == 1 && state.isSessionRunning(state.sessions[0].ID)
	})
	firstID := state.sessions[0].ID

	// Immediately create Session 2 while Session 1 is still in-flight.
	app.Press("id:new-session-btn")
	app.WaitFor("id:empty-view", 2*time.Second)
	app.Type("id:empty-url-input", "https://www.xiaoyuzhoufm.com/episode/bg-run-2")
	app.Press("id:start-brief-btn")

	// Both sessions must finish cleanly to StatusReady without cancelling each other.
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
			Model:           "gemini-4-hydrogen",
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
			SummaryMarkdown: "## 核心结论\n半截流式内容...",
		},
		CreatedAt: now.Add(-8 * time.Minute),
		UpdatedAt: now,
	})

	state, app := startTestApp(t, demo)

	sCompleted := state.findSession("stale-with-completed-summary")
	if sCompleted == nil || sCompleted.Status != contracts.StatusReady {
		t.Fatalf("expected completed-summary session reconciled to StatusReady, got %+v", sCompleted)
	}
	sPartial := state.findSession("stale-partial-stream")
	if sPartial == nil || sPartial.Status != contracts.StatusIdle {
		t.Fatalf("expected partial-stream session reconciled to StatusIdle, got %+v", sPartial)
	}

	// Selecting either reconciled session must NEVER display a fake streaming spinner banner.
	app.Press("id:session-item-stale-with-completed-summary")
	app.WaitFor("id:reader-panel-summary", 2*time.Second)
	if app.Exists("id:summary-streaming-banner") {
		t.Fatal("reconciled ready session must not show summary-streaming-banner")
	}

	app.Press("id:session-item-stale-partial-stream")
	app.WaitFor("id:reader-panel-summary", 2*time.Second)
	if app.Exists("id:summary-streaming-banner") {
		t.Fatal("reconciled stopped session must not show summary-streaming-banner")
	}
}
