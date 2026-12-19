package pipeline

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
)

const defaultSummaryInputBudgetRunes = 45000

// Callbacks receives live streaming updates from the deterministic Pipeline.
type Callbacks struct {
	OnSummaryDelta    func(delta string)
	OnPromptDraft     func(draft string)
	OnCleanTranscript func(cleaned string)
	OnStageChange     func(stage string)
}

// Option customizes Pipeline chunking and token/character budgets.
type Option func(*Pipeline)

// WithChunkCharLimit sets the per-chunk rune limit for transcript cleaning.
func WithChunkCharLimit(limit int) Option {
	return func(p *Pipeline) {
		if limit > 0 {
			p.cleanerChunkLimit = limit
		}
	}
}

// WithSummaryInputBudget sets the single-call rune budget before chunked
// map-reduce summarization is used.
func WithSummaryInputBudget(budget int) Option {
	return func(p *Pipeline) {
		if budget > 0 {
			p.summaryInputBudget = budget
			p.customSummaryBudget = true
		}
	}
}

// Pipeline executes MediaBrief's signature summary-first parallel workflow:
// streaming the structured summary immediately while cleaning the timestamped
// transcript in parallel.
type Pipeline struct {
	llm                 llm.Client
	cleanerChunkLimit   int
	summaryInputBudget  int
	customSummaryBudget bool
}

// New constructs a deterministic Pipeline backed by client.
func New(client llm.Client, opts ...Option) *Pipeline {
	p := &Pipeline{
		llm:                client,
		cleanerChunkLimit:  defaultCleanerChunkLimit,
		summaryInputBudget: defaultSummaryInputBudgetRunes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

// Run executes summary streaming and transcript cleaning in parallel for bundle.
func (p *Pipeline) Run(
	ctx context.Context,
	sessionID string,
	bundle *contracts.TranscriptBundle,
	cfg contracts.Settings,
	cb Callbacks,
) (*contracts.SummaryResult, error) {
	if bundle == nil {
		return nil, fmt.Errorf("transcript bundle is nil")
	}
	if p.llm == nil {
		return nil, fmt.Errorf("LLM client is nil")
	}

	sourceText := buildSummarySource(bundle)
	if strings.TrimSpace(sourceText) == "" {
		return nil, fmt.Errorf("transcript bundle contains no text")
	}

	outLang := NormalizeOutputLanguage(cfg.OutputLanguage)
	mode := strings.ToLower(strings.TrimSpace(cfg.SummaryMode))
	if mode != "two_step" {
		mode = "standard"
	}
	model := strings.TrimSpace(cfg.LLMModel)
	reasoningEffort := strings.TrimSpace(cfg.LLMReasoningEffort)

	if cb.OnStageChange != nil {
		cb.OnStageChange("summarizing")
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg          sync.WaitGroup
		summaryMD   string
		promptDraft string
		summaryErr  error
		cleanText   string
		cleanErr    error
	)

	// Goroutine 1 (Summary-First): streams SummaryMarkdown immediately so the user starts reading within seconds.
	wg.Add(1)
	go func() {
		defer wg.Done()
		summaryMD, promptDraft, summaryErr = p.runSummary(runCtx, sourceText, bundle.Meta.Title, outLang, mode, model, reasoningEffort, bundle.Glossary, cb)
		if summaryErr != nil {
			cancel()
		}
	}()

	// Goroutine 2 (Parallel Transcript Cleanup): cleans & timestamps full transcript concurrently.
	wg.Add(1)
	go func() {
		defer wg.Done()
		cleanText, cleanErr = cleanTranscriptWithLimit(runCtx, p.llm, bundle, model, p.cleanerChunkLimit)
		if cleanErr == nil && cb.OnCleanTranscript != nil {
			cb.OnCleanTranscript(cleanText)
		}
	}()

	wg.Wait()

	if summaryErr != nil {
		return nil, summaryErr
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if cleanErr != nil || strings.TrimSpace(cleanText) == "" {
		// Fall back to deterministic timestamped formatting so transcript.md is always complete.
		cleanText = normalizeMarkdownParagraphs(strings.Join(buildTimestampedInputBlocks(bundle), "\n\n"))
		if cb.OnCleanTranscript != nil {
			cb.OnCleanTranscript(cleanText)
		}
	}

	result := &contracts.SummaryResult{
		SessionID:       sessionID,
		ArtifactDir:     bundle.ArtifactDir,
		OutputLanguage:  outLang,
		Mode:            mode,
		SummaryMarkdown: strings.TrimSpace(summaryMD),
		CleanTranscript: strings.TrimSpace(cleanText),
		PromptDraft:     strings.TrimSpace(promptDraft),
		Model:           model,
		GeneratedAt:     time.Now().UTC(),
	}

	if cb.OnStageChange != nil {
		cb.OnStageChange("ready")
	}
	return result, nil
}

func (p *Pipeline) budgetForModel(model string) (inputBudgetRunes int, summaryMaxTokens int, sectionMaxTokens int) {
	inputBudgetRunes = p.summaryInputBudget
	if inputBudgetRunes <= 0 {
		inputBudgetRunes = defaultSummaryInputBudgetRunes
	}
	summaryMaxTokens = 4000
	sectionMaxTokens = 2000

	resolver, ok := p.llm.(llm.ModelResolver)
	if !ok {
		return inputBudgetRunes, summaryMaxTokens, sectionMaxTokens
	}
	spec, found := resolver.ResolveModel(model)
	if !found {
		return inputBudgetRunes, summaryMaxTokens, sectionMaxTokens
	}

	if !p.customSummaryBudget {
		availTokens := spec.MaxInputTokens
		if availTokens <= 0 && spec.ContextWindow > 0 {
			availTokens = spec.ContextWindow - max(spec.MaxOutputTokens, 8192)
		}
		if availTokens > 0 {
			inputBudgetRunes = clampInt(availTokens*2/3, 24000, 400000)
		}
	}
	if spec.MaxOutputTokens > 0 {
		summaryMaxTokens = clampInt(8192, min(1024, spec.MaxOutputTokens), spec.MaxOutputTokens)
		sectionMaxTokens = clampInt(3000, min(1024, spec.MaxOutputTokens), spec.MaxOutputTokens)
	}
	return inputBudgetRunes, summaryMaxTokens, sectionMaxTokens
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (p *Pipeline) runSummary(
	ctx context.Context,
	source string,
	title string,
	outputLang string,
	mode string,
	model string,
	reasoningEffort string,
	glossary []contracts.GlossaryEntry,
	cb Callbacks,
) (summaryMD, promptDraft string, err error) {
	if mode == "two_step" {
		return p.runTwoStepSummary(ctx, source, title, outputLang, model, reasoningEffort, glossary, cb)
	}
	md, err := p.runStandardSummary(ctx, source, title, outputLang, model, reasoningEffort, glossary, cb.OnSummaryDelta)
	return md, "", err
}

func (p *Pipeline) runStandardSummary(
	ctx context.Context,
	source string,
	title string,
	outputLang string,
	model string,
	reasoningEffort string,
	glossary []contracts.GlossaryEntry,
	onDelta func(string),
) (string, error) {
	temp := 0.25
	isCJK := outputLang != "en"
	inputBudget, summaryMaxTokens, sectionMaxTokens := p.budgetForModel(model)
	if len([]rune(source)) <= inputBudget {
		msgs := BuildStandardSummaryMessagesWithGlossary(source, title, outputLang, glossary)
		return p.streamTaggedSummary(ctx, msgs, model, reasoningEffort, summaryMaxTokens, temp, onDelta)
	}

	// Oversized transcript: map-reduce section summaries, then stream integrated final summary.
	chunks := splitOversizedBlock(source, inputBudget)
	sectionSummaries := make([]string, 0, len(chunks))
	for i, chunk := range chunks {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		msgs := appendGlossaryToMessages(BuildSectionSummaryMessages(chunk, outputLang, i+1, len(chunks)), glossary, isCJK)
		resp, err := p.llm.StreamChat(ctx, llm.ChatRequest{
			Model:           model,
			Messages:        msgs,
			MaxTokens:       sectionMaxTokens,
			Temperature:     &temp,
			ReasoningEffort: reasoningEffort,
		}, nil)
		if err != nil {
			return "", fmt.Errorf("summarize section %d/%d: %w", i+1, len(chunks), err)
		}
		sec := StripSummaryScaffolding(ExtractTagged(resp.Content, "summary"))
		if sec != "" {
			sectionSummaries = append(sectionSummaries, sec)
		}
	}

	combined := strings.Join(sectionSummaries, "\n\n---\n\n")
	integrateMsgs := appendGlossaryToMessages(BuildIntegrateSummaryMessages(combined, title, outputLang), glossary, isCJK)
	return p.streamTaggedSummary(ctx, integrateMsgs, model, reasoningEffort, summaryMaxTokens, temp, onDelta)
}

func (p *Pipeline) runTwoStepSummary(
	ctx context.Context,
	source string,
	title string,
	outputLang string,
	model string,
	reasoningEffort string,
	glossary []contracts.GlossaryEntry,
	cb Callbacks,
) (summaryMD, promptDraft string, err error) {
	if cb.OnStageChange != nil {
		cb.OnStageChange("drafting_prompt")
	}
	isCJK := outputLang != "en"
	inputBudget, summaryMaxTokens, sectionMaxTokens := p.budgetForModel(model)
	preview := source
	if r := []rune(preview); len(r) > inputBudget {
		half := inputBudget / 2
		preview = string(r[:half]) + "\n\n[...]\n\n" + string(r[len(r)-half:])
	}

	draftTemp := 0.3
	draftMsgs := appendGlossaryToMessages(BuildTwoStepDraftMessages(preview, title, outputLang), glossary, isCJK)
	draftResp, err := p.llm.StreamChat(ctx, llm.ChatRequest{
		Model:           model,
		Messages:        draftMsgs,
		MaxTokens:       sectionMaxTokens,
		Temperature:     &draftTemp,
		ReasoningEffort: reasoningEffort,
	}, nil)
	if err != nil {
		return "", "", fmt.Errorf("two-step draft prompt: %w", err)
	}
	promptDraft = strings.TrimSpace(stripOuterCodeFence(draftResp.Content))
	if promptDraft == "" {
		// Fallback to standard summary if Step 1 returned empty.
		md, sErr := p.runStandardSummary(ctx, source, title, outputLang, model, reasoningEffort, glossary, cb.OnSummaryDelta)
		return md, "", sErr
	}
	if cb.OnPromptDraft != nil {
		cb.OnPromptDraft(promptDraft)
	}

	if cb.OnStageChange != nil {
		cb.OnStageChange("summarizing")
	}

	// Step 2: execute custom prompt (truncate input safely only if oversized).
	execSource := source
	if r := []rune(execSource); len(r) > inputBudget {
		// Condense sections first if the source exceeds single-call budget.
		chunks := splitOversizedBlock(source, inputBudget)
		secTemp := 0.25
		var sections []string
		for i, ch := range chunks {
			resp, sErr := p.llm.StreamChat(ctx, llm.ChatRequest{
				Model:           model,
				Messages:        appendGlossaryToMessages(BuildSectionSummaryMessages(ch, outputLang, i+1, len(chunks)), glossary, isCJK),
				MaxTokens:       sectionMaxTokens,
				Temperature:     &secTemp,
				ReasoningEffort: reasoningEffort,
			}, nil)
			if sErr != nil {
				return "", promptDraft, sErr
			}
			if sec := StripSummaryScaffolding(ExtractTagged(resp.Content, "summary")); sec != "" {
				sections = append(sections, sec)
			}
		}
		execSource = strings.Join(sections, "\n\n---\n\n")
	}

	execTemp := 0.25
	execMsgs := appendGlossaryToMessages(BuildTwoStepExecuteMessages(promptDraft, execSource, outputLang), glossary, isCJK)
	summaryMD, err = p.streamTaggedSummary(ctx, execMsgs, model, reasoningEffort, summaryMaxTokens, execTemp, cb.OnSummaryDelta)
	return summaryMD, promptDraft, err
}

func (p *Pipeline) streamTaggedSummary(
	ctx context.Context,
	msgs []llm.Message,
	model string,
	reasoningEffort string,
	maxTokens int,
	temperature float64,
	onDelta func(string),
) (string, error) {
	filter := newTagStreamFilter("summary", onDelta)
	resp, err := p.llm.StreamChat(ctx, llm.ChatRequest{
		Model:           model,
		Messages:        msgs,
		MaxTokens:       maxTokens,
		Temperature:     &temperature,
		ReasoningEffort: reasoningEffort,
	}, func(delta string) {
		filter.Write(delta)
	})
	if err != nil {
		return "", err
	}
	streamed := filter.Flush()
	if streamed == "" {
		streamed = ExtractTagged(resp.Content, "summary")
	}
	return StripSummaryScaffolding(streamed), nil
}

// buildSummarySource builds timestamped input when segments exist so the LLM
// can cite accurate [MM:SS] timestamps in key takeaways and quotes.
func buildSummarySource(bundle *contracts.TranscriptBundle) string {
	blocks := buildTimestampedInputBlocks(bundle)
	if len(blocks) > 0 {
		return strings.Join(blocks, "\n\n")
	}
	return strings.TrimSpace(bundle.RawText)
}
