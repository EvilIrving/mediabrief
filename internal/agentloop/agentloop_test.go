package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
	"github.com/EvilIrving/mediabrief/internal/search"
)

type fakeToolset struct {
	mu               sync.Mutex
	probeFn          func(ctx context.Context, url, cookieBrowser, cookieFile string) (ProbeSummary, error)
	fetchSubFn       func(ctx context.Context, url, lang, cookieBrowser, cookieFile string) (*contracts.TranscriptBundle, error)
	downloadAudioFn  func(ctx context.Context, url, cookieBrowser, cookieFile string) (string, contracts.MediaMeta, error)
	transcribeFn     func(ctx context.Context, inputPath, langHint, engineID string) (*contracts.TranscriptBundle, error)
	updateYTDLPFn    func(ctx context.Context) (string, error)
	runCustomYTDLPFn func(ctx context.Context, args []string) (string, error)
	browsers         []string
	readTextFn       func(path string) (*contracts.TranscriptBundle, error)

	probeCalls     int
	fetchSubCalls  int
	lastCookieUsed string
}

func (f *fakeToolset) ProbeURL(ctx context.Context, url, cookieBrowser, cookieFile string) (ProbeSummary, error) {
	f.mu.Lock()
	f.probeCalls++
	f.lastCookieUsed = cookieBrowser
	fn := f.probeFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, url, cookieBrowser, cookieFile)
	}
	return ProbeSummary{URL: url, Platform: "youtube", Title: "Demo Video", SubtitleLangs: []string{"en"}, HasAudio: true}, nil
}

func (f *fakeToolset) FetchSubtitles(ctx context.Context, url, lang, cookieBrowser, cookieFile string) (*contracts.TranscriptBundle, error) {
	f.mu.Lock()
	f.fetchSubCalls++
	f.lastCookieUsed = cookieBrowser
	fn := f.fetchSubFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, url, lang, cookieBrowser, cookieFile)
	}
	return &contracts.TranscriptBundle{
		Meta: contracts.MediaMeta{
			ID:           "vid123",
			URL:          url,
			Platform:     "youtube",
			Title:        "Demo Video",
			Language:     "en",
			SourceMethod: "subtitles",
			CreatedAt:    time.Now().UTC(),
		},
		RawText: "Hello world. Today we build MediaBrief in Go.",
		Segments: []contracts.Segment{
			{Start: 0, End: 4, Text: "Hello world."},
			{Start: 4, End: 10, Text: "Today we build MediaBrief in Go."},
		},
	}, nil
}

func (f *fakeToolset) DownloadAudio(ctx context.Context, url, cookieBrowser, cookieFile string) (string, contracts.MediaMeta, error) {
	if f.downloadAudioFn != nil {
		return f.downloadAudioFn(ctx, url, cookieBrowser, cookieFile)
	}
	return "/tmp/audio.m4a", contracts.MediaMeta{URL: url, Title: "Audio Title"}, nil
}

func (f *fakeToolset) TranscribeLocal(ctx context.Context, inputPath, langHint, engineID string) (*contracts.TranscriptBundle, error) {
	if f.transcribeFn != nil {
		return f.transcribeFn(ctx, inputPath, langHint, engineID)
	}
	return &contracts.TranscriptBundle{
		Meta:    contracts.MediaMeta{ID: "asr1", LocalPath: inputPath, Platform: "local", Title: "Local Audio", SourceMethod: "asr:" + engineID},
		RawText: "Transcribed text.",
	}, nil
}

func (f *fakeToolset) UpdateYTDLP(ctx context.Context) (string, error) {
	if f.updateYTDLPFn != nil {
		return f.updateYTDLPFn(ctx)
	}
	return "yt-dlp updated", nil
}

func (f *fakeToolset) RunCustomYTDLP(ctx context.Context, args []string) (string, error) {
	if f.runCustomYTDLPFn != nil {
		return f.runCustomYTDLPFn(ctx, args)
	}
	return "ok", nil
}

func (f *fakeToolset) ListCookieBrowsers() []string {
	if len(f.browsers) > 0 {
		return f.browsers
	}
	return []string{"chrome", "safari"}
}

func (f *fakeToolset) ReadTextFile(path string) (*contracts.TranscriptBundle, error) {
	if f.readTextFn != nil {
		return f.readTextFn(path)
	}
	return &contracts.TranscriptBundle{
		Meta:    contracts.MediaMeta{ID: "txt1", LocalPath: path, Platform: "local", Title: "Notes", SourceMethod: "text-file"},
		RawText: "Local transcript file body.",
	}, nil
}

func writeOpenAISSE(w http.ResponseWriter, chunks ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for _, c := range chunks {
		fmt.Fprintf(w, "data: %s\n\n", c)
		if flusher != nil {
			flusher.Flush()
		}
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func TestOpenAIMultiTurnToolCallsAndHandoff(t *testing.T) {
	var turn int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test-openai-key" {
			t.Errorf("unexpected auth header: %s", got)
		}
		n := atomic.AddInt32(&turn, 1)
		switch n {
		case 1:
			// Turn 1: stream text + probe_url tool call split across argument chunks.
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"content":"Inspecting "}}]}`,
				`{"choices":[{"delta":{"content":"video..."}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"probe_url","arguments":"{\"url\":"}}]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"https://youtube.com/watch?v=demo\"}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 2:
			// Turn 2: call fetch_subtitles.
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_2","type":"function","function":{"name":"fetch_subtitles","arguments":"{\"url\":\"https://youtube.com/watch?v=demo\",\"lang\":\"en\"}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 3:
			// Turn 3: call handoff_transcript.
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"content":" Subtitles ready."}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_3","type":"function","function":{"name":"handoff_transcript","arguments":"{\"title\":\"MediaBrief Demo\"}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		default:
			t.Errorf("unexpected extra turn %d", n)
			http.Error(w, "too many turns", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	client := llm.NewAdapter(llm.Config{
		Protocol: "openai",
		BaseURL:  srv.URL + "/v1",
		APIKey:   "sk-test-openai-key",
		Model:    "gpt-6.1-sol",
	})
	tools := &fakeToolset{}
	agent := NewAgent(client, tools, AgentConfig{
		MaxTurns:      10,
		OutputLang:    "en",
		LLMConfigured: true,
	})

	sess := &contracts.Session{ID: "s-multi", OutputLanguage: "en"}
	var (
		deltas      strings.Builder
		toolEvents  []contracts.ToolEvent
		readyCount  int
		readyBundle *contracts.TranscriptBundle
	)

	res, err := agent.RunTurn(context.Background(), sess, "Summarize https://youtube.com/watch?v=demo", Callbacks{
		OnTextDelta: func(d string) { deltas.WriteString(d) },
		OnToolUpdate: func(ev contracts.ToolEvent) {
			toolEvents = append(toolEvents, ev)
		},
		OnTranscriptReady: func(b *contracts.TranscriptBundle) {
			readyCount++
			readyBundle = b
		},
	})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if res.StoppedReason != "handoff" {
		t.Fatalf("expected StoppedReason=handoff, got %q", res.StoppedReason)
	}
	if res.TurnsUsed != 3 {
		t.Fatalf("expected 3 turns, got %d", res.TurnsUsed)
	}
	if readyCount != 1 || readyBundle == nil {
		t.Fatalf("expected OnTranscriptReady once, got count=%d", readyCount)
	}
	if readyBundle.Meta.Title != "MediaBrief Demo" {
		t.Fatalf("expected handoff title override 'MediaBrief Demo', got %q", readyBundle.Meta.Title)
	}
	if !strings.Contains(deltas.String(), "Inspecting video...") {
		t.Fatalf("missing streamed text deltas: %q", deltas.String())
	}
	if len(toolEvents) != 6 { // 3 tools x (running + done)
		t.Fatalf("expected 6 tool events, got %d", len(toolEvents))
	}
}

func TestCookieActionRequestPauseAndResumeSameSession(t *testing.T) {
	var turn int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&turn, 1)
		switch n {
		case 1:
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"probe_url","arguments":"{\"url\":\"https://www.bilibili.com/video/BV1test\"}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 2:
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"content":"Bilibili requires cookies."}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c2","type":"function","function":{"name":"request_user_action","arguments":"{\"kind\":\"need_cookie\",\"title\":\"Select browser cookies\",\"detail\":\"Please share Chrome cookies to fetch Bilibili subtitles.\",\"platform\":\"bilibili\",\"options\":[{\"id\":\"browser_chrome\",\"label\":\"Use Chrome cookies\",\"primary\":true}]}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 3:
			// Resumed turn: verify tool result was supplied for c2, then fetch subtitles!
			var body struct {
				Messages []map[string]any `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			foundToolResult := false
			for _, m := range body.Messages {
				if m["role"] == "tool" && m["tool_call_id"] == "c2" {
					foundToolResult = true
				}
			}
			if !foundToolResult {
				t.Errorf("resumed turn missing tool result for c2")
			}
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c3","type":"function","function":{"name":"fetch_subtitles","arguments":"{\"url\":\"https://www.bilibili.com/video/BV1test\"}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 4:
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"content":"Done! Subtitles fetched with Chrome cookies."},"finish_reason":"stop"}]}`,
			)
		}
	}))
	defer srv.Close()

	tools := &fakeToolset{
		probeFn: func(ctx context.Context, url, cookieBrowser, cookieFile string) (ProbeSummary, error) {
			if cookieBrowser == "" {
				return ProbeSummary{URL: url, Platform: "bilibili", NeedCookie: true, Note: "Login required"}, nil
			}
			return ProbeSummary{URL: url, Platform: "bilibili", SubtitleLangs: []string{"zh"}}, nil
		},
		fetchSubFn: func(ctx context.Context, url, lang, cookieBrowser, cookieFile string) (*contracts.TranscriptBundle, error) {
			if cookieBrowser != "chrome" {
				return nil, fmt.Errorf("expected chrome cookie browser, got %q", cookieBrowser)
			}
			return &contracts.TranscriptBundle{
				Meta:    contracts.MediaMeta{ID: "bili1", URL: url, Platform: "bilibili", Title: "Bili Video", SourceMethod: "subtitles"},
				RawText: "你好世界，这是 B 站字幕。",
			}, nil
		},
	}

	client := llm.NewAdapter(llm.Config{Protocol: "openai", BaseURL: srv.URL + "/v1", APIKey: "sk-test", Model: "gpt-6.1-sol"})
	agent := NewAgent(client, tools, AgentConfig{MaxTurns: 10, LLMConfigured: true})
	sess := &contracts.Session{ID: "s-cookie"}

	var gotAction *contracts.ActionRequest
	res1, err := agent.RunTurn(context.Background(), sess, "https://www.bilibili.com/video/BV1test", Callbacks{
		OnActionRequest: func(req contracts.ActionRequest) {
			rCopy := req
			gotAction = &rCopy
		},
	})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if res1.StoppedReason != "action_required" || res1.Status != contracts.StatusWaitingUser || gotAction == nil {
		t.Fatalf("expected pause on action_required, got %+v", res1)
	}
	if gotAction.Kind != contracts.ActionNeedCookie {
		t.Fatalf("expected need_cookie action, got %s", gotAction.Kind)
	}

	// Resume in the SAME session with Chrome cookies chosen!
	var readyBundle *contracts.TranscriptBundle
	res2, err := agent.ResumeAction(context.Background(), sess, gotAction.ID, "browser_chrome", "chrome", Callbacks{
		OnTranscriptReady: func(b *contracts.TranscriptBundle) {
			readyBundle = b
		},
	})
	if err != nil {
		t.Fatalf("ResumeAction failed: %v", err)
	}
	if res2.StoppedReason != "completed" || readyBundle == nil {
		t.Fatalf("expected completed resume with bundle, got %+v", res2)
	}
	if tools.lastCookieUsed != "chrome" {
		t.Fatalf("expected chrome cookie browser propagated to fetch_subtitles, got %q", tools.lastCookieUsed)
	}
	// Verify original persisted action was marked resolved.
	foundResolved := false
	for _, m := range sess.Messages {
		if m.Action != nil && m.Action.ID == gotAction.ID && m.Action.Resolved && m.Action.ChosenID == "browser_chrome" {
			foundResolved = true
		}
	}
	if !foundResolved {
		t.Fatalf("expected action to be marked resolved in session messages")
	}
}

func TestDoomLoopGuardStopsAfterTwoIdenticalFailures(t *testing.T) {
	var turns int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&turns, 1)
		// LLM stubbornly repeats the exact same failing probe_url call every turn.
		writeOpenAISSE(w,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"loop_call","type":"function","function":{"name":"probe_url","arguments":"{\"url\":\"https://example.com/private\"}"}}]},"finish_reason":"tool_calls"}]}`,
		)
	}))
	defer srv.Close()

	tools := &fakeToolset{
		probeFn: func(ctx context.Context, url, cookieBrowser, cookieFile string) (ProbeSummary, error) {
			return ProbeSummary{}, errors.New("HTTP 403 Forbidden: Sign in to confirm you're not a bot")
		},
	}
	client := llm.NewAdapter(llm.Config{Protocol: "openai", BaseURL: srv.URL + "/v1", APIKey: "sk-test", Model: "gpt-6.1-sol"})
	agent := NewAgent(client, tools, AgentConfig{MaxTurns: 10, LLMConfigured: true})

	sess := &contracts.Session{ID: "s-doom"}
	res, err := agent.RunTurn(context.Background(), sess, "https://example.com/private", Callbacks{})
	if err != nil {
		t.Fatalf("RunTurn returned unexpected error: %v", err)
	}
	if res.StoppedReason != "doom_loop" {
		t.Fatalf("expected StoppedReason=doom_loop, got %q", res.StoppedReason)
	}
	if res.PendingAction == nil || res.PendingAction.Kind != contracts.ActionNeedCookie {
		t.Fatalf("expected cookie ActionRequest on 403 doom loop, got %+v", res.PendingAction)
	}
	if got := atomic.LoadInt32(&turns); got != 2 {
		t.Fatalf("expected doom loop to stop after 2 turns, ran %d turns", got)
	}
}

func TestAnthropicSSEParsingAndToolUse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected Anthropic path: %s", r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "sk-ant-key-99999999" {
			t.Errorf("missing x-api-key header")
		}
		if r.Header.Get("anthropic-version") != "2023-06-01" {
			t.Errorf("missing anthropic-version header")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		events := []string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\"}}\n\n",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Checking \"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"subtitles.\"}}\n\n",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_01\",\"name\":\"probe_url\",\"input\":{}}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"url\\\":\"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"\\\"https://youtu.be/abc\\\"}\"}}\n\n",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}\n\n",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"}}\n\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		}
		for _, e := range events {
			_, _ = w.Write([]byte(e))
		}
	}))
	defer srv.Close()

	client := llm.NewAdapter(llm.Config{
		Protocol: "anthropic",
		BaseURL:  srv.URL,
		APIKey:   "sk-ant-key-99999999",
		Model:    "claude-sonnet-5-5",
	})

	var streamed strings.Builder
	resp, err := client.StreamChat(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{
			{Role: "system", Content: "Be brief."},
			{Role: "user", Content: "Probe video"},
		},
		Tools: BuiltInToolSpecs()[:1],
	}, func(delta string) {
		streamed.WriteString(delta)
	})
	if err != nil {
		t.Fatalf("Anthropic StreamChat failed: %v", err)
	}
	if streamed.String() != "Checking subtitles." || resp.Content != "Checking subtitles." {
		t.Fatalf("unexpected Anthropic content: %q / %q", streamed.String(), resp.Content)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "toolu_01" || resp.ToolCalls[0].Name != "probe_url" {
		t.Fatalf("unexpected Anthropic tool calls: %+v", resp.ToolCalls)
	}
	if resp.ToolCalls[0].Arguments != `{"url":"https://youtu.be/abc"}` {
		t.Fatalf("unexpected tool arguments: %q", resp.ToolCalls[0].Arguments)
	}
	if resp.FinishReason != "tool_use" {
		t.Fatalf("expected finish_reason=tool_use, got %q", resp.FinishReason)
	}
}

func TestLLMRetryAndAPIKeySanitization(t *testing.T) {
	var attempts int32
	secretKey := "sk-super-secret-value-987654321"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&attempts, 1)
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit hit"}}`))
			return
		}
		if n == 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`upstream down`))
			return
		}
		writeOpenAISSE(w, `{"choices":[{"delta":{"content":"Recovered!"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	client := llm.NewAdapter(llm.Config{
		Protocol:       "openai",
		BaseURL:        srv.URL + "/v1",
		APIKey:         secretKey,
		Model:          "gpt-6.1-sol",
		MaxRetries:     2,
		RetryBaseDelay: 10 * time.Millisecond,
	})

	resp, err := client.StreamChat(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{{Role: "user", Content: "hi"}},
	}, nil)
	if err != nil {
		t.Fatalf("expected retry recovery, got err: %v", err)
	}
	if resp.Content != "Recovered!" || atomic.LoadInt32(&attempts) != 3 {
		t.Fatalf("unexpected retry outcome: content=%q attempts=%d", resp.Content, attempts)
	}

	// Verify API key is never leaked in HTTP error responses.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key ` + secretKey + ` rejected"}}`))
	}))
	defer errSrv.Close()

	errClient := llm.NewAdapter(llm.Config{
		Protocol: "openai",
		BaseURL:  errSrv.URL + "/v1",
		APIKey:   secretKey,
		Model:    "gpt-6.1-sol",
	})
	_, err = errClient.StreamChat(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{{Role: "user", Content: "hi"}},
	}, nil)
	if err == nil {
		t.Fatalf("expected error on HTTP 400")
	}
	if strings.Contains(err.Error(), secretKey) {
		t.Fatalf("API key leaked into error message: %s", err.Error())
	}
}

func TestRunSmartOrAgentFastPathWithoutLLMKey(t *testing.T) {
	tools := &fakeToolset{}
	agent := NewAgent(nil, tools, AgentConfig{LLMConfigured: false})

	// URL fast-path fetches subtitles directly.
	sess := &contracts.Session{ID: "s-fast-url"}
	var gotBundle *contracts.TranscriptBundle
	res, err := agent.RunSmartOrAgent(context.Background(), sess, "https://youtube.com/watch?v=fast1", Callbacks{
		OnTranscriptReady: func(b *contracts.TranscriptBundle) { gotBundle = b },
	})
	if err != nil {
		t.Fatalf("RunSmartOrAgent URL failed: %v", err)
	}
	if res.StoppedReason != "fast_path" || gotBundle == nil {
		t.Fatalf("expected fast_path bundle, got %+v", res)
	}

	// Local text file fast-path.
	sessFile := &contracts.Session{ID: "s-fast-file"}
	resFile, err := agent.RunSmartOrAgent(context.Background(), sessFile, "/tmp/lecture.srt", Callbacks{})
	if err != nil {
		t.Fatalf("RunSmartOrAgent file failed: %v", err)
	}
	if resFile.Bundle == nil || resFile.Bundle.Meta.SourceMethod != "text-file" {
		t.Fatalf("expected text-file bundle, got %+v", resFile.Bundle)
	}

	// Plain chat without LLM key provides guidance.
	sessChat := &contracts.Session{ID: "s-fast-chat"}
	resChat, err := agent.RunSmartOrAgent(context.Background(), sessChat, "hello there", Callbacks{})
	if err != nil {
		t.Fatalf("RunSmartOrAgent chat failed: %v", err)
	}
	if !strings.Contains(resChat.AssistantMessage.Content, "API key") {
		t.Fatalf("expected API key guidance, got %q", resChat.AssistantMessage.Content)
	}
}

func TestDetectCLIsAndBuilder(t *testing.T) {
	mockLookup := func(bin string) (string, error) {
		switch bin {
		case "claude":
			return "/usr/local/bin/claude", nil
		case "opencode":
			return "/opt/homebrew/bin/opencode", nil
		default:
			return "", errors.New("not found")
		}
	}

	statuses := detectCLIsWithLookup(mockLookup)
	if len(statuses) != 4 {
		t.Fatalf("expected 4 CLI entries, got %d", len(statuses))
	}
	installed := map[string]bool{}
	for _, st := range statuses {
		installed[st.ID] = st.Installed
	}
	if !installed["claude"] || !installed["opencode"] || installed["codex"] || installed["pi"] {
		t.Fatalf("unexpected CLI detection map: %+v", installed)
	}

	runner := &CLIRunner{lookPath: mockLookup}
	bin, args, err := runner.BuildCommand("claude", "extract https://example.com/v")
	if err != nil {
		t.Fatalf("BuildCommand claude failed: %v", err)
	}
	if bin != "/usr/local/bin/claude" || len(args) < 2 || args[0] != "-p" {
		t.Fatalf("unexpected claude command: %s %v", bin, args)
	}
	if _, _, err := runner.BuildCommand("codex", "hi"); err == nil {
		t.Fatalf("expected error for missing codex binary")
	}
}

func TestStreamContextCancellationAndMaxTurns(t *testing.T) {
	// Test streaming cancellation mid-response.
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()

	client := llm.NewAdapter(llm.Config{
		Protocol: "openai",
		BaseURL:  srv.URL + "/v1",
		APIKey:   "sk-cancel-test",
		Model:    "gpt-6.1-sol",
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	_, err := client.StreamChat(ctx, llm.ChatRequest{
		Messages: []llm.Message{{Role: "user", Content: "stream"}},
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Test MaxTurns bound stops loop cleanly even if distinct calls keep succeeding.
	var step int32
	loopSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&step, 1)
		writeOpenAISSE(w,
			fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c_%d","type":"function","function":{"name":"probe_url","arguments":"{\"url\":\"https://example.com/%d\"}"}}]},"finish_reason":"tool_calls"}]}`, n, n),
		)
	}))
	defer loopSrv.Close()

	loopLLM := llm.NewAdapter(llm.Config{
		Protocol: "openai",
		BaseURL:  loopSrv.URL + "/v1",
		APIKey:   "sk-loop-test",
		Model:    "gpt-6.1-sol",
	})
	agent := NewAgent(loopLLM, &fakeToolset{}, AgentConfig{MaxTurns: 3, LLMConfigured: true})
	res, err := agent.RunTurn(context.Background(), &contracts.Session{ID: "s-max"}, "explore", Callbacks{})
	if err != nil {
		t.Fatalf("MaxTurns RunTurn failed: %v", err)
	}
	if res.StoppedReason != "max_turns" || res.TurnsUsed != 3 {
		t.Fatalf("expected max_turns after 3 turns, got reason=%q turns=%d", res.StoppedReason, res.TurnsUsed)
	}
}

func TestAgentSearchAssistedASRCorrectionAndHandoff(t *testing.T) {
	t.Setenv("ANYSEARCH_API_KEY", "")

	var batchQueriesSeen []string
	var batchMu sync.Mutex
	anySearchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/search" || r.Method != http.MethodPost {
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
			return
		}
		var reqBody struct {
			Query string `json:"query"`
			Zone  string `json:"zone"`
		}
		if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		batchMu.Lock()
		batchQueriesSeen = append(batchQueriesSeen, reqBody.Query)
		batchMu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(reqBody.Query, "恩斯够") || strings.Contains(strings.ToLower(reqBody.Query), "nsgo") {
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"results":[{"title":"NSGo - Cross-platform Native Desktop UI for Go","url":"https://nsgo.dev/docs","content":"NSGo v0.7.0 builds native macOS and Windows desktop apps in Go.","site_name":"nsgo.dev"}],"metadata":{"total_results":1,"search_time_ms":8}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"results":[{"title":"Andrej Karpathy - Software 3.0 & Agent Loops","url":"https://karpathy.ai/talks","content":"Andrej Karpathy (安德烈·卡帕西) describes LLM tool loops.","site_name":"karpathy.ai"}],"metadata":{"total_results":1,"search_time_ms":9}}}`))
	}))
	defer anySearchSrv.Close()

	var llmTurn int32
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var chatReq struct {
			Messages []struct {
				Role       string `json:"role"`
				ToolName   string `json:"name"`
				ToolCallID string `json:"tool_call_id"`
				Content    string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&chatReq)

		n := atomic.AddInt32(&llmTurn, 1)
		switch n {
		case 1:
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"asr_1","type":"function","function":{"name":"transcribe_local","arguments":"{\"input_path\":\"/tmp/episode.m4a\"}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 2:
			lastMsg := chatReq.Messages[len(chatReq.Messages)-1]
			if !strings.Contains(lastMsg.Content, "read_transcript") {
				t.Errorf("expected formatBundleToolOutput tip mentioning read_transcript, got %s", lastMsg.Content)
			}
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"asr_2","type":"function","function":{"name":"read_transcript","arguments":"{\"offset\":0,\"limit\":20}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 3:
			lastMsg := chatReq.Messages[len(chatReq.Messages)-1]
			if !strings.Contains(lastMsg.Content, "[0] [00:00]") || !strings.Contains(lastMsg.Content, "恩斯够") {
				t.Errorf("expected timestamped ASR segments in read_transcript output, got %s", lastMsg.Content)
			}
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"asr_3","type":"function","function":{"name":"web_batch_search","arguments":"{\"queries\":[\"恩斯够 Go 桌面框架\",{\"query\":\"卡帕西 Agent 循环\",\"zone\":\"intl\"}],\"max_results\":3}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 4:
			lastMsg := chatReq.Messages[len(chatReq.Messages)-1]
			if !strings.Contains(lastMsg.Content, "NSGo") || !strings.Contains(lastMsg.Content, "Andrej Karpathy") {
				t.Errorf("expected batch search evidence for NSGo and Andrej Karpathy, got %s", lastMsg.Content)
			}
			editArgs := `{"replacements":[{"find":"恩斯够","replace":"NSGo","reason":"Official Go native UI framework spelling"},{"find":"卡帕西","replace":"Andrej Karpathy","reason":"Speaker proper noun verified via karpathy.ai"}],"glossary":[{"term":"恩斯够","canonical":"NSGo","translation":"NSGo 原生桌面框架","reference_url":"https://nsgo.dev/docs"},{"term":"卡帕西","canonical":"Andrej Karpathy","translation":"安德烈·卡帕西","reference_url":"https://karpathy.ai/talks"}],"note":"Fixed ASR homophones via AnySearch"}`
			escapedArgs, _ := json.Marshal(editArgs)
			writeOpenAISSE(w,
				fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"asr_4","type":"function","function":{"name":"apply_transcript_edits","arguments":%s}}]},"finish_reason":"tool_calls"}]}`, string(escapedArgs)),
			)
		case 5:
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"content":"已通过检索完成专有名词纠偏并转交摘要管线。"}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"asr_5","type":"function","function":{"name":"handoff_transcript","arguments":"{\"title\":\"NSGo 与 Agent 架构访谈\",\"language\":\"zh\"}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		default:
			t.Errorf("unexpected extra turn %d", n)
			http.Error(w, "unexpected turn", http.StatusInternalServerError)
		}
	}))
	defer llmSrv.Close()

	tools := &fakeToolset{
		transcribeFn: func(ctx context.Context, inputPath, langHint, engineID string) (*contracts.TranscriptBundle, error) {
			return &contracts.TranscriptBundle{
				Meta: contracts.MediaMeta{
					ID:           "asr_ep1",
					LocalPath:    inputPath,
					Platform:     "local",
					Title:        "episode.m4a",
					Language:     "zh",
					SourceMethod: "asr:macos-mlx",
					CreatedAt:    time.Now().UTC(),
				},
				RawText: "今天我们用恩斯够构建跨端桌面应用\n正如卡帕西提到的工具循环设计",
				Segments: []contracts.Segment{
					{Start: 0, End: 11, Text: "今天我们用恩斯够构建跨端桌面应用"},
					{Start: 12, End: 25, Text: "正如卡帕西提到的工具循环设计"},
				},
			}, nil
		},
	}

	searchClient := search.NewClient(search.Config{
		Provider:         "anysearch",
		BaseURL:          anySearchSrv.URL,
		AnySearchEnvPath: filepath.Join(t.TempDir(), "empty.env"),
	})
	llmClient := llm.NewAdapter(llm.Config{
		Protocol: "openai",
		BaseURL:  llmSrv.URL + "/v1",
		APIKey:   "sk-test-asr-search",
		Model:    "gpt-6.1-sol",
	})
	agent := NewAgent(llmClient, tools, AgentConfig{
		MaxTurns:      10,
		OutputLang:    "zh",
		LLMConfigured: true,
		Search:        searchClient,
	})

	sess := &contracts.Session{ID: "s-asr-correct", OutputLanguage: "zh"}
	var updatedCalls int
	res, err := agent.RunTurn(context.Background(), sess, "/tmp/episode.m4a", Callbacks{
		OnTranscriptUpdated: func(b *contracts.TranscriptBundle) {
			updatedCalls++
		},
	})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if res.StoppedReason != "handoff" {
		t.Fatalf("expected StoppedReason=handoff, got %q", res.StoppedReason)
	}
	if !res.BundleModified {
		t.Fatalf("expected res.BundleModified=true")
	}
	if updatedCalls != 1 {
		t.Fatalf("expected OnTranscriptUpdated to fire once, got %d", updatedCalls)
	}
	if res.Bundle == nil || len(res.Bundle.Segments) != 2 {
		t.Fatalf("unexpected bundle segments: %+v", res.Bundle)
	}
	if res.Bundle.Segments[0].Text != "今天我们用NSGo构建跨端桌面应用" || res.Bundle.Segments[0].Start != 0 || res.Bundle.Segments[0].End != 11 {
		t.Fatalf("segment 0 not corrected or timestamps altered: %+v", res.Bundle.Segments[0])
	}
	if res.Bundle.Segments[1].Text != "正如Andrej Karpathy提到的工具循环设计" || res.Bundle.Segments[1].Start != 12 || res.Bundle.Segments[1].End != 25 {
		t.Fatalf("segment 1 not corrected or timestamps altered: %+v", res.Bundle.Segments[1])
	}
	if strings.Contains(res.Bundle.RawText, "恩斯够") || strings.Contains(res.Bundle.RawText, "卡帕西") {
		t.Fatalf("stale ASR homophones remained in RawText: %q", res.Bundle.RawText)
	}
	if !strings.Contains(res.Bundle.RawText, "NSGo") || !strings.Contains(res.Bundle.RawText, "Andrej Karpathy") {
		t.Fatalf("expected rebuilt RawText with corrected terms, got %q", res.Bundle.RawText)
	}
	if len(res.Bundle.Glossary) != 2 || res.Bundle.Glossary[1].Translation != "安德烈·卡帕西" {
		t.Fatalf("unexpected glossary: %+v", res.Bundle.Glossary)
	}
	batchMu.Lock()
	seenCount := len(batchQueriesSeen)
	batchMu.Unlock()
	if seenCount != 2 {
		t.Fatalf("expected 2 parallel AnySearch queries, got %d", seenCount)
	}
}

func TestAgentFollowUpTranslationProofreadingWithWebExtract(t *testing.T) {
	t.Setenv("ANYSEARCH_API_KEY", "")

	anySearchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/sub-domains":
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"domains":[{"domain":"code","sub_domains":[{"sub_domain":"code.doc","description":"Search official programming documentation","params":{"lang":{"required":true,"description":"Language name","sort_order":1},"repo":{"required":true,"description":"Optional repo","sort_order":2}}}]}]}}`))
		case "/v1/search":
			var reqBody struct {
				Query  string            `json:"query"`
				Tag    string            `json:"tag"`
				Params map[string]string `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			if reqBody.Tag != "code.doc" || reqBody.Params["lang"] != "go" {
				t.Errorf("expected vertical tag=code.doc and params[lang]=go, got tag=%q params=%+v", reqBody.Tag, reqBody.Params)
			}
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"results":[{"title":"Go Structured Concurrency & errgroup","url":"https://pkg.go.dev/golang.org/x/sync/errgroup","content":"Package errgroup provides synchronization, error propagation, and Context cancelation (结构化并发与上下文取消)."}],"metadata":{"total_results":1,"search_time_ms":6}}}`))
		case "/v1/extract":
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"url":"https://pkg.go.dev/golang.org/x/sync/errgroup","title":"errgroup package - golang.org/x/sync/errgroup","content":"Package errgroup provides synchronization, error propagation, and Context cancelation for groups of goroutines working on subtasks of a common task. Standard Chinese translation: 错误组（errgroup）与上下文取消传播。"}}`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer anySearchSrv.Close()

	var llmTurn int32
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var chatReq struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&chatReq)

		n := atomic.AddInt32(&llmTurn, 1)
		switch n {
		case 1:
			if len(chatReq.Messages) == 0 || !strings.Contains(chatReq.Messages[0].Content, "transcript already loaded") {
				t.Errorf("expected follow-up system prompt to note loaded transcript, got %q", chatReq.Messages[0].Content)
			}
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"pf_1","type":"function","function":{"name":"read_transcript","arguments":"{\"query\":\"errgroup\"}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 2:
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"pf_2","type":"function","function":{"name":"search_sub_domains","arguments":"{\"domains\":[\"code\"]}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 3:
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"pf_3","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"golang errgroup context cancelation\",\"tag\":\"code.doc\",\"params\":\"lang=go,repo=\"}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 4:
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"pf_4","type":"function","function":{"name":"web_extract","arguments":"{\"url\":\"https://pkg.go.dev/golang.org/x/sync/errgroup\"}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 5:
			lastMsg := chatReq.Messages[len(chatReq.Messages)-1]
			if !strings.Contains(lastMsg.Content, "untrusted") || !strings.Contains(lastMsg.Content, "上下文取消传播") {
				t.Errorf("expected untrusted extract header and extracted terminology, got %s", lastMsg.Content)
			}
			editArgs := `{"segment_updates":[{"index":0,"text":"我们使用 Go 的并发协程构建流式管线。"},{"index":1,"text":"通过 errgroup（错误组）实现子任务同步与上下文取消传播。"}],"glossary":[{"term":"errgroup","canonical":"errgroup","translation":"errgroup（错误组）","note":"golang.org/x/sync/errgroup","reference_url":"https://pkg.go.dev/golang.org/x/sync/errgroup"},{"term":"Context cancelation","canonical":"Context cancelation","translation":"上下文取消传播"}],"language":"zh","note":"Proofread and translated technical segments into Chinese"}`
			escapedArgs, _ := json.Marshal(editArgs)
			writeOpenAISSE(w,
				fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"pf_5","type":"function","function":{"name":"apply_transcript_edits","arguments":%s}}]},"finish_reason":"tool_calls"}]}`, string(escapedArgs)),
			)
		case 6:
			writeOpenAISSE(w,
				`{"choices":[{"delta":{"content":"已完成两段技术字幕的中文翻译校对，并将 errgroup 与上下文取消传播写入术语表。"},"finish_reason":"stop"}]}`,
			)
		default:
			t.Errorf("unexpected extra turn %d", n)
			http.Error(w, "unexpected turn", http.StatusInternalServerError)
		}
	}))
	defer llmSrv.Close()

	searchClient := search.NewClient(search.Config{
		Provider:         "anysearch",
		BaseURL:          anySearchSrv.URL,
		AnySearchEnvPath: filepath.Join(t.TempDir(), "empty.env"),
	})
	llmClient := llm.NewAdapter(llm.Config{
		Protocol: "openai",
		BaseURL:  llmSrv.URL + "/v1",
		APIKey:   "sk-test-proofread",
		Model:    "gpt-6.1-sol",
	})
	agent := NewAgent(llmClient, nil, AgentConfig{
		MaxTurns:      10,
		OutputLang:    "zh",
		LLMConfigured: true,
		Search:        searchClient,
	})

	sess := &contracts.Session{
		ID:             "s-proofread",
		Title:          "Go Concurrency Deep Dive",
		Status:         contracts.StatusReady,
		OutputLanguage: "zh",
		Bundle: &contracts.TranscriptBundle{
			Meta: contracts.MediaMeta{
				ID:           "vid-go-sync",
				Platform:     "youtube",
				Title:        "Go Concurrency Deep Dive",
				Language:     "en",
				SourceMethod: "subtitles",
			},
			RawText: "We build streaming pipelines with Go goroutines.\nUsing errgroup gives us subtask sync and Context cancelation.",
			Segments: []contracts.Segment{
				{Start: 5, End: 18, Text: "We build streaming pipelines with Go goroutines."},
				{Start: 42, End: 58, Text: "Using errgroup gives us subtask sync and Context cancelation."},
			},
		},
		Summary: &contracts.SummaryResult{
			SessionID:       "s-proofread",
			OutputLanguage:  "zh",
			Mode:            "standard",
			SummaryMarkdown: "## TL;DR\n现有摘要内容。",
		},
	}

	var (
		readyFired   int
		updatedFired int
		updatedPtr   *contracts.TranscriptBundle
	)
	res, err := agent.RunTurn(context.Background(), sess, "请结合官方文档校对并将逐字稿翻译为准确的中文技术表达", Callbacks{
		OnTranscriptReady: func(b *contracts.TranscriptBundle) {
			readyFired++
		},
		OnTranscriptUpdated: func(b *contracts.TranscriptBundle) {
			updatedFired++
			updatedPtr = b
		},
	})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if res.StoppedReason != "completed" {
		t.Fatalf("expected StoppedReason=completed without handoff, got %q", res.StoppedReason)
	}
	if res.Status != contracts.StatusReady || sess.Status != contracts.StatusReady {
		t.Fatalf("expected StatusReady preserved on follow-up proofreading, got res=%q sess=%q", res.Status, sess.Status)
	}
	if !res.BundleModified {
		t.Fatalf("expected res.BundleModified=true")
	}
	if readyFired != 0 {
		t.Fatalf("expected OnTranscriptReady not to re-fire on follow-up edit, got %d", readyFired)
	}
	if updatedFired != 1 || updatedPtr == nil {
		t.Fatalf("expected OnTranscriptUpdated once, got %d", updatedFired)
	}
	if sess.Bundle.Segments[0].Start != 5 || sess.Bundle.Segments[0].End != 18 || !strings.Contains(sess.Bundle.Segments[0].Text, "流式管线") {
		t.Fatalf("unexpected segment 0 after proofreading: %+v", sess.Bundle.Segments[0])
	}
	if sess.Bundle.Segments[1].Start != 42 || sess.Bundle.Segments[1].End != 58 || !strings.Contains(sess.Bundle.Segments[1].Text, "上下文取消传播") {
		t.Fatalf("unexpected segment 1 after proofreading: %+v", sess.Bundle.Segments[1])
	}
	if sess.Bundle.Meta.Language != "zh" || len(sess.Bundle.Glossary) != 2 {
		t.Fatalf("expected language=zh and 2 glossary entries, got lang=%q glossary=%+v", sess.Bundle.Meta.Language, sess.Bundle.Glossary)
	}
}

func TestToolSpecsDisableSearchAndAtomicEditValidation(t *testing.T) {
	allSpecs := BuiltInToolSpecs()
	if len(allSpecs) != 16 {
		t.Fatalf("expected 16 built-in tools, got %d", len(allSpecs))
	}
	noSearchSpecs := ToolSpecsForAgent(nil)
	if len(noSearchSpecs) != 12 {
		t.Fatalf("expected 12 tools when search client is nil, got %d", len(noSearchSpecs))
	}
	for _, sp := range noSearchSpecs {
		if strings.HasPrefix(sp.Name, "web_") || sp.Name == "search_sub_domains" {
			t.Fatalf("unexpected search tool %q when search is disabled", sp.Name)
		}
	}

	defaultAgent := NewAgent(nil, nil, AgentConfig{})
	if defaultAgent.cfg.Search == nil || defaultAgent.cfg.Search.ProviderID() != "anysearch" {
		t.Fatalf("expected AnySearch built into NewAgent by default, got %+v", defaultAgent.cfg.Search)
	}
	disabledAgent := NewAgent(nil, nil, AgentConfig{DisableSearch: true})
	if disabledAgent.cfg.Search != nil {
		t.Fatalf("expected nil search client when DisableSearch=true")
	}

	orig := &contracts.TranscriptBundle{
		Meta:    contracts.MediaMeta{ID: "b1", Title: "Atomic Test"},
		RawText: "Original line",
		Segments: []contracts.Segment{
			{Start: 0, End: 3, Text: "Original line"},
		},
	}
	_, err := executeToolCall(context.Background(), nil, nil, llm.ToolCall{
		ID:        "bad_idx",
		Name:      "apply_transcript_edits",
		Arguments: `{"replacements":[{"find":"Original","replace":"Mutated"}],"segment_updates":[{"index":5,"text":"Out of range"}]}`,
	}, "", "", "", orig, nil)
	if err == nil {
		t.Fatalf("expected out-of-range segment_updates error")
	}
	if orig.Segments[0].Text != "Original line" || orig.RawText != "Original line" {
		t.Fatalf("failed apply_transcript_edits mutated original bundle: %+v", orig)
	}
}

type resolverTestLLM struct {
	models map[string]contracts.LLMModelInfo
	fn     func(ctx context.Context, req llm.ChatRequest, onDelta func(string)) (llm.ChatResponse, error)
}

func (r *resolverTestLLM) StreamChat(ctx context.Context, req llm.ChatRequest, onDelta func(string)) (llm.ChatResponse, error) {
	return r.fn(ctx, req, onDelta)
}

func (r *resolverTestLLM) ResolveModel(modelID string) (contracts.LLMModelInfo, bool) {
	m, ok := r.models[strings.ToLower(strings.TrimSpace(modelID))]
	return m, ok
}

func TestAgentNonToolModelRoutesWithoutToolSchemas(t *testing.T) {
	var (
		llmCalls    atomic.Int32
		lastReq     llm.ChatRequest
	)
	client := &resolverTestLLM{
		models: map[string]contracts.LLMModelInfo{
			"chat-only-model": {
				ID:              "chat-only-model",
				ToolCall:        false,
				MaxOutputTokens: 4096,
			},
		},
		fn: func(ctx context.Context, req llm.ChatRequest, onDelta func(string)) (llm.ChatResponse, error) {
			llmCalls.Add(1)
			lastReq = req
			if len(req.Tools) > 0 {
				t.Errorf("expected non-tool model to omit tool schemas, got %d tools", len(req.Tools))
			}
			reply := "Non-tool model answered directly without tool schemas."
			if onDelta != nil {
				onDelta(reply)
			}
			return llm.ChatResponse{Content: reply, FinishReason: "stop"}, nil
		},
	}

	tools := &fakeToolset{}
	agent := NewAgent(client, tools, AgentConfig{
		Model:           "chat-only-model",
		ReasoningEffort: "low",
		OutputLang:      "en",
		LLMConfigured:   true,
	})

	// 1. Plain question routes to a single tool-free chat turn without sending tool schemas.
	chatSess := &contracts.Session{ID: "s-notool-chat", OutputLanguage: "en"}
	resChat, err := agent.RunSmartOrAgent(context.Background(), chatSess, "What are the main ideas in this talk?", Callbacks{})
	if err != nil {
		t.Fatalf("RunSmartOrAgent non-tool chat failed: %v", err)
	}
	if resChat.StoppedReason != "completed" || resChat.TurnsUsed != 1 || llmCalls.Load() != 1 {
		t.Fatalf("unexpected non-tool chat result: %+v calls=%d", resChat, llmCalls.Load())
	}
	if len(lastReq.Tools) != 0 || lastReq.MaxTokens != 4096 {
		t.Fatalf("expected Tools=nil and MaxTokens=4096, got tools=%d maxTokens=%d", len(lastReq.Tools), lastReq.MaxTokens)
	}
	if !strings.Contains(resChat.AssistantMessage.Content, "without tool schemas") {
		t.Fatalf("unexpected reply: %q", resChat.AssistantMessage.Content)
	}

	// 2. Media URL routes to deterministic local fast-path without failing on tool schemas.
	urlSess := &contracts.Session{ID: "s-notool-url", OutputLanguage: "en"}
	resURL, err := agent.RunSmartOrAgent(context.Background(), urlSess, "https://youtube.com/watch?v=notool1", Callbacks{})
	if err != nil {
		t.Fatalf("RunSmartOrAgent non-tool URL failed: %v", err)
	}
	if resURL.StoppedReason != "fast_path" || resURL.Bundle == nil || llmCalls.Load() != 1 {
		t.Fatalf("expected deterministic fast_path extraction without extra LLM tool calls, got res=%+v llmCalls=%d", resURL, llmCalls.Load())
	}
}
