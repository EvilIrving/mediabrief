package agentloop

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
	"github.com/EvilIrving/mediabrief/internal/search"
)

const defaultMaxTurns = 10

// Callbacks receives live streaming updates from the Exploration Agent so the UI
// updates incrementally without polling.
type Callbacks struct {
	OnTextDelta         func(delta string)
	OnToolUpdate        func(event contracts.ToolEvent)
	OnActionRequest     func(req contracts.ActionRequest)
	OnStatusChange      func(status contracts.SessionStatus, note string)
	OnTranscriptReady   func(bundle *contracts.TranscriptBundle)
	OnTranscriptUpdated func(bundle *contracts.TranscriptBundle)
}

// AgentConfig configures one Exploration Agent instance.
type AgentConfig struct {
	MaxTurns        int
	CookieBrowser   string
	CookieFile      string
	ASREngine       string
	OutputLang      string
	Model           string
	ReasoningEffort string
	LLMConfigured   bool
	Search          search.Client
	DisableSearch   bool
}

// RunResult summarizes the outcome of one Agent turn or resume cycle.
type RunResult struct {
	AssistantMessage contracts.ChatMessage
	Bundle           *contracts.TranscriptBundle
	BundleModified   bool
	PendingAction    *contracts.ActionRequest
	Status           contracts.SessionStatus
	StageNote        string
	TurnsUsed        int
	StoppedReason    string // "completed", "handoff", "action_required", "doom_loop", "max_turns", "fast_path"
}

type pausedSessionState struct {
	messages          []llm.Message
	pendingToolCallID string
	pendingToolName   string
	action            contracts.ActionRequest
	failCounts        map[string]int
	bundle            *contracts.TranscriptBundle
	bundleModified    bool
	handoffEmitted    bool
	lastMeta          contracts.MediaMeta
	cookieBrowser     string
	cookieFile        string
}

// Agent runs the Chat-First MediaBrief Exploration Loop.
type Agent struct {
	llm   llm.Client
	tools MediaToolset
	cfg   AgentConfig

	mu     sync.Mutex
	paused map[string]*pausedSessionState
}

// NewAgent constructs a MediaBrief Exploration Agent.
func NewAgent(client llm.Client, tools MediaToolset, cfg AgentConfig) *Agent {
	if cfg.MaxTurns <= 0 {
		cfg.MaxTurns = defaultMaxTurns
	}
	if strings.TrimSpace(cfg.OutputLang) == "" {
		cfg.OutputLang = "zh"
	}
	if cfg.Search == nil && !cfg.DisableSearch {
		cfg.Search = search.NewClient(search.Config{Provider: "anysearch"})
	}
	return &Agent{
		llm:    client,
		tools:  tools,
		cfg:    cfg,
		paused: make(map[string]*pausedSessionState),
	}
}

func (a *Agent) activeModelSpec() (contracts.LLMModelInfo, bool) {
	if a == nil || a.llm == nil {
		return contracts.LLMModelInfo{}, false
	}
	resolver, ok := a.llm.(llm.ModelResolver)
	if !ok {
		return contracts.LLMModelInfo{}, false
	}
	return resolver.ResolveModel(a.cfg.Model)
}

func agentTurnMaxTokens(spec contracts.LLMModelInfo, ok bool) int {
	if ok && spec.MaxOutputTokens > 0 {
		return min(16384, spec.MaxOutputTokens)
	}
	return 0
}

// RunSmartOrAgent runs the full LLM exploration loop when an LLM is configured,
// routes non-tool models cleanly without tool schemas, or falls back to a
// deterministic local fast-path when no LLM API key has been configured yet.
func (a *Agent) RunSmartOrAgent(ctx context.Context, sess *contracts.Session, userInput string, cb Callbacks) (*RunResult, error) {
	if a.llm != nil && a.cfg.LLMConfigured {
		if spec, ok := a.activeModelSpec(); ok && !spec.ToolCall {
			trimmed := strings.TrimSpace(userInput)
			if extractFirstURL(trimmed) != "" || isTextFilePath(trimmed) || isMediaFilePath(trimmed) {
				return a.runDeterministicFastPath(ctx, sess, userInput, cb)
			}
			return a.runToolFreeTurn(ctx, sess, userInput, spec, cb)
		}
		return a.RunTurn(ctx, sess, userInput, cb)
	}
	return a.runDeterministicFastPath(ctx, sess, userInput, cb)
}

func (a *Agent) runToolFreeTurn(
	ctx context.Context,
	sess *contracts.Session,
	userInput string,
	spec contracts.LLMModelInfo,
	cb Callbacks,
) (*RunResult, error) {
	if sess == nil {
		return nil, fmt.Errorf("session is nil")
	}
	if a.llm == nil {
		return nil, fmt.Errorf("LLM client is not configured")
	}

	userInput = strings.TrimSpace(userInput)
	now := time.Now().UTC()
	if userInput != "" {
		sess.Messages = append(sess.Messages, contracts.ChatMessage{
			ID:        fmt.Sprintf("msg_%d", now.UnixNano()),
			Role:      contracts.RoleUser,
			Content:   userInput,
			CreatedAt: now,
		})
	}

	setStatus := func(st contracts.SessionStatus, note string) {
		sess.Status = st
		sess.StageNote = note
		sess.UpdatedAt = time.Now().UTC()
		if cb.OnStatusChange != nil {
			cb.OnStatusChange(st, note)
		}
	}
	setStatus(contracts.StatusExploring, "Generating response...")

	var textBuf strings.Builder
	resp, err := a.llm.StreamChat(ctx, llm.ChatRequest{
		Model:           a.cfg.Model,
		Messages:        a.buildMessagesFromSession(sess),
		Tools:           nil,
		MaxTokens:       agentTurnMaxTokens(spec, true),
		ReasoningEffort: a.cfg.ReasoningEffort,
	}, func(delta string) {
		textBuf.WriteString(delta)
		if cb.OnTextDelta != nil {
			cb.OnTextDelta(delta)
		}
	})
	if err != nil {
		setStatus(contracts.StatusFailed, err.Error())
		return nil, err
	}

	content := strings.TrimSpace(textBuf.String())
	if content == "" {
		content = strings.TrimSpace(resp.Content)
	}

	finalStatus := contracts.StatusIdle
	finalNote := "Completed"
	if sess.Summary != nil {
		finalStatus = contracts.StatusReady
	} else if sess.Bundle != nil {
		finalStatus = contracts.StatusSummarizing
		finalNote = "Transcript ready"
	}
	setStatus(finalStatus, finalNote)
	msg := finalizeAssistantMessage(sess, content, nil, nil)
	return &RunResult{
		AssistantMessage: msg,
		Bundle:           sess.Bundle,
		Status:           finalStatus,
		StageNote:        finalNote,
		TurnsUsed:        1,
		StoppedReason:    "completed",
	}, nil
}

// RunTurn processes a new user message in the given session using the LLM tool loop.
func (a *Agent) RunTurn(ctx context.Context, sess *contracts.Session, userInput string, cb Callbacks) (*RunResult, error) {
	if sess == nil {
		return nil, fmt.Errorf("session is nil")
	}
	if a.llm == nil {
		return nil, fmt.Errorf("LLM client is not configured")
	}

	userInput = strings.TrimSpace(userInput)
	now := time.Now().UTC()
	if userInput != "" {
		sess.Messages = append(sess.Messages, contracts.ChatMessage{
			ID:        fmt.Sprintf("msg_%d", now.UnixNano()),
			Role:      contracts.RoleUser,
			Content:   userInput,
			CreatedAt: now,
		})
		if urlStr := extractFirstURL(userInput); urlStr != "" && sess.SourceURL == "" {
			sess.SourceURL = urlStr
		}
	}

	state := &pausedSessionState{
		messages:       a.buildMessagesFromSession(sess),
		failCounts:     make(map[string]int),
		bundle:         sess.Bundle,
		handoffEmitted: sess.Bundle != nil,
		cookieBrowser:  a.cfg.CookieBrowser,
		cookieFile:     a.cfg.CookieFile,
	}

	// Clear any stale paused state for this session before starting a fresh turn.
	a.mu.Lock()
	delete(a.paused, sess.ID)
	a.mu.Unlock()

	return a.runLoop(ctx, sess, state, cb)
}

// ResumeAction resumes a session that paused on an inline ActionRequest (for
// example after the user picked a cookie browser, provided cookies.txt, or
// chose a fallback route).
func (a *Agent) ResumeAction(ctx context.Context, sess *contracts.Session, actionID, chosenID, userInput string, cb Callbacks) (*RunResult, error) {
	if sess == nil {
		return nil, fmt.Errorf("session is nil")
	}

	// Mark the persisted action as resolved in sess.Messages.
	var resolvedKind contracts.ActionKind
	for i := len(sess.Messages) - 1; i >= 0; i-- {
		act := sess.Messages[i].Action
		if act != nil && (actionID == "" || act.ID == actionID) {
			act.Resolved = true
			act.ChosenID = chosenID
			act.UserInput = userInput
			resolvedKind = act.Kind
			break
		}
	}

	a.mu.Lock()
	state := a.paused[sess.ID]
	delete(a.paused, sess.ID)
	a.mu.Unlock()

	// If no LLM is configured, handle cookie resume in deterministic fast-path too.
	if a.llm == nil || !a.cfg.LLMConfigured {
		cbBrowser, cbFile := extractCookieChoice(resolvedKind, chosenID, userInput)
		if cbBrowser != "" {
			a.cfg.CookieBrowser = cbBrowser
		}
		if cbFile != "" {
			a.cfg.CookieFile = cbFile
		}
		target := firstNonEmpty(sess.SourceURL, sess.LocalFile, userInput)
		return a.runDeterministicFastPath(ctx, sess, target, cb)
	}

	if state == nil {
		// Session was restored from disk after restart; reconstruct history.
		state = &pausedSessionState{
			messages:       a.buildMessagesFromSession(sess),
			failCounts:     make(map[string]int),
			bundle:         sess.Bundle,
			handoffEmitted: sess.Bundle != nil,
			cookieBrowser:  a.cfg.CookieBrowser,
			cookieFile:     a.cfg.CookieFile,
		}
		applyCookieOverride(state, resolvedKind, chosenID, userInput)
		state.messages = append(state.messages, llm.Message{
			Role:    "user",
			Content: fmt.Sprintf("User resolved action %q: chosen_id=%q user_input=%q (cookie_browser=%q cookie_file=%q). Please continue.", actionID, chosenID, userInput, state.cookieBrowser, state.cookieFile),
		})
	} else {
		if resolvedKind == "" {
			resolvedKind = state.action.Kind
		}
		applyCookieOverride(state, resolvedKind, chosenID, userInput)
		// Reset doom-loop failure counters if the user supplied new cookies or explicitly retried.
		if chosenID != "" || userInput != "" {
			state.failCounts = make(map[string]int)
		}
		payload, _ := json.Marshal(map[string]any{
			"action_id":      firstNonEmpty(actionID, state.action.ID),
			"resolved":       true,
			"chosen_id":      chosenID,
			"user_input":     userInput,
			"cookie_browser": state.cookieBrowser,
			"cookie_file":    state.cookieFile,
		})
		if state.pendingToolCallID != "" {
			state.messages = append(state.messages, llm.Message{
				Role:       "tool",
				ToolCallID: state.pendingToolCallID,
				ToolName:   state.pendingToolName,
				Content:    string(payload),
			})
			state.pendingToolCallID = ""
			state.pendingToolName = ""
		} else {
			state.messages = append(state.messages, llm.Message{
				Role:    "user",
				Content: "User action response: " + string(payload),
			})
		}
	}

	return a.runLoop(ctx, sess, state, cb)
}

func (a *Agent) runLoop(ctx context.Context, sess *contracts.Session, state *pausedSessionState, cb Callbacks) (*RunResult, error) {
	setStatus := func(st contracts.SessionStatus, note string) {
		sess.Status = st
		sess.StageNote = note
		sess.UpdatedAt = time.Now().UTC()
		if cb.OnStatusChange != nil {
			cb.OnStatusChange(st, note)
		}
	}

	setStatus(contracts.StatusExploring, "Exploring media source...")

	var (
		allTools          []contracts.ToolEvent
		textBuf           strings.Builder
		turnsUsed         int
		toolSpecs         = ToolSpecsForAgent(a.cfg.Search)
		maxTurns          = a.cfg.MaxTurns
		spec, hasSpec     = a.activeModelSpec()
		turnMaxTokens     = agentTurnMaxTokens(spec, hasSpec)
	)

	emitTranscriptIfNeeded := func(b *contracts.TranscriptBundle) {
		if !isVerifiedBundle(b) {
			return
		}
		state.bundle = b
		sess.Bundle = b
		if sess.Title == "" && b.Meta.Title != "" {
			sess.Title = b.Meta.Title
		}
		if sess.Platform == "" && b.Meta.Platform != "" {
			sess.Platform = b.Meta.Platform
		}
		if sess.SourceURL == "" && b.Meta.URL != "" {
			sess.SourceURL = b.Meta.URL
		}
		if sess.LocalFile == "" && b.Meta.LocalPath != "" {
			sess.LocalFile = b.Meta.LocalPath
		}
		if !state.handoffEmitted {
			state.handoffEmitted = true
			if cb.OnTranscriptReady != nil {
				cb.OnTranscriptReady(b)
			}
		}
	}

	for turn := 0; turn < maxTurns; turn++ {
		if err := ctx.Err(); err != nil {
			setStatus(contracts.StatusFailed, "Canceled")
			return nil, err
		}
		turnsUsed++

		resp, err := a.llm.StreamChat(ctx, llm.ChatRequest{
			Model:           a.cfg.Model,
			Messages:        state.messages,
			Tools:           toolSpecs,
			MaxTokens:       turnMaxTokens,
			ReasoningEffort: a.cfg.ReasoningEffort,
		}, func(delta string) {
			textBuf.WriteString(delta)
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(delta)
			}
		})
		if err != nil {
			setStatus(contracts.StatusFailed, err.Error())
			return nil, err
		}

		// Record assistant message in LLM conversation history.
		state.messages = append(state.messages, llm.Message{
			Role:      "assistant",
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		})

		// If the LLM produced no tool calls, this exploration turn is complete.
		if len(resp.ToolCalls) == 0 {
			finalStatus := contracts.StatusIdle
			finalNote := "Completed"
			if sess.Summary != nil {
				finalStatus = contracts.StatusReady
				finalNote = "Completed"
			} else if state.bundle != nil {
				finalStatus = contracts.StatusSummarizing
				finalNote = "Transcript ready"
			}
			setStatus(finalStatus, finalNote)
			msg := finalizeAssistantMessage(sess, textBuf.String(), allTools, nil)
			return &RunResult{
				AssistantMessage: msg,
				Bundle:           state.bundle,
				BundleModified:   state.bundleModified,
				Status:           finalStatus,
				StageNote:        finalNote,
				TurnsUsed:        turnsUsed,
				StoppedReason:    "completed",
			}, nil
		}

		// Execute requested tool calls sequentially within the turn.
		for idx, tc := range resp.ToolCalls {
			started := time.Now().UTC()
			ev := contracts.ToolEvent{
				ID:        firstNonEmpty(tc.ID, fmt.Sprintf("tool_%d_%d", turn+1, idx+1)),
				Name:      tc.Name,
				Summary:   fmt.Sprintf("Running %s", tc.Name),
				ArgsJSON:  tc.Arguments,
				State:     contracts.ToolRunning,
				StartedAt: started,
			}
			if cb.OnToolUpdate != nil {
				cb.OnToolUpdate(ev)
			}

			outcome, toolErr := executeToolCall(
				ctx,
				a.tools,
				a.cfg.Search,
				tc,
				state.cookieBrowser,
				state.cookieFile,
				a.cfg.ASREngine,
				state.bundle,
				&state.lastMeta,
			)
			ended := time.Now().UTC()
			ev.EndedAt = &ended

			if outcome.summary != "" {
				ev.Summary = outcome.summary
			}

			if toolErr != nil {
				ev.State = contracts.ToolFailed
				ev.Error = toolErr.Error()
				allTools = append(allTools, ev)
				if cb.OnToolUpdate != nil {
					cb.OnToolUpdate(ev)
				}

				// Doom-loop detection: identical (tool, canonical args) failing twice stops looping immediately.
				doomKey := doomLoopKey(tc.Name, tc.Arguments)
				state.failCounts[doomKey]++
				if state.failCounts[doomKey] >= 2 {
					actionReq := buildDoomLoopAction(tc.Name, toolErr.Error(), sess.Platform, a.tools)
					setStatus(contracts.StatusWaitingUser, actionReq.Title)
					if cb.OnActionRequest != nil {
						cb.OnActionRequest(actionReq)
					}
					// Complete the pending tool_call in message history so a later resume stays valid.
					state.messages = append(state.messages, llm.Message{
						Role:       "tool",
						ToolCallID: tc.ID,
						ToolName:   tc.Name,
						Content:    fmt.Sprintf("ERROR (repeated failure, stopped to avoid loop): %s", toolErr.Error()),
					})
					appendSkippedTools(state, resp.ToolCalls[idx+1:])
					state.action = actionReq
					a.mu.Lock()
					a.paused[sess.ID] = state
					a.mu.Unlock()

					content := strings.TrimSpace(textBuf.String())
					if content == "" {
						content = fmt.Sprintf("Stopped retrying %s after repeated failure: %s", tc.Name, toolErr.Error())
					}
					msg := finalizeAssistantMessage(sess, content, allTools, &actionReq)
					return &RunResult{
						AssistantMessage: msg,
						Bundle:           state.bundle,
						BundleModified:   state.bundleModified,
						PendingAction:    &actionReq,
						Status:           contracts.StatusWaitingUser,
						StageNote:        actionReq.Title,
						TurnsUsed:        turnsUsed,
						StoppedReason:    "doom_loop",
					}, nil
				}

				state.messages = append(state.messages, llm.Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					ToolName:   tc.Name,
					Content:    fmt.Sprintf("ERROR: %s. Do NOT repeat the exact same call with identical arguments; try another recovery method or call request_user_action.", toolErr.Error()),
				})
				continue
			}

			// Tool succeeded.
			ev.State = contracts.ToolDone
			ev.Output = outcome.output
			allTools = append(allTools, ev)
			if cb.OnToolUpdate != nil {
				cb.OnToolUpdate(ev)
			}

			if outcome.bundleModified {
				state.bundleModified = true
			}
			if outcome.bundle != nil {
				if outcome.bundleEdited {
					state.bundle = outcome.bundle
					sess.Bundle = outcome.bundle
					state.bundleModified = true
					if cb.OnTranscriptUpdated != nil {
						cb.OnTranscriptUpdated(state.bundle)
					} else if !state.handoffEmitted {
						state.handoffEmitted = true
						if cb.OnTranscriptReady != nil {
							cb.OnTranscriptReady(state.bundle)
						}
					}
				} else {
					if isVerifiedBundle(outcome.bundle) {
						state.bundleModified = true
					}
					emitTranscriptIfNeeded(outcome.bundle)
				}
			}

			// If tool requested inline user action, pause cleanly and wait for ResumeAction.
			if outcome.actionReq != nil {
				act := *outcome.actionReq
				setStatus(contracts.StatusWaitingUser, act.Title)
				if cb.OnActionRequest != nil {
					cb.OnActionRequest(act)
				}
				// Defer the tool result for request_user_action until ResumeAction supplies the user's answer.
				appendSkippedTools(state, resp.ToolCalls[idx+1:])
				state.pendingToolCallID = tc.ID
				state.pendingToolName = tc.Name
				state.action = act
				a.mu.Lock()
				a.paused[sess.ID] = state
				a.mu.Unlock()

				content := strings.TrimSpace(textBuf.String())
				if content == "" {
					content = act.Detail
				}
				msg := finalizeAssistantMessage(sess, content, allTools, &act)
				return &RunResult{
					AssistantMessage: msg,
					Bundle:           state.bundle,
					BundleModified:   state.bundleModified,
					PendingAction:    &act,
					Status:           contracts.StatusWaitingUser,
					StageNote:        act.Title,
					TurnsUsed:        turnsUsed,
					StoppedReason:    "action_required",
				}, nil
			}

			state.messages = append(state.messages, llm.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				ToolName:   tc.Name,
				Content:    outcome.output,
			})

			if outcome.statusUpdate != "" {
				setStatus(outcome.statusUpdate, outcome.stageNote)
			}

			// If handoff_transcript succeeded, exploration is complete.
			if outcome.handoffDone {
				appendSkippedTools(state, resp.ToolCalls[idx+1:])
				setStatus(contracts.StatusSummarizing, firstNonEmpty(outcome.stageNote, "Starting summary pipeline"))
				content := strings.TrimSpace(textBuf.String())
				if content == "" {
					content = outcome.output
				}
				msg := finalizeAssistantMessage(sess, content, allTools, nil)
				return &RunResult{
					AssistantMessage: msg,
					Bundle:           state.bundle,
					BundleModified:   state.bundleModified,
					Status:           contracts.StatusSummarizing,
					StageNote:        outcome.stageNote,
					TurnsUsed:        turnsUsed,
					StoppedReason:    "handoff",
				}, nil
			}
		}
	}

	// Bounded max turns reached.
	note := fmt.Sprintf("Reached maximum exploration turns (%d)", maxTurns)
	finalStatus := contracts.StatusFailed
	if sess.Summary != nil {
		finalStatus = contracts.StatusReady
	} else if state.bundle != nil {
		finalStatus = contracts.StatusSummarizing
	}
	setStatus(finalStatus, note)
	content := strings.TrimSpace(textBuf.String())
	if content == "" {
		content = note + ". Please refine your request or supply cookies / a local file."
	}
	msg := finalizeAssistantMessage(sess, content, allTools, nil)
	return &RunResult{
		AssistantMessage: msg,
		Bundle:           state.bundle,
		BundleModified:   state.bundleModified,
		Status:           finalStatus,
		StageNote:        note,
		TurnsUsed:        turnsUsed,
		StoppedReason:    "max_turns",
	}, nil
}

// ── Deterministic Fast-Path (no LLM API key configured) ──────────────────────

func (a *Agent) runDeterministicFastPath(ctx context.Context, sess *contracts.Session, userInput string, cb Callbacks) (*RunResult, error) {
	if sess == nil {
		return nil, fmt.Errorf("session is nil")
	}
	input := strings.TrimSpace(userInput)
	now := time.Now().UTC()
	if input != "" {
		sess.Messages = append(sess.Messages, contracts.ChatMessage{
			ID:        fmt.Sprintf("msg_%d", now.UnixNano()),
			Role:      contracts.RoleUser,
			Content:   input,
			CreatedAt: now,
		})
	}

	setStatus := func(st contracts.SessionStatus, note string) {
		sess.Status = st
		sess.StageNote = note
		sess.UpdatedAt = time.Now().UTC()
		if cb.OnStatusChange != nil {
			cb.OnStatusChange(st, note)
		}
	}

	var tools []contracts.ToolEvent
	runStep := func(name, summary string, fn func() (string, error)) error {
		started := time.Now().UTC()
		ev := contracts.ToolEvent{
			ID:        fmt.Sprintf("fast_%d", started.UnixNano()),
			Name:      name,
			Summary:   summary,
			State:     contracts.ToolRunning,
			StartedAt: started,
		}
		if cb.OnToolUpdate != nil {
			cb.OnToolUpdate(ev)
		}
		out, err := fn()
		ended := time.Now().UTC()
		ev.EndedAt = &ended
		if err != nil {
			ev.State = contracts.ToolFailed
			ev.Error = err.Error()
		} else {
			ev.State = contracts.ToolDone
			ev.Output = out
		}
		tools = append(tools, ev)
		if cb.OnToolUpdate != nil {
			cb.OnToolUpdate(ev)
		}
		return err
	}

	finishWithBundle := func(b *contracts.TranscriptBundle, method string) *RunResult {
		sess.Bundle = b
		if sess.Title == "" && b.Meta.Title != "" {
			sess.Title = b.Meta.Title
		}
		if sess.Platform == "" && b.Meta.Platform != "" {
			sess.Platform = b.Meta.Platform
		}
		if cb.OnTranscriptReady != nil {
			cb.OnTranscriptReady(b)
		}
		note := fmt.Sprintf("Transcript extracted via %s. Configure an LLM API key in Settings to generate AI summaries.", method)
		finalStatus := contracts.StatusReady
		stageNote := "Transcript extracted (LLM key needed for summary)"
		if a.llm != nil && a.cfg.LLMConfigured {
			note = fmt.Sprintf("Transcript extracted locally via %s.", method)
			finalStatus = contracts.StatusSummarizing
			stageNote = "Transcript ready"
		}
		if cb.OnTextDelta != nil {
			cb.OnTextDelta(note)
		}
		setStatus(finalStatus, stageNote)
		msg := finalizeAssistantMessage(sess, note, tools, nil)
		return &RunResult{
			AssistantMessage: msg,
			Bundle:           b,
			BundleModified:   true,
			Status:           finalStatus,
			StageNote:        sess.StageNote,
			TurnsUsed:        1,
			StoppedReason:    "fast_path",
		}
	}

	if a.tools != nil {
		// Case 1: URL input
		if urlStr := extractFirstURL(input); urlStr != "" {
			sess.SourceURL = urlStr
			setStatus(contracts.StatusExploring, "Probing URL locally...")
			var probe ProbeSummary
			err := runStep("probe_url", "Inspecting URL", func() (string, error) {
				var pErr error
				probe, pErr = a.tools.ProbeURL(ctx, urlStr, a.cfg.CookieBrowser, a.cfg.CookieFile)
				if pErr != nil {
					return "", pErr
				}
				b, _ := json.Marshal(probe)
				return string(b), nil
			})
			if err != nil {
				if looksLikeCookieError(err.Error()) {
					act := buildCookieAction(probe.Platform, err.Error(), a.tools)
					setStatus(contracts.StatusWaitingUser, act.Title)
					if cb.OnActionRequest != nil {
						cb.OnActionRequest(act)
					}
					msg := finalizeAssistantMessage(sess, act.Detail, tools, &act)
					return &RunResult{
						AssistantMessage: msg,
						PendingAction:    &act,
						Status:           contracts.StatusWaitingUser,
						StageNote:        act.Title,
						TurnsUsed:        1,
						StoppedReason:    "action_required",
					}, nil
				}
				setStatus(contracts.StatusFailed, err.Error())
				reply := fmt.Sprintf("Local URL extraction failed: %s. Configure an LLM API key in Settings to enable adaptive Agent recovery.", err.Error())
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(reply)
				}
				msg := finalizeAssistantMessage(sess, reply, tools, nil)
				return &RunResult{
					AssistantMessage: msg,
					Status:           contracts.StatusFailed,
					StageNote:        err.Error(),
					TurnsUsed:        1,
					StoppedReason:    "fast_path",
				}, nil
			}

			if probe.NeedCookie && a.cfg.CookieBrowser == "" && a.cfg.CookieFile == "" {
				act := buildCookieAction(probe.Platform, firstNonEmpty(probe.Note, "This source requires browser cookies to access."), a.tools)
				setStatus(contracts.StatusWaitingUser, act.Title)
				if cb.OnActionRequest != nil {
					cb.OnActionRequest(act)
				}
				msg := finalizeAssistantMessage(sess, act.Detail, tools, &act)
				return &RunResult{
					AssistantMessage: msg,
					PendingAction:    &act,
					Status:           contracts.StatusWaitingUser,
					StageNote:        act.Title,
					TurnsUsed:        1,
					StoppedReason:    "action_required",
				}, nil
			}

			// Prefer subtitles first.
			if len(probe.SubtitleLangs) > 0 || len(probe.AutoSubLangs) > 0 {
				var bundle *contracts.TranscriptBundle
				lang := ""
				if len(probe.SubtitleLangs) > 0 {
					lang = probe.SubtitleLangs[0]
				} else {
					lang = probe.AutoSubLangs[0]
				}
				subErr := runStep("fetch_subtitles", "Fetching subtitles", func() (string, error) {
					var fErr error
					bundle, fErr = a.tools.FetchSubtitles(ctx, urlStr, lang, a.cfg.CookieBrowser, a.cfg.CookieFile)
					if fErr != nil {
						return "", fErr
					}
					if !isVerifiedBundle(bundle) {
						return "", fmt.Errorf("empty subtitles")
					}
					return formatBundleToolOutput(bundle), nil
				})
				if subErr == nil && isVerifiedBundle(bundle) {
					return finishWithBundle(bundle, "subtitles"), nil
				}
			}

			// Fallback: download audio + transcribe locally.
			var audioPath string
			var meta contracts.MediaMeta
			dlErr := runStep("download_audio", "Downloading audio", func() (string, error) {
				var dErr error
				audioPath, meta, dErr = a.tools.DownloadAudio(ctx, urlStr, a.cfg.CookieBrowser, a.cfg.CookieFile)
				if dErr != nil {
					return "", dErr
				}
				return audioPath, nil
			})
			if dlErr == nil && audioPath != "" {
				setStatus(contracts.StatusTranscribing, "Transcribing audio locally...")
				var bundle *contracts.TranscriptBundle
				trErr := runStep("transcribe_local", "Transcribing audio", func() (string, error) {
					var tErr error
					bundle, tErr = a.tools.TranscribeLocal(ctx, audioPath, "", firstNonEmpty(a.cfg.ASREngine, "auto"))
					if tErr != nil {
						return "", tErr
					}
					if !isVerifiedBundle(bundle) {
						return "", fmt.Errorf("empty transcript")
					}
					if bundle.Meta.Title == "" {
						bundle.Meta.Title = meta.Title
					}
					if bundle.Meta.URL == "" {
						bundle.Meta.URL = urlStr
					}
					return formatBundleToolOutput(bundle), nil
				})
				if trErr == nil && isVerifiedBundle(bundle) {
					return finishWithBundle(bundle, "local ASR"), nil
				}
			}
		}

		// Case 2: Local text/subtitle file
		if isTextFilePath(input) {
			sess.LocalFile = input
			var bundle *contracts.TranscriptBundle
			err := runStep("read_text_file", "Reading local text file", func() (string, error) {
				var rErr error
				bundle, rErr = a.tools.ReadTextFile(input)
				if rErr != nil {
					return "", rErr
				}
				if !isVerifiedBundle(bundle) {
					return "", fmt.Errorf("empty text file")
				}
				return formatBundleToolOutput(bundle), nil
			})
			if err == nil && isVerifiedBundle(bundle) {
				return finishWithBundle(bundle, "local text file"), nil
			}
		}

		// Case 3: Local audio/video file
		if isMediaFilePath(input) {
			sess.LocalFile = input
			setStatus(contracts.StatusTranscribing, "Transcribing local media file...")
			var bundle *contracts.TranscriptBundle
			err := runStep("transcribe_local", "Transcribing local file", func() (string, error) {
				var tErr error
				bundle, tErr = a.tools.TranscribeLocal(ctx, input, "", firstNonEmpty(a.cfg.ASREngine, "auto"))
				if tErr != nil {
					return "", tErr
				}
				if !isVerifiedBundle(bundle) {
					return "", fmt.Errorf("empty transcript")
				}
				return formatBundleToolOutput(bundle), nil
			})
			if err == nil && isVerifiedBundle(bundle) {
				return finishWithBundle(bundle, "local ASR"), nil
			}
		}
	}

	guide := "No LLM API key is configured yet. Paste a video/podcast URL or local file path for instant local extraction, or configure an OpenAI / Anthropic API key in Settings to unlock the full Exploration Agent and AI summarization."
	if cb.OnTextDelta != nil {
		cb.OnTextDelta(guide)
	}
	setStatus(contracts.StatusIdle, "LLM API key not configured")
	msg := finalizeAssistantMessage(sess, guide, tools, nil)
	return &RunResult{
		AssistantMessage: msg,
		Status:           contracts.StatusIdle,
		StageNote:        sess.StageNote,
		TurnsUsed:        1,
		StoppedReason:    "fast_path",
	}, nil
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func (a *Agent) buildMessagesFromSession(sess *contracts.Session) []llm.Message {
	outLang := firstNonEmpty(sess.OutputLanguage, a.cfg.OutputLang, "zh")
	searchProvider := ""
	if a.cfg.Search != nil {
		searchProvider = a.cfg.Search.ProviderID()
	}
	msgs := []llm.Message{
		{
			Role:    "system",
			Content: ExplorationSystemPromptWithContext(outLang, searchProvider, sess.Bundle != nil),
		},
	}
	for _, m := range sess.Messages {
		role := string(m.Role)
		if role != "user" && role != "assistant" {
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		msgs = append(msgs, llm.Message{
			Role:    role,
			Content: m.Content,
		})
	}
	return msgs
}

func finalizeAssistantMessage(sess *contracts.Session, content string, tools []contracts.ToolEvent, action *contracts.ActionRequest) contracts.ChatMessage {
	now := time.Now().UTC()
	msg := contracts.ChatMessage{
		ID:        fmt.Sprintf("msg_%d", now.UnixNano()),
		Role:      contracts.RoleAssistant,
		Content:   strings.TrimSpace(content),
		Tools:     tools,
		Action:    action,
		CreatedAt: now,
	}
	sess.Messages = append(sess.Messages, msg)
	sess.UpdatedAt = now
	return msg
}

func appendSkippedTools(state *pausedSessionState, remaining []llm.ToolCall) {
	for _, tc := range remaining {
		state.messages = append(state.messages, llm.Message{
			Role:       "tool",
			ToolCallID: tc.ID,
			ToolName:   tc.Name,
			Content:    "Skipped because turn paused for user action or completion.",
		})
	}
}

func doomLoopKey(toolName, rawArgs string) string {
	var parsed any
	if err := json.Unmarshal([]byte(rawArgs), &parsed); err == nil {
		if canon, err := json.Marshal(parsed); err == nil {
			return toolName + ":" + string(canon)
		}
	}
	return toolName + ":" + strings.TrimSpace(rawArgs)
}

func buildDoomLoopAction(toolName, errText, platform string, tools MediaToolset) contracts.ActionRequest {
	if looksLikeCookieError(errText) {
		return buildCookieAction(platform, fmt.Sprintf("%s failed repeatedly: %s", toolName, errText), tools)
	}
	return contracts.ActionRequest{
		ID:       fmt.Sprintf("act_%d", time.Now().UnixNano()),
		Kind:     contracts.ActionConfirmTool,
		Title:    fmt.Sprintf("Stopped repeated %s failures", toolName),
		Detail:   fmt.Sprintf("Tool %s failed twice with the same parameters (%s). Choose how to proceed.", toolName, errText),
		Platform: platform,
		Options: []contracts.ActionOption{
			{ID: "cookie_file", Label: "Provide cookies.txt", Primary: true},
			{ID: "retry_different", Label: "Try another method"},
			{ID: "cancel", Label: "Cancel"},
		},
	}
}

func buildCookieAction(platform, detail string, tools MediaToolset) contracts.ActionRequest {
	title := "Cookies required to access this media"
	if platform != "" {
		title = fmt.Sprintf("Cookies required for %s", platform)
	}
	return contracts.ActionRequest{
		ID:       fmt.Sprintf("act_%d", time.Now().UnixNano()),
		Kind:     contracts.ActionNeedCookie,
		Title:    title,
		Detail:   detail,
		Platform: platform,
		Options:  defaultOptionsForKind(contracts.ActionNeedCookie, tools),
	}
}

func looksLikeCookieError(msg string) bool {
	lower := strings.ToLower(msg)
	for _, kw := range []string{"cookie", "sign in", "login", "logged in", "not a bot", "403", "forbidden", "age-restricted", "members-only"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func applyCookieOverride(state *pausedSessionState, kind contracts.ActionKind, chosenID, userInput string) {
	cbBrowser, cbFile := extractCookieChoice(kind, chosenID, userInput)
	if cbBrowser != "" {
		state.cookieBrowser = cbBrowser
		state.cookieFile = ""
	}
	if cbFile != "" {
		state.cookieFile = cbFile
	}
}

func extractCookieChoice(kind contracts.ActionKind, chosenID, userInput string) (browser, file string) {
	chosen := strings.TrimSpace(chosenID)
	input := strings.TrimSpace(userInput)

	if strings.HasPrefix(chosen, "browser_") {
		return strings.TrimPrefix(chosen, "browser_"), ""
	}
	if chosen == "cookie_file" && input != "" {
		return "", input
	}
	if kind == contracts.ActionNeedCookie && input != "" {
		lower := strings.ToLower(input)
		switch lower {
		case "chrome", "edge", "firefox", "safari", "brave", "chromium":
			return lower, ""
		default:
			if strings.ContainsAny(input, `/\`) || strings.HasSuffix(lower, ".txt") {
				return "", input
			}
		}
	}
	return "", ""
}

var urlRe = regexp.MustCompile(`https?://[^\s<>"'()]+`)

func extractFirstURL(text string) string {
	m := urlRe.FindString(text)
	return strings.TrimRight(m, ".,;:!?")
}

func isTextFilePath(s string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(s)))
	switch ext {
	case ".txt", ".md", ".srt", ".vtt":
		return true
	default:
		return false
	}
}

func isMediaFilePath(s string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(s)))
	switch ext {
	case ".mp3", ".m4a", ".wav", ".flac", ".ogg", ".opus", ".aac", ".mp4", ".mkv", ".mov", ".webm", ".avi":
		return true
	default:
		return false
	}
}
