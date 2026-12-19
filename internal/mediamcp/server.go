package mediamcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/pipeline"
	"github.com/EvilIrving/mediabrief/internal/search"
	"github.com/nsgo-dev/nsgo-agio/agent"
	"github.com/nsgo-dev/nsgo-agio/mcp"
)

const ServerName = "mediabrief"

type SessionState struct {
	SessionID      string
	Title          string
	SourceURL      string
	LocalFile      string
	Platform       string
	OutputLanguage string
	SummaryMode    string
	CookieBrowser  string
	CookieFile     string
	ASREngine      string
	ArtifactDir    string
	Model          string
	Bundle         *contracts.TranscriptBundle
	Summary        *contracts.SummaryResult
	LastMeta       contracts.MediaMeta
}

type Hooks struct {
	OnStatus  func(sessionID string, status contracts.SessionStatus, note string, title string, platform string)
	OnBundle  func(sessionID string, bundle *contracts.TranscriptBundle, edited bool)
	OnAction  func(sessionID string, action contracts.ActionRequest)
	OnSummary func(sessionID string, bundle *contracts.TranscriptBundle, summary *contracts.SummaryResult)
}

type ServerOptions struct {
	Tools         MediaToolset
	Search        search.Client
	CookieBrowser string
	CookieFile    string
	ASREngine     string
	Hooks         Hooks
}

type Server struct {
	mcp *mcp.Server

	mu            sync.Mutex
	tools         MediaToolset
	searchClient  search.Client
	cookieBrowser string
	cookieFile    string
	asrEngine     string
	hooks         Hooks
	sessions      map[string]*SessionState
	actionSeq     int64
}

func Listen(opts ServerOptions) (*Server, error) {
	s := &Server{
		tools:         opts.Tools,
		searchClient:  opts.Search,
		cookieBrowser: opts.CookieBrowser,
		cookieFile:    opts.CookieFile,
		asrEngine:     opts.ASREngine,
		hooks:         opts.Hooks,
		sessions:      make(map[string]*SessionState),
	}
	if s.searchClient == nil {
		s.searchClient = search.NewClient(search.Config{Provider: "anysearch"})
	}
	srv, err := mcp.Listen(mcp.Options{
		Name:         ServerName,
		Version:      "1",
		Instructions: "MediaBrief domain tools for probing video/podcast URLs, extracting subtitles, local speech-to-text transcription, web-verified ASR proofreading, and exporting Brief summaries.",
		Tools:        ToolDefinitions(),
		Call:         s.call,
	})
	if err != nil {
		return nil, err
	}
	s.mcp = srv
	return s, nil
}

func (s *Server) Close() error {
	if s == nil || s.mcp == nil {
		return nil
	}
	return s.mcp.Close()
}

func (s *Server) Agent() agent.MCPServer {
	return s.mcp.Agent()
}

func (s *Server) RegisterSession(st SessionState) agent.MCPServer {
	s.mu.Lock()
	cp := cloneSessionState(&st)
	if prev, ok := s.sessions[st.SessionID]; ok && prev != nil {
		if cp.CookieBrowser == "" && prev.CookieBrowser != "" {
			cp.CookieBrowser = prev.CookieBrowser
		}
		if cp.CookieFile == "" && prev.CookieFile != "" {
			cp.CookieFile = prev.CookieFile
		}
		if cp.LastMeta == (contracts.MediaMeta{}) && prev.LastMeta != (contracts.MediaMeta{}) {
			cp.LastMeta = prev.LastMeta
		}
		if cp.Bundle == nil && prev.Bundle != nil {
			cp.Bundle = cloneBundle(prev.Bundle)
		}
		if cp.Summary == nil && prev.Summary != nil {
			sumCopy := *prev.Summary
			cp.Summary = &sumCopy
		}
	}
	s.sessions[st.SessionID] = &cp
	s.mu.Unlock()
	return s.mcp.AgentFor(st.SessionID)
}

func (s *Server) UpdateSession(sessionID string, fn func(*SessionState)) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.sessions[sessionID]
	if !ok {
		st = &SessionState{SessionID: sessionID}
		s.sessions[sessionID] = st
	}
	fn(st)
}

func (s *Server) SessionSnapshot(sessionID string) (SessionState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.sessions[sessionID]
	if !ok {
		return SessionState{}, false
	}
	return cloneSessionState(st), true
}

func (s *Server) ForgetSession(sessionID string) {
	s.mu.Lock()
	delete(s.sessions, sessionID)
	s.mu.Unlock()
	if s.mcp != nil {
		s.mcp.Forget(sessionID)
	}
}

func (s *Server) SetDefaults(cookieBrowser, cookieFile, asrEngine string, sc search.Client) {
	s.mu.Lock()
	s.cookieBrowser = cookieBrowser
	s.cookieFile = cookieFile
	s.asrEngine = asrEngine
	if sc != nil {
		s.searchClient = sc
	}
	s.mu.Unlock()
}

func (s *Server) call(ctx context.Context, name string, rawArgs json.RawMessage) (string, bool) {
	sessionID := mcp.Caller(ctx)
	text, err := s.dispatch(ctx, sessionID, name, rawArgs)
	if err != nil {
		return "Error: " + err.Error(), true
	}
	return text, false
}

func (s *Server) snapshotForCall(sessionID string) (SessionState, MediaToolset, search.Client, Hooks) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st SessionState
	if cur, ok := s.sessions[sessionID]; ok {
		st = cloneSessionState(cur)
	} else {
		st = SessionState{SessionID: sessionID}
	}
	if st.CookieBrowser == "" {
		st.CookieBrowser = s.cookieBrowser
	}
	if st.CookieFile == "" {
		st.CookieFile = s.cookieFile
	}
	if st.ASREngine == "" {
		st.ASREngine = s.asrEngine
	}
	if st.OutputLanguage == "" {
		st.OutputLanguage = "zh"
	}
	if st.SummaryMode == "" {
		st.SummaryMode = "standard"
	}
	return st, s.tools, s.searchClient, s.hooks
}

func (s *Server) dispatch(ctx context.Context, sessionID, name string, rawArgs json.RawMessage) (string, error) {
	st, tools, searchClient, hooks := s.snapshotForCall(sessionID)

	switch name {
	case "get_session_context":
		payload := map[string]any{
			"session_id":       st.SessionID,
			"title":            st.Title,
			"source_url":       st.SourceURL,
			"local_file":       st.LocalFile,
			"platform":         st.Platform,
			"output_language":  st.OutputLanguage,
			"summary_mode":     st.SummaryMode,
			"cookie_browser":   st.CookieBrowser,
			"cookie_file":      st.CookieFile,
			"asr_engine":       firstNonEmpty(st.ASREngine, "auto"),
			"artifact_dir":     st.ArtifactDir,
			"has_transcript":   isVerifiedBundle(st.Bundle),
			"segment_count":    bundleSegmentCount(st.Bundle),
			"glossary_count":   bundleGlossaryCount(st.Bundle),
			"has_summary":      st.Summary != nil && strings.TrimSpace(st.Summary.SummaryMarkdown) != "",
		}
		out, _ := json.MarshalIndent(payload, "", "  ")
		return string(out), nil

	case "probe_url":
		if tools == nil {
			return "", fmt.Errorf("media toolset is not configured")
		}
		var args struct {
			URL           string `json:"url"`
			CookieBrowser string `json:"cookie_browser"`
			CookieFile    string `json:"cookie_file"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", fmt.Errorf("invalid probe_url args: %w", err)
		}
		targetURL := firstNonEmpty(args.URL, st.SourceURL)
		if targetURL == "" {
			return "", fmt.Errorf("probe_url requires url")
		}
		cb := firstNonEmpty(args.CookieBrowser, st.CookieBrowser)
		cf := firstNonEmpty(args.CookieFile, st.CookieFile)
		info, err := tools.ProbeURL(ctx, targetURL, cb, cf)
		if err != nil {
			return "", err
		}
		s.UpdateSession(sessionID, func(cur *SessionState) {
			if cur.SourceURL == "" {
				cur.SourceURL = targetURL
			}
			if info.Title != "" {
				cur.Title = info.Title
			}
			if info.Platform != "" {
				cur.Platform = info.Platform
			}
			cur.LastMeta = contracts.MediaMeta{
				URL:         targetURL,
				Platform:    info.Platform,
				Title:       info.Title,
				Channel:     info.Channel,
				DurationSec: info.DurationSec,
			}
		})
		note := fmt.Sprintf("Probed %s", firstNonEmpty(info.Title, info.Platform, targetURL))
		if hooks.OnStatus != nil {
			hooks.OnStatus(sessionID, contracts.StatusExploring, note, info.Title, info.Platform)
		}
		out, _ := json.MarshalIndent(info, "", "  ")
		return string(out), nil

	case "fetch_subtitles":
		if tools == nil {
			return "", fmt.Errorf("media toolset is not configured")
		}
		var args struct {
			URL           string `json:"url"`
			Lang          string `json:"lang"`
			CookieBrowser string `json:"cookie_browser"`
			CookieFile    string `json:"cookie_file"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", fmt.Errorf("invalid fetch_subtitles args: %w", err)
		}
		targetURL := firstNonEmpty(args.URL, st.SourceURL)
		if targetURL == "" {
			return "", fmt.Errorf("fetch_subtitles requires url")
		}
		cb := firstNonEmpty(args.CookieBrowser, st.CookieBrowser)
		cf := firstNonEmpty(args.CookieFile, st.CookieFile)
		bundle, err := tools.FetchSubtitles(ctx, targetURL, args.Lang, cb, cf)
		if err != nil {
			return "", err
		}
		if !isVerifiedBundle(bundle) {
			return "", fmt.Errorf("fetched subtitles were empty")
		}
		return s.commitBundle(sessionID, bundle, false, "Transcript ready from subtitles", hooks)

	case "download_audio":
		if tools == nil {
			return "", fmt.Errorf("media toolset is not configured")
		}
		var args struct {
			URL           string `json:"url"`
			CookieBrowser string `json:"cookie_browser"`
			CookieFile    string `json:"cookie_file"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", fmt.Errorf("invalid download_audio args: %w", err)
		}
		targetURL := firstNonEmpty(args.URL, st.SourceURL)
		if targetURL == "" {
			return "", fmt.Errorf("download_audio requires url")
		}
		cb := firstNonEmpty(args.CookieBrowser, st.CookieBrowser)
		cf := firstNonEmpty(args.CookieFile, st.CookieFile)
		audioPath, meta, err := tools.DownloadAudio(ctx, targetURL, cb, cf)
		if err != nil {
			return "", err
		}
		s.UpdateSession(sessionID, func(cur *SessionState) {
			cur.LastMeta = meta
			if meta.Title != "" && cur.Title == "" {
				cur.Title = meta.Title
			}
			if meta.Platform != "" && cur.Platform == "" {
				cur.Platform = meta.Platform
			}
		})
		if hooks.OnStatus != nil {
			hooks.OnStatus(sessionID, contracts.StatusTranscribing, "Audio downloaded, ready for transcription", meta.Title, meta.Platform)
		}
		out, _ := json.MarshalIndent(map[string]any{
			"audio_path": audioPath,
			"meta":       meta,
		}, "", "  ")
		return string(out), nil

	case "transcribe_local":
		if tools == nil {
			return "", fmt.Errorf("media toolset is not configured")
		}
		var args struct {
			InputPath string `json:"input_path"`
			LangHint  string `json:"lang_hint"`
			EngineID  string `json:"engine_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", fmt.Errorf("invalid transcribe_local args: %w", err)
		}
		inputPath := firstNonEmpty(args.InputPath, st.LocalFile)
		if inputPath == "" {
			return "", fmt.Errorf("transcribe_local requires input_path")
		}
		if hooks.OnStatus != nil {
			hooks.OnStatus(sessionID, contracts.StatusTranscribing, "Running local speech-to-text", "", "")
		}
		engine := firstNonEmpty(args.EngineID, st.ASREngine, "auto")
		bundle, err := tools.TranscribeLocal(ctx, inputPath, args.LangHint, engine)
		if err != nil {
			return "", err
		}
		if !isVerifiedBundle(bundle) {
			return "", fmt.Errorf("transcription returned empty text")
		}
		mergeLastMeta(bundle, st.LastMeta, inputPath)
		return s.commitBundle(sessionID, bundle, false, "Transcript ready from ASR", hooks)

	case "read_text_file":
		if tools == nil {
			return "", fmt.Errorf("media toolset is not configured")
		}
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", fmt.Errorf("invalid read_text_file args: %w", err)
		}
		path := firstNonEmpty(args.Path, st.LocalFile)
		if path == "" {
			return "", fmt.Errorf("read_text_file requires path")
		}
		bundle, err := tools.ReadTextFile(path)
		if err != nil {
			return "", err
		}
		if !isVerifiedBundle(bundle) {
			return "", fmt.Errorf("text file was empty")
		}
		return s.commitBundle(sessionID, bundle, false, "Transcript loaded from local file", hooks)

	case "update_ytdlp":
		if tools == nil {
			return "", fmt.Errorf("media toolset is not configured")
		}
		return tools.UpdateYTDLP(ctx)

	case "run_custom_ytdlp":
		if tools == nil {
			return "", fmt.Errorf("media toolset is not configured")
		}
		var args struct {
			Args []string `json:"args"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", fmt.Errorf("invalid run_custom_ytdlp args: %w", err)
		}
		if len(args.Args) == 0 {
			return "", fmt.Errorf("run_custom_ytdlp requires non-empty args")
		}
		out, err := tools.RunCustomYTDLP(ctx, args.Args)
		if err != nil {
			return "", err
		}
		return truncateRunes(out, 4000), nil

	case "list_cookie_browsers":
		var browsers []string
		if tools != nil {
			browsers = tools.ListCookieBrowsers()
		}
		out, _ := json.Marshal(map[string]any{"browsers": browsers})
		return string(out), nil

	case "request_user_action":
		var args struct {
			Kind     contracts.ActionKind     `json:"kind"`
			Title    string                   `json:"title"`
			Detail   string                   `json:"detail"`
			Platform string                   `json:"platform"`
			Options  []contracts.ActionOption `json:"options"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", fmt.Errorf("invalid request_user_action args: %w", err)
		}
		if args.Kind == "" {
			args.Kind = contracts.ActionNeedCookie
		}
		if strings.TrimSpace(args.Title) == "" {
			args.Title = "需要站点登录授权"
		}
		if len(args.Options) == 0 {
			args.Options = defaultOptionsForKind(args.Kind, tools)
		}
		s.mu.Lock()
		s.actionSeq++
		actID := fmt.Sprintf("act_%d_%d", time.Now().UnixMilli(), s.actionSeq)
		s.mu.Unlock()

		req := contracts.ActionRequest{
			ID:       actID,
			Kind:     args.Kind,
			Title:    args.Title,
			Detail:   args.Detail,
			Platform: firstNonEmpty(args.Platform, st.Platform),
			Options:  args.Options,
		}
		if hooks.OnAction != nil {
			hooks.OnAction(sessionID, req)
		}
		if hooks.OnStatus != nil {
			hooks.OnStatus(sessionID, contracts.StatusWaitingUser, req.Title, "", req.Platform)
		}
		return "UI action card displayed to the user. End your turn now and wait for the user's follow-up message with their selection.", nil

	case "web_search":
		return execWebSearch(ctx, searchClient, rawArgs)

	case "web_batch_search":
		return execWebBatchSearch(ctx, searchClient, rawArgs)

	case "web_extract":
		return execWebExtract(ctx, searchClient, rawArgs)

	case "search_sub_domains":
		return execSearchSubDomains(ctx, searchClient, rawArgs)

	case "read_transcript":
		return execReadTranscript(st.Bundle, rawArgs)

	case "apply_transcript_edits":
		updated, report, err := execApplyTranscriptEdits(st.Bundle, rawArgs)
		if err != nil {
			return "", err
		}
		if _, cErr := s.commitBundle(sessionID, updated, true, "Updated transcript and glossary", hooks); cErr != nil {
			return "", cErr
		}
		return report, nil

	case "save_summary":
		return s.execSaveSummary(sessionID, st, rawArgs, hooks)

	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}

func (s *Server) commitBundle(sessionID string, bundle *contracts.TranscriptBundle, edited bool, note string, hooks Hooks) (string, error) {
	cp := cloneBundle(bundle)
	var existingSummary *contracts.SummaryResult
	s.UpdateSession(sessionID, func(cur *SessionState) {
		if cp.ArtifactDir == "" && cur.ArtifactDir != "" {
			cp.ArtifactDir = cur.ArtifactDir
		}
		if cp.Meta.ID == "" {
			cp.Meta.ID = firstNonEmpty(sessionID, "session")
		}
		if cp.Meta.CreatedAt.IsZero() {
			cp.Meta.CreatedAt = time.Now().UTC()
		}
		if cp.Meta.Title != "" && (cur.Title == "" || !edited) {
			cur.Title = cp.Meta.Title
		}
		if cp.Meta.Platform != "" && cur.Platform == "" {
			cur.Platform = cp.Meta.Platform
		}
		cur.Bundle = cloneBundle(cp)
		if cur.Summary != nil {
			sumCopy := *cur.Summary
			existingSummary = &sumCopy
		}
	})
	if cp.ArtifactDir != "" {
		_ = pipeline.WriteArtifacts(cp.ArtifactDir, cp, existingSummary)
	}
	if hooks.OnBundle != nil {
		hooks.OnBundle(sessionID, cloneBundle(cp), edited)
	}
	if !edited && hooks.OnStatus != nil {
		hooks.OnStatus(sessionID, contracts.StatusSummarizing, note, cp.Meta.Title, cp.Meta.Platform)
	}
	return formatBundleSummary(cp), nil
}

func (s *Server) execSaveSummary(sessionID string, st SessionState, rawArgs json.RawMessage, hooks Hooks) (string, error) {
	var args struct {
		SummaryMarkdown string `json:"summary_markdown"`
		Title           string `json:"title"`
		CleanTranscript string `json:"clean_transcript"`
		OutputLanguage  string `json:"output_language"`
		Mode            string `json:"mode"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", fmt.Errorf("invalid save_summary args: %w", err)
	}
	md := strings.TrimSpace(args.SummaryMarkdown)
	if md == "" {
		return "", fmt.Errorf("save_summary requires non-empty summary_markdown")
	}
	bundle := st.Bundle
	if !isVerifiedBundle(bundle) {
		return "", fmt.Errorf("cannot save_summary before loading a verified transcript via fetch_subtitles, transcribe_local, or read_text_file")
	}
	cpBundle := cloneBundle(bundle)
	if cpBundle.ArtifactDir == "" {
		cpBundle.ArtifactDir = st.ArtifactDir
	}
	if cpBundle.Meta.ID == "" {
		cpBundle.Meta.ID = sessionID
	}
	if cpBundle.Meta.CreatedAt.IsZero() {
		cpBundle.Meta.CreatedAt = time.Now().UTC()
	}
	if title := strings.TrimSpace(args.Title); title != "" {
		cpBundle.Meta.Title = title
	}
	cleanTranscript := strings.TrimSpace(args.CleanTranscript)
	if cleanTranscript == "" {
		cleanTranscript = pipeline.FormatTimestampedTranscript(cpBundle)
	}
	outLang := firstNonEmpty(args.OutputLanguage, st.OutputLanguage, "zh")
	mode := firstNonEmpty(args.Mode, st.SummaryMode, "standard")
	sum := &contracts.SummaryResult{
		SessionID:       sessionID,
		ArtifactDir:     cpBundle.ArtifactDir,
		OutputLanguage:  outLang,
		Mode:            mode,
		SummaryMarkdown: md,
		CleanTranscript: cleanTranscript,
		Model:           st.Model,
		GeneratedAt:     time.Now().UTC(),
	}
	if cpBundle.ArtifactDir != "" {
		if err := pipeline.WriteArtifacts(cpBundle.ArtifactDir, cpBundle, sum); err != nil {
			return "", fmt.Errorf("write brief artifacts: %w", err)
		}
	}
	s.UpdateSession(sessionID, func(cur *SessionState) {
		if cpBundle.Meta.Title != "" {
			cur.Title = cpBundle.Meta.Title
		}
		cur.Bundle = cloneBundle(cpBundle)
		sumCopy := *sum
		cur.Summary = &sumCopy
	})
	if hooks.OnSummary != nil {
		sumCopy := *sum
		hooks.OnSummary(sessionID, cloneBundle(cpBundle), &sumCopy)
	}
	if hooks.OnStatus != nil {
		hooks.OnStatus(sessionID, contracts.StatusReady, "Summary and artifacts saved", cpBundle.Meta.Title, cpBundle.Meta.Platform)
	}
	resp, _ := json.Marshal(map[string]any{
		"status":          "saved",
		"artifact_dir":    cpBundle.ArtifactDir,
		"output_language": outLang,
		"mode":            mode,
		"summary_chars":   len([]rune(md)),
	})
	return string(resp), nil
}

func execWebSearch(ctx context.Context, sc search.Client, rawArgs json.RawMessage) (string, error) {
	if sc == nil {
		return "", fmt.Errorf("web search client is not configured")
	}
	var args struct {
		Query      string `json:"query"`
		MaxResults int    `json:"max_results"`
		Tag        string `json:"tag"`
		Params     any    `json:"params"`
		Zone       string `json:"zone"`
		Language   string `json:"language"`
		Freshness  string `json:"freshness"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", fmt.Errorf("invalid web_search args: %w", err)
	}
	query := strings.TrimSpace(args.Query)
	if query == "" {
		return "", fmt.Errorf("web_search requires query")
	}
	params, err := search.ParseSubDomainParams(args.Params)
	if err != nil {
		return "", fmt.Errorf("invalid web_search params: %w", err)
	}
	resp, err := sc.Search(ctx, search.SearchRequest{
		Query:      query,
		Tag:        strings.TrimSpace(args.Tag),
		Params:     params,
		Zone:       strings.TrimSpace(args.Zone),
		Language:   strings.TrimSpace(args.Language),
		Freshness:  strings.TrimSpace(args.Freshness),
		MaxResults: clampInt(args.MaxResults, 5, 10),
	})
	if err != nil {
		return "", err
	}
	return search.FormatSearchMarkdown(resp), nil
}

func execWebBatchSearch(ctx context.Context, sc search.Client, rawArgs json.RawMessage) (string, error) {
	if sc == nil {
		return "", fmt.Errorf("web search client is not configured")
	}
	var args struct {
		Queries    []json.RawMessage `json:"queries"`
		MaxResults int               `json:"max_results"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", fmt.Errorf("invalid web_batch_search args: %w", err)
	}
	if len(args.Queries) < 1 || len(args.Queries) > 5 {
		return "", fmt.Errorf("web_batch_search requires 1 to 5 queries (got %d)", len(args.Queries))
	}
	sharedMax := clampInt(args.MaxResults, 5, 10)
	reqs := make([]search.SearchRequest, 0, len(args.Queries))
	for i, item := range args.Queries {
		trimmed := bytes.TrimSpace(item)
		if len(trimmed) == 0 {
			return "", fmt.Errorf("web_batch_search query %d is empty", i+1)
		}
		var plain string
		if err := json.Unmarshal(trimmed, &plain); err == nil {
			q := strings.TrimSpace(plain)
			if q == "" {
				return "", fmt.Errorf("web_batch_search query %d requires non-empty text", i+1)
			}
			reqs = append(reqs, search.SearchRequest{Query: q, MaxResults: sharedMax})
			continue
		}
		var obj struct {
			Query      string `json:"query"`
			Tag        string `json:"tag"`
			Params     any    `json:"params"`
			Zone       string `json:"zone"`
			Language   string `json:"language"`
			Freshness  string `json:"freshness"`
			MaxResults int    `json:"max_results"`
		}
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return "", fmt.Errorf("invalid web_batch_search query %d: %w", i+1, err)
		}
		q := strings.TrimSpace(obj.Query)
		if q == "" {
			return "", fmt.Errorf("web_batch_search query %d requires non-empty query", i+1)
		}
		params, err := search.ParseSubDomainParams(obj.Params)
		if err != nil {
			return "", fmt.Errorf("invalid web_batch_search query %d params: %w", i+1, err)
		}
		mr := sharedMax
		if obj.MaxResults > 0 {
			mr = clampInt(obj.MaxResults, sharedMax, 10)
		}
		reqs = append(reqs, search.SearchRequest{
			Query:      q,
			Tag:        strings.TrimSpace(obj.Tag),
			Params:     params,
			Zone:       strings.TrimSpace(obj.Zone),
			Language:   strings.TrimSpace(obj.Language),
			Freshness:  strings.TrimSpace(obj.Freshness),
			MaxResults: mr,
		})
	}
	items, err := sc.BatchSearch(ctx, reqs)
	if err != nil {
		return "", err
	}
	return search.FormatBatchSearchMarkdown(items), nil
}

func execWebExtract(ctx context.Context, sc search.Client, rawArgs json.RawMessage) (string, error) {
	if sc == nil {
		return "", fmt.Errorf("web search client is not configured")
	}
	var args struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", fmt.Errorf("invalid web_extract args: %w", err)
	}
	targetURL := strings.TrimSpace(args.URL)
	if targetURL == "" {
		return "", fmt.Errorf("web_extract requires url")
	}
	resp, err := sc.Extract(ctx, targetURL)
	if err != nil {
		return "", err
	}
	return search.FormatExtractMarkdown(resp, 12000), nil
}

func execSearchSubDomains(ctx context.Context, sc search.Client, rawArgs json.RawMessage) (string, error) {
	if sc == nil {
		return "", fmt.Errorf("web search client is not configured")
	}
	var args struct {
		Domains []string `json:"domains"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", fmt.Errorf("invalid search_sub_domains args: %w", err)
	}
	var domains []string
	for _, d := range args.Domains {
		if clean := strings.TrimSpace(d); clean != "" {
			domains = append(domains, clean)
		}
	}
	if len(domains) < 1 || len(domains) > 5 {
		return "", fmt.Errorf("search_sub_domains requires 1 to 5 domains")
	}
	resp, err := sc.ListSubDomains(ctx, domains)
	if err != nil {
		return "", err
	}
	return search.FormatSubDomainsMarkdown(resp, domains), nil
}

func execReadTranscript(bundle *contracts.TranscriptBundle, rawArgs json.RawMessage) (string, error) {
	if !isVerifiedBundle(bundle) {
		return "", fmt.Errorf("no transcript is loaded in this session yet")
	}
	var args struct {
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
		Query  string `json:"query"`
	}
	if len(bytes.TrimSpace(rawArgs)) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", fmt.Errorf("invalid read_transcript args: %w", err)
		}
	}
	if args.Offset < 0 {
		args.Offset = 0
	}
	query := strings.TrimSpace(args.Query)
	queryLower := strings.ToLower(query)

	var sb strings.Builder
	fmt.Fprintf(&sb, "Title: %s\n", firstNonEmpty(bundle.Meta.Title, "(untitled)"))
	if bundle.Meta.Language != "" {
		fmt.Fprintf(&sb, "Language: %s\n", bundle.Meta.Language)
	}
	if len(bundle.Glossary) > 0 {
		fmt.Fprintf(&sb, "Verified Glossary (%d):\n", len(bundle.Glossary))
		for _, g := range bundle.Glossary {
			line := fmt.Sprintf("- %s -> %s", g.Term, g.Canonical)
			if g.Translation != "" {
				line += fmt.Sprintf(" (translation: %s)", g.Translation)
			}
			if g.Note != "" {
				line += fmt.Sprintf(" [%s]", g.Note)
			}
			sb.WriteString(line + "\n")
		}
	}

	if len(bundle.Segments) > 0 {
		limit := args.Limit
		if limit <= 0 {
			limit = 50
		} else if limit > 150 {
			limit = 150
		}
		type indexedSeg struct {
			idx int
			seg contracts.Segment
		}
		matched := make([]indexedSeg, 0, len(bundle.Segments))
		for i, seg := range bundle.Segments {
			if queryLower != "" && !strings.Contains(strings.ToLower(seg.Text), queryLower) {
				continue
			}
			matched = append(matched, indexedSeg{idx: i, seg: seg})
		}
		start := min(args.Offset, len(matched))
		end := min(start+limit, len(matched))
		page := matched[start:end]
		if query != "" {
			fmt.Fprintf(&sb, "Total Segments: %d | Matched %q: %d | Showing: %d..%d (has_more=%t)\n\n",
				len(bundle.Segments), query, len(matched), start, end, end < len(matched))
		} else {
			fmt.Fprintf(&sb, "Total Segments: %d | Showing: %d..%d (has_more=%t)\n\n",
				len(bundle.Segments), start, end, end < len(matched))
		}
		for _, item := range page {
			fmt.Fprintf(&sb, "[%d] %s %s\n", item.idx, formatTimestamp(item.seg.Start), strings.TrimSpace(item.seg.Text))
		}
		return strings.TrimRight(sb.String(), "\n"), nil
	}

	raw := bundle.RawText
	if queryLower != "" {
		limit := clampInt(args.Limit, 50, 150)
		lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
		type indexedLine struct {
			idx  int
			text string
		}
		var matched []indexedLine
		for i, ln := range lines {
			if strings.Contains(strings.ToLower(ln), queryLower) {
				matched = append(matched, indexedLine{idx: i, text: strings.TrimSpace(ln)})
			}
		}
		start := min(args.Offset, len(matched))
		end := min(start+limit, len(matched))
		fmt.Fprintf(&sb, "Total Lines: %d | Matched %q: %d | Showing: %d..%d\n\n", len(lines), query, len(matched), start, end)
		for _, item := range matched[start:end] {
			fmt.Fprintf(&sb, "[line %d] %s\n", item.idx, item.text)
		}
		return strings.TrimRight(sb.String(), "\n"), nil
	}

	runes := []rune(raw)
	limit := args.Limit
	if limit <= 0 {
		limit = 4000
	} else if limit > 12000 {
		limit = 12000
	}
	start := min(args.Offset, len(runes))
	end := min(start+limit, len(runes))
	fmt.Fprintf(&sb, "Total Chars: %d | Showing: %d..%d (has_more=%t)\n\n%s",
		len(runes), start, end, end < len(runes), string(runes[start:end]))
	return sb.String(), nil
}

func execApplyTranscriptEdits(bundle *contracts.TranscriptBundle, rawArgs json.RawMessage) (*contracts.TranscriptBundle, string, error) {
	if !isVerifiedBundle(bundle) {
		return nil, "", fmt.Errorf("no transcript is loaded in this session yet")
	}
	type replacementSpec struct {
		Find    string `json:"find"`
		Replace string `json:"replace"`
		Reason  string `json:"reason"`
	}
	type segmentUpdateSpec struct {
		Index int    `json:"index"`
		Text  string `json:"text"`
	}
	var args struct {
		Replacements   []replacementSpec         `json:"replacements"`
		SegmentUpdates []segmentUpdateSpec       `json:"segment_updates"`
		RawText        string                    `json:"raw_text"`
		Glossary       []contracts.GlossaryEntry `json:"glossary"`
		Language       string                    `json:"language"`
		Note           string                    `json:"note"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, "", fmt.Errorf("invalid apply_transcript_edits args: %w", err)
	}
	if len(args.Replacements) == 0 && len(args.SegmentUpdates) == 0 && strings.TrimSpace(args.RawText) == "" && len(args.Glossary) == 0 {
		return nil, "", fmt.Errorf("apply_transcript_edits requires at least one replacement, segment_update, raw_text, or glossary entry")
	}
	for i, rep := range args.Replacements {
		if rep.Find == "" {
			return nil, "", fmt.Errorf("replacements[%d].find must not be empty", i)
		}
	}
	for _, su := range args.SegmentUpdates {
		if su.Index < 0 || su.Index >= len(bundle.Segments) {
			return nil, "", fmt.Errorf("segment_updates index %d out of range [0, %d)", su.Index, len(bundle.Segments))
		}
	}
	for i, g := range args.Glossary {
		if strings.TrimSpace(g.Term) == "" && strings.TrimSpace(g.Canonical) == "" {
			return nil, "", fmt.Errorf("glossary[%d] requires term or canonical", i)
		}
	}

	updated := cloneBundle(bundle)
	if len(updated.Segments) == 0 && strings.TrimSpace(args.RawText) != "" {
		updated.RawText = strings.TrimSpace(args.RawText)
	}

	replacementsApplied := 0
	if len(args.Replacements) > 0 {
		if len(updated.Segments) > 0 {
			for _, rep := range args.Replacements {
				for i := range updated.Segments {
					if cnt := strings.Count(updated.Segments[i].Text, rep.Find); cnt > 0 {
						updated.Segments[i].Text = strings.ReplaceAll(updated.Segments[i].Text, rep.Find, rep.Replace)
						replacementsApplied += cnt
					}
				}
			}
		} else {
			for _, rep := range args.Replacements {
				if cnt := strings.Count(updated.RawText, rep.Find); cnt > 0 {
					updated.RawText = strings.ReplaceAll(updated.RawText, rep.Find, rep.Replace)
					replacementsApplied += cnt
				}
			}
		}
	}

	segmentsUpdated := 0
	for _, su := range args.SegmentUpdates {
		updated.Segments[su.Index].Text = strings.TrimSpace(su.Text)
		segmentsUpdated++
	}

	if len(updated.Segments) > 0 && (len(args.Replacements) > 0 || len(args.SegmentUpdates) > 0) {
		parts := make([]string, 0, len(updated.Segments))
		for _, seg := range updated.Segments {
			if t := strings.TrimSpace(seg.Text); t != "" {
				parts = append(parts, t)
			}
		}
		updated.RawText = strings.Join(parts, "\n")
	}

	for _, g := range args.Glossary {
		term := strings.TrimSpace(g.Term)
		canonical := strings.TrimSpace(g.Canonical)
		if term == "" {
			term = canonical
		}
		if canonical == "" {
			canonical = term
		}
		entry := contracts.GlossaryEntry{
			Term:         term,
			Canonical:    canonical,
			Translation:  strings.TrimSpace(g.Translation),
			Note:         strings.TrimSpace(g.Note),
			ReferenceURL: strings.TrimSpace(g.ReferenceURL),
		}
		key := strings.ToLower(term)
		idx := slices.IndexFunc(updated.Glossary, func(cur contracts.GlossaryEntry) bool {
			return strings.ToLower(strings.TrimSpace(cur.Term)) == key
		})
		if idx >= 0 {
			updated.Glossary[idx] = entry
		} else {
			updated.Glossary = append(updated.Glossary, entry)
		}
	}
	if lang := strings.TrimSpace(args.Language); lang != "" {
		updated.Meta.Language = lang
	}

	out := map[string]any{
		"status":               "transcript_updated",
		"replacements_applied": replacementsApplied,
		"segments_updated":     segmentsUpdated,
		"glossary_count":       len(updated.Glossary),
	}
	if note := strings.TrimSpace(args.Note); note != "" {
		out["note"] = note
	}
	outBytes, _ := json.Marshal(out)
	return updated, string(outBytes), nil
}

func mergeLastMeta(bundle *contracts.TranscriptBundle, lastMeta contracts.MediaMeta, inputPath string) {
	if bundle == nil || (lastMeta.Title == "" && lastMeta.URL == "") {
		return
	}
	if lastMeta.LocalPath != "" && filepath.Clean(lastMeta.LocalPath) != filepath.Clean(inputPath) {
		return
	}
	if lastMeta.ID != "" && (bundle.Meta.ID == "" || strings.HasPrefix(bundle.Meta.ID, "local-")) {
		bundle.Meta.ID = lastMeta.ID
	}
	if lastMeta.Title != "" && (bundle.Meta.Title == "" || bundle.Meta.Platform == "local") {
		bundle.Meta.Title = lastMeta.Title
	}
	if bundle.Meta.URL == "" && lastMeta.URL != "" {
		bundle.Meta.URL = lastMeta.URL
	}
	if (bundle.Meta.Platform == "" || bundle.Meta.Platform == "local") && lastMeta.Platform != "" {
		bundle.Meta.Platform = lastMeta.Platform
	}
	if bundle.Meta.Channel == "" && lastMeta.Channel != "" {
		bundle.Meta.Channel = lastMeta.Channel
	}
	if bundle.Meta.DurationSec <= 0 && lastMeta.DurationSec > 0 {
		bundle.Meta.DurationSec = lastMeta.DurationSec
	}
}

func defaultOptionsForKind(kind contracts.ActionKind, tools MediaToolset) []contracts.ActionOption {
	if kind == contracts.ActionNeedCookie {
		var opts []contracts.ActionOption
		var browsers []string
		if tools != nil {
			browsers = tools.ListCookieBrowsers()
		}
		if len(browsers) == 0 {
			browsers = []string{"chrome", "safari", "edge", "firefox"}
		}
		for i, b := range browsers {
			opts = append(opts, contracts.ActionOption{
				ID:      b,
				Label:   "使用 " + strings.ToUpper(b[:1]) + b[1:] + " Cookie",
				Primary: i == 0,
			})
		}
		opts = append(opts,
			contracts.ActionOption{ID: "cookie_file", Label: "使用 cookies.txt"},
			contracts.ActionOption{ID: "skip", Label: "无 Cookie 重试"},
		)
		return opts
	}
	return []contracts.ActionOption{
		{ID: "confirm", Label: "继续", Primary: true},
		{ID: "cancel", Label: "取消"},
	}
}

func cloneSessionState(in *SessionState) SessionState {
	if in == nil {
		return SessionState{}
	}
	cp := *in
	cp.Bundle = cloneBundle(in.Bundle)
	if in.Summary != nil {
		sumCopy := *in.Summary
		cp.Summary = &sumCopy
	}
	return cp
}

func cloneBundle(in *contracts.TranscriptBundle) *contracts.TranscriptBundle {
	if in == nil {
		return nil
	}
	cp := *in
	if in.Segments != nil {
		cp.Segments = slices.Clone(in.Segments)
	}
	if in.Glossary != nil {
		cp.Glossary = slices.Clone(in.Glossary)
	}
	return &cp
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

func bundleSegmentCount(b *contracts.TranscriptBundle) int {
	if b == nil {
		return 0
	}
	return len(b.Segments)
}

func bundleGlossaryCount(b *contracts.TranscriptBundle) int {
	if b == nil {
		return 0
	}
	return len(b.Glossary)
}

func formatBundleSummary(b *contracts.TranscriptBundle) string {
	preview := b.RawText
	if strings.TrimSpace(preview) == "" && len(b.Segments) > 0 {
		var lines []string
		for i := 0; i < len(b.Segments) && i < 12; i++ {
			lines = append(lines, fmt.Sprintf("%s %s", formatTimestamp(b.Segments[i].Start), b.Segments[i].Text))
		}
		preview = strings.Join(lines, "\n")
	}
	res := map[string]any{
		"status":         "transcript_ready",
		"title":          b.Meta.Title,
		"platform":       b.Meta.Platform,
		"language":       b.Meta.Language,
		"source_method":  b.Meta.SourceMethod,
		"segment_count":  len(b.Segments),
		"char_count":     len([]rune(b.RawText)),
		"preview_sample": truncateRunes(preview, 600),
	}
	out, _ := json.MarshalIndent(res, "", "  ")
	return string(out)
}

func formatTimestamp(sec float64) string {
	if sec < 0 || math.IsNaN(sec) || math.IsInf(sec, 0) {
		sec = 0
	}
	total := int(math.Floor(sec + 0.0001))
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("[%02d:%02d:%02d]", h, m, s)
	}
	return fmt.Sprintf("[%02d:%02d]", m, s)
}

func clampInt(n, def, maxVal int) int {
	if n <= 0 {
		return def
	}
	if n > maxVal {
		return maxVal
	}
	return n
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
