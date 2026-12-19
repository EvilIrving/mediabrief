package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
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
