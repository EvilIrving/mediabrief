package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/EvilIrving/mediabrief/internal/contracts"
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
	if app.Exists("id:protocol-openai") || app.Exists("id:protocol-anthropic") {
		t.Fatal("API protocol tabs must be hidden for OpenAI preset")
	}

	app.Press("id:provider-preset-deepseek")
	if app.Exists("id:protocol-openai") || app.Exists("id:protocol-anthropic") {
		t.Fatal("API protocol tabs must stay hidden for DeepSeek preset")
	}
	if got := state.draftBaseURL.Get(); got != "https://api.deepseek.com/v1" {
		t.Fatalf("expected DeepSeek Base URL, got %q", got)
	}
	if got := state.draftModel.Get(); got != "deepseek-chat" {
		t.Fatalf("expected DeepSeek model deepseek-chat, got %q", got)
	}

	app.Press("id:provider-preset-anthropic")
	if app.Exists("id:protocol-openai") || app.Exists("id:protocol-anthropic") {
		t.Fatal("API protocol tabs must stay hidden for Anthropic preset")
	}
	if got := state.draftBaseURL.Get(); got != "https://api.anthropic.com" {
		t.Fatalf("expected Anthropic Base URL, got %q", got)
	}
	if got := state.draftModel.Get(); got != "claude-sonnet-4-5" {
		t.Fatalf("expected Anthropic model claude-sonnet-4-5, got %q", got)
	}

	app.Press("id:provider-preset-openai")
	if app.Exists("id:protocol-openai") || app.Exists("id:protocol-anthropic") {
		t.Fatal("API protocol tabs must stay hidden for OpenAI preset")
	}
	if got := state.draftBaseURL.Get(); got != "https://api.openai.com/v1" {
		t.Fatalf("expected OpenAI Base URL, got %q", got)
	}
	if got := state.draftModel.Get(); got != "gpt-5-mini" {
		t.Fatalf("expected OpenAI model gpt-5-mini, got %q", got)
	}

	// Selecting Custom reveals protocol-openai & protocol-anthropic.
	app.Press("id:provider-preset-custom")
	app.WaitFor("id:protocol-openai", 2*time.Second)
	app.WaitFor("id:protocol-anthropic", 2*time.Second)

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

	// Switch to Artifacts tab and verify all 5 Brief-compatible artifact rows.
	app.Press("id:reader-tab-artifacts")
	app.WaitFor("id:reader-panel-artifacts", 2*time.Second)
	for _, name := range []string{"source.txt", "segments.json", "summary.md", "transcript.md", "meta.json"} {
		app.WaitFor("id:artifact-pill-"+name, 2*time.Second)
	}

	// Switch back to Summary tab.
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
