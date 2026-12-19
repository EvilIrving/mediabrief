package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/modelcatalog"
	agio "github.com/nsgo-dev/nsgo-agio"
	"github.com/nsgo-dev/nsgo-agio/agent"
	"github.com/nsgo-dev/nsgo-agio/agent/builtin"
	"github.com/nsgo-dev/nsgo-agio/naming"
	"github.com/nsgo-dev/nsgo-agio/quota"
	"github.com/nsgo-dev/nsgo-agio/transcript"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func init() {
	agent.Client = agent.ClientInfo{
		Name:    "mediabrief",
		Title:   "MediaBrief",
		Version: "1",
	}
}

func presetDisplayName(providerID string) string {
	if spec, ok := contracts.BuiltinPresetByID(providerID); ok {
		return spec.NameEN
	}
	if providerID == "" {
		return "Custom"
	}
	return strings.ToUpper(providerID[:1]) + providerID[1:]
}

func sanitizeSettingsModels(s *contracts.Settings, cat *modelcatalog.Catalog) {
	if s == nil {
		return
	}
	if cat == nil {
		cat = modelcatalog.Default()
	}
	s.LLMModel = modelcatalog.CleanModelID(s.LLMModel)
	for pid, prof := range s.LLMProviders {
		prof.Model = modelcatalog.CleanModelID(prof.Model)
		if len(prof.Models) > 0 {
			prof.Models = cat.FilterModelIDs(pid, prof.Models, time.Time{})
		}
		s.LLMProviders[pid] = prof
	}
}

func builtinModelsFromSettings(s contracts.Settings) []builtin.ModelConfig {
	return builtinModelsFromSettingsWithCatalog(s, modelcatalog.Default())
}

func builtinModelsFromSettingsWithCatalog(s contracts.Settings, cat *modelcatalog.Catalog) []builtin.ModelConfig {
	if cat == nil {
		cat = modelcatalog.Default()
	}
	s = s.Clone()
	contracts.NormalizeLLMSettings(&s)
	sanitizeSettingsModels(&s, cat)
	s.SyncActiveProfiles()

	var out []builtin.ModelConfig
	for _, preset := range contracts.BuiltinProviderPresets() {
		pid := preset.ID
		prof, ok := s.LLMProviders[pid]
		if !ok || strings.TrimSpace(prof.APIKey) == "" {
			continue
		}
		baseURL := strings.TrimSpace(prof.BaseURL)
		if baseURL == "" {
			baseURL = preset.BaseURL
		}
		proto := strings.TrimSpace(prof.Protocol)
		if proto == "" {
			proto = preset.Protocol
		}
		if proto == "" {
			proto = string(builtin.APIChat)
		}

		var modelIDs []string
		addModel := func(m string) {
			m = modelcatalog.CleanModelID(m)
			if m != "" && !slices.Contains(modelIDs, m) {
				modelIDs = append(modelIDs, m)
			}
		}
		addModel(prof.Model)
		if len(prof.Models) > 0 {
			for _, m := range prof.Models {
				addModel(m)
			}
		} else {
			for _, m := range preset.Models {
				addModel(m)
			}
		}
		if len(modelIDs) == 0 && preset.DefaultModel != "" {
			addModel(preset.DefaultModel)
		}
		if pid != "custom" && len(modelIDs) > modelcatalog.MaxModelsPerVendor {
			modelIDs = modelIDs[:modelcatalog.MaxModelsPerVendor]
		}

		for _, mid := range modelIDs {
			efforts := slices.Clone(builtin.DefaultEfforts)
			defEffort := strings.TrimSpace(prof.ReasoningEffort)
			if defEffort != "" && !slices.Contains(efforts, defEffort) {
				defEffort = ""
			}
			provLabel := presetDisplayName(pid)
			if pid == "custom" {
				if v := modelcatalog.CanonicalVendor(mid, "", ""); v != "" {
					provLabel = modelcatalog.VendorDisplayName(v)
				}
			}
			out = append(out, builtin.ModelConfig{
				ID:            pid + "/" + mid,
				Name:          mid,
				Provider:      provLabel,
				API:           builtin.API(proto),
				BaseURL:       baseURL,
				APIKey:        strings.TrimSpace(prof.APIKey),
				Model:         mid,
				ContextWindow: cat.ResolveContextWindow(pid, mid),
				Efforts:       efforts,
				DefaultEffort: defEffort,
				Images:        true,
			})
		}
	}
	return out
}

func namingProviderFromSettings(s contracts.Settings) (naming.Provider, bool) {
	s = s.Clone()
	contracts.NormalizeLLMSettings(&s)
	s.SyncActiveProfiles()

	titleLang := "zh-Hans"
	if s.UILanguage == "en" {
		titleLang = "en"
	}
	client := proxyHTTPClient(s.ProxyURL, 15*time.Second)

	check := func(prof contracts.LLMProviderProfile, preset contracts.LLMProviderSpec) (naming.Provider, bool) {
		key := strings.TrimSpace(prof.APIKey)
		model := firstNonEmptyStr(prof.Model, preset.DefaultModel)
		proto := firstNonEmptyStr(prof.Protocol, preset.Protocol)
		if key == "" || model == "" || strings.EqualFold(proto, "anthropic") {
			return naming.Provider{}, false
		}
		baseURL := firstNonEmptyStr(prof.BaseURL, preset.BaseURL)
		return naming.Provider{
			BaseURL:       baseURL,
			APIKey:        key,
			Model:         model,
			TitleLanguage: titleLang,
			Client:        client,
		}, true
	}

	if activePreset, ok := contracts.BuiltinPresetByID(s.LLMProvider); ok {
		if p, ok := check(s.LLMProviders[s.LLMProvider], activePreset); ok {
			return p, true
		}
	}
	for _, preset := range contracts.BuiltinProviderPresets() {
		if preset.ID == "anthropic" {
			continue
		}
		if p, ok := check(s.LLMProviders[preset.ID], preset); ok {
			return p, true
		}
	}
	return naming.Provider{}, false
}

func isLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func proxyFuncForURL(proxyURLFn func() string) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if req != nil && req.URL != nil && isLoopbackHostname(req.URL.Hostname()) {
			return nil, nil
		}
		if proxyURLFn != nil {
			if raw := strings.TrimSpace(proxyURLFn()); raw != "" {
				if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" {
					return parsed, nil
				}
			}
		}
		return http.ProxyFromEnvironment(req)
	}
}

func proxyHTTPClient(proxyURL string, timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = proxyFuncForURL(func() string { return proxyURL })
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
}

func dynamicStreamingHTTPClient(proxyURLFn func() string) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = proxyFuncForURL(proxyURLFn)
	tr.ResponseHeaderTimeout = 90 * time.Second
	return &http.Client{
		Transport: tr,
	}
}

func envWithProxy(baseEnv []string, proxyURL string) []string {
	raw := strings.TrimSpace(proxyURL)
	if raw == "" {
		return slices.Clone(baseEnv)
	}
	proxyKeys := map[string]bool{
		"HTTP_PROXY":  true,
		"HTTPS_PROXY": true,
		"ALL_PROXY":   true,
		"http_proxy":  true,
		"https_proxy": true,
		"all_proxy":   true,
	}
	var existingNoProxy string
	out := make([]string, 0, len(baseEnv)+8)
	for _, kv := range baseEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			out = append(out, kv)
			continue
		}
		if proxyKeys[k] {
			continue
		}
		if strings.EqualFold(k, "NO_PROXY") {
			if existingNoProxy == "" {
				existingNoProxy = v
			}
			continue
		}
		out = append(out, kv)
	}
	noProxyParts := []string{"127.0.0.1", "localhost", "::1"}
	for _, part := range strings.Split(existingNoProxy, ",") {
		p := strings.TrimSpace(part)
		if p != "" && !slices.Contains(noProxyParts, p) {
			noProxyParts = append(noProxyParts, p)
		}
	}
	noProxyVal := strings.Join(noProxyParts, ",")
	out = append(out,
		"HTTP_PROXY="+raw,
		"HTTPS_PROXY="+raw,
		"ALL_PROXY="+raw,
		"http_proxy="+raw,
		"https_proxy="+raw,
		"all_proxy="+raw,
		"NO_PROXY="+noProxyVal,
		"no_proxy="+noProxyVal,
	)
	return out
}

func listRemoteModels(ctx context.Context, s contracts.Settings) ([]string, error) {
	return listRemoteModelsWithCatalog(ctx, s, modelcatalog.Default(), true)
}

func listRemoteModelsWithCatalog(ctx context.Context, s contracts.Settings, cat *modelcatalog.Catalog, allowCatalogFallback bool) ([]string, error) {
	if cat == nil {
		cat = modelcatalog.Default()
	}
	contracts.NormalizeLLMSettings(&s)
	pid := strings.ToLower(strings.TrimSpace(s.LLMProvider))
	key := strings.TrimSpace(s.LLMAPIKey)
	baseURL := strings.TrimRight(strings.TrimSpace(s.LLMBaseURL), "/")
	proto := strings.ToLower(strings.TrimSpace(s.LLMProtocol))
	client := proxyHTTPClient(s.ProxyURL, 15*time.Second)

	isLocalCustom := false
	if parsed, err := url.Parse(baseURL); err == nil && isLoopbackHostname(parsed.Hostname()) {
		isLocalCustom = true
	}

	catalogFallback := func() ([]string, bool) {
		if pid == "" || pid == "custom" {
			return nil, false
		}
		_ = cat.Sync(ctx)
		top := cat.ProviderTopModels(pid, time.Time{})
		if len(top) == 0 {
			return nil, false
		}
		ids := make([]string, 0, len(top))
		for _, m := range top {
			ids = append(ids, m.ID)
		}
		return ids, true
	}

	if key == "" && !isLocalCustom {
		if allowCatalogFallback {
			if ids, ok := catalogFallback(); ok {
				return ids, nil
			}
		}
		if proto == "anthropic" {
			return nil, errors.New("请先填写 Anthropic API Key")
		}
		return nil, errors.New("请先填写 API Key")
	}

	var endpoint string
	isNativeGemini := strings.Contains(strings.ToLower(baseURL), "generativelanguage.googleapis.com") &&
		!strings.Contains(strings.ToLower(baseURL), "/openai")
	switch {
	case proto == "anthropic":
		if baseURL == "" {
			baseURL = builtin.DefaultAnthropicBaseURL
		}
		endpoint = strings.TrimSuffix(baseURL, "/v1") + "/v1/models"
	case isNativeGemini:
		endpoint = strings.TrimSuffix(baseURL, "/models") + "/models?pageSize=100"
	default:
		if baseURL == "" {
			baseURL = builtin.DefaultBaseURL
		}
		endpoint = strings.TrimSuffix(baseURL, "/chat/completions") + "/models"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, sanitizeErrSecret(err, key)
	}
	req.Header.Set("Accept", "application/json")
	switch {
	case proto == "anthropic":
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	case isNativeGemini:
		if key != "" {
			req.Header.Set("x-goog-api-key", key)
		}
	default:
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, sanitizeErrSecret(err, key)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusNotFound && allowCatalogFallback {
		if ids, ok := catalogFallback(); ok {
			return ids, nil
		}
	}
	if resp.StatusCode/100 != 2 {
		return nil, sanitizeErrSecret(fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))), key)
	}

	rawModels, err := decodeModelListPayload(body)
	if err != nil {
		return nil, err
	}
	if len(rawModels) == 0 {
		return nil, errors.New("接口未返回可用模型")
	}

	filtered := cat.FilterVendorModels(pid, rawModels, time.Time{})
	ids := make([]string, 0, len(filtered))
	for _, m := range filtered {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

func decodeModelListPayload(body []byte) ([]contracts.LLMModelInfo, error) {
	var parsed struct {
		Data []struct {
			ID        string `json:"id"`
			Name      string `json:"display_name"`
			Created   int64  `json:"created"`
			CreatedAt string `json:"created_at"`
		} `json:"data"`
		Models []struct {
			ID                         string   `json:"id"`
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName"`
			InputTokenLimit            int      `json:"inputTokenLimit"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &parsed); err != nil {
		return nil, fmt.Errorf("decode models list: %w", err)
	}
	var out []contracts.LLMModelInfo
	for _, item := range parsed.Data {
		id := modelcatalog.CleanModelID(item.ID)
		if id == "" {
			continue
		}
		created := item.Created
		if created == 0 && strings.TrimSpace(item.CreatedAt) != "" {
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(item.CreatedAt)); err == nil {
				created = t.UTC().Unix()
			}
		}
		out = append(out, contracts.LLMModelInfo{
			ID:        id,
			Name:      strings.TrimSpace(item.Name),
			CreatedAt: created,
		})
	}
	for _, item := range parsed.Models {
		if len(item.SupportedGenerationMethods) > 0 && !slices.Contains(item.SupportedGenerationMethods, "generateContent") {
			continue
		}
		id := modelcatalog.CleanModelID(firstNonEmptyStr(item.ID, item.Name))
		if id == "" {
			continue
		}
		out = append(out, contracts.LLMModelInfo{
			ID:            id,
			Name:          strings.TrimSpace(item.DisplayName),
			ContextWindow: item.InputTokenLimit,
		})
	}
	return out, nil
}

func testModelEndpoint(ctx context.Context, s contracts.Settings) (string, error) {
	contracts.NormalizeLLMSettings(&s)
	key := strings.TrimSpace(s.LLMAPIKey)
	if key == "" {
		return "", errors.New("请先填写 API Key")
	}
	if models, err := listRemoteModels(ctx, s); err == nil && len(models) > 0 {
		cur := strings.TrimSpace(s.LLMModel)
		if cur != "" && slices.Contains(models, cur) {
			return fmt.Sprintf("连接正常 · %s（共 %d 个模型）", cur, len(models)), nil
		}
		return fmt.Sprintf("连接正常 · 可用 %d 个模型", len(models)), nil
	}
	return probeModelCompletion(ctx, s, key)
}

func probeModelCompletion(ctx context.Context, s contracts.Settings, key string) (string, error) {
	client := proxyHTTPClient(s.ProxyURL, 15*time.Second)
	proto := strings.ToLower(strings.TrimSpace(s.LLMProtocol))
	baseURL := strings.TrimRight(strings.TrimSpace(s.LLMBaseURL), "/")
	model := modelcatalog.CleanModelID(firstNonEmptyStr(s.LLMModel, "gpt-6.3-astra"))

	endpoint := strings.TrimSuffix(firstNonEmptyStr(baseURL, builtin.DefaultBaseURL), "/chat/completions") + "/chat/completions"
	if proto == "anthropic" {
		endpoint = strings.TrimSuffix(firstNonEmptyStr(baseURL, builtin.DefaultAnthropicBaseURL), "/v1") + "/v1/messages"
	}

	payload, _ := json.Marshal(map[string]any{
		"model":      model,
		"max_tokens": 4,
		"messages":   []map[string]string{{"role": "user", "content": "ping"}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", sanitizeErrSecret(err, key)
	}
	req.Header.Set("Content-Type", "application/json")
	if proto == "anthropic" {
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", sanitizeErrSecret(err, key)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		return "连接正常 · " + model, nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return "", sanitizeErrSecret(fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw))), key)
}

func sanitizeErrSecret(err error, secret string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if s := strings.TrimSpace(secret); len(s) >= 4 {
		msg = strings.ReplaceAll(msg, s, "***")
	}
	return errors.New(msg)
}

func formatMediaInitialPrompt(sess contracts.Session, userText, localFile string) (string, []string) {
	langName := map[string]string{
		"zh": "中文 (zh)",
		"en": "English (en)",
		"ja": "日本語 (ja)",
		"ko": "한국어 (ko)",
	}[sess.OutputLanguage]
	if langName == "" {
		langName = firstNonEmptyStr(sess.OutputLanguage, "中文 (zh)")
	}
	modeDesc := "standard（标准结构化摘要：核心结论、带时间锚点章节脉络、关键论据与要点）"
	if sess.SummaryMode == "two_step" {
		modeDesc = "two_step（两步精读摘要：先提取高密度事实与数据，再输出核心结论、论证主线、带时间锚点分段精读、关键原话与数据）"
	}

	var sb strings.Builder
	if strings.TrimSpace(userText) != "" {
		sb.WriteString(strings.TrimSpace(userText))
		sb.WriteString("\n\n")
	} else if localFile != "" {
		fmt.Fprintf(&sb, "请转录、校对并整理本地文件：%s\n\n", filepath.Base(localFile))
	}
	sb.WriteString("会话整理参数（请直接调用 mediabrief MCP 工具执行）：\n")
	if sess.SourceURL != "" {
		fmt.Fprintf(&sb, "- 媒体链接：%s\n", sess.SourceURL)
	}
	if localFile != "" {
		fmt.Fprintf(&sb, "- 本地文件路径：%s\n", localFile)
	}
	fmt.Fprintf(&sb, "- 输出语言：%s\n", langName)
	fmt.Fprintf(&sb, "- 摘要模式：%s\n", modeDesc)
	sb.WriteString("- 流程要求：先获取字幕或本地语音转录文稿，若遇站点登录限制立即调用 request_user_action 暂停等待用户授权；拿到文稿后用 read_transcript 检查同音错词与专有名词，通过 web_batch_search / web_search 查证并用 apply_transcript_edits 写入修正与术语表；最后调用 save_summary 保存结构化摘要与归档文件。")
	return sb.String(), nil
}

func normalizeMediaToolName(raw string) string {
	name := strings.TrimSpace(raw)
	for _, prefix := range []string{"mcp__mediabrief__", "mediabrief__", "mediabrief:", "mediabrief."} {
		if strings.HasPrefix(strings.ToLower(name), prefix) {
			name = name[len(prefix):]
			break
		}
	}
	return name
}

type mediaToolDisplay struct {
	Canonical string
	Action    string
	Icon      func() *core.SVG
	IsDomain  bool
}

func describeMediaTool(rawTool string, uiLang string) mediaToolDisplay {
	tr := func(zh, en string) string {
		if uiLang == "en" {
			return en
		}
		return zh
	}
	clean := normalizeMediaToolName(rawTool)
	switch strings.ToLower(clean) {
	case "get_session_context":
		return mediaToolDisplay{Canonical: "get_session_context", Action: tr("读取会话参数", "Read session context"), Icon: lucide.SlidersHorizontal, IsDomain: true}
	case "probe_url":
		return mediaToolDisplay{Canonical: "probe_url", Action: tr("探查媒体源", "Probe media source"), Icon: lucide.Compass, IsDomain: true}
	case "fetch_subtitles":
		return mediaToolDisplay{Canonical: "fetch_subtitles", Action: tr("提取字幕轨", "Extract subtitles"), Icon: lucide.Captions, IsDomain: true}
	case "download_audio":
		return mediaToolDisplay{Canonical: "download_audio", Action: tr("下载音轨并转码", "Download audio"), Icon: lucide.Download, IsDomain: true}
	case "transcribe_local":
		return mediaToolDisplay{Canonical: "transcribe_local", Action: tr("本地语音转录", "Transcribe speech"), Icon: lucide.AudioLines, IsDomain: true}
	case "read_text_file":
		return mediaToolDisplay{Canonical: "read_text_file", Action: tr("读取本地文稿", "Read local file"), Icon: lucide.FileText, IsDomain: true}
	case "update_ytdlp":
		return mediaToolDisplay{Canonical: "update_ytdlp", Action: tr("更新 yt-dlp", "Update yt-dlp"), Icon: lucide.RefreshCw, IsDomain: true}
	case "run_custom_ytdlp":
		return mediaToolDisplay{Canonical: "run_custom_ytdlp", Action: tr("执行自定义提取参数", "Custom yt-dlp"), Icon: lucide.Terminal, IsDomain: true}
	case "list_cookie_browsers":
		return mediaToolDisplay{Canonical: "list_cookie_browsers", Action: tr("检测本机浏览器凭证", "Detect cookie browsers"), Icon: lucide.Globe, IsDomain: true}
	case "request_user_action":
		return mediaToolDisplay{Canonical: "request_user_action", Action: tr("等待用户授权选择", "Request user choice"), Icon: lucide.KeyRound, IsDomain: true}
	case "web_search", "web_batch_search":
		return mediaToolDisplay{Canonical: clean, Action: tr("联网查证专有名词", "Verify terms online"), Icon: lucide.Search, IsDomain: true}
	case "web_extract":
		return mediaToolDisplay{Canonical: "web_extract", Action: tr("核对参考网页正文", "Read reference page"), Icon: lucide.BookOpen, IsDomain: true}
	case "search_sub_domains":
		return mediaToolDisplay{Canonical: "search_sub_domains", Action: tr("检索垂直领域目录", "Inspect search domains"), Icon: lucide.Layers, IsDomain: true}
	case "read_transcript":
		return mediaToolDisplay{Canonical: "read_transcript", Action: tr("审阅时间轴文稿", "Inspect transcript"), Icon: lucide.FileSearch, IsDomain: true}
	case "apply_transcript_edits":
		return mediaToolDisplay{Canonical: "apply_transcript_edits", Action: tr("修订同音词与术语表", "Proofread transcript"), Icon: lucide.FilePen, IsDomain: true}
	case "save_summary":
		return mediaToolDisplay{Canonical: "save_summary", Action: tr("写入结构化摘要与归档", "Save summary & artifacts"), Icon: lucide.FileCheck, IsDomain: true}
	case "bash":
		return mediaToolDisplay{Canonical: "bash", Action: tr("运行命令", "Run command"), Icon: lucide.Terminal}
	case "read":
		return mediaToolDisplay{Canonical: "read", Action: tr("读取文件", "Read file"), Icon: lucide.FileText}
	case "edit", "write":
		return mediaToolDisplay{Canonical: clean, Action: tr("写入文件", "Edit file"), Icon: lucide.FilePen}
	default:
		return mediaToolDisplay{Canonical: clean, Action: clean, Icon: lucide.Wrench}
	}
}

func toAgioEarlier(in []contracts.AgioSessionRef) []agio.Session {
	if len(in) == 0 {
		return nil
	}
	out := make([]agio.Session, 0, len(in))
	for _, item := range in {
		if item.Tool != "" && item.Cursor != "" {
			out = append(out, agio.Session{Tool: agent.Tool(item.Tool), Cursor: item.Cursor})
		}
	}
	return out
}

func fromAgioEarlier(in []agio.Session) []contracts.AgioSessionRef {
	if len(in) == 0 {
		return nil
	}
	out := make([]contracts.AgioSessionRef, 0, len(in))
	for _, item := range in {
		out = append(out, contracts.AgioSessionRef{Tool: string(item.Tool), Cursor: item.Cursor})
	}
	return out
}

func disabledToolsFromSettings(s contracts.Settings) []agent.Tool {
	var out []agent.Tool
	for _, raw := range s.AgioDisabledAgents {
		t := agent.Tool(strings.TrimSpace(raw))
		if t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

type filteredAgioBackend struct {
	inner         agio.Backend
	cat           *modelcatalog.Catalog
	stopSyncWatch func()

	mu            sync.Mutex
	syncedDropped map[string]bool
}

func newFilteredAgioBackend(inner agio.Backend, cat *modelcatalog.Catalog) *filteredAgioBackend {
	if cat == nil {
		cat = modelcatalog.Default()
	}
	fb := &filteredAgioBackend{
		inner:         inner,
		cat:           cat,
		syncedDropped: make(map[string]bool),
	}
	fb.syncDroppedModels()
	fb.stopSyncWatch = inner.Watch(fb.syncDroppedModels)
	return fb
}

func (f *filteredAgioBackend) syncDroppedModels() {
	raw := f.inner.State()
	_, dropped := f.transformState(raw)
	if len(dropped) == 0 {
		return
	}
	var toDisable []string
	f.mu.Lock()
	for _, key := range dropped {
		if !f.syncedDropped[key] {
			f.syncedDropped[key] = true
			toDisable = append(toDisable, key)
		}
	}
	f.mu.Unlock()
	if len(toDisable) > 0 {
		_ = f.inner.EnableModels(toDisable, false)
	}
}

func (f *filteredAgioBackend) transformState(st agio.State) (agio.State, []string) {
	if len(st.Tools) == 0 {
		return st, nil
	}
	tools := make([]agio.Tool, len(st.Tools))
	var allDropped []string
	for i, t := range st.Tools {
		if t.Tool != agent.Builtin && len(t.Catalog.Models) > 0 {
			filteredCat, dropped := f.cat.FilterAgentCatalog(t.Tool, t.Catalog, time.Time{})
			t.Catalog = filteredCat
			allDropped = append(allDropped, dropped...)
			if len(t.DisabledModels) > 0 {
				keptSet := make(map[string]bool, len(filteredCat.Models))
				for _, m := range filteredCat.Models {
					keptSet[m.ID] = true
				}
				var cleanDisabled []string
				for _, id := range t.DisabledModels {
					if keptSet[id] {
						cleanDisabled = append(cleanDisabled, id)
					}
				}
				t.DisabledModels = cleanDisabled
			}
		}
		tools[i] = t
	}
	st.Tools = tools
	return st, allDropped
}

func (f *filteredAgioBackend) State() agio.State {
	st, _ := f.transformState(f.inner.State())
	return st
}

func (f *filteredAgioBackend) StateSummary() agio.State {
	if sr, ok := f.inner.(agio.StateReader); ok {
		st, _ := f.transformState(sr.StateSummary())
		return st
	}
	return f.State()
}

func (f *filteredAgioBackend) ConversationTurns(id string, sinceRev uint64) (string, uint64, []*transcript.Turn, bool, bool) {
	if sr, ok := f.inner.(agio.StateReader); ok {
		return sr.ConversationTurns(id, sinceRev)
	}
	c := f.inner.State().Conversation(id)
	if c == nil {
		return "", 0, nil, false, false
	}
	return c.Dir, c.TurnsRev, c.Turns, true, true
}

func (f *filteredAgioBackend) Watch(fn func()) func()                { return f.inner.Watch(fn) }
func (f *filteredAgioBackend) Create(c agio.Create) (string, error)  { return f.inner.Create(c) }
func (f *filteredAgioBackend) Send(id string, m agio.Message) error  { return f.inner.Send(id, m) }
func (f *filteredAgioBackend) Stop(id string) error                  { return f.inner.Stop(id) }
func (f *filteredAgioBackend) Choose(id string, c agio.Choice) error { return f.inner.Choose(id, c) }
func (f *filteredAgioBackend) Remove(id string) error                { return f.inner.Remove(id) }
func (f *filteredAgioBackend) Enable(t agent.Tool, on bool) error    { return f.inner.Enable(t, on) }
func (f *filteredAgioBackend) RefreshQuota(p quota.Provider)         { f.inner.RefreshQuota(p) }

func (f *filteredAgioBackend) Discover() {
	f.mu.Lock()
	clear(f.syncedDropped)
	f.mu.Unlock()
	f.inner.Discover()
}

func (f *filteredAgioBackend) EnableModels(keys []string, on bool) error {
	return f.inner.EnableModels(keys, on)
}

func (f *filteredAgioBackend) CancelQueued(id, messageID string) error {
	if qc, ok := f.inner.(agio.QueueController); ok {
		return qc.CancelQueued(id, messageID)
	}
	return nil
}

func (f *filteredAgioBackend) LoadHistory(id string) {
	if hc, ok := f.inner.(agio.HistoryController); ok {
		hc.LoadHistory(id)
	}
}

func (f *filteredAgioBackend) UnloadHistory(id string) {
	if hc, ok := f.inner.(agio.HistoryController); ok {
		hc.UnloadHistory(id)
	}
}

func (f *filteredAgioBackend) Close() error {
	if f.stopSyncWatch != nil {
		f.stopSyncWatch()
	}
	return f.inner.Close()
}
