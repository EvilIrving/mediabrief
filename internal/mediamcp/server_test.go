package mediamcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/pipeline"
	"github.com/EvilIrving/mediabrief/internal/search"
	"github.com/nsgo-dev/nsgo-agio/agent"
)

type fakeToolset struct {
	mu      sync.Mutex
	cookies map[string]string
}

func (f *fakeToolset) ProbeURL(_ context.Context, url, cookieBrowser, _ string) (ProbeSummary, error) {
	f.mu.Lock()
	if f.cookies == nil {
		f.cookies = map[string]string{}
	}
	f.cookies[url] = cookieBrowser
	f.mu.Unlock()
	if cookieBrowser == "" {
		return ProbeSummary{
			URL:        url,
			Platform:   "bilibili",
			Title:      "NSGo Agio 桌面架构访谈",
			NeedCookie: true,
		}, nil
	}
	return ProbeSummary{
		URL:           url,
		Platform:      "bilibili",
		Title:         "NSGo Agio 桌面架构访谈",
		DurationSec:   120,
		SubtitleLangs: []string{"zh"},
		HasAudio:      true,
	}, nil
}

func (f *fakeToolset) FetchSubtitles(_ context.Context, url, _, cookieBrowser, _ string) (*contracts.TranscriptBundle, error) {
	if cookieBrowser == "" {
		return nil, fmt.Errorf("HTTP 403: login cookies required")
	}
	return &contracts.TranscriptBundle{
		Meta: contracts.MediaMeta{
			ID:           "bili-1",
			URL:          url,
			Platform:     "bilibili",
			Title:        "NSGo Agio 桌面架构访谈",
			Language:     "zh",
			SourceMethod: "subtitles",
			CreatedAt:    time.Now().UTC(),
		},
		Segments: []contracts.Segment{
			{Start: 5, End: 12, Text: "今天聊一下恩斯够框架和阿吉欧核心。"},
			{Start: 13, End: 25, Text: "它用本地回环 MCP 把媒体工具暴露给已登录 CLI。"},
		},
		RawText: "今天聊一下恩斯够框架和阿吉欧核心。\n它用本地回环 MCP 把媒体工具暴露给已登录 CLI。",
	}, nil
}

func (f *fakeToolset) DownloadAudio(context.Context, string, string, string) (string, contracts.MediaMeta, error) {
	return "/tmp/audio.wav", contracts.MediaMeta{Title: "Audio"}, nil
}

func (f *fakeToolset) TranscribeLocal(_ context.Context, inputPath, _, _ string) (*contracts.TranscriptBundle, error) {
	return &contracts.TranscriptBundle{
		Meta: contracts.MediaMeta{
			ID:           "local-1",
			LocalPath:    inputPath,
			Platform:     "local",
			Title:        "Local Episode",
			SourceMethod: "asr",
			CreatedAt:    time.Now().UTC(),
		},
		RawText: "Transcribed local audio.",
	}, nil
}

func (f *fakeToolset) UpdateYTDLP(context.Context) (string, error) { return "2026.12.19", nil }
func (f *fakeToolset) RunCustomYTDLP(context.Context, []string) (string, error) {
	return "ok", nil
}
func (f *fakeToolset) ListCookieBrowsers() []string { return []string{"chrome", "safari"} }
func (f *fakeToolset) ReadTextFile(path string) (*contracts.TranscriptBundle, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return &contracts.TranscriptBundle{
		Meta: contracts.MediaMeta{
			ID:           "txt-1",
			LocalPath:    path,
			Platform:     "local",
			Title:        filepath.Base(path),
			SourceMethod: "text-file",
			CreatedAt:    time.Now().UTC(),
		},
		RawText: strings.TrimSpace(string(data)),
	}, nil
}

type fakeSearch struct{}

func (fakeSearch) ProviderID() string { return "anysearch" }
func (fakeSearch) Search(_ context.Context, req search.SearchRequest) (search.SearchResponse, error) {
	return search.SearchResponse{
		Provider: "anysearch",
		Query:    req.Query,
		Results: []search.SearchHit{
			{
				Title:   "NSGo Agio - Agent Core for NSGo Apps",
				URL:     "https://nsgo.dev/agio/",
				Snippet: "NSGo and Agio power native desktop and mobile agent apps in Go.",
			},
		},
	}, nil
}
func (f fakeSearch) BatchSearch(ctx context.Context, reqs []search.SearchRequest) ([]search.BatchSearchResult, error) {
	out := make([]search.BatchSearchResult, len(reqs))
	for i, r := range reqs {
		resp, _ := f.Search(ctx, r)
		out[i] = search.BatchSearchResult{Query: r.Query, Response: resp}
	}
	return out, nil
}
func (fakeSearch) Extract(_ context.Context, targetURL string) (search.ExtractResponse, error) {
	return search.ExtractResponse{Provider: "anysearch", URL: targetURL, Title: "Agio Docs", Content: "Agio documentation."}, nil
}
func (fakeSearch) ListSubDomains(_ context.Context, _ []string) (search.SubDomainsResponse, error) {
	return search.SubDomainsResponse{Provider: "anysearch"}, nil
}
func (fakeSearch) Ping(context.Context) (string, error) { return "ok", nil }

func callMCPTool(t *testing.T, srv agent.MCPServer, toolName string, args map[string]any) (string, bool) {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      toolName,
			"arguments": args,
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal rpc: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, srv.URL, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range srv.Headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	var rpcResp struct {
		Result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		t.Fatalf("decode rpc response: %v", err)
	}
	if rpcResp.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", rpcResp.Error)
	}
	if len(rpcResp.Result.Content) == 0 {
		return "", rpcResp.Result.IsError
	}
	return rpcResp.Result.Content[0].Text, rpcResp.Result.IsError
}

func TestSkillDirAndEndToEndMediaMCPWorkflow(t *testing.T) {
	tmp := t.TempDir()
	skillDir, err := EnsureSkillDir(filepath.Join(tmp, "skills"))
	if err != nil {
		t.Fatalf("EnsureSkillDir: %v", err)
	}
	skillBytes, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	if err != nil || !strings.Contains(string(skillBytes), "save_summary") {
		t.Fatalf("expected valid SKILL.md, err=%v", err)
	}

	var (
		mu          sync.Mutex
		gotAction   *contracts.ActionRequest
		gotSummary  *contracts.SummaryResult
		lastStatus  contracts.SessionStatus
		bundleCalls int
	)

	srv, err := Listen(ServerOptions{
		Tools:  &fakeToolset{},
		Search: fakeSearch{},
		Hooks: Hooks{
			OnStatus: func(_ string, status contracts.SessionStatus, _, _, _ string) {
				mu.Lock()
				lastStatus = status
				mu.Unlock()
			},
			OnBundle: func(_ string, _ *contracts.TranscriptBundle, _ bool) {
				mu.Lock()
				bundleCalls++
				mu.Unlock()
			},
			OnAction: func(_ string, act contracts.ActionRequest) {
				mu.Lock()
				cp := act
				gotAction = &cp
				mu.Unlock()
			},
			OnSummary: func(_ string, _ *contracts.TranscriptBundle, sum *contracts.SummaryResult) {
				mu.Lock()
				cp := *sum
				gotSummary = &cp
				mu.Unlock()
			},
		},
	})
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer srv.Close()

	// Unauthenticated requests must be rejected with 401.
	unauthReq, _ := http.NewRequest(http.MethodPost, srv.Agent().URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth request: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated call, got %d", unauthResp.StatusCode)
	}

	artA := filepath.Join(tmp, "art-a")
	artB := filepath.Join(tmp, "art-b")
	agentA := srv.RegisterSession(SessionState{
		SessionID:      "sess-a",
		SourceURL:      "https://www.bilibili.com/video/BV1agio",
		OutputLanguage: "zh",
		SummaryMode:    "standard",
		ArtifactDir:    artA,
		Model:          "claude:claude-sonnet-4-6",
	})
	agentB := srv.RegisterSession(SessionState{
		SessionID:      "sess-b",
		SourceURL:      "https://www.youtube.com/watch?v=isolated",
		OutputLanguage: "en",
		SummaryMode:    "two_step",
		ArtifactDir:    artB,
	})

	// Per-session token isolation: each token sees only its own SessionState.
	ctxA, isErr := callMCPTool(t, agentA, "get_session_context", nil)
	if isErr || !strings.Contains(ctxA, `"session_id": "sess-a"`) {
		t.Fatalf("unexpected context A: %s (isErr=%v)", ctxA, isErr)
	}
	ctxB, isErr := callMCPTool(t, agentB, "get_session_context", nil)
	if isErr || !strings.Contains(ctxB, `"session_id": "sess-b"`) || !strings.Contains(ctxB, `"summary_mode": "two_step"`) {
		t.Fatalf("unexpected context B: %s (isErr=%v)", ctxB, isErr)
	}

	// 1. Probe URL -> detects NeedCookie -> agent calls request_user_action.
	probeOut, isErr := callMCPTool(t, agentA, "probe_url", map[string]any{"url": "https://www.bilibili.com/video/BV1agio"})
	if isErr || !strings.Contains(probeOut, `"need_cookie": true`) {
		t.Fatalf("unexpected probe output: %s (isErr=%v)", probeOut, isErr)
	}
	_, isErr = callMCPTool(t, agentA, "request_user_action", map[string]any{
		"kind":   "need_cookie",
		"title":  "需要 Bilibili 登录 Cookie",
		"detail": "高清字幕接口要求浏览器登录态。",
	})
	if isErr {
		t.Fatal("request_user_action failed")
	}
	mu.Lock()
	if gotAction == nil || gotAction.Kind != contracts.ActionNeedCookie || lastStatus != contracts.StatusWaitingUser {
		t.Fatalf("expected need_cookie action and waiting_user status, got action=%+v status=%q", gotAction, lastStatus)
	}
	mu.Unlock()

	// 2. UI resolves cookie -> UpdateSession -> fetch_subtitles succeeds.
	srv.UpdateSession("sess-a", func(st *SessionState) {
		st.CookieBrowser = "chrome"
	})
	subOut, isErr := callMCPTool(t, agentA, "fetch_subtitles", map[string]any{"url": "https://www.bilibili.com/video/BV1agio"})
	if isErr || !strings.Contains(subOut, `"transcript_ready"`) {
		t.Fatalf("fetch_subtitles failed: %s (isErr=%v)", subOut, isErr)
	}

	// 3. Read transcript, verify spelling via web_search, and apply homophone edits + glossary.
	readOut, isErr := callMCPTool(t, agentA, "read_transcript", nil)
	if isErr || !strings.Contains(readOut, "恩斯够") {
		t.Fatalf("read_transcript missing expected segment: %s", readOut)
	}
	searchOut, isErr := callMCPTool(t, agentA, "web_search", map[string]any{"query": "NSGo Agio"})
	if isErr || !strings.Contains(searchOut, "nsgo.dev/agio") {
		t.Fatalf("web_search unexpected: %s", searchOut)
	}
	editOut, isErr := callMCPTool(t, agentA, "apply_transcript_edits", map[string]any{
		"replacements": []map[string]any{
			{"find": "恩斯够", "replace": "NSGo", "reason": "Official framework name"},
			{"find": "阿吉欧", "replace": "Agio", "reason": "Official agent core name"},
		},
		"glossary": []map[string]any{
			{"term": "恩斯够", "canonical": "NSGo", "translation": "NSGo 原生桌面引擎", "reference_url": "https://nsgo.dev/"},
			{"term": "阿吉欧", "canonical": "Agio", "translation": "Agio Agent 核心", "reference_url": "https://nsgo.dev/agio/"},
		},
	})
	if isErr || !strings.Contains(editOut, `"glossary_count":2`) {
		t.Fatalf("apply_transcript_edits failed: %s (isErr=%v)", editOut, isErr)
	}

	// 4. Save structured summary -> writes all 5 Brief artifacts and sets StatusReady.
	sumMD := "## 核心结论\n\nNSGo 与 Agio 通过本地回环 MCP 统一复用本机已登录 Coding Agent CLI。\n\n## 章节脉络\n\n- [00:05] 介绍 NSGo 与 Agio 架构分工\n- [00:13] 说明回环 MCP 工具注入机制"
	saveOut, isErr := callMCPTool(t, agentA, "save_summary", map[string]any{
		"summary_markdown": sumMD,
	})
	if isErr || !strings.Contains(saveOut, `"status":"saved"`) {
		t.Fatalf("save_summary failed: %s (isErr=%v)", saveOut, isErr)
	}

	mu.Lock()
	if gotSummary == nil || lastStatus != contracts.StatusReady || bundleCalls < 2 {
		t.Fatalf("expected summary hook and StatusReady, got summary=%+v status=%q bundleCalls=%d", gotSummary, lastStatus, bundleCalls)
	}
	mu.Unlock()

	for _, name := range []string{"source.txt", "segments.json", "meta.json", "summary.md", "transcript.md"} {
		if _, err := os.Stat(filepath.Join(artA, name)); err != nil {
			t.Fatalf("missing exported artifact %s: %v", name, err)
		}
	}
	metaRaw, err := os.ReadFile(filepath.Join(artA, "meta.json"))
	if err != nil {
		t.Fatalf("read meta.json: %v", err)
	}
	var meta pipeline.ArtifactMeta
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		t.Fatalf("unmarshal meta.json: %v", err)
	}
	if len(meta.Glossary) != 2 || meta.Glossary[0].Canonical != "NSGo" || meta.Model != "claude:claude-sonnet-4-6" {
		t.Fatalf("unexpected meta.json content: %+v", meta)
	}
	transcriptBytes, _ := os.ReadFile(filepath.Join(artA, "transcript.md"))
	if !strings.Contains(string(transcriptBytes), "NSGo") || !strings.Contains(string(transcriptBytes), "Agio") {
		t.Fatalf("expected corrected terms in transcript.md, got: %s", string(transcriptBytes))
	}
}
