package agentloop

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
)

// ProbeSummary summarizes URL metadata and available extraction routes.
type ProbeSummary struct {
	URL           string   `json:"url"`
	Platform      string   `json:"platform"`
	Title         string   `json:"title"`
	Channel       string   `json:"channel,omitempty"`
	DurationSec   float64  `json:"duration_sec,omitempty"`
	SubtitleLangs []string `json:"subtitle_langs,omitempty"`
	AutoSubLangs  []string `json:"auto_sub_langs,omitempty"`
	HasAudio      bool     `json:"has_audio"`
	NeedCookie    bool     `json:"need_cookie,omitempty"`
	Note          string   `json:"note,omitempty"`
}

// MediaToolset is the narrow decoupling boundary satisfied by apps/mediabrief
// using internal/media and internal/asr.
type MediaToolset interface {
	ProbeURL(ctx context.Context, url, cookieBrowser, cookieFile string) (ProbeSummary, error)
	FetchSubtitles(ctx context.Context, url, lang, cookieBrowser, cookieFile string) (*contracts.TranscriptBundle, error)
	DownloadAudio(ctx context.Context, url, cookieBrowser, cookieFile string) (audioPath string, meta contracts.MediaMeta, err error)
	TranscribeLocal(ctx context.Context, inputPath, langHint, engineID string) (*contracts.TranscriptBundle, error)
	UpdateYTDLP(ctx context.Context) (string, error)
	RunCustomYTDLP(ctx context.Context, args []string) (string, error)
	ListCookieBrowsers() []string
	ReadTextFile(path string) (*contracts.TranscriptBundle, error)
}

// BuiltInToolSpecs returns the JSON-schema tool definitions exposed to the exploration LLM.
func BuiltInToolSpecs() []llm.ToolSpec {
	return []llm.ToolSpec{
		{
			Name:        "probe_url",
			Description: "Inspect a video/podcast URL to discover platform, title, duration, available subtitle languages, and whether cookies are required.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url":            map[string]any{"type": "string", "description": "Media URL to inspect."},
					"cookie_browser": map[string]any{"type": "string", "description": "Optional browser name for cookies (chrome, edge, firefox, safari, brave)."},
					"cookie_file":    map[string]any{"type": "string", "description": "Optional path to a Netscape cookies.txt file."},
				},
				"required": []string{"url"},
			},
		},
		{
			Name:        "fetch_subtitles",
			Description: "Download official or auto-generated subtitles for a URL directly into a verified transcript bundle. Prefer this over downloading audio when subtitles exist.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url":            map[string]any{"type": "string", "description": "Media URL."},
					"lang":           map[string]any{"type": "string", "description": "Preferred subtitle language code (e.g. zh, en, ja, ko, or empty for auto)."},
					"cookie_browser": map[string]any{"type": "string", "description": "Optional browser name for cookies."},
					"cookie_file":    map[string]any{"type": "string", "description": "Optional cookies.txt path."},
				},
				"required": []string{"url"},
			},
		},
		{
			Name:        "download_audio",
			Description: "Download the audio stream of a media URL to a local file so transcribe_local can transcribe it.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url":            map[string]any{"type": "string", "description": "Media URL."},
					"cookie_browser": map[string]any{"type": "string", "description": "Optional browser name for cookies."},
					"cookie_file":    map[string]any{"type": "string", "description": "Optional cookies.txt path."},
				},
				"required": []string{"url"},
			},
		},
		{
			Name:        "transcribe_local",
			Description: "Transcribe a local audio or video file using the platform-best local or cloud ASR engine into a verified transcript bundle.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"input_path": map[string]any{"type": "string", "description": "Local audio or video file path."},
					"lang_hint":  map[string]any{"type": "string", "description": "Optional language hint (zh, en, ja, ko, or empty for auto)."},
					"engine_id":  map[string]any{"type": "string", "description": "Optional ASR engine ID (defaults to configured engine / auto)."},
				},
				"required": []string{"input_path"},
			},
		},
		{
			Name:        "read_text_file",
			Description: "Read a local text, markdown, SRT, or VTT transcript/subtitle file into a verified transcript bundle.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{"type": "string", "description": "Path to the local text or subtitle file."},
				},
				"required": []string{"path"},
			},
		},
		{
			Name:        "update_ytdlp",
			Description: "Update the local yt-dlp binary when site extraction breaks due to upstream platform changes.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "run_custom_ytdlp",
			Description: "Run yt-dlp with custom arguments for recovery or diagnostics on tricky sites.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"args": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Explicit yt-dlp CLI flags and URL.",
					},
				},
				"required": []string{"args"},
			},
		},
		{
			Name:        "list_cookie_browsers",
			Description: "List installed desktop browsers on this machine that can supply cookies for authenticated sites.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "request_user_action",
			Description: "Pause the exploration turn and show an inline action card asking the user for cookies, a cookies.txt file, or a fallback choice.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":     map[string]any{"type": "string", "enum": []string{"need_cookie", "choose_format", "confirm_tool"}},
					"title":    map[string]any{"type": "string", "description": "Short action card title."},
					"detail":   map[string]any{"type": "string", "description": "Clear explanation of what is needed and why."},
					"platform": map[string]any{"type": "string", "description": "Optional platform name (youtube, bilibili, etc.)."},
					"options": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"id":          map[string]any{"type": "string"},
								"label":       map[string]any{"type": "string"},
								"description": map[string]any{"type": "string"},
								"primary":     map[string]any{"type": "boolean"},
							},
							"required": []string{"id", "label"},
						},
					},
				},
				"required": []string{"kind", "title", "detail", "options"},
			},
		},
		{
			Name:        "handoff_transcript",
			Description: "Hand off the verified transcript bundle to the deterministic summarization pipeline and finish exploration.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"title":    map[string]any{"type": "string", "description": "Optional refined title for the media item."},
					"language": map[string]any{"type": "string", "description": "Optional detected transcript language code."},
					"raw_text": map[string]any{"type": "string", "description": "Only needed if transcript text was obtained without fetch_subtitles/transcribe_local/read_text_file."},
					"note":     map[string]any{"type": "string", "description": "Brief status note for the user."},
				},
			},
		},
	}
}

type toolExecOutcome struct {
	output       string
	summary      string
	bundle       *contracts.TranscriptBundle
	actionReq    *contracts.ActionRequest
	handoffDone  bool
	statusUpdate contracts.SessionStatus
	stageNote    string
}

func executeToolCall(
	ctx context.Context,
	tools MediaToolset,
	tc llm.ToolCall,
	defaultCookieBrowser string,
	defaultCookieFile string,
	defaultASREngine string,
	currentBundle *contracts.TranscriptBundle,
	lastMeta *contracts.MediaMeta,
) (toolExecOutcome, error) {
	if tools == nil && tc.Name != "request_user_action" && tc.Name != "handoff_transcript" {
		return toolExecOutcome{}, fmt.Errorf("media toolset is not configured")
	}

	switch tc.Name {
	case "probe_url":
		var args struct {
			URL           string `json:"url"`
			CookieBrowser string `json:"cookie_browser"`
			CookieFile    string `json:"cookie_file"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return toolExecOutcome{}, fmt.Errorf("invalid probe_url args: %w", err)
		}
		if strings.TrimSpace(args.URL) == "" {
			return toolExecOutcome{}, fmt.Errorf("probe_url requires url")
		}
		cb := firstNonEmpty(args.CookieBrowser, defaultCookieBrowser)
		cf := firstNonEmpty(args.CookieFile, defaultCookieFile)
		info, err := tools.ProbeURL(ctx, args.URL, cb, cf)
		if err != nil {
			return toolExecOutcome{summary: "Probed URL"}, err
		}
		outBytes, _ := json.Marshal(info)
		summary := fmt.Sprintf("Probed %s", firstNonEmpty(info.Title, info.Platform, args.URL))
		return toolExecOutcome{
			output:       string(outBytes),
			summary:      summary,
			statusUpdate: contracts.StatusExploring,
			stageNote:    summary,
		}, nil

	case "fetch_subtitles":
		var args struct {
			URL           string `json:"url"`
			Lang          string `json:"lang"`
			CookieBrowser string `json:"cookie_browser"`
			CookieFile    string `json:"cookie_file"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return toolExecOutcome{}, fmt.Errorf("invalid fetch_subtitles args: %w", err)
		}
		if strings.TrimSpace(args.URL) == "" {
			return toolExecOutcome{}, fmt.Errorf("fetch_subtitles requires url")
		}
		cb := firstNonEmpty(args.CookieBrowser, defaultCookieBrowser)
		cf := firstNonEmpty(args.CookieFile, defaultCookieFile)
		bundle, err := tools.FetchSubtitles(ctx, args.URL, args.Lang, cb, cf)
		if err != nil {
			return toolExecOutcome{summary: "Fetched subtitles"}, err
		}
		if !isVerifiedBundle(bundle) {
			return toolExecOutcome{summary: "Fetched subtitles"}, fmt.Errorf("fetched subtitles were empty")
		}
		return toolExecOutcome{
			output:       formatBundleToolOutput(bundle),
			summary:      fmt.Sprintf("Fetched subtitles (%d segments)", len(bundle.Segments)),
			bundle:       bundle,
			statusUpdate: contracts.StatusSummarizing,
			stageNote:    "Transcript ready from subtitles",
		}, nil

	case "download_audio":
		var args struct {
			URL           string `json:"url"`
			CookieBrowser string `json:"cookie_browser"`
			CookieFile    string `json:"cookie_file"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return toolExecOutcome{}, fmt.Errorf("invalid download_audio args: %w", err)
		}
		if strings.TrimSpace(args.URL) == "" {
			return toolExecOutcome{}, fmt.Errorf("download_audio requires url")
		}
		cb := firstNonEmpty(args.CookieBrowser, defaultCookieBrowser)
		cf := firstNonEmpty(args.CookieFile, defaultCookieFile)
		audioPath, meta, err := tools.DownloadAudio(ctx, args.URL, cb, cf)
		if err != nil {
			return toolExecOutcome{summary: "Downloaded audio"}, err
		}
		if lastMeta != nil {
			*lastMeta = meta
		}
		res := map[string]any{
			"audio_path": audioPath,
			"meta":       meta,
		}
		outBytes, _ := json.Marshal(res)
		return toolExecOutcome{
			output:       string(outBytes),
			summary:      fmt.Sprintf("Downloaded audio: %s", firstNonEmpty(meta.Title, audioPath)),
			statusUpdate: contracts.StatusTranscribing,
			stageNote:    "Audio downloaded, ready for transcription",
		}, nil

	case "transcribe_local":
		var args struct {
			InputPath string `json:"input_path"`
			LangHint  string `json:"lang_hint"`
			EngineID  string `json:"engine_id"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return toolExecOutcome{}, fmt.Errorf("invalid transcribe_local args: %w", err)
		}
		if strings.TrimSpace(args.InputPath) == "" {
			return toolExecOutcome{}, fmt.Errorf("transcribe_local requires input_path")
		}
		engine := firstNonEmpty(args.EngineID, defaultASREngine, "auto")
		bundle, err := tools.TranscribeLocal(ctx, args.InputPath, args.LangHint, engine)
		if err != nil {
			return toolExecOutcome{summary: "Transcribed audio"}, err
		}
		if !isVerifiedBundle(bundle) {
			return toolExecOutcome{summary: "Transcribed audio"}, fmt.Errorf("transcription returned empty text")
		}
		if lastMeta != nil && lastMeta.Title != "" && bundle.Meta.Title == "" {
			bundle.Meta.Title = lastMeta.Title
			if bundle.Meta.URL == "" {
				bundle.Meta.URL = lastMeta.URL
			}
			if bundle.Meta.Platform == "" {
				bundle.Meta.Platform = lastMeta.Platform
			}
			if bundle.Meta.Channel == "" {
				bundle.Meta.Channel = lastMeta.Channel
			}
		}
		return toolExecOutcome{
			output:       formatBundleToolOutput(bundle),
			summary:      fmt.Sprintf("Transcribed audio (%d segments)", len(bundle.Segments)),
			bundle:       bundle,
			statusUpdate: contracts.StatusSummarizing,
			stageNote:    "Transcript ready from ASR",
		}, nil

	case "read_text_file":
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return toolExecOutcome{}, fmt.Errorf("invalid read_text_file args: %w", err)
		}
		if strings.TrimSpace(args.Path) == "" {
			return toolExecOutcome{}, fmt.Errorf("read_text_file requires path")
		}
		bundle, err := tools.ReadTextFile(args.Path)
		if err != nil {
			return toolExecOutcome{summary: "Read local text file"}, err
		}
		if !isVerifiedBundle(bundle) {
			return toolExecOutcome{summary: "Read local text file"}, fmt.Errorf("text file was empty")
		}
		return toolExecOutcome{
			output:       formatBundleToolOutput(bundle),
			summary:      fmt.Sprintf("Loaded text file (%d chars)", len([]rune(bundle.RawText))),
			bundle:       bundle,
			statusUpdate: contracts.StatusSummarizing,
			stageNote:    "Transcript loaded from local file",
		}, nil

	case "update_ytdlp":
		out, err := tools.UpdateYTDLP(ctx)
		if err != nil {
			return toolExecOutcome{summary: "Updated yt-dlp"}, err
		}
		return toolExecOutcome{
			output:  out,
			summary: "Updated yt-dlp",
		}, nil

	case "run_custom_ytdlp":
		var args struct {
			Args []string `json:"args"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return toolExecOutcome{}, fmt.Errorf("invalid run_custom_ytdlp args: %w", err)
		}
		if len(args.Args) == 0 {
			return toolExecOutcome{}, fmt.Errorf("run_custom_ytdlp requires non-empty args")
		}
		out, err := tools.RunCustomYTDLP(ctx, args.Args)
		if err != nil {
			return toolExecOutcome{summary: "Ran custom yt-dlp"}, err
		}
		return toolExecOutcome{
			output:  truncateText(out, 4000),
			summary: "Ran custom yt-dlp",
		}, nil

	case "list_cookie_browsers":
		browsers := tools.ListCookieBrowsers()
		outBytes, _ := json.Marshal(map[string]any{"browsers": browsers})
		return toolExecOutcome{
			output:  string(outBytes),
			summary: fmt.Sprintf("Detected %d cookie browsers", len(browsers)),
		}, nil

	case "request_user_action":
		var args struct {
			Kind     contracts.ActionKind     `json:"kind"`
			Title    string                   `json:"title"`
			Detail   string                   `json:"detail"`
			Platform string                   `json:"platform"`
			Options  []contracts.ActionOption `json:"options"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return toolExecOutcome{}, fmt.Errorf("invalid request_user_action args: %w", err)
		}
		if args.Kind == "" {
			args.Kind = contracts.ActionConfirmTool
		}
		if strings.TrimSpace(args.Title) == "" {
			args.Title = "Action required"
		}
		if len(args.Options) == 0 {
			args.Options = defaultOptionsForKind(args.Kind, tools)
		}
		req := &contracts.ActionRequest{
			ID:       fmt.Sprintf("act_%d", time.Now().UnixNano()),
			Kind:     args.Kind,
			Title:    args.Title,
			Detail:   args.Detail,
			Platform: args.Platform,
			Options:  args.Options,
		}
		return toolExecOutcome{
			output:       "Paused waiting for user action.",
			summary:      args.Title,
			actionReq:    req,
			statusUpdate: contracts.StatusWaitingUser,
			stageNote:    args.Title,
		}, nil

	case "handoff_transcript":
		var args struct {
			Title    string `json:"title"`
			Language string `json:"language"`
			RawText  string `json:"raw_text"`
			Note     string `json:"note"`
		}
		if strings.TrimSpace(tc.Arguments) != "" {
			_ = json.Unmarshal([]byte(tc.Arguments), &args)
		}
		bundle := currentBundle
		if bundle == nil && strings.TrimSpace(args.RawText) != "" {
			bundle = &contracts.TranscriptBundle{
				Meta: contracts.MediaMeta{
					ID:           fmt.Sprintf("manual_%d", time.Now().UnixNano()),
					Platform:     "generic",
					Title:        firstNonEmpty(args.Title, "Transcript"),
					Language:     args.Language,
					SourceMethod: "text-file",
					CreatedAt:    time.Now().UTC(),
				},
				RawText: strings.TrimSpace(args.RawText),
			}
		}
		if !isVerifiedBundle(bundle) {
			return toolExecOutcome{summary: "Handoff transcript"}, fmt.Errorf("no verified transcript is available to hand off yet; fetch subtitles, transcribe audio, or read a text file first")
		}
		if strings.TrimSpace(args.Title) != "" {
			bundle.Meta.Title = strings.TrimSpace(args.Title)
		}
		if strings.TrimSpace(args.Language) != "" {
			bundle.Meta.Language = strings.TrimSpace(args.Language)
		}
		return toolExecOutcome{
			output:       fmt.Sprintf("Transcript handed off to summary pipeline (%s).", firstNonEmpty(bundle.Meta.Title, "media")),
			summary:      "Handed off transcript for summary",
			bundle:       bundle,
			handoffDone:  true,
			statusUpdate: contracts.StatusSummarizing,
			stageNote:    firstNonEmpty(args.Note, "Starting summary pipeline"),
		}, nil

	default:
		return toolExecOutcome{}, fmt.Errorf("unknown tool %q", tc.Name)
	}
}

func isVerifiedBundle(b *contracts.TranscriptBundle) bool {
	if b == nil {
		return false
	}
	if strings.TrimSpace(b.RawText) != "" {
		return true
	}
	for _, seg := range b.Segments {
		if strings.TrimSpace(seg.Text) != "" {
			return true
		}
	}
	return false
}

func formatBundleToolOutput(b *contracts.TranscriptBundle) string {
	text := strings.TrimSpace(b.RawText)
	if text == "" {
		parts := make([]string, 0, len(b.Segments))
		for _, s := range b.Segments {
			if t := strings.TrimSpace(s.Text); t != "" {
				parts = append(parts, t)
			}
		}
		text = strings.Join(parts, " ")
		b.RawText = text
	}
	out := map[string]any{
		"status":        "transcript_ready",
		"title":         b.Meta.Title,
		"platform":      b.Meta.Platform,
		"language":      b.Meta.Language,
		"source_method": b.Meta.SourceMethod,
		"segment_count": len(b.Segments),
		"char_count":    len([]rune(text)),
		"preview":       truncateText(text, 240),
	}
	data, _ := json.Marshal(out)
	return string(data)
}

func defaultOptionsForKind(kind contracts.ActionKind, tools MediaToolset) []contracts.ActionOption {
	if kind == contracts.ActionNeedCookie {
		var opts []contracts.ActionOption
		if tools != nil {
			for i, b := range tools.ListCookieBrowsers() {
				opts = append(opts, contracts.ActionOption{
					ID:      "browser_" + strings.ToLower(b),
					Label:   fmt.Sprintf("Use %s cookies", b),
					Primary: i == 0,
				})
			}
		}
		opts = append(opts,
			contracts.ActionOption{
				ID:          "cookie_file",
				Label:       "Provide cookies.txt",
				Description: "Select a Netscape cookies.txt file",
			},
			contracts.ActionOption{
				ID:    "skip_cookie",
				Label: "Try without cookies",
			},
		)
		return opts
	}
	return []contracts.ActionOption{
		{ID: "retry", Label: "Retry", Primary: true},
		{ID: "cancel", Label: "Cancel"},
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func truncateText(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "..."
}
