package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

// ErrorKind classifies actionable media acquisition failures so the Agent can
// decide whether to retry with different flags, run `yt-dlp -U`, or ask the
// user for browser cookies.
type ErrorKind string

const (
	ErrKindNone            ErrorKind = ""
	ErrKindNeedCookie      ErrorKind = "need_cookie"
	ErrKindRateLimited     ErrorKind = "rate_limited"
	ErrKindGeoBlocked      ErrorKind = "geo_blocked"
	ErrKindUnsupported     ErrorKind = "unsupported"
	ErrKindNeedYTDLPUpdate ErrorKind = "need_ytdlp_update"
	ErrKindUnavailable     ErrorKind = "unavailable"
	ErrKindNetwork         ErrorKind = "network"
	ErrKindToolMissing     ErrorKind = "tool_missing"
	ErrKindNoSubtitles     ErrorKind = "no_subtitles"
	ErrKindUnknown         ErrorKind = "unknown"
)

// MediaError wraps subprocess/extractor errors with structured Agent classification.
type MediaError struct {
	Kind      ErrorKind `json:"kind"`
	Platform  string    `json:"platform,omitempty"`
	Message   string    `json:"message"`
	Hint      string    `json:"hint,omitempty"`
	RawStderr string    `json:"raw_stderr,omitempty"`
	Err       error     `json:"-"`
}

func (e *MediaError) Error() string {
	if e == nil {
		return ""
	}
	if e.Kind != "" {
		return fmt.Sprintf("[%s] %s", e.Kind, e.Message)
	}
	return e.Message
}

func (e *MediaError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// YTDLPOptions configures cookies, proxy, subtitle language preference, and extra flags.
type YTDLPOptions struct {
	CookieBrowser  string
	CookieFile     string
	ProxyURL       string
	PreferredLangs []string // e.g., ["zh-Hans", "zh-CN", "zh", "en"]
	ExtraArgs      []string
	Timeout        time.Duration
	JSRuntimePath  string // Optional override for deno binary path
}

// SubtitleTrack describes one available subtitle language returned by ProbeURL.
type SubtitleTrack struct {
	Lang    string   `json:"lang"`
	Auto    bool     `json:"auto"`
	Formats []string `json:"formats,omitempty"`
}

// ProbeResult captures lightweight metadata from `yt-dlp --dump-single-json`.
type ProbeResult struct {
	URL             string          `json:"url"`
	ID              string          `json:"id"`
	Platform        string          `json:"platform"`
	Extractor       string          `json:"extractor"`
	Title           string          `json:"title"`
	Channel         string          `json:"channel,omitempty"`
	DurationSec     float64         `json:"duration_sec,omitempty"`
	Language        string          `json:"language,omitempty"`
	ManualSubtitles []SubtitleTrack `json:"manual_subtitles,omitempty"`
	AutoSubtitles   []SubtitleTrack `json:"auto_subtitles,omitempty"`
	HasSubtitles    bool            `json:"has_subtitles"`
}

// Client coordinates yt-dlp, ffmpeg, and deno via a Toolkit instance.
type Client struct {
	Toolkit *Toolkit
	RunFn   func(ctx context.Context, name string, args []string, opts ExecOptions) (ExecResult, error)
}

// NewClient creates a media Client backed by tk (or a default Toolkit when nil).
func NewClient(tk *Toolkit) *Client {
	if tk == nil {
		tk = NewToolkit("")
	}
	return &Client{Toolkit: tk}
}

var defaultClient = NewClient(nil)

// DefaultClient returns a package-level Client backed by ~/.mediabrief/tools.
func DefaultClient() *Client {
	return defaultClient
}

func (c *Client) run(ctx context.Context, name string, args []string, opts ExecOptions) (ExecResult, error) {
	if c != nil && c.RunFn != nil {
		return c.RunFn(ctx, name, args, opts)
	}
	return RunCommand(ctx, name, args, opts)
}

func (c *Client) toolkit() *Toolkit {
	if c != nil && c.Toolkit != nil {
		return c.Toolkit
	}
	return NewToolkit("")
}

func (c *Client) requireYTDLP() (string, error) {
	st := c.toolkit().Lookup(ToolYTDLP)
	if !st.Installed {
		return "", &MediaError{
			Kind:    ErrKindToolMissing,
			Message: "yt-dlp binary is not installed",
			Hint:    "Run Toolkit.Ensure(ctx, media.ToolYTDLP, ...) to download the standalone yt-dlp binary.",
		}
	}
	return st.Path, nil
}

// DetectPlatform normalizes a URL or yt-dlp extractor name into a canonical platform ID.
func DetectPlatform(rawURL, extractor string) string {
	ext := strings.ToLower(strings.TrimSpace(extractor))
	switch {
	case strings.Contains(ext, "youtube"):
		return "youtube"
	case strings.Contains(ext, "bilibili"):
		return "bilibili"
	case strings.Contains(ext, "xiaoyuzhou"):
		return "xiaoyuzhou"
	case strings.Contains(ext, "tiktok"):
		return "tiktok"
	}

	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err == nil && u.Host != "" {
		host := strings.ToLower(u.Hostname())
		switch {
		case host == "youtu.be" || strings.HasSuffix(host, ".youtube.com") || host == "youtube.com":
			return "youtube"
		case host == "b23.tv" || strings.HasSuffix(host, ".bilibili.com") || host == "bilibili.com":
			return "bilibili"
		case strings.HasSuffix(host, ".xiaoyuzhoufm.com") || host == "xiaoyuzhoufm.com":
			return "xiaoyuzhou"
		case strings.HasSuffix(host, ".tiktok.com") || host == "tiktok.com" || host == "vm.tiktok.com":
			return "tiktok"
		}
	}
	return "generic"
}

// ClassifyYTDLPError inspects yt-dlp stderr and classifies the failure into an
// actionable ErrorKind for the Agent.
func ClassifyYTDLPError(stderr, rawURL string) *MediaError {
	platform := DetectPlatform(rawURL, "")
	low := strings.ToLower(stderr)
	summary := extractYTDLPErrorLine(stderr)
	if summary == "" {
		summary = "yt-dlp command failed"
	}

	// 1. Unsupported URL
	if strings.Contains(low, "unsupported url") || strings.Contains(low, "no suitable extractor") {
		return &MediaError{
			Kind:      ErrKindUnsupported,
			Platform:  platform,
			Message:   summary,
			Hint:      "This URL is not supported by yt-dlp extractors. Try downloading the media locally or providing a direct audio/video URL.",
			RawStderr: stderr,
		}
	}

	// 2. Explicit yt-dlp extractor / JS challenge / nsig breakage -> suggest `yt-dlp -U`
	if strings.Contains(low, "nsig extraction failed") ||
		strings.Contains(low, "signature extraction failed") ||
		strings.Contains(low, "unable to extract") ||
		strings.Contains(low, "please update yt-dlp") ||
		strings.Contains(low, "yt-dlp -u") ||
		strings.Contains(low, "n challenge solving failed") ||
		strings.Contains(low, "ejs") && strings.Contains(low, "challenge") {
		return &MediaError{
			Kind:      ErrKindNeedYTDLPUpdate,
			Platform:  platform,
			Message:   summary,
			Hint:      "Run yt-dlp -U (Toolkit.UpdateYTDLP) and ensure deno is installed for YouTube JS challenges.",
			RawStderr: stderr,
		}
	}

	// 3. Rate limiting (HTTP 429 / Too Many Requests)
	if strings.Contains(low, "http error 429") ||
		strings.Contains(low, "too many requests") ||
		strings.Contains(low, "rate limit") ||
		strings.Contains(low, "rate-limit") ||
		strings.Contains(low, "temporarily blocked") ||
		strings.Contains(low, "quota exceeded") {
		return &MediaError{
			Kind:      ErrKindRateLimited,
			Platform:  platform,
			Message:   summary,
			Hint:      "The platform rate-limited requests. Retry after a short pause, switch proxy, or supply authenticated cookies.",
			RawStderr: stderr,
		}
	}

	// 4. Geo-blocking / regional copyright restriction
	if strings.Contains(low, "available in your country") ||
		strings.Contains(low, "available in your region") ||
		strings.Contains(low, "geo-restricted") ||
		strings.Contains(low, "geoblocked") ||
		strings.Contains(low, "region-locked") ||
		strings.Contains(low, "blocked it in your country") ||
		strings.Contains(low, "地区限制") ||
		strings.Contains(low, "版权限制") ||
		strings.Contains(low, "仅限") {
		return &MediaError{
			Kind:      ErrKindGeoBlocked,
			Platform:  platform,
			Message:   summary,
			Hint:      "Content is geo-restricted. Configure a ProxyURL in settings to access from an allowed region.",
			RawStderr: stderr,
		}
	}

	// 5. Cookie / Authentication / Bot Verification / 401 / 403 / Bilibili 412
	if strings.Contains(low, "sign in to confirm") ||
		strings.Contains(low, "not a bot") ||
		strings.Contains(low, "cookies-from-browser") ||
		strings.Contains(low, "use --cookies") ||
		strings.Contains(low, "login required") ||
		strings.Contains(low, "members-only") ||
		strings.Contains(low, "age-restricted") ||
		strings.Contains(low, "private video") ||
		strings.Contains(low, "registered users") ||
		strings.Contains(low, "http error 401") ||
		strings.Contains(low, "http error 403") ||
		strings.Contains(low, "http error 412") ||
		strings.Contains(low, "412 precondition failed") ||
		strings.Contains(low, "请先登录") ||
		strings.Contains(low, "需要登录") ||
		strings.Contains(low, "大会员") {
		return &MediaError{
			Kind:      ErrKindNeedCookie,
			Platform:  platform,
			Message:   summary,
			Hint:      "Supply browser cookies (--cookies-from-browser) or import a Netscape cookies.txt file.",
			RawStderr: stderr,
		}
	}

	// 6. Unavailable / removed content
	if strings.Contains(low, "video unavailable") ||
		strings.Contains(low, "has been removed") ||
		strings.Contains(low, "http error 404") ||
		strings.Contains(low, "this video is no longer available") {
		return &MediaError{
			Kind:      ErrKindUnavailable,
			Platform:  platform,
			Message:   summary,
			Hint:      "The media appears to have been deleted or made unavailable.",
			RawStderr: stderr,
		}
	}

	// 7. Network / TLS / DNS
	if strings.Contains(low, "timed out") ||
		strings.Contains(low, "unable to download webpage") ||
		strings.Contains(low, "connection refused") ||
		strings.Contains(low, "name or service not known") ||
		strings.Contains(low, "ssl:") ||
		strings.Contains(low, "proxyerror") {
		return &MediaError{
			Kind:      ErrKindNetwork,
			Platform:  platform,
			Message:   summary,
			Hint:      "Check network connectivity or ProxyURL settings and retry.",
			RawStderr: stderr,
		}
	}

	return &MediaError{
		Kind:      ErrKindUnknown,
		Platform:  platform,
		Message:   summary,
		Hint:      "Inspect RawStderr or retry with custom yt-dlp flags.",
		RawStderr: stderr,
	}
}

func extractYTDLPErrorLine(stderr string) string {
	lines := strings.Split(normalizeLineEndings(stderr), "\n")
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "ERROR:") {
			return strings.TrimSpace(strings.TrimPrefix(t, "ERROR:"))
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return t
		}
	}
	return ""
}

type ytdlpInfoJSON struct {
	ID                 string                       `json:"id"`
	WebpageURL         string                       `json:"webpage_url"`
	Extractor          string                       `json:"extractor"`
	ExtractorKey       string                       `json:"extractor_key"`
	Title              string                       `json:"title"`
	Channel            string                       `json:"channel"`
	Uploader           string                       `json:"uploader"`
	Duration           float64                      `json:"duration"`
	Language           string                       `json:"language"`
	Subtitles          map[string][]ytdlpSubFormat  `json:"subtitles"`
	AutomaticCaptions  map[string][]ytdlpSubFormat  `json:"automatic_captions"`
}

type ytdlpSubFormat struct {
	Ext string `json:"ext"`
}

// ProbeURL runs `yt-dlp --dump-single-json --no-warnings` to inspect platform,
// title, channel, duration, and available manual/auto subtitle languages.
func ProbeURL(ctx context.Context, rawURL string, opts YTDLPOptions) (ProbeResult, error) {
	return defaultClient.ProbeURL(ctx, rawURL, opts)
}

// ProbeURL runs `yt-dlp --dump-single-json --no-warnings` via this Client.
func (c *Client) ProbeURL(ctx context.Context, rawURL string, opts YTDLPOptions) (ProbeResult, error) {
	bin, err := c.requireYTDLP()
	if err != nil {
		return ProbeResult{}, err
	}
	args := []string{"--dump-single-json", "--no-warnings", "--skip-download", "--no-playlist"}
	args = append(args, c.buildCommonArgs(rawURL, opts)...)
	args = append(args, rawURL)

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}

	res, runErr := c.run(ctx, bin, args, ExecOptions{Timeout: timeout})
	if runErr != nil {
		me := ClassifyYTDLPError(res.Stderr, rawURL)
		me.Err = runErr
		return ProbeResult{}, me
	}

	return parseProbeJSON([]byte(res.Stdout), rawURL)
}

func parseProbeJSON(data []byte, fallbackURL string) (ProbeResult, error) {
	trimmed := strings.TrimSpace(string(data))
	// Some extractors emit multiple lines; pick the last JSON object line if needed.
	if idx := strings.Index(trimmed, "{"); idx > 0 {
		trimmed = trimmed[idx:]
	}
	var info ytdlpInfoJSON
	if err := json.Unmarshal([]byte(trimmed), &info); err != nil {
		return ProbeResult{}, fmt.Errorf("parse yt-dlp probe JSON: %w", err)
	}

	extractor := info.Extractor
	if extractor == "" {
		extractor = info.ExtractorKey
	}
	finalURL := info.WebpageURL
	if finalURL == "" {
		finalURL = fallbackURL
	}
	channel := info.Channel
	if channel == "" {
		channel = info.Uploader
	}

	manual := extractSubTracks(info.Subtitles, false)
	auto := extractSubTracks(info.AutomaticCaptions, true)

	return ProbeResult{
		URL:             finalURL,
		ID:              info.ID,
		Platform:        DetectPlatform(finalURL, extractor),
		Extractor:       extractor,
		Title:           info.Title,
		Channel:         channel,
		DurationSec:     info.Duration,
		Language:        info.Language,
		ManualSubtitles: manual,
		AutoSubtitles:   auto,
		HasSubtitles:    len(manual) > 0 || len(auto) > 0,
	}, nil
}

func extractSubTracks(m map[string][]ytdlpSubFormat, isAuto bool) []SubtitleTrack {
	if len(m) == 0 {
		return nil
	}
	langs := make([]string, 0, len(m))
	for k := range m {
		if k == "live_chat" {
			continue
		}
		langs = append(langs, k)
	}
	sort.Strings(langs)

	tracks := make([]SubtitleTrack, 0, len(langs))
	for _, lang := range langs {
		seen := make(map[string]bool)
		var exts []string
		for _, f := range m[lang] {
			if f.Ext != "" && !seen[f.Ext] {
				seen[f.Ext] = true
				exts = append(exts, f.Ext)
			}
		}
		tracks = append(tracks, SubtitleTrack{
			Lang:    lang,
			Auto:    isAuto,
			Formats: exts,
		})
	}
	return tracks
}

// FetchSubtitles downloads subtitles only via yt-dlp, parses VTT/SRT/JSON3 in
// pure Go with rolling auto-caption deduplication, and returns a normalized
// TranscriptBundle.
func FetchSubtitles(ctx context.Context, rawURL string, opts YTDLPOptions) (*contracts.TranscriptBundle, error) {
	return defaultClient.FetchSubtitles(ctx, rawURL, opts)
}

// FetchSubtitles downloads and parses subtitles via this Client.
func (c *Client) FetchSubtitles(ctx context.Context, rawURL string, opts YTDLPOptions) (*contracts.TranscriptBundle, error) {
	bin, err := c.requireYTDLP()
	if err != nil {
		return nil, err
	}

	tmpDir, err := os.MkdirTemp("", "mediabrief-subs-*")
	if err != nil {
		return nil, fmt.Errorf("create temp subtitle dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	langs := opts.PreferredLangs
	if len(langs) == 0 {
		langs = []string{"zh-Hans", "zh-CN", "zh", "zh-Hant", "en", "en-US", "en-orig"}
	}
	langArg := strings.Join(langs, ",") + ",-live_chat"

	outTpl := filepath.Join(tmpDir, "sub.%(ext)s")
	args := []string{
		"--skip-download",
		"--write-subs",
		"--write-auto-subs",
		"--write-info-json",
		"--no-playlist",
		"--no-warnings",
		"--sub-format", "json3/vtt/srt/best",
		"--sub-langs", langArg,
		"-o", outTpl,
	}
	args = append(args, c.buildCommonArgs(rawURL, opts)...)
	args = append(args, rawURL)

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}

	res, runErr := c.run(ctx, bin, args, ExecOptions{Timeout: timeout})
	if runErr != nil {
		me := ClassifyYTDLPError(res.Stderr, rawURL)
		me.Err = runErr
		return nil, me
	}

	meta := loadInfoJSONMeta(tmpDir, rawURL, "subtitles")
	subPath, detectedLang := pickBestSubtitleFile(tmpDir, langs)
	if subPath == "" {
		return nil, &MediaError{
			Kind:     ErrKindNoSubtitles,
			Platform: meta.Platform,
			Message:  "no subtitles were downloaded for this URL",
			Hint:     "Fall back to DownloadAudio + NormalizeToWAV16k + local/cloud ASR.",
		}
	}

	segments, err := ParseSubtitleFile(subPath)
	if err != nil {
		return nil, fmt.Errorf("parse downloaded subtitle %s: %w", filepath.Base(subPath), err)
	}
	if len(segments) == 0 {
		return nil, &MediaError{
			Kind:     ErrKindNoSubtitles,
			Platform: meta.Platform,
			Message:  "downloaded subtitle file contained no text segments",
			Hint:     "Fall back to DownloadAudio + ASR.",
		}
	}

	if detectedLang != "" {
		meta.Language = detectedLang
	}
	if meta.DurationSec == 0 && len(segments) > 0 {
		meta.DurationSec = segments[len(segments)-1].End
	}

	return &contracts.TranscriptBundle{
		Meta:     meta,
		RawText:  BuildRawText(segments),
		Segments: segments,
	}, nil
}

// DownloadAudio downloads the best audio stream for rawURL into outDir via yt-dlp.
func DownloadAudio(ctx context.Context, rawURL, outDir string, opts YTDLPOptions) (string, contracts.MediaMeta, error) {
	return defaultClient.DownloadAudio(ctx, rawURL, outDir, opts)
}

// DownloadAudio downloads the best audio stream via this Client.
func (c *Client) DownloadAudio(ctx context.Context, rawURL, outDir string, opts YTDLPOptions) (string, contracts.MediaMeta, error) {
	bin, err := c.requireYTDLP()
	if err != nil {
		return "", contracts.MediaMeta{}, err
	}
	if outDir == "" {
		return "", contracts.MediaMeta{}, errors.New("outDir is required")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", contracts.MediaMeta{}, fmt.Errorf("create output dir %s: %w", outDir, err)
	}

	outTpl := filepath.Join(outDir, "audio.%(ext)s")
	args := []string{
		"-f", "bestaudio/best",
		"--no-playlist",
		"--no-warnings",
		"--write-info-json",
		"-o", outTpl,
	}
	args = append(args, c.buildCommonArgs(rawURL, opts)...)
	args = append(args, rawURL)

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}

	res, runErr := c.run(ctx, bin, args, ExecOptions{Timeout: timeout})
	if runErr != nil {
		me := ClassifyYTDLPError(res.Stderr, rawURL)
		me.Err = runErr
		return "", contracts.MediaMeta{}, me
	}

	meta := loadInfoJSONMeta(outDir, rawURL, "audio")
	audioPath := findDownloadedAudio(outDir)
	if audioPath == "" {
		return "", meta, fmt.Errorf("yt-dlp completed but no audio file was found in %s", outDir)
	}
	meta.LocalPath = audioPath
	return audioPath, meta, nil
}

// RunCustomYTDLP runs yt-dlp with Agent-supplied custom arguments under strict
// argument sanitization and bounded timeout so the Agent can explore edge-case
// extractors safely without enabling arbitrary shell execution.
func RunCustomYTDLP(ctx context.Context, args []string) (ExecResult, error) {
	return defaultClient.RunCustomYTDLP(ctx, args)
}

// RunCustomYTDLP runs sanitized custom yt-dlp arguments via this Client.
func (c *Client) RunCustomYTDLP(ctx context.Context, args []string) (ExecResult, error) {
	bin, err := c.requireYTDLP()
	if err != nil {
		return ExecResult{}, err
	}
	safeArgs, err := sanitizeYTDLPArgs(args)
	if err != nil {
		return ExecResult{}, err
	}
	return c.run(ctx, bin, safeArgs, ExecOptions{Timeout: 3 * time.Minute})
}

func sanitizeYTDLPArgs(args []string) ([]string, error) {
	if len(args) == 0 {
		return nil, errors.New("yt-dlp args cannot be empty")
	}
	if len(args) > 64 {
		return nil, fmt.Errorf("too many yt-dlp args (%d > 64)", len(args))
	}
	blockedPrefixes := []string{
		"--exec",
		"--exec-before-download",
		"--print-to-file",
		"--config-location",
		"--config-locations",
		"--batch-file",
		"--plugin-dirs",
	}
	out := make([]string, 0, len(args))
	for _, a := range args {
		if strings.ContainsRune(a, 0) {
			return nil, errors.New("yt-dlp arg contains NUL byte")
		}
		low := strings.ToLower(strings.TrimSpace(a))
		if low == "-a" {
			return nil, errors.New("yt-dlp flag -a (--batch-file) is disallowed")
		}
		for _, bp := range blockedPrefixes {
			if low == bp || strings.HasPrefix(low, bp+"=") {
				return nil, fmt.Errorf("yt-dlp flag %q is disallowed for safety", bp)
			}
		}
		out = append(out, a)
	}
	return out, nil
}

func expandUserPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return p
		}
		rest := strings.ReplaceAll(p[2:], `\`, "/")
		return filepath.Join(home, filepath.FromSlash(rest))
	}
	return p
}

func hasExtractorArgs(extra []string) bool {
	for _, a := range extra {
		low := strings.ToLower(strings.TrimSpace(a))
		if low == "--extractor-args" || strings.HasPrefix(low, "--extractor-args=") {
			return true
		}
	}
	return false
}

func (c *Client) buildCommonArgs(rawURL string, opts YTDLPOptions) []string {
	var args []string
	cookieFile := expandUserPath(opts.CookieFile)
	cookieBrowser := strings.TrimSpace(opts.CookieBrowser)
	if cookieFile != "" {
		args = append(args, "--cookies", cookieFile)
	} else if cookieBrowser != "" {
		args = append(args, "--cookies-from-browser", cookieBrowser)
	} else if DetectPlatform(rawURL, "") == "youtube" && !hasExtractorArgs(opts.ExtraArgs) {
		args = append(args, "--extractor-args", "youtube:player_client=default,ios_producer,web_embedded")
	}
	if opts.ProxyURL != "" {
		args = append(args, "--proxy", opts.ProxyURL)
	}
	denoPath := opts.JSRuntimePath
	if denoPath == "" {
		if st := c.toolkit().Lookup(ToolDeno); st.Installed {
			denoPath = st.Path
		}
	}
	if denoPath != "" {
		args = append(args, "--js-runtimes", "deno:"+denoPath)
	}
	if len(opts.ExtraArgs) > 0 {
		if safe, err := sanitizeYTDLPArgs(opts.ExtraArgs); err == nil {
			args = append(args, safe...)
		}
	}
	return args
}

func LoadAudioSidecarMeta(inputPath string) (contracts.MediaMeta, bool) {
	p := strings.TrimSpace(inputPath)
	if p == "" {
		return contracts.MediaMeta{}, false
	}
	sidecar := strings.TrimSuffix(p, filepath.Ext(p)) + ".info.json"
	data, err := os.ReadFile(sidecar)
	if err != nil {
		return contracts.MediaMeta{}, false
	}
	pr, err := parseProbeJSON(data, "")
	if err != nil || (pr.ID == "" && pr.Title == "" && pr.URL == "") {
		return contracts.MediaMeta{}, false
	}
	return contracts.MediaMeta{
		ID:          pr.ID,
		URL:         pr.URL,
		Platform:    pr.Platform,
		Title:       pr.Title,
		Channel:     pr.Channel,
		DurationSec: pr.DurationSec,
		Language:    pr.Language,
		LocalPath:   p,
	}, true
}

func loadInfoJSONMeta(dir, fallbackURL, sourceMethod string) contracts.MediaMeta {
	meta := contracts.MediaMeta{
		URL:          fallbackURL,
		Platform:     DetectPlatform(fallbackURL, ""),
		SourceMethod: sourceMethod,
		CreatedAt:    time.Now().UTC(),
	}
	entries, err := os.ReadDir(dir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".info.json") {
				continue
			}
			data, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
			if rerr != nil {
				continue
			}
			if pr, perr := parseProbeJSON(data, fallbackURL); perr == nil {
				meta.ID = pr.ID
				meta.URL = pr.URL
				meta.Platform = pr.Platform
				meta.Title = pr.Title
				meta.Channel = pr.Channel
				meta.DurationSec = pr.DurationSec
				meta.Language = pr.Language
				break
			}
		}
	}
	if meta.ID == "" {
		sum := sha256.Sum256([]byte(fallbackURL))
		meta.ID = meta.Platform + "-" + hex.EncodeToString(sum[:6])
	}
	if meta.Title == "" {
		meta.Title = meta.ID
	}
	return meta
}

func pickBestSubtitleFile(dir string, preferredLangs []string) (string, string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", ""
	}
	type candidate struct {
		path      string
		lang      string
		extRank   int // lower is better: json3=0, vtt=1, srt=2
		langRank  int // lower is better
	}
	var cands []candidate
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		extRank := -1
		switch ext {
		case ".json3":
			extRank = 0
		case ".vtt":
			extRank = 1
		case ".srt":
			extRank = 2
		default:
			continue
		}
		// Filename pattern: sub.<lang>.<ext>
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		lang := ""
		if dot := strings.IndexByte(stem, '.'); dot >= 0 && dot+1 < len(stem) {
			lang = stem[dot+1:]
		}
		langRank := len(preferredLangs) + 10
		for i, pl := range preferredLangs {
			if strings.EqualFold(lang, pl) {
				langRank = i
				break
			}
			if strings.HasPrefix(strings.ToLower(lang), strings.ToLower(pl)+"-") {
				if langRank > i+1 {
					langRank = i + 1
				}
			}
		}
		cands = append(cands, candidate{
			path:     filepath.Join(dir, name),
			lang:     lang,
			extRank:  extRank,
			langRank: langRank,
		})
	}
	if len(cands) == 0 {
		return "", ""
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].langRank != cands[j].langRank {
			return cands[i].langRank < cands[j].langRank
		}
		if cands[i].extRank != cands[j].extRank {
			return cands[i].extRank < cands[j].extRank
		}
		return cands[i].path < cands[j].path
	})
	return cands[0].path, cands[0].lang
}

func findDownloadedAudio(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var fallback string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		low := strings.ToLower(name)
		if strings.HasSuffix(low, ".info.json") || strings.HasSuffix(low, ".part") || strings.HasSuffix(low, ".ytdl") {
			continue
		}
		full := filepath.Join(dir, name)
		if strings.HasPrefix(low, "audio.") {
			return full
		}
		if fallback == "" {
			fallback = full
		}
	}
	return fallback
}
