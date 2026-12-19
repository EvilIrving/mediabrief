package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
)

type stubLLM struct {
	fn func(ctx context.Context, req llm.ChatRequest, onDelta func(string)) (llm.ChatResponse, error)
}

func (s *stubLLM) StreamChat(ctx context.Context, req llm.ChatRequest, onDelta func(string)) (llm.ChatResponse, error) {
	return s.fn(ctx, req, onDelta)
}

func TestParallelSummaryFirstStreamingAndTagFilter(t *testing.T) {
	// Channel proves summary streaming starts & emits its first delta BEFORE transcript cleaning finishes.
	firstSummaryDeltaSeen := make(chan struct{})
	var closeOnce sync.Once
	var cleanerWaitedForSummary atomic.Bool

	client := &stubLLM{
		fn: func(ctx context.Context, req llm.ChatRequest, onDelta func(string)) (llm.ChatResponse, error) {
			sys := req.Messages[0].Content
			if strings.Contains(sys, "transcript copy-editor") || strings.Contains(sys, "校对与排版助手") {
				select {
				case <-firstSummaryDeltaSeen:
					cleanerWaitedForSummary.Store(true)
				case <-time.After(2 * time.Second):
					return llm.ChatResponse{}, errors.New("timed out waiting for parallel summary delta")
				}
				return llm.ChatResponse{
					Content: "<transcript>\n[00:00] Welcome everyone. Today we examine Go concurrency.\n\n[00:45] Channels coordinate goroutines safely.\n</transcript>",
				}, nil
			}

			// Summary call streams tag-wrapped markdown in fragmented chunks.
			chunks := []string{
				"<sum",
				"mary>\n",
				"## TL;DR\n",
				"Go makes parallel pipelines clean.\n\n",
				"## Key Takeaways\n",
				"- [00:00] Concurrency primitives are built in.\n",
				"- [00:45] Channels coordinate safely.\n",
				"</sum",
				"mary>",
			}
			var full strings.Builder
			for _, ch := range chunks {
				full.WriteString(ch)
				if onDelta != nil {
					onDelta(ch)
				}
			}
			return llm.ChatResponse{Content: full.String()}, nil
		},
	}

	bundle := &contracts.TranscriptBundle{
		Meta: contracts.MediaMeta{
			ID:           "vid-parallel",
			URL:          "https://youtube.com/watch?v=par1",
			Platform:     "youtube",
			Title:        "Go Concurrency",
			SourceMethod: "subtitles",
			CreatedAt:    time.Now().UTC(),
		},
		RawText: "Welcome everyone today we examine Go concurrency channels coordinate goroutines safely",
		Segments: []contracts.Segment{
			{Start: 0, End: 5, Text: "Welcome everyone today we examine Go concurrency"},
			{Start: 45, End: 55, Text: "channels coordinate goroutines safely"},
		},
	}

	p := New(client)
	var streamed strings.Builder
	var mu sync.Mutex
	var gotClean string

	cfg := contracts.DefaultSettings()
	cfg.OutputLanguage = "en"
	cfg.SummaryMode = "standard"
	cfg.LLMModel = "gpt-6.1-sol"

	res, err := p.Run(context.Background(), "sess-par", bundle, cfg, Callbacks{
		OnSummaryDelta: func(d string) {
			mu.Lock()
			streamed.WriteString(d)
			mu.Unlock()
			closeOnce.Do(func() { close(firstSummaryDeltaSeen) })
		},
		OnCleanTranscript: func(c string) {
			mu.Lock()
			gotClean = c
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("Pipeline.Run failed: %v", err)
	}
	if !cleanerWaitedForSummary.Load() {
		t.Fatalf("expected summary streaming to run concurrently with transcript cleaning")
	}

	mu.Lock()
	streamedText := streamed.String()
	mu.Unlock()

	if strings.Contains(streamedText, "<summary>") || strings.Contains(streamedText, "</summary>") {
		t.Fatalf("summary tags leaked into streamed deltas: %q", streamedText)
	}
	if !strings.Contains(streamedText, "## TL;DR") || !strings.Contains(streamedText, "[00:45]") {
		t.Fatalf("unexpected streamed summary: %q", streamedText)
	}
	if !strings.Contains(res.CleanTranscript, "[00:00]") || !strings.Contains(gotClean, "[00:45]") {
		t.Fatalf("expected timestamped clean transcript, got %q", res.CleanTranscript)
	}
}

func TestTwoStepSummaryMode(t *testing.T) {
	var sawDraftPrompt atomic.Bool
	client := &stubLLM{
		fn: func(ctx context.Context, req llm.ChatRequest, onDelta func(string)) (llm.ChatResponse, error) {
			sys := req.Messages[0].Content
			switch {
			case strings.Contains(sys, "editorial prompt designer"):
				return llm.ChatResponse{
					Content: "You are summarizing a technical architecture talk. Focus on tradeoffs and benchmarks.",
				}, nil
			case strings.Contains(sys, "technical architecture talk"):
				sawDraftPrompt.Store(true)
				text := "<summary>\n## TL;DR\nTradeoffs and benchmarks summarized.\n</summary>"
				if onDelta != nil {
					onDelta(text)
				}
				return llm.ChatResponse{Content: text}, nil
			default:
				return llm.ChatResponse{
					Content: "<transcript>\n[00:00] Clean transcript body.\n</transcript>",
				}, nil
			}
		},
	}

	bundle := &contracts.TranscriptBundle{
		Meta:     contracts.MediaMeta{ID: "two1", Platform: "youtube", Title: "Arch Talk", SourceMethod: "subtitles"},
		RawText:  "Benchmark results show 3x speedup.",
		Segments: []contracts.Segment{{Start: 0, End: 8, Text: "Benchmark results show 3x speedup."}},
	}

	cfg := contracts.DefaultSettings()
	cfg.SummaryMode = "two_step"
	cfg.OutputLanguage = "zh"

	var draftCallback string
	res, err := New(client).Run(context.Background(), "sess-two", bundle, cfg, Callbacks{
		OnPromptDraft: func(d string) { draftCallback = d },
	})
	if err != nil {
		t.Fatalf("two-step run failed: %v", err)
	}
	if !sawDraftPrompt.Load() {
		t.Fatalf("Step 2 did not receive custom prompt from Step 1")
	}
	if res.Mode != "two_step" || res.PromptDraft == "" || draftCallback != res.PromptDraft {
		t.Fatalf("unexpected two-step result: mode=%q draft=%q cb=%q", res.Mode, res.PromptDraft, draftCallback)
	}
	if !strings.Contains(res.SummaryMarkdown, "Tradeoffs and benchmarks summarized.") {
		t.Fatalf("unexpected summary markdown: %q", res.SummaryMarkdown)
	}
}

func TestLongTranscriptChunkedCleaningAndMapReduceSummary(t *testing.T) {
	var cleanCalls int32
	var sectionCalls int32
	var integrateCalls int32

	client := &stubLLM{
		fn: func(ctx context.Context, req llm.ChatRequest, onDelta func(string)) (llm.ChatResponse, error) {
			sys := req.Messages[0].Content
			switch {
			case strings.Contains(sys, "transcript copy-editor") || strings.Contains(sys, "校对与排版助手"):
				n := atomic.AddInt32(&cleanCalls, 1)
				if n == 2 {
					// Simulate transient failure on chunk 2 to verify deterministic fallback preserves content!
					return llm.ChatResponse{}, errors.New("temporary chunk failure")
				}
				// Echo chunk cleanly wrapped in <transcript>
				return llm.ChatResponse{
					Content: fmt.Sprintf("<transcript>\n[00:%02d] Cleaned chunk %d content.\n</transcript>", n*10, n),
				}, nil
			case strings.Contains(sys, "compact section summary"):
				n := atomic.AddInt32(&sectionCalls, 1)
				return llm.ChatResponse{
					Content: fmt.Sprintf("<summary>Section %d takeaway.</summary>", n),
				}, nil
			case strings.Contains(sys, "integrate partial section summaries"):
				atomic.AddInt32(&integrateCalls, 1)
				out := "<summary>\n## TL;DR\nIntegrated multi-section summary.\n</summary>"
				if onDelta != nil {
					onDelta(out)
				}
				return llm.ChatResponse{Content: out}, nil
			default:
				return llm.ChatResponse{Content: "<summary>single</summary>"}, nil
			}
		},
	}

	// Build a multi-segment transcript that exceeds our small test chunk limits.
	var segs []contracts.Segment
	var rawParts []string
	for i := 0; i < 12; i++ {
		txt := fmt.Sprintf("Segment %d discusses distributed storage consensus and checkpoint recovery in detail.", i)
		segs = append(segs, contracts.Segment{Start: float64(i * 40), End: float64(i*40 + 35), Text: txt})
		rawParts = append(rawParts, txt)
	}
	bundle := &contracts.TranscriptBundle{
		Meta:     contracts.MediaMeta{ID: "long1", Platform: "youtube", Title: "Long Lecture", SourceMethod: "subtitles"},
		RawText:  strings.Join(rawParts, " "),
		Segments: segs,
	}

	p := New(client, WithChunkCharLimit(220), WithSummaryInputBudget(350))
	cfg := contracts.DefaultSettings()
	cfg.OutputLanguage = "ja"

	res, err := p.Run(context.Background(), "sess-long", bundle, cfg, Callbacks{})
	if err != nil {
		t.Fatalf("long pipeline run failed: %v", err)
	}
	if atomic.LoadInt32(&cleanCalls) < 3 {
		t.Fatalf("expected >=3 chunked cleaning calls, got %d", cleanCalls)
	}
	if atomic.LoadInt32(&sectionCalls) < 2 || atomic.LoadInt32(&integrateCalls) != 1 {
		t.Fatalf("expected map-reduce summarization (>=2 sections + 1 integrate), got sections=%d integrate=%d", sectionCalls, integrateCalls)
	}
	if res.OutputLanguage != "ja" {
		t.Fatalf("expected output_language=ja, got %q", res.OutputLanguage)
	}
	if !strings.Contains(res.SummaryMarkdown, "Integrated multi-section summary.") {
		t.Fatalf("unexpected integrated summary: %q", res.SummaryMarkdown)
	}
	// Chunk 2 fell back deterministically and should still appear in CleanTranscript.
	if !strings.Contains(res.CleanTranscript, "Cleaned chunk 1 content.") || !strings.Contains(res.CleanTranscript, "Segment") {
		t.Fatalf("expected merged cleaned + fallback chunks, got %q", res.CleanTranscript)
	}
}

func TestBriefCompatibleArtifactExportAndSessionExporters(t *testing.T) {
	artDir := filepath.Join(t.TempDir(), "artifacts", "ep001")
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	bundle := &contracts.TranscriptBundle{
		Meta: contracts.MediaMeta{
			ID:           "ep001",
			URL:          "https://youtube.com/watch?v=brief1",
			Platform:     "youtube",
			Title:        "Agent-First Desktop Apps",
			Channel:      "Systems Weekly",
			DurationSec:  1245,
			Language:     "en",
			SourceMethod: "subtitles",
			CreatedAt:    now,
		},
		RawText: "Raw exact transcript line one.\nRaw exact transcript line two.",
		Segments: []contracts.Segment{
			{Start: 0, End: 12, Text: "Raw exact transcript line one."},
			{Start: 75, End: 90, Text: "Raw exact transcript line two."},
		},
		ArtifactDir: artDir,
	}

	summary := &contracts.SummaryResult{
		SessionID:       "sess-ep001",
		ArtifactDir:     artDir,
		OutputLanguage:  "ko",
		Mode:            "standard",
		SummaryMarkdown: "## TL;DR\nAgent-first desktop architecture.\n\n## Key Takeaways\n- [01:15] Brief-compatible artifacts.",
		CleanTranscript: "[00:00] Raw exact transcript line one.\n\n[01:15] Raw exact transcript line two.",
		Model:           "gpt-6.1-sol",
		GeneratedAt:     now.Add(10 * time.Second),
	}

	if err := WriteArtifacts(artDir, bundle, summary); err != nil {
		t.Fatalf("WriteArtifacts failed: %v", err)
	}

	// 1. Verify source.txt matches exact RawText.
	srcBytes, err := os.ReadFile(filepath.Join(artDir, "source.txt"))
	if err != nil {
		t.Fatalf("read source.txt: %v", err)
	}
	if string(srcBytes) != bundle.RawText {
		t.Fatalf("source.txt mismatch: got %q", string(srcBytes))
	}

	// 2. Verify segments.json decodes cleanly.
	segBytes, err := os.ReadFile(filepath.Join(artDir, "segments.json"))
	if err != nil {
		t.Fatalf("read segments.json: %v", err)
	}
	var segs []contracts.Segment
	if err := json.Unmarshal(segBytes, &segs); err != nil || len(segs) != 2 {
		t.Fatalf("segments.json parse failed: len=%d err=%v", len(segs), err)
	}

	// 3. Verify meta.json has brief_schema_version == 1 and valid hashes.
	metaBytes, err := os.ReadFile(filepath.Join(artDir, "meta.json"))
	if err != nil {
		t.Fatalf("read meta.json: %v", err)
	}
	var meta ArtifactMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatalf("parse meta.json: %v", err)
	}
	if meta.BriefSchemaVersion != 1 || meta.ID != "ep001" || meta.SourceSHA256 != sha256Hex(srcBytes) || meta.OutputLanguage != "ko" {
		t.Fatalf("unexpected meta.json: %+v", meta)
	}

	// 4. Verify summary.md has YAML frontmatter and body.
	sumBytes, err := os.ReadFile(filepath.Join(artDir, "summary.md"))
	if err != nil {
		t.Fatalf("read summary.md: %v", err)
	}
	sumStr := string(sumBytes)
	if !strings.HasPrefix(sumStr, "---\n") || !strings.Contains(sumStr, "brief_schema_version: 1") || !strings.Contains(sumStr, "## TL;DR") {
		t.Fatalf("unexpected summary.md: %q", sumStr)
	}

	// 5. Verify transcript.md contains [MM:SS] timestamps.
	trBytes, err := os.ReadFile(filepath.Join(artDir, "transcript.md"))
	if err != nil {
		t.Fatalf("read transcript.md: %v", err)
	}
	if !strings.Contains(string(trBytes), "[00:00]") || !strings.Contains(string(trBytes), "[01:15]") {
		t.Fatalf("unexpected transcript.md: %q", string(trBytes))
	}

	// Verify ExportMarkdown and ExportPlainText helpers.
	sess := &contracts.Session{
		ID:        "sess-ep001",
		Title:     bundle.Meta.Title,
		SourceURL: bundle.Meta.URL,
		Platform:  bundle.Meta.Platform,
		Bundle:    bundle,
		Summary:   summary,
	}
	mdExport := ExportMarkdown(sess)
	if !strings.Contains(mdExport, "# Agent-First Desktop Apps") || !strings.Contains(mdExport, "## Summary") || !strings.Contains(mdExport, "## Transcript") {
		t.Fatalf("unexpected ExportMarkdown: %q", mdExport)
	}
	txtExport := ExportPlainText(sess)
	if strings.Contains(txtExport, "## TL;DR") || !strings.Contains(txtExport, "SUMMARY") || !strings.Contains(txtExport, "[01:15]") {
		t.Fatalf("unexpected ExportPlainText: %q", txtExport)
	}

	// Verify FormatTimestamp edge cases including >= 1 hour.
	if FormatTimestamp(0) != "[00:00]" || FormatTimestamp(75) != "[01:15]" || FormatTimestamp(3661) != "[01:01:01]" {
		t.Fatalf("unexpected FormatTimestamp values")
	}
}
