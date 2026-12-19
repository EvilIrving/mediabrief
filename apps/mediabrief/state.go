package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
	"github.com/EvilIrving/mediabrief/internal/search"
)

type AppState struct {
	backend Backend

	settings contracts.Settings
	sessions []contracts.Session

	activeSessionID  string
	showingSettings  bool
	sidebarCollapsed bool
	readerOpen       bool
	readerTab        string
	composerFile     string
	chatSplitWidth   core.Points

	renamingSessionID string
	confirmDeleteID   string

	expandedTools   map[string]bool
	actionInputText map[string]*core.Signal[string]

	asrEngines    []contracts.ASREngineInfo
	toolsStatus   []ToolStatusInfo
	updatingYTDLP bool

	draftSettings       contracts.Settings
	draftCustomProvider bool
	draftCustomProxy    bool
	settingsSaved       bool
	settingsSaveErr     string
	testingLLM          bool
	llmTestStatus       string
	llmTestOK           bool
	fetchingModels      bool
	modelsFetchStatus   string
	modelsFetchOK       bool
	discoveredModels    map[string][]contracts.LLMModelInfo
	downloadingModel    bool
	modelDownloadStatus string
	modelDownloadOK     bool
	testingSearch       bool
	searchTestStatus    string
	searchTestOK        bool

	activeRuns map[string]sessionRun
	runSeq     uint64

	cx                  *core.Scope
	toasts              *ui.Toaster
	rev                 *core.Signal[int]
	sidebarOpen         *core.Signal[bool]
	sidebarWidth        *core.Signal[core.Points]
	sidebarSearchRef    *core.Ref
	transcriptSearchRef *core.Ref
	dropActive          *core.Signal[bool]
	settingsCategory    *core.Signal[string]
	settingsQuery       *core.Signal[string]
	renameInput         *core.Signal[string]
	sidebarQuery        *core.Signal[string]
	emptyInput          *core.Signal[string]
	chatInput           *core.Signal[string]
	transcriptQuery     *core.Signal[string]
	draftBaseURL        *core.Signal[string]
	draftAPIKey         *core.Signal[string]
	draftModel          *core.Signal[string]
	draftCookieFile     *core.Signal[string]
	draftProxyURL       *core.Signal[string]
	draftCloudASRURL    *core.Signal[string]
	draftCloudASRKey    *core.Signal[string]
	draftSearchBaseURL  *core.Signal[string]
	draftSearchAPIKey   *core.Signal[string]

	dispatch  func(func())
	pickFiles func(core.PickFilesOptions, func([]core.File, error))
	saveFile  func(core.SaveOptions, func(bool, string, error))
	setClip   func(string)

	idSeq int
}

type sessionRun struct {
	id     uint64
	cancel context.CancelFunc
}

func reconcileInterruptedSession(sess *contracts.Session, stoppedNote string) bool {
	if sess == nil || !isSessionBusy(sess.Status) {
		return false
	}
	if sess.Summary != nil && !sess.Summary.GeneratedAt.IsZero() && strings.TrimSpace(sess.Summary.SummaryMarkdown) != "" {
		sess.Status = contracts.StatusReady
		sess.StageNote = stoppedNote
		return true
	}
	sess.Status = contracts.StatusIdle
	sess.StageNote = stoppedNote
	return true
}

func NewAppState(b Backend) *AppState {
	if b == nil {
		b = NewDemoBackend()
	}
	settings, err := b.LoadSettings()
	if err != nil {
		settings = contracts.DefaultSettings()
	}
	if settings.Theme == "" {
		settings.Theme = "dark"
	}
	if settings.UILanguage == "" {
		settings.UILanguage = "zh"
	}
	if settings.OutputLanguage == "" {
		settings.OutputLanguage = "zh"
	}
	if settings.SummaryMode == "" {
		settings.SummaryMode = "standard"
	}
	if settings.AgentBackend == "" {
		settings.AgentBackend = "builtin"
	}
	llm.NormalizeSettings(&settings)
	search.NormalizeSettings(&settings)
	settings.SyncActiveProfiles()
	if settings.ASREngine == "" {
		settings.ASREngine = "auto"
	}
	if settings.ASRModel == "" {
		settings.ASRModel = "sensevoice-small-q8_0"
	}
	if settings.ModelMirror == "" {
		settings.ModelMirror = "modelscope"
	}

	sessions, _ := b.ListSessions()
	stoppedNote := "已中断"
	if settings.UILanguage == "en" {
		stoppedNote = "Interrupted"
	}
	for i := range sessions {
		if reconcileInterruptedSession(&sessions[i], stoppedNote) {
			_ = b.SaveSession(sessions[i])
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	engines := b.ListASREngines(ctx)
	tools := b.ListToolsStatus(ctx)

	return &AppState{
		backend:             b,
		settings:            settings.Clone(),
		draftSettings:       settings.Clone(),
		draftCustomProvider: settings.LLMProvider == "custom",
		draftCustomProxy:    strings.TrimSpace(settings.ProxyURL) != "",
		discoveredModels:    map[string][]contracts.LLMModelInfo{},
		activeRuns:          map[string]sessionRun{},
		sessions:            sessions,
		readerTab:           "summary",
		chatSplitWidth:      400,
		expandedTools:       map[string]bool{},
		actionInputText:     map[string]*core.Signal[string]{},
		asrEngines:          engines,
		toolsStatus:         tools,
	}
}

func (a *AppState) attach(cx *core.Scope) {
	a.cx = cx
	if a.rev == nil {
		a.rev = core.NewSignal(cx, 0)
		a.toasts = ui.NewToaster(cx)
		a.sidebarOpen = core.NewSignal(cx, !a.sidebarCollapsed)
		a.sidebarWidth = core.NewSignal(cx, defaultSidebarWidth)
		a.sidebarSearchRef = &core.Ref{}
		a.transcriptSearchRef = &core.Ref{}
		a.dropActive = core.NewSignal(cx, false)
		a.settingsCategory = core.NewSignal(cx, "model")
		a.settingsQuery = core.NewSignal(cx, "")
		a.renameInput = core.NewSignal(cx, "")
		a.sidebarQuery = core.NewSignal(cx, "")
		a.emptyInput = core.NewSignal(cx, "")
		a.chatInput = core.NewSignal(cx, "")
		a.transcriptQuery = core.NewSignal(cx, "")
		a.draftBaseURL = core.NewSignal(cx, a.settings.LLMBaseURL)
		a.draftAPIKey = core.NewSignal(cx, a.settings.LLMAPIKey)
		a.draftModel = core.NewSignal(cx, a.settings.LLMModel)
		a.draftCookieFile = core.NewSignal(cx, a.settings.CookieFile)
		a.draftProxyURL = core.NewSignal(cx, a.settings.ProxyURL)
		a.draftCloudASRURL = core.NewSignal(cx, a.settings.CloudASRURL)
		a.draftCloudASRKey = core.NewSignal(cx, a.settings.CloudASRKey)
		a.draftSearchBaseURL = core.NewSignal(cx, a.settings.SearchBaseURL)
		a.draftSearchAPIKey = core.NewSignal(cx, a.settings.SearchAPIKey)
		a.bindShortcuts(cx)
		desktop.OnOpenFiles(cx, a.handleOpenFiles)
	}
}

func (a *AppState) track() {
	if a.rev != nil {
		a.rev.Get()
	}
}

func (a *AppState) invalidate() {
	if a.rev != nil {
		a.rev.Update(func(n int) int { return n + 1 })
	}
}

func (a *AppState) bump() {
	a.invalidate()
}

func (a *AppState) poster() func(func()) {
	if a.dispatch != nil {
		return a.dispatch
	}
	if a.cx != nil {
		return a.cx.Post
	}
	return func(fn func()) { fn() }
}

func (a *AppState) tr(zh, en string) string {
	if a.settings.UILanguage == "en" {
		return en
	}
	return zh
}

func (a *AppState) showToast(kind ui.ToastType, title, desc string) {
	if a.toasts != nil {
		a.toasts.Show(ui.ToastContent{
			Type:        kind,
			Title:       title,
			Description: desc,
		})
	}
}

func (a *AppState) nextID(prefix string) string {
	a.idSeq++
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixMilli(), a.idSeq)
}

func (a *AppState) activeSession() *contracts.Session {
	if a.activeSessionID == "" {
		return nil
	}
	for i := range a.sessions {
		if a.sessions[i].ID == a.activeSessionID {
			return &a.sessions[i]
		}
	}
	return nil
}

func (a *AppState) findSession(id string) *contracts.Session {
	for i := range a.sessions {
		if a.sessions[i].ID == id {
			return &a.sessions[i]
		}
	}
	return nil
}

func (a *AppState) actionInputSignal(actionID string) *core.Signal[string] {
	if sig, ok := a.actionInputText[actionID]; ok && sig != nil {
		return sig
	}
	initial := a.settings.CookieFile
	var sig *core.Signal[string]
	if a.cx != nil {
		sig = core.NewSignal(a.cx, initial)
	}
	a.actionInputText[actionID] = sig
	return sig
}

func (a *AppState) findASREngine(enginePref string) *contracts.ASREngineInfo {
	if len(a.asrEngines) == 0 {
		return nil
	}
	if enginePref != "" && enginePref != "auto" {
		for i := range a.asrEngines {
			if a.asrEngines[i].ID == enginePref {
				return &a.asrEngines[i]
			}
		}
	}
	for i := range a.asrEngines {
		if a.asrEngines[i].Recommended {
			return &a.asrEngines[i]
		}
	}
	for i := range a.asrEngines {
		if a.asrEngines[i].Available && a.asrEngines[i].Installed {
			return &a.asrEngines[i]
		}
	}
	for i := range a.asrEngines {
		if a.asrEngines[i].Available {
			return &a.asrEngines[i]
		}
	}
	return &a.asrEngines[0]
}

func (a *AppState) activeASREngine() *contracts.ASREngineInfo {
	return a.findASREngine(a.settings.ASREngine)
}

func (a *AppState) selectedDraftASREngine() *contracts.ASREngineInfo {
	return a.findASREngine(a.draftSettings.ASREngine)
}

func (a *AppState) effectiveASREngineID() string {
	if sel := a.selectedDraftASREngine(); sel != nil {
		return sel.ID
	}
	return ""
}

func (a *AppState) activeASREngineInfo() (contracts.ASREngineInfo, bool) {
	if sel := a.selectedDraftASREngine(); sel != nil {
		return *sel, true
	}
	return contracts.ASREngineInfo{}, false
}

func (a *AppState) activeASRStatus() (string, bool) {
	chosen := a.activeASREngine()
	if chosen == nil {
		return a.tr("ASR 检测中", "ASR Detecting"), false
	}
	ready := chosen.Available && chosen.Installed
	var status string
	switch {
	case ready:
		status = a.tr("就绪", "Ready")
	case chosen.Available && !chosen.Installed:
		status = a.tr("待安装", "Install")
	case !chosen.Available && chosen.ID == "cloud-openai":
		status = a.tr("待配置", "Setup")
	default:
		status = a.tr("未安装", "Not installed")
	}
	return fmt.Sprintf("%s · %s", chosen.Accelerator, status), ready
}

func (a *AppState) activeASRBadge() string {
	label, _ := a.activeASRStatus()
	return label
}

func (a *AppState) startNewSession() {
	a.showingSettings = false
	a.activeSessionID = ""
	a.readerOpen = false
	a.readerTab = "summary"
	a.composerFile = ""
	if a.emptyInput != nil {
		a.emptyInput.Set("")
	}
	if a.transcriptQuery != nil {
		a.transcriptQuery.Set("")
	}
	a.invalidate()
}

func (a *AppState) selectSession(id string) {
	a.showingSettings = false
	a.activeSessionID = id
	if s := a.activeSession(); s != nil {
		a.readerOpen = s.Bundle != nil || s.Summary != nil
	} else {
		a.readerOpen = false
	}
	if a.transcriptQuery != nil {
		a.transcriptQuery.Set("")
	}
	a.invalidate()
}

func (a *AppState) deleteSession(id string) {
	a.cancelSessionRun(id)
	if a.activeSessionID == id {
		a.activeSessionID = ""
		a.readerOpen = false
	}
	if a.renamingSessionID == id {
		a.renamingSessionID = ""
	}
	if a.confirmDeleteID == id {
		a.confirmDeleteID = ""
	}
	a.sessions = slices.DeleteFunc(a.sessions, func(s contracts.Session) bool {
		return s.ID == id
	})
	_ = a.backend.DeleteSession(id)
	a.bump()
}

func (a *AppState) beginRenameSession(id string) {
	sess := a.findSession(id)
	if sess == nil {
		return
	}
	a.renamingSessionID = id
	if a.renameInput != nil {
		a.renameInput.Set(sess.Title)
	}
	a.bump()
}

func (a *AppState) commitRenameSession() {
	id := a.renamingSessionID
	if id == "" {
		return
	}
	a.renamingSessionID = ""
	if sess := a.findSession(id); sess != nil && a.renameInput != nil {
		next := strings.TrimSpace(a.renameInput.Get())
		if next != "" && next != sess.Title {
			sess.Title = next
			sess.UpdatedAt = time.Now()
			_ = a.backend.SaveSession(*sess)
		}
	}
	a.bump()
}

func (a *AppState) cancelRenameSession() {
	if a.renamingSessionID == "" {
		return
	}
	a.renamingSessionID = ""
	a.bump()
}

func (a *AppState) requestDeleteSession(id string) {
	if a.findSession(id) == nil {
		return
	}
	a.confirmDeleteID = id
	a.bump()
}

func (a *AppState) confirmDeleteSession() {
	id := a.confirmDeleteID
	a.confirmDeleteID = ""
	if id != "" {
		a.deleteSession(id)
		return
	}
	a.bump()
}

func (a *AppState) cancelDeleteSession() {
	if a.confirmDeleteID == "" {
		return
	}
	a.confirmDeleteID = ""
	a.bump()
}

func (a *AppState) setSidebarOpen(open bool) {
	a.sidebarCollapsed = !open
	if a.sidebarOpen != nil {
		a.sidebarOpen.Set(open)
	}
	a.bump()
}

func (a *AppState) toggleSidebar() {
	a.setSidebarOpen(a.sidebarCollapsed)
}

func (a *AppState) toggleTheme() {
	switch a.settings.Theme {
	case "light":
		a.setTheme("dark")
	case "dark":
		a.setTheme("light")
	default:
		if a.cx != nil && a.cx.Dark() {
			a.setTheme("light")
		} else {
			a.setTheme("dark")
		}
	}
}

func (a *AppState) setTheme(theme string) {
	if theme != "dark" && theme != "light" && theme != "system" {
		return
	}
	a.settings.Theme = theme
	a.draftSettings.Theme = theme
	a.persistSettings(false)
}

func (a *AppState) setUILanguage(lang string) {
	if lang != "zh" && lang != "en" {
		return
	}
	a.settings.UILanguage = lang
	a.draftSettings.UILanguage = lang
	a.persistSettings(false)
}

func (a *AppState) openSettings() {
	a.openSettingsAt("model")
}

func (a *AppState) openSettingsAt(category string) {
	if category == "" {
		category = "model"
	}
	if a.settingsCategory != nil {
		a.settingsCategory.Set(category)
	}
	if a.settingsQuery != nil {
		a.settingsQuery.Set("")
	}
	a.draftSettings = a.settings.Clone()
	a.draftSettings.AgentBackend = "builtin"
	a.draftSettings.SyncActiveProfiles()
	a.draftCustomProvider = a.settings.LLMProvider == "custom"
	a.draftCustomProxy = strings.TrimSpace(a.settings.ProxyURL) != ""
	a.settingsSaved = false
	a.settingsSaveErr = ""
	a.llmTestStatus = ""
	a.llmTestOK = false
	a.fetchingModels = false
	a.modelsFetchStatus = ""
	a.modelsFetchOK = false
	a.modelDownloadStatus = ""
	a.modelDownloadOK = false
	a.testingSearch = false
	a.searchTestStatus = ""
	a.searchTestOK = false
	if a.draftBaseURL != nil {
		a.draftBaseURL.Set(a.settings.LLMBaseURL)
		a.draftAPIKey.Set(a.settings.LLMAPIKey)
		a.draftModel.Set(a.settings.LLMModel)
		a.draftCookieFile.Set(a.settings.CookieFile)
		a.draftProxyURL.Set(a.settings.ProxyURL)
		a.draftCloudASRURL.Set(a.settings.CloudASRURL)
		a.draftCloudASRKey.Set(a.settings.CloudASRKey)
	}
	if a.draftSearchBaseURL != nil {
		a.draftSearchBaseURL.Set(a.settings.SearchBaseURL)
		a.draftSearchAPIKey.Set(a.settings.SearchAPIKey)
	}
	a.syncDraftASRModelForSelectedEngine()
	a.showingSettings = true
	a.refreshPlatformInfo()
	a.bump()
}

func (a *AppState) closeSettings() {
	a.commitSettingsTextFields(true)
	a.showingSettings = false
	a.bump()
}

func (a *AppState) persistSettings(refreshPlatform bool) {
	a.draftSettings.AgentBackend = "builtin"
	if a.draftBaseURL != nil {
		a.draftSettings.LLMBaseURL = strings.TrimSpace(a.draftBaseURL.Get())
		a.draftSettings.LLMAPIKey = strings.TrimSpace(a.draftAPIKey.Get())
		a.draftSettings.LLMModel = strings.TrimSpace(a.draftModel.Get())
		a.draftSettings.CookieFile = strings.TrimSpace(a.draftCookieFile.Get())
		if a.draftCustomProxy {
			a.draftSettings.ProxyURL = strings.TrimSpace(a.draftProxyURL.Get())
		} else {
			a.draftSettings.ProxyURL = ""
			a.draftProxyURL.Set("")
		}
		a.draftSettings.CloudASRURL = strings.TrimSpace(a.draftCloudASRURL.Get())
		a.draftSettings.CloudASRKey = strings.TrimSpace(a.draftCloudASRKey.Get())
	} else if !a.draftCustomProxy {
		a.draftSettings.ProxyURL = ""
	}
	if a.draftSearchBaseURL != nil {
		a.draftSettings.SearchBaseURL = strings.TrimSpace(a.draftSearchBaseURL.Get())
		a.draftSettings.SearchAPIKey = strings.TrimSpace(a.draftSearchAPIKey.Get())
	}
	a.draftSettings.SearchProvider = normalizeSearchProviderID(a.draftSettings.SearchProvider, a.draftSettings.SearchBaseURL)
	a.draftSettings.LLMProvider = a.activeProviderPreset()
	a.sanitizeDraftReasoningEffort()
	a.draftSettings.SyncActiveProfiles()
	if sel := a.selectedDraftASREngine(); sel != nil && sel.ID == "cloud-openai" && a.draftSettings.ASRModel != "" {
		a.draftSettings.CloudASRModel = a.draftSettings.ASRModel
	}
	if err := a.backend.SaveSettings(a.draftSettings); err != nil {
		a.settingsSaveErr = err.Error()
		a.settingsSaved = false
		a.showToast(ui.ToastError, a.tr("保存设置失败", "Failed to save settings"), err.Error())
		a.bump()
		return
	}
	a.settings = a.draftSettings.Clone()
	if a.cx != nil {
		a.cx.SetAppearance(themeAppearance(a.settings.Theme))
	}
	a.settingsSaved = true
	a.settingsSaveErr = ""
	if refreshPlatform {
		a.refreshPlatformInfo()
	}
	a.bump()
}

func (a *AppState) commitSettingsTextFields(silent bool) {
	if a.draftBaseURL == nil {
		if !silent {
			a.persistSettings(false)
		}
		return
	}
	baseURL := strings.TrimSpace(a.draftBaseURL.Get())
	apiKey := strings.TrimSpace(a.draftAPIKey.Get())
	model := strings.TrimSpace(a.draftModel.Get())
	cookieFile := strings.TrimSpace(a.draftCookieFile.Get())
	proxyURL := ""
	if a.draftCustomProxy {
		proxyURL = strings.TrimSpace(a.draftProxyURL.Get())
	}
	cloudURL := strings.TrimSpace(a.draftCloudASRURL.Get())
	cloudKey := strings.TrimSpace(a.draftCloudASRKey.Get())
	searchBaseURL := a.draftSettings.SearchBaseURL
	searchAPIKey := a.draftSettings.SearchAPIKey
	if a.draftSearchBaseURL != nil {
		searchBaseURL = strings.TrimSpace(a.draftSearchBaseURL.Get())
		searchAPIKey = strings.TrimSpace(a.draftSearchAPIKey.Get())
	}
	normSearchProvider := normalizeSearchProviderID(a.draftSettings.SearchProvider, searchBaseURL)

	cloudChanged := cloudURL != a.draftSettings.CloudASRURL || cloudKey != a.draftSettings.CloudASRKey
	changed := cloudChanged ||
		baseURL != a.draftSettings.LLMBaseURL ||
		apiKey != a.draftSettings.LLMAPIKey ||
		model != a.draftSettings.LLMModel ||
		cookieFile != a.draftSettings.CookieFile ||
		proxyURL != a.draftSettings.ProxyURL ||
		searchBaseURL != a.draftSettings.SearchBaseURL ||
		searchAPIKey != a.draftSettings.SearchAPIKey ||
		normSearchProvider != a.draftSettings.SearchProvider

	if changed || !silent {
		a.persistSettings(cloudChanged)
	}
}

func (a *AppState) saveSettingsDraft() {
	a.draftSettings.LLMProvider = a.activeProviderPreset()
	a.persistSettings(true)
}

func normalizePresetURL(raw string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
}

func (a *AppState) currentDraftBaseURL() string {
	if a.draftBaseURL != nil {
		return strings.TrimSpace(a.draftBaseURL.Get())
	}
	return strings.TrimSpace(a.draftSettings.LLMBaseURL)
}

func (a *AppState) currentDraftModel() string {
	if a.draftModel != nil {
		return strings.TrimSpace(a.draftModel.Get())
	}
	return strings.TrimSpace(a.draftSettings.LLMModel)
}

func (a *AppState) setDraftBaseURL(v string) {
	a.draftSettings.LLMBaseURL = v
	if a.draftBaseURL != nil {
		a.draftBaseURL.Set(v)
	}
}

func (a *AppState) setDraftModel(v string) {
	a.draftSettings.LLMModel = v
	if a.draftModel != nil {
		a.draftModel.Set(v)
	}
}

func (a *AppState) setDraftAPIKey(v string) {
	a.draftSettings.LLMAPIKey = v
	if a.draftAPIKey != nil {
		a.draftAPIKey.Set(v)
	}
}

func (a *AppState) setDraftSearchAPIKey(v string) {
	a.draftSettings.SearchAPIKey = v
	if a.draftSearchAPIKey != nil {
		a.draftSearchAPIKey.Set(v)
	}
}

func (a *AppState) snapshotCurrentLLMProfile() {
	if a.draftBaseURL != nil {
		a.draftSettings.LLMBaseURL = strings.TrimSpace(a.draftBaseURL.Get())
		a.draftSettings.LLMAPIKey = strings.TrimSpace(a.draftAPIKey.Get())
		a.draftSettings.LLMModel = strings.TrimSpace(a.draftModel.Get())
	}
	a.draftSettings.LLMProvider = a.activeProviderPreset()
	a.draftSettings.SyncActiveProfiles()
}

func (a *AppState) snapshotCurrentSearchProfile() {
	if a.draftSearchBaseURL != nil {
		a.draftSettings.SearchBaseURL = strings.TrimSpace(a.draftSearchBaseURL.Get())
		a.draftSettings.SearchAPIKey = strings.TrimSpace(a.draftSearchAPIKey.Get())
	}
	a.draftSettings.SearchProvider = normalizeSearchProviderID(a.draftSettings.SearchProvider, a.draftSettings.SearchBaseURL)
	a.draftSettings.SyncActiveProfiles()
}

func (a *AppState) draftModelsCacheKey() string {
	return a.activeProviderPreset() + "|" + strings.ToLower(strings.TrimSpace(a.draftSettings.LLMProtocol)) + "|" + normalizePresetURL(a.currentDraftBaseURL())
}

const maxDisplayedModelChips = 12

func capDisplayedModels(full []string, curModel string, limit int) []string {
	if limit <= 0 || len(full) <= limit {
		return slices.Clone(full)
	}
	out := slices.Clone(full[:limit])
	if curModel == "" {
		return out
	}
	for _, id := range out {
		if strings.EqualFold(id, curModel) {
			return out
		}
	}
	for _, id := range full[limit:] {
		if strings.EqualFold(id, curModel) {
			out[limit-1] = id
			break
		}
	}
	return out
}

func (a *AppState) availableDraftModels() (models []string, fromOnline bool) {
	curModel := a.currentDraftModel()
	if list := a.discoveredModels[a.draftModelsCacheKey()]; len(list) > 0 {
		out := make([]string, 0, len(list))
		for _, m := range list {
			out = append(out, m.ID)
		}
		return capDisplayedModels(out, curModel, maxDisplayedModelChips), true
	}
	if spec, ok := llm.ProviderByID(a.activeProviderPreset()); ok && len(spec.Models) > 0 {
		return capDisplayedModels(spec.Models, curModel, maxDisplayedModelChips), false
	}
	return nil, false
}

func (a *AppState) currentDraftModelInfo() (contracts.LLMModelInfo, bool) {
	curModel := a.currentDraftModel()
	if curModel == "" {
		return contracts.LLMModelInfo{}, false
	}
	for _, m := range a.discoveredModels[a.draftModelsCacheKey()] {
		if strings.EqualFold(m.ID, curModel) && hasNonZeroModelSpecs(m) {
			return m, true
		}
	}
	return a.backend.ResolveLLMModel(a.activeProviderPreset(), curModel)
}

func (a *AppState) sanitizeDraftReasoningEffort() {
	eff := strings.ToLower(strings.TrimSpace(a.draftSettings.LLMReasoningEffort))
	if eff == "" || eff == "auto" || eff == "default" {
		a.draftSettings.LLMReasoningEffort = ""
		return
	}
	if info, ok := a.currentDraftModelInfo(); ok {
		if !info.Reasoning || !slices.ContainsFunc(info.ReasoningEfforts, func(v string) bool {
			return strings.EqualFold(v, eff)
		}) {
			a.draftSettings.LLMReasoningEffort = ""
			return
		}
	}
	a.draftSettings.LLMReasoningEffort = eff
}

func (a *AppState) setLLMReasoningEffort(effort string) {
	eff := strings.ToLower(strings.TrimSpace(effort))
	if eff == "auto" || eff == "default" {
		eff = ""
	}
	a.draftSettings.LLMReasoningEffort = eff
	a.sanitizeDraftReasoningEffort()
	a.persistSettings(false)
}

func (a *AppState) activeProviderPreset() string {
	if a.draftCustomProvider {
		return "custom"
	}
	detected := llm.DetectProviderID(a.draftSettings.LLMProtocol, a.currentDraftBaseURL())
	if spec, ok := llm.ProviderByID(detected); ok && strings.EqualFold(a.draftSettings.LLMProtocol, spec.Protocol) {
		return spec.ID
	}
	return "custom"
}

func (a *AppState) applyProviderPreset(presetID string) {
	a.snapshotCurrentLLMProfile()
	a.llmTestStatus = ""
	a.llmTestOK = false
	a.modelsFetchStatus = ""
	a.modelsFetchOK = false
	if presetID == "custom" {
		prof := a.draftSettings.LLMProviders["custom"]
		a.draftCustomProvider = true
		a.draftSettings.LLMProvider = "custom"
		proto := strings.TrimSpace(prof.Protocol)
		if proto == "" {
			proto = "openai"
		}
		a.draftSettings.LLMProtocol = proto
		baseURL := strings.TrimSpace(prof.BaseURL)
		if baseURL == "" {
			baseURL = llm.DefaultBaseURLForProtocol(proto)
		}
		a.setDraftBaseURL(baseURL)
		model := strings.TrimSpace(prof.Model)
		if model == "" {
			model = llm.DefaultModelForProtocol(proto)
		}
		a.setDraftModel(model)
		a.setDraftAPIKey(strings.TrimSpace(prof.APIKey))
		a.draftSettings.LLMReasoningEffort = strings.TrimSpace(prof.ReasoningEffort)
		a.sanitizeDraftReasoningEffort()
		a.persistSettings(false)
		return
	}
	spec, ok := llm.ProviderByID(presetID)
	if !ok {
		return
	}
	prof, hasProf := a.draftSettings.LLMProviders[spec.ID]
	a.draftCustomProvider = false
	a.draftSettings.AgentBackend = "builtin"
	a.draftSettings.LLMProvider = spec.ID
	a.draftSettings.LLMProtocol = spec.Protocol
	a.setDraftBaseURL(spec.BaseURL)
	a.setDraftAPIKey(strings.TrimSpace(prof.APIKey))
	savedModel := strings.TrimSpace(prof.Model)
	if hasProf && savedModel != "" {
		a.setDraftModel(savedModel)
	} else if online, ok := a.discoveredModels[a.draftModelsCacheKey()]; ok && len(online) > 0 {
		a.setDraftModel(online[0].ID)
	} else {
		a.setDraftModel(spec.DefaultModel)
	}
	a.draftSettings.LLMReasoningEffort = strings.TrimSpace(prof.ReasoningEffort)
	a.sanitizeDraftReasoningEffort()
	a.persistSettings(false)
}

func (a *AppState) isKnownCatalogOrPresetModel(modelID string) bool {
	trimmed := strings.TrimSpace(modelID)
	if trimmed == "" {
		return false
	}
	if llm.IsPresetModel(trimmed) {
		return true
	}
	if _, ok := a.backend.ResolveLLMModel("", trimmed); ok {
		return true
	}
	for _, list := range a.discoveredModels {
		for _, m := range list {
			if strings.EqualFold(m.ID, trimmed) {
				return true
			}
		}
	}
	return false
}

func (a *AppState) setLLMProtocol(protocol string) {
	a.llmTestStatus = ""
	a.llmTestOK = false
	a.modelsFetchStatus = ""
	a.modelsFetchOK = false
	a.draftSettings.LLMProtocol = protocol
	curURL := a.currentDraftBaseURL()
	if curURL == "" || llm.IsPresetBaseURL(curURL) {
		newURL := llm.DefaultBaseURLForProtocol(protocol)
		a.setDraftBaseURL(newURL)
		if !a.draftCustomProvider {
			a.draftSettings.LLMProvider = llm.DetectProviderID(protocol, newURL)
		}
	}
	curModel := a.currentDraftModel()
	if curModel == "" || a.isKnownCatalogOrPresetModel(curModel) {
		a.setDraftModel(llm.DefaultModelForProtocol(protocol))
	}
	a.sanitizeDraftReasoningEffort()
	a.persistSettings(false)
}

func (a *AppState) selectDraftLLMModel(modelID string) {
	a.setDraftModel(modelID)
	a.sanitizeDraftReasoningEffort()
	a.persistSettings(false)
}

func (a *AppState) fetchLatestLLMModels() {
	if a.fetchingModels {
		return
	}
	snap := a.draftSettings
	snap.LLMProvider = a.activeProviderPreset()
	if a.draftBaseURL != nil {
		snap.LLMBaseURL = strings.TrimSpace(a.draftBaseURL.Get())
		snap.LLMAPIKey = strings.TrimSpace(a.draftAPIKey.Get())
		snap.LLMModel = strings.TrimSpace(a.draftModel.Get())
		if a.draftCustomProxy {
			snap.ProxyURL = strings.TrimSpace(a.draftProxyURL.Get())
		} else {
			snap.ProxyURL = ""
		}
	}
	cacheKey := a.draftModelsCacheKey()
	a.fetchingModels = true
	a.modelsFetchStatus = ""
	a.modelsFetchOK = false
	a.invalidate()

	post := a.poster()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		models, err := a.backend.ListLLMModels(ctx, snap)
		post(func() {
			a.fetchingModels = false
			if err != nil {
				a.modelsFetchOK = false
				a.modelsFetchStatus = err.Error()
			} else if len(models) == 0 {
				a.modelsFetchOK = false
				a.modelsFetchStatus = a.tr("未查询到近两年的可用模型", "No recent models found")
			} else {
				a.discoveredModels[cacheKey] = models
				a.modelsFetchOK = true
				a.modelsFetchStatus = fmt.Sprintf(a.tr("已获取 %d 个最新模型", "Fetched %d latest models"), len(models))
				cur := a.currentDraftModel()
				inModels := false
				for _, m := range models {
					if strings.EqualFold(m.ID, cur) {
						inModels = true
						break
					}
				}
				if cur == "" || (!inModels && a.isKnownCatalogOrPresetModel(cur)) {
					a.setDraftModel(models[0].ID)
					a.sanitizeDraftReasoningEffort()
					a.persistSettings(false)
					return
				}
				prevEffort := a.draftSettings.LLMReasoningEffort
				a.sanitizeDraftReasoningEffort()
				if a.draftSettings.LLMReasoningEffort != prevEffort {
					a.persistSettings(false)
					return
				}
			}
			a.invalidate()
		})
	}()
}

func (a *AppState) testLLMConnection() {
	if a.testingLLM {
		return
	}
	snap := a.draftSettings
	snap.LLMProvider = a.activeProviderPreset()
	if a.draftBaseURL != nil {
		snap.LLMBaseURL = strings.TrimSpace(a.draftBaseURL.Get())
		snap.LLMAPIKey = strings.TrimSpace(a.draftAPIKey.Get())
		snap.LLMModel = strings.TrimSpace(a.draftModel.Get())
		if a.draftCustomProxy {
			snap.ProxyURL = strings.TrimSpace(a.draftProxyURL.Get())
		} else {
			snap.ProxyURL = ""
		}
	}
	a.testingLLM = true
	a.llmTestStatus = ""
	a.llmTestOK = false
	a.invalidate()

	post := a.poster()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		detail, err := a.backend.TestLLMConnection(ctx, snap)
		post(func() {
			a.testingLLM = false
			if err != nil {
				a.llmTestOK = false
				a.llmTestStatus = err.Error()
			} else {
				a.llmTestOK = true
				if detail == "" {
					detail = a.tr("连接成功", "Connected")
				}
				a.llmTestStatus = detail
			}
			a.invalidate()
		})
	}()
}

func normalizeSearchProviderID(id, baseURL string) string {
	if spec, ok := search.ProviderByID(id); ok {
		return spec.ID
	}
	if detected := search.DetectProviderID(baseURL); detected != "" {
		if spec, ok := search.ProviderByID(detected); ok {
			return spec.ID
		}
	}
	return "anysearch"
}

func (a *AppState) activeSearchProviderID() string {
	if spec, ok := search.ProviderByID(a.draftSettings.SearchProvider); ok {
		return spec.ID
	}
	return normalizeSearchProviderID(a.draftSettings.SearchProvider, a.currentDraftSearchBaseURL())
}

func (a *AppState) currentDraftSearchBaseURL() string {
	if a.draftSearchBaseURL != nil {
		return strings.TrimSpace(a.draftSearchBaseURL.Get())
	}
	return strings.TrimSpace(a.draftSettings.SearchBaseURL)
}

func (a *AppState) setDraftSearchBaseURL(v string) {
	a.draftSettings.SearchBaseURL = v
	if a.draftSearchBaseURL != nil {
		a.draftSearchBaseURL.Set(v)
	}
}

func (a *AppState) applySearchProviderPreset(providerID string) {
	spec, ok := search.ProviderByID(providerID)
	if !ok {
		return
	}
	a.snapshotCurrentSearchProfile()
	a.searchTestStatus = ""
	a.searchTestOK = false
	prof := a.draftSettings.SearchProviders[spec.ID]
	a.draftSettings.SearchProvider = spec.ID
	baseURL := strings.TrimSpace(prof.BaseURL)
	if baseURL == "" || search.IsPresetBaseURL(baseURL) {
		baseURL = spec.BaseURL
	}
	a.setDraftSearchBaseURL(baseURL)
	a.setDraftSearchAPIKey(strings.TrimSpace(prof.APIKey))
	a.persistSettings(false)
}

func (a *AppState) testSearchConnection() {
	if a.testingSearch {
		return
	}
	a.commitSettingsTextFields(true)
	snap := a.draftSettings
	if a.draftSearchBaseURL != nil {
		snap.SearchBaseURL = strings.TrimSpace(a.draftSearchBaseURL.Get())
		snap.SearchAPIKey = strings.TrimSpace(a.draftSearchAPIKey.Get())
	}
	snap.SearchProvider = normalizeSearchProviderID(snap.SearchProvider, snap.SearchBaseURL)
	if a.draftBaseURL != nil {
		if a.draftCustomProxy {
			snap.ProxyURL = strings.TrimSpace(a.draftProxyURL.Get())
		} else {
			snap.ProxyURL = ""
		}
	}
	a.testingSearch = true
	a.searchTestStatus = ""
	a.searchTestOK = false
	a.invalidate()

	post := a.poster()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		detail, err := a.backend.TestSearchConnection(ctx, snap)
		post(func() {
			a.testingSearch = false
			if err != nil {
				a.searchTestOK = false
				a.searchTestStatus = err.Error()
			} else {
				a.searchTestOK = true
				if detail == "" {
					detail = a.tr("连接成功", "Connected")
				}
				a.searchTestStatus = detail
			}
			a.invalidate()
		})
	}()
}

func (a *AppState) pickCookieFile() {
	opts := core.PickFilesOptions{
		Title:     a.tr("选择 cookies.txt 文件", "Choose cookies.txt File"),
		Button:    a.tr("选择", "Choose"),
		TypesName: "Cookies (.txt)",
		Types:     []string{".txt"},
	}
	done := func(files []core.File, err error) {
		if err != nil {
			a.showToast(ui.ToastError, a.tr("选择文件失败", "File picker failed"), err.Error())
			return
		}
		if len(files) == 0 {
			return
		}
		path := files[0].Path
		if path == "" {
			path = files[0].Name
		}
		a.draftSettings.CookieFile = path
		if a.draftCookieFile != nil {
			a.draftCookieFile.Set(path)
		}
		a.persistSettings(false)
	}
	if a.pickFiles != nil {
		a.pickFiles(opts, done)
		return
	}
	if a.cx != nil {
		a.cx.PickFiles(opts, done)
	}
}

func (a *AppState) pickActionCookieFile(actionID string) {
	opts := core.PickFilesOptions{
		Title:     a.tr("选择 cookies.txt 文件", "Choose cookies.txt File"),
		Button:    a.tr("选择", "Choose"),
		TypesName: "Cookies (.txt)",
		Types:     []string{".txt"},
	}
	done := func(files []core.File, err error) {
		if err != nil {
			a.showToast(ui.ToastError, a.tr("选择文件失败", "File picker failed"), err.Error())
			return
		}
		if len(files) == 0 {
			return
		}
		path := files[0].Path
		if path == "" {
			path = files[0].Name
		}
		if sig := a.actionInputSignal(actionID); sig != nil {
			sig.Set(path)
		}
		a.bump()
	}
	if a.pickFiles != nil {
		a.pickFiles(opts, done)
		return
	}
	if a.cx != nil {
		a.cx.PickFiles(opts, done)
	}
}

func (a *AppState) setCustomProxyMode(custom bool) {
	a.draftCustomProxy = custom
	if !custom {
		a.draftSettings.ProxyURL = ""
		if a.draftProxyURL != nil {
			a.draftProxyURL.Set("")
		}
	}
	a.persistSettings(false)
}

func (a *AppState) setProxyMode(custom bool) {
	a.setCustomProxyMode(custom)
}

func (a *AppState) setASREngine(id string) {
	a.draftSettings.ASREngine = id
	a.modelDownloadStatus = ""
	a.modelDownloadOK = false
	if eng := a.findASREngine(id); eng != nil {
		a.syncDraftASRModelForEngine(*eng)
	}
	a.persistSettings(true)
}

func (a *AppState) selectDraftASREngine(eng contracts.ASREngineInfo) {
	a.setASREngine(eng.ID)
}

func (a *AppState) setASRModel(model string) {
	a.draftSettings.ASRModel = model
	if sel := a.selectedDraftASREngine(); sel != nil && sel.ID == "cloud-openai" {
		a.draftSettings.CloudASRModel = model
	}
	a.persistSettings(false)
}

func (a *AppState) setModelMirror(mirror string) {
	a.draftSettings.ModelMirror = mirror
	a.persistSettings(false)
}

func (a *AppState) setCookieBrowser(browser string) {
	a.draftSettings.CookieBrowser = browser
	a.persistSettings(false)
}

func (a *AppState) syncDraftASRModelForSelectedEngine() {
	if sel := a.selectedDraftASREngine(); sel != nil {
		a.syncDraftASRModelForEngine(*sel)
	}
}

func (a *AppState) syncDraftASRModelForEngine(eng contracts.ASREngineInfo) {
	if len(eng.Models) == 0 {
		return
	}
	if eng.ID == "cloud-openai" {
		if slices.Contains(eng.Models, a.draftSettings.CloudASRModel) {
			a.draftSettings.ASRModel = a.draftSettings.CloudASRModel
			return
		}
	}
	if !slices.Contains(eng.Models, a.draftSettings.ASRModel) {
		if eng.DefaultModel != "" && slices.Contains(eng.Models, eng.DefaultModel) {
			a.draftSettings.ASRModel = eng.DefaultModel
		} else {
			a.draftSettings.ASRModel = eng.Models[0]
		}
	}
	if eng.ID == "cloud-openai" {
		a.draftSettings.CloudASRModel = a.draftSettings.ASRModel
	}
}

func engineSupportsModelDownload(engineID string) bool {
	switch engineID {
	case "macos-whisper-coreml", "windows-whisper-vulkan", "windows-whisper-cuda":
		return true
	default:
		return false
	}
}

func (a *AppState) downloadSelectedASRModel() {
	if a.downloadingModel {
		return
	}
	modelID := strings.TrimSpace(a.draftSettings.ASRModel)
	if sel := a.selectedDraftASREngine(); sel != nil && (modelID == "" || !slices.Contains(sel.Models, modelID)) {
		modelID = sel.DefaultModel
	}
	if modelID == "" {
		modelID = "sensevoice-small-q8_0"
	}
	mirror := a.draftSettings.ModelMirror
	if mirror == "" {
		mirror = "modelscope"
	}

	a.downloadingModel = true
	a.modelDownloadStatus = a.tr("正在下载模型…", "Downloading model…")
	a.modelDownloadOK = false
	a.invalidate()

	post := a.poster()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		savedPath, err := a.backend.DownloadASRModel(ctx, modelID, mirror)
		engines := a.backend.ListASREngines(ctx)
		post(func() {
			a.downloadingModel = false
			a.asrEngines = engines
			if err != nil {
				a.modelDownloadOK = false
				a.modelDownloadStatus = err.Error()
				a.showToast(ui.ToastError, a.tr("模型下载失败", "Model download failed"), err.Error())
			} else {
				a.modelDownloadOK = true
				a.modelDownloadStatus = a.tr("已下载：", "Downloaded: ") + filepath.Base(savedPath)
				a.showToast(ui.ToastSuccess, a.tr("模型已就绪", "Model ready"), filepath.Base(savedPath))
			}
			a.invalidate()
		})
	}()
}

func (a *AppState) refreshPlatformInfo() {
	post := a.poster()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		engines := a.backend.ListASREngines(ctx)
		tools := a.backend.ListToolsStatus(ctx)
		post(func() {
			a.asrEngines = engines
			a.toolsStatus = tools
			if a.showingSettings {
				a.syncDraftASRModelForSelectedEngine()
			}
			a.invalidate()
		})
	}()
}

func (a *AppState) updateYTDLP() {
	if a.updatingYTDLP {
		return
	}
	a.updatingYTDLP = true
	a.invalidate()
	post := a.poster()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		ver, err := a.backend.UpdateYTDLP(ctx)
		tools := a.backend.ListToolsStatus(ctx)
		post(func() {
			a.updatingYTDLP = false
			a.toolsStatus = tools
			if err != nil {
				a.showToast(ui.ToastError, a.tr("更新 yt-dlp 失败", "yt-dlp update failed"), err.Error())
			} else {
				a.showToast(ui.ToastSuccess, a.tr("yt-dlp 已更新", "yt-dlp updated"), ver)
			}
			a.invalidate()
		})
	}()
}

func (a *AppState) updateYTDLPAndRetry() {
	sess := a.activeSession()
	if sess == nil || a.updatingYTDLP {
		return
	}
	sessID := sess.ID
	retryText := sess.SourceURL
	retryFile := sess.LocalFile
	if retryText == "" && retryFile == "" {
		for i := len(sess.Messages) - 1; i >= 0; i-- {
			if sess.Messages[i].Role == contracts.RoleUser && strings.TrimSpace(sess.Messages[i].Content) != "" {
				retryText = sess.Messages[i].Content
				break
			}
		}
	}
	a.updatingYTDLP = true
	sess.Status = contracts.StatusExploring
	sess.StageNote = a.tr("正在更新 yt-dlp", "Updating yt-dlp")
	a.invalidate()

	post := a.poster()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		ver, err := a.backend.UpdateYTDLP(ctx)
		tools := a.backend.ListToolsStatus(ctx)
		post(func() {
			a.updatingYTDLP = false
			a.toolsStatus = tools
			if err != nil {
				if cur := a.findSession(sessID); cur != nil {
					cur.Status = contracts.StatusFailed
					cur.StageNote = err.Error()
					_ = a.backend.SaveSession(*cur)
				}
				a.showToast(ui.ToastError, a.tr("更新 yt-dlp 失败", "yt-dlp update failed"), err.Error())
				a.invalidate()
				return
			}
			a.showToast(ui.ToastSuccess, a.tr("yt-dlp 已更新", "yt-dlp updated"), ver)
			if cur := a.findSession(sessID); cur != nil {
				cur.Status = contracts.StatusExploring
				cur.StageNote = a.tr("重试中", "Retrying")
				_ = a.backend.SaveSession(*cur)
			}
			a.invalidate()
			a.runSendUserMessage(sessID, retryText, retryFile)
		})
	}()
}

func (a *AppState) pickLocalMediaFile() {
	opts := core.PickFilesOptions{
		Title:     a.tr("选择音视频或文本文件", "Choose Media or Text File"),
		Button:    a.tr("选择", "Choose"),
		TypesName: a.tr("音视频与文本", "Media & Text"),
		Types:     []string{".mp4", ".mkv", ".mov", ".webm", ".mp3", ".m4a", ".wav", ".flac", ".ogg", ".txt", ".srt", ".vtt", ".md"},
	}
	done := func(files []core.File, err error) {
		if err != nil {
			a.showToast(ui.ToastError, a.tr("选择文件失败", "File picker failed"), err.Error())
			return
		}
		if len(files) == 0 {
			return
		}
		path := files[0].Path
		if path == "" {
			path = files[0].Name
		}
		a.attachLocalMediaPath(path)
	}
	if a.pickFiles != nil {
		a.pickFiles(opts, done)
		return
	}
	if a.cx != nil {
		a.cx.PickFiles(opts, done)
	}
}

func (a *AppState) attachLocalMediaPath(path string) {
	a.composerFile = path
	a.showingSettings = false
	if a.activeSessionID != "" {
		a.activeSessionID = ""
		a.readerOpen = false
	}
	a.bump()
}

func (a *AppState) handleFileDrop(uris []string) {
	if a.dropActive != nil {
		a.dropActive.Set(false)
	}
	if len(uris) == 0 {
		a.showToast(ui.ToastWarning, a.tr("未检测到可用文件", "No readable file dropped"), "")
		return
	}
	for _, raw := range uris {
		f, err := core.FileFromURL(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		path := f.Path
		if path == "" {
			path = f.Name
		}
		if path != "" {
			a.attachLocalMediaPath(path)
			return
		}
	}
	a.showToast(ui.ToastWarning, a.tr("仅支持拖入本地文件", "Drop a local file"), a.tr("不支持文件夹或无效链接", "Folders and unsupported URLs cannot be dropped"))
}

func (a *AppState) handleOpenFiles(paths []string) {
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			continue
		}
		a.attachLocalMediaPath(p)
		return
	}
}

func (a *AppState) setOutputLanguage(lang string) {
	a.settings.OutputLanguage = lang
	a.draftSettings.OutputLanguage = lang
	a.persistSettings(false)
}

func (a *AppState) setSummaryMode(mode string) {
	a.settings.SummaryMode = mode
	a.draftSettings.SummaryMode = mode
	a.persistSettings(false)
}

func (a *AppState) submitEmptyComposer() {
	text := ""
	if a.emptyInput != nil {
		text = strings.TrimSpace(a.emptyInput.Get())
	}
	localFile := strings.TrimSpace(a.composerFile)
	if text == "" && localFile == "" {
		a.showToast(ui.ToastWarning, a.tr("请输入链接或选择本地文件", "Paste a link or pick a local file"), "")
		return
	}

	now := time.Now()
	platform := detectPlatform(text, localFile)
	sourceURL := ""
	if strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://") {
		sourceURL = strings.Fields(text)[0]
	}
	userDisplay := text
	if userDisplay == "" && localFile != "" {
		userDisplay = a.tr("整理本地文件：", "Summarize local file: ") + filepath.Base(localFile)
	} else if localFile != "" {
		userDisplay = text + "\n[" + filepath.Base(localFile) + "]"
	}

	sess := contracts.Session{
		ID:             a.nextID("sess"),
		Title:          inferSessionTitle(text, localFile, platform),
		SourceURL:      sourceURL,
		LocalFile:      localFile,
		Platform:       platform,
		Status:         contracts.StatusExploring,
		StageNote:      a.tr("启动 Agent 探源", "Starting Agent"),
		OutputLanguage: a.settings.OutputLanguage,
		SummaryMode:    a.settings.SummaryMode,
		Messages: []contracts.ChatMessage{
			{
				ID:        a.nextID("msg-user"),
				Role:      contracts.RoleUser,
				Content:   userDisplay,
				CreatedAt: now,
			},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}

	a.sessions = append([]contracts.Session{sess}, a.sessions...)
	a.activeSessionID = sess.ID
	a.showingSettings = false
	a.readerOpen = false
	a.readerTab = "summary"
	a.composerFile = ""
	if a.emptyInput != nil {
		a.emptyInput.Set("")
	}
	_ = a.backend.SaveSession(sess)
	a.invalidate()

	a.runSendUserMessage(sess.ID, text, localFile)
}

func (a *AppState) submitChatComposer() {
	sess := a.activeSession()
	if sess == nil {
		return
	}
	text := ""
	if a.chatInput != nil {
		text = strings.TrimSpace(a.chatInput.Get())
	}
	if text == "" {
		return
	}
	if a.chatInput != nil {
		a.chatInput.Set("")
	}
	now := time.Now()
	sess.Messages = append(sess.Messages, contracts.ChatMessage{
		ID:        a.nextID("msg-user"),
		Role:      contracts.RoleUser,
		Content:   text,
		CreatedAt: now,
	})
	sess.Status = contracts.StatusExploring
	sess.UpdatedAt = now
	_ = a.backend.SaveSession(*sess)
	a.invalidate()

	a.runSendUserMessage(sess.ID, text, "")
}

func (a *AppState) isSessionRunning(sessionID string) bool {
	if sessionID == "" || len(a.activeRuns) == 0 {
		return false
	}
	_, ok := a.activeRuns[sessionID]
	return ok
}

func (a *AppState) isActiveSessionRunning() bool {
	return a.isSessionRunning(a.activeSessionID)
}

func (a *AppState) startSessionRun(sessionID string) (context.Context, context.CancelFunc, uint64) {
	if a.activeRuns == nil {
		a.activeRuns = map[string]sessionRun{}
	}
	if prev, ok := a.activeRuns[sessionID]; ok {
		delete(a.activeRuns, sessionID)
		if prev.cancel != nil {
			prev.cancel()
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.runSeq++
	runID := a.runSeq
	a.activeRuns[sessionID] = sessionRun{id: runID, cancel: cancel}
	a.invalidate()
	return ctx, cancel, runID
}

func (a *AppState) finishSessionRun(sessionID string, runID uint64) {
	if cur, ok := a.activeRuns[sessionID]; ok && cur.id == runID {
		delete(a.activeRuns, sessionID)
		if sess := a.findSession(sessionID); reconcileInterruptedSession(sess, a.tr("已停止当前任务", "Stopped")) {
			_ = a.backend.SaveSession(*sess)
		}
		a.invalidate()
	}
}

func (a *AppState) runSendUserMessage(sessionID, text, localFile string) {
	target := a.findSession(sessionID)
	if target == nil {
		return
	}
	ctx, cancel, runID := a.startSessionRun(sessionID)
	sessCopy := *target
	post := a.poster()
	go func() {
		defer func() {
			cancel()
			post(func() {
				a.finishSessionRun(sessionID, runID)
			})
		}()
		a.backend.SendUserMessage(ctx, &sessCopy, text, localFile, func(ev UIEvent) {
			post(func() {
				cur, ok := a.activeRuns[sessionID]
				if !ok || cur.id != runID {
					return
				}
				a.applyEvent(ev)
			})
		})
	}()
}

func (a *AppState) resolveAction(actionID, chosenID string) {
	sess := a.activeSession()
	if sess == nil {
		return
	}
	sessionID := sess.ID
	userInput := ""
	if sig, ok := a.actionInputText[actionID]; ok && sig != nil {
		userInput = strings.TrimSpace(sig.Get())
	}
	for i := range sess.Messages {
		if act := sess.Messages[i].Action; act != nil && act.ID == actionID {
			act.Resolved = true
			act.ChosenID = chosenID
			act.UserInput = userInput
			break
		}
	}
	sess.Status = contracts.StatusExploring
	sess.UpdatedAt = time.Now()
	_ = a.backend.SaveSession(*sess)

	ctx, cancel, runID := a.startSessionRun(sessionID)
	sessCopy := *sess
	post := a.poster()
	go func() {
		defer func() {
			cancel()
			post(func() {
				a.finishSessionRun(sessionID, runID)
			})
		}()
		a.backend.ResolveAction(ctx, &sessCopy, actionID, chosenID, userInput, func(ev UIEvent) {
			post(func() {
				cur, ok := a.activeRuns[sessionID]
				if !ok || cur.id != runID {
					return
				}
				a.applyEvent(ev)
			})
		})
	}()
}

func (a *AppState) cancelSessionRun(sessionID string) {
	if sessionID == "" {
		return
	}
	run, ok := a.activeRuns[sessionID]
	if !ok {
		return
	}
	delete(a.activeRuns, sessionID)
	if run.cancel != nil {
		run.cancel()
	}
	if sess := a.findSession(sessionID); reconcileInterruptedSession(sess, a.tr("已停止当前任务", "Stopped")) {
		_ = a.backend.SaveSession(*sess)
	}
	a.invalidate()
}

func (a *AppState) cancelActiveRun() {
	a.cancelSessionRun(a.activeSessionID)
}

func (a *AppState) applyEvent(ev UIEvent) {
	sess := a.findSession(ev.SessionID)
	if sess == nil {
		return
	}
	now := time.Now()
	sess.UpdatedAt = now
	if ev.Status != "" {
		sess.Status = ev.Status
	}
	if ev.StageNote != "" {
		sess.StageNote = ev.StageNote
	}
	if ev.Title != "" {
		sess.Title = ev.Title
	}
	if ev.Platform != "" {
		sess.Platform = ev.Platform
	}

	switch ev.Kind {
	case EventToolUpdate:
		if ev.Tool != nil {
			msg := a.ensureAssistantMessage(sess, ev.MessageID, now)
			upsertToolEvent(msg, *ev.Tool)
		}
	case EventAssistantDelta:
		msg := a.ensureAssistantMessage(sess, ev.MessageID, now)
		msg.Content += ev.Delta
	case EventActionRequest:
		if ev.Action != nil {
			msg := a.ensureAssistantMessage(sess, ev.MessageID, now)
			actCopy := *ev.Action
			msg.Action = &actCopy
			sess.Status = contracts.StatusWaitingUser
		}
	case EventBundleReady:
		if ev.Bundle != nil {
			bCopy := *ev.Bundle
			sess.Bundle = &bCopy
			if sess.ID == a.activeSessionID {
				a.readerOpen = true
			}
		}
	case EventSummaryDelta:
		if sess.Summary == nil || !sess.Summary.GeneratedAt.IsZero() {
			sess.Summary = &contracts.SummaryResult{
				SessionID:      sess.ID,
				OutputLanguage: sess.OutputLanguage,
				Mode:           sess.SummaryMode,
			}
		}
		sess.Summary.SummaryMarkdown += ev.Delta
		if sess.ID == a.activeSessionID {
			a.readerOpen = true
		}
	case EventSummaryDone:
		if ev.Summary != nil {
			sCopy := *ev.Summary
			sess.Summary = &sCopy
			if sess.ID == a.activeSessionID {
				a.readerOpen = true
			}
		}
		sess.Status = contracts.StatusReady
	case EventError:
		sess.Status = contracts.StatusFailed
		errText := ev.Err
		if errText == "" {
			errText = a.tr("执行失败", "Execution failed")
		}
		sess.StageNote = errText
		msg := a.ensureAssistantMessage(sess, ev.MessageID, now)
		if msg.Content != "" {
			msg.Content += "\n\n"
		}
		msg.Content += a.tr("错误：", "Error: ") + errText
		a.showToast(ui.ToastError, a.tr("处理失败", "Processing failed"), errText)
	case EventDone:
		delete(a.activeRuns, ev.SessionID)
	}

	_ = a.backend.SaveSession(*sess)
	a.invalidate()
}

func (a *AppState) ensureAssistantMessage(sess *contracts.Session, msgID string, now time.Time) *contracts.ChatMessage {
	if msgID != "" {
		for i := range sess.Messages {
			if sess.Messages[i].ID == msgID {
				return &sess.Messages[i]
			}
		}
	} else if n := len(sess.Messages); n > 0 && sess.Messages[n-1].Role == contracts.RoleAssistant {
		return &sess.Messages[n-1]
	}
	if msgID == "" {
		msgID = a.nextID("msg-asst")
	}
	sess.Messages = append(sess.Messages, contracts.ChatMessage{
		ID:        msgID,
		Role:      contracts.RoleAssistant,
		CreatedAt: now,
	})
	return &sess.Messages[len(sess.Messages)-1]
}

func upsertToolEvent(msg *contracts.ChatMessage, ev contracts.ToolEvent) {
	for i := range msg.Tools {
		if msg.Tools[i].ID == ev.ID {
			msg.Tools[i] = ev
			return
		}
	}
	msg.Tools = append(msg.Tools, ev)
}

func (a *AppState) toggleToolExpanded(toolID string) {
	a.expandedTools[toolID] = !a.expandedTools[toolID]
	a.invalidate()
}

func (a *AppState) isReaderVisible() bool {
	sess := a.activeSession()
	return sess != nil && a.readerOpen && (sess.Bundle != nil || sess.Summary != nil)
}

func (a *AppState) hasReaderData() bool {
	sess := a.activeSession()
	return sess != nil && (sess.Bundle != nil || sess.Summary != nil)
}

func (a *AppState) setReaderTab(tab string) {
	a.readerTab = tab
	a.bump()
}

func (a *AppState) selectReaderTabFromShortcut(tab string) {
	if !a.hasReaderData() {
		return
	}
	a.readerOpen = true
	a.readerTab = tab
	a.bump()
}

func (a *AppState) toggleReaderPane() {
	if !a.hasReaderData() {
		return
	}
	a.readerOpen = !a.readerOpen
	a.bump()
}

func (a *AppState) copyActiveContent() {
	sess := a.activeSession()
	if sess == nil {
		return
	}
	var text string
	switch a.readerTab {
	case "transcript":
		if sess.Bundle != nil {
			text = sess.Bundle.RawText
		}
	default:
		if sess.Summary != nil {
			text = sess.Summary.SummaryMarkdown
		}
	}
	if text == "" {
		a.showToast(ui.ToastWarning, a.tr("暂无可复制的内容", "Nothing to copy yet"), "")
		return
	}
	if a.setClip != nil {
		a.setClip(text)
	} else if a.cx != nil {
		a.cx.SetClipboard(text)
	}
	a.showToast(ui.ToastSuccess, a.tr("已复制到剪贴板", "Copied to clipboard"), "")
}

func (a *AppState) exportActiveMarkdown() {
	sess := a.activeSession()
	if sess == nil {
		return
	}
	path, err := a.backend.ExportArtifact(*sess, "md", "")
	if err != nil {
		a.showToast(ui.ToastError, a.tr("导出失败", "Export failed"), err.Error())
		return
	}
	a.showToast(ui.ToastSuccess, a.tr("已导出 Markdown", "Exported Markdown"), path)
}

func (a *AppState) sessionArtifactDir(sess *contracts.Session) string {
	if sess == nil {
		return ""
	}
	if sess.Summary != nil && sess.Summary.ArtifactDir != "" {
		return sess.Summary.ArtifactDir
	}
	if sess.Bundle != nil && sess.Bundle.ArtifactDir != "" {
		return sess.Bundle.ArtifactDir
	}
	return ""
}

func (a *AppState) openActiveArtifactDir() {
	dir := a.sessionArtifactDir(a.activeSession())
	if dir == "" {
		a.showToast(ui.ToastWarning, a.tr("尚无归档目录", "No artifact directory yet"), "")
		return
	}
	if err := a.backend.OpenFolder(dir); err != nil {
		a.showToast(ui.ToastError, a.tr("无法打开目录", "Could not open folder"), err.Error())
		return
	}
	a.showToast(ui.ToastInfo, a.tr("已打开产物目录", "Opened artifact folder"), dir)
}

func (a *AppState) openSessionArtifactDir(id string) {
	dir := a.sessionArtifactDir(a.findSession(id))
	if dir == "" {
		a.showToast(ui.ToastWarning, a.tr("尚无归档目录", "No artifact directory yet"), "")
		return
	}
	if a.cx != nil && desktop.IsAvailable(a.cx) && runtime.GOOS == "darwin" {
		desktop.RevealFile(a.cx, dir, func(err error) {
			if err == nil {
				a.showToast(ui.ToastInfo, a.tr("已在访达中显示", "Revealed in Finder"), dir)
				return
			}
			if openErr := a.backend.OpenFolder(dir); openErr != nil {
				a.showToast(ui.ToastError, a.tr("无法打开目录", "Could not open folder"), openErr.Error())
				return
			}
			a.showToast(ui.ToastInfo, a.tr("已打开产物目录", "Opened artifact folder"), dir)
		})
		return
	}
	if err := a.backend.OpenFolder(dir); err != nil {
		a.showToast(ui.ToastError, a.tr("无法打开目录", "Could not open folder"), err.Error())
		return
	}
	a.showToast(ui.ToastInfo, a.tr("已打开产物目录", "Opened artifact folder"), dir)
}

func (a *AppState) focusSearch() {
	if a.isReaderVisible() && a.readerTab == "transcript" && a.transcriptSearchRef != nil {
		a.transcriptSearchRef.Focus()
		return
	}
	if a.sidebarCollapsed {
		a.setSidebarOpen(true)
	}
	if a.sidebarSearchRef != nil {
		a.sidebarSearchRef.Focus()
	}
}

func (a *AppState) submitActiveComposer() {
	if a.showingSettings || a.confirmDeleteID != "" || a.renamingSessionID != "" {
		return
	}
	if a.activeSessionID == "" {
		a.submitEmptyComposer()
		return
	}
	a.submitChatComposer()
}

func (a *AppState) handleEscapeKey() {
	if a.renamingSessionID != "" {
		a.cancelRenameSession()
		return
	}
	if a.confirmDeleteID != "" {
		a.cancelDeleteSession()
		return
	}
	if a.showingSettings {
		a.closeSettings()
		return
	}
	if a.sidebarSearchRef != nil && a.sidebarSearchRef.HoldsFocus() && a.sidebarQuery != nil && a.sidebarQuery.Get() != "" {
		a.sidebarQuery.Set("")
		return
	}
	if a.isActiveSessionRunning() {
		a.cancelActiveRun()
	}
}

func (a *AppState) bindShortcuts(cx *core.Scope) {
	cx.OnKey("mod+,", a.openSettings)
	cx.OnKey("mod+n", a.startNewSession)
	cx.OnKey("mod+o", a.pickLocalMediaFile)
	cx.OnKey("mod+f", a.focusSearch)
	cx.OnKey("mod+\\", a.toggleSidebar)
	cx.OnKey("mod+shift+\\", a.toggleReaderPane)
	cx.OnKey("mod+1", func() { a.selectReaderTabFromShortcut("summary") })
	cx.OnKey("mod+2", func() { a.selectReaderTabFromShortcut("transcript") })
	cx.OnKey("mod+3", func() { a.selectReaderTabFromShortcut("artifacts") })
	cx.OnKeyWith("mod+enter", core.KeyOptions{When: core.KeyAlways}, a.submitActiveComposer)
	cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, a.handleEscapeKey)
}

func (a *AppState) applicationMenu() []desktop.MenuItem {
	hasReader := a.hasReaderData()
	return []desktop.MenuItem{
		{
			Label: "MediaBrief",
			Items: []desktop.MenuItem{
				{Role: desktop.MenuAbout},
				{Separator: true},
				{Label: a.tr("设置…", "Settings…"), Shortcut: "mod+,", OnSelect: a.openSettings},
				{Separator: true},
				{Role: desktop.MenuServices},
				{Separator: true},
				{Role: desktop.MenuHide},
				{Role: desktop.MenuHideOthers},
				{Role: desktop.MenuShowAll},
				{Separator: true},
				{Role: desktop.MenuQuit},
			},
		},
		{
			Label: a.tr("文件", "File"),
			Items: []desktop.MenuItem{
				{Label: a.tr("新建会话", "New Session"), Shortcut: "mod+n", OnSelect: a.startNewSession},
				{Label: a.tr("打开音视频文件…", "Open Media File…"), Shortcut: "mod+o", OnSelect: a.pickLocalMediaFile},
				{Separator: true},
				{Role: desktop.MenuClose},
			},
		},
		{
			Label: a.tr("编辑", "Edit"),
			Items: []desktop.MenuItem{
				{Role: desktop.MenuUndo},
				{Role: desktop.MenuRedo},
				{Separator: true},
				{Role: desktop.MenuCut},
				{Role: desktop.MenuCopy},
				{Role: desktop.MenuPaste},
				{Role: desktop.MenuSelectAll},
			},
		},
		{
			Label: a.tr("视图", "View"),
			Items: []desktop.MenuItem{
				{Label: a.tr("切换侧边栏", "Toggle Sidebar"), Shortcut: "mod+\\", OnSelect: a.toggleSidebar},
				{Label: a.tr("切换阅读分栏", "Toggle Reader Pane"), Shortcut: "mod+shift+\\", Disabled: !hasReader, OnSelect: a.toggleReaderPane},
				{Separator: true},
				{Label: a.tr("摘要", "Summary"), Shortcut: "mod+1", Disabled: !hasReader, Radio: true, Checked: hasReader && a.readerTab == "summary", OnSelect: func() { a.selectReaderTabFromShortcut("summary") }},
				{Label: a.tr("逐字稿", "Transcript"), Shortcut: "mod+2", Disabled: !hasReader, Radio: true, Checked: hasReader && a.readerTab == "transcript", OnSelect: func() { a.selectReaderTabFromShortcut("transcript") }},
				{Label: a.tr("产物", "Artifacts"), Shortcut: "mod+3", Disabled: !hasReader, Radio: true, Checked: hasReader && a.readerTab == "artifacts", OnSelect: func() { a.selectReaderTabFromShortcut("artifacts") }},
				{Separator: true},
				{Label: a.tr("搜索", "Find"), Shortcut: "mod+f", OnSelect: a.focusSearch},
				{Separator: true},
				{
					Label: a.tr("外观", "Appearance"),
					Items: []desktop.MenuItem{
						{Label: a.tr("跟随系统", "System"), Radio: true, Checked: a.settings.Theme == "system", OnSelect: func() { a.setTheme("system") }},
						{Label: a.tr("浅色", "Light"), Radio: true, Checked: a.settings.Theme == "light", OnSelect: func() { a.setTheme("light") }},
						{Label: a.tr("深色", "Dark"), Radio: true, Checked: a.settings.Theme == "dark", OnSelect: func() { a.setTheme("dark") }},
					},
				},
				{Separator: true},
				{Role: desktop.MenuToggleFullScreen},
			},
		},
		{
			Label: a.tr("窗口", "Window"),
			Items: []desktop.MenuItem{
				{Role: desktop.MenuMinimize},
				{Role: desktop.MenuZoom},
				{Separator: true},
				{Role: desktop.MenuBringAllToFront},
			},
		},
	}
}

func isSessionBusy(status contracts.SessionStatus) bool {
	return status == contracts.StatusExploring || status == contracts.StatusTranscribing || status == contracts.StatusSummarizing
}

func region(cx *core.Scope, key func() string, build func(cx *core.Scope) core.Node) core.Node {
	k := core.NewMemo(cx, key)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		k.Get()
		var node core.Node
		cx.Untrack(func() { node = build(cx) })
		return node
	})
}

func (a *AppState) root(cx *core.Scope) core.Node {
	a.attach(cx)
	cx.SetTheme(MediaBriefTheme())
	cx.SetAppearance(themeAppearance(a.settings.Theme))

	cx.Effect(func() {
		a.track()
		if a.sidebarOpen != nil {
			_ = a.sidebarOpen.Get()
		}
		menu := a.applicationMenu()
		cx.Untrack(func() {
			desktop.SetApplicationMenu(cx, menu)
		})
	})

	return region(cx, func() string {
		a.track()
		return a.settings.UILanguage
	}, func(cx *core.Scope) core.Node {
		mainPane := region(cx, func() string {
			a.track()
			if a.activeSessionID == "" {
				return "empty"
			}
			return "workspace:" + a.activeSessionID
		}, func(cx *core.Scope) core.Node {
			if a.activeSessionID == "" {
				return a.emptyView(cx)
			}
			return a.workspaceSplitView(cx)
		})

		shell := ui.SidebarShell{
			Variant:        ui.SidebarShellPlain,
			TestID:         "app-root",
			Open:           a.sidebarOpen.Get,
			OnOpenChange:   a.setSidebarOpen,
			ToggleLabel:    a.tr("切换侧边栏", "Toggle sidebar"),
			Width:          a.sidebarWidth.Get,
			OnWidthChange:  a.sidebarWidth.Set,
			DefaultWidth:   defaultSidebarWidth,
			MinWidth:       200,
			MaxWidth:       340,
			ResizeLabel:    a.tr("调整侧边栏宽度", "Resize sidebar"),
			SidebarActions: a.sidebarActions(cx),
			Sidebar:        []core.Node{a.sidebarContent(cx)},
			SidebarFooter:  a.sidebarFooter(cx),
			Header:         []core.Node{a.workspaceHeader(cx)},
			Actions:        a.workspaceHeaderActions(cx),
			Content:        []core.Node{mainPane},
		}

		return core.Group{
			shell,
			a.settingsDialog(cx),
			a.deleteSessionDialog(cx),
			ui.Toasts{
				Toaster:    a.toasts,
				Placement:  ui.ToastBottomEnd,
				CloseLabel: a.tr("关闭", "Close"),
			},
		}
	})
}

func (a *AppState) workspaceSplitView(cx *core.Scope) core.Node {
	colors := themeOf(cx)
	readerVisible := func() bool {
		a.track()
		return a.isReaderVisible()
	}

	split := ui.ResizablePanelGroup{
		Axis:        base.Horizontal,
		TestID:      "workspace-split",
		HandleLabel: a.tr("调整对话与阅读分栏宽度", "Resize chat and reader panes"),
		Style:       ui.FillRest,
		Panels: []base.ResizablePanel{
			{
				TestID:  "workspace-chat-panel",
				MinSize: 320,
				Size: func() core.Points {
					a.track()
					if a.isReaderVisible() {
						return a.chatSplitWidth
					}
					return 0
				},
				OnResize: func(sz core.Points) {
					if sz > 0 {
						a.chatSplitWidth = sz
					}
				},
				Style: core.Style{
					Height:    core.Pct(100),
					MinHeight: core.Pt(0),
					Overflow:  core.Hidden,
				},
				Children: []core.Node{a.chatPane(cx)},
			},
			{
				TestID:  "workspace-reader-panel",
				Visible: readerVisible,
				MinSize: 380,
				Style: core.Style{
					Height:    core.Pct(100),
					MinHeight: core.Pt(0),
					Overflow:  core.Hidden,
				},
				Children: []core.Node{
					core.Show{
						When: readerVisible,
						Then: func(cx *core.Scope) core.Node {
							return a.readerPane(cx)
						},
					},
				},
			},
		},
	}

	return core.View{
		TestID: "workspace-split-frame",
		Style:  ui.FillRest.Merge(core.Style{Borders: core.Edges{Top: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: colors.Border()}
		},
		Children: []core.Node{split},
	}
}
