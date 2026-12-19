package pipeline

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
)

const defaultCleanerChunkLimit = 3500

// CleanTranscript cleans a transcript bundle using the LLM while preserving
// [MM:SS] timestamps and speaker perspective. Long transcripts are safely
// chunked so model context limits never overflow.
func CleanTranscript(ctx context.Context, client llm.Client, bundle *contracts.TranscriptBundle, model string) (string, error) {
	return cleanTranscriptWithLimit(ctx, client, bundle, model, defaultCleanerChunkLimit)
}

func cleanTranscriptWithLimit(ctx context.Context, client llm.Client, bundle *contracts.TranscriptBundle, model string, maxRunesPerChunk int) (string, error) {
	if bundle == nil {
		return "", fmt.Errorf("transcript bundle is nil")
	}
	if maxRunesPerChunk <= 0 {
		maxRunesPerChunk = defaultCleanerChunkLimit
	}

	timestampedBlocks := buildTimestampedInputBlocks(bundle)
	if len(timestampedBlocks) == 0 {
		return "", nil
	}

	joined := strings.Join(timestampedBlocks, "\n\n")
	if client == nil {
		return normalizeMarkdownParagraphs(joined), nil
	}

	isCJK := looksMostlyCJK(joined)
	chunks := chunkBlocks(timestampedBlocks, maxRunesPerChunk)
	cleanedParts := make([]string, 0, len(chunks))
	temp := 0.1

	chunkMaxTokens := 4096
	cleanerEffort := ""
	if resolver, ok := client.(llm.ModelResolver); ok {
		if spec, found := resolver.ResolveModel(model); found {
			if spec.MaxOutputTokens > 0 && spec.MaxOutputTokens < chunkMaxTokens {
				chunkMaxTokens = spec.MaxOutputTokens
			}
			cleanerEffort = fastCleanerEffort(spec)
		}
	}

	for i, chunk := range chunks {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		prevTail := ""
		if i > 0 {
			prevTail = tailRunes(chunks[i-1], 90)
		}

		msgs := BuildCleanTranscriptMessages(chunk, isCJK, prevTail, bundle.Glossary...)
		resp, err := client.StreamChat(ctx, llm.ChatRequest{
			Model:           model,
			Messages:        msgs,
			MaxTokens:       chunkMaxTokens,
			Temperature:     &temp,
			ReasoningEffort: cleanerEffort,
		}, nil)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			// Graceful deterministic fallback for this chunk so transcript cleaning never fails the run.
			cleanedParts = append(cleanedParts, normalizeMarkdownParagraphs(chunk))
			continue
		}

		extracted := ExtractTagged(resp.Content, "transcript")
		extracted = stripTranscriptMetaHeadings(extracted)
		extracted = stripContinuityEcho(extracted)
		if strings.TrimSpace(extracted) == "" {
			cleanedParts = append(cleanedParts, normalizeMarkdownParagraphs(chunk))
			continue
		}
		cleanedParts = append(cleanedParts, normalizeMarkdownParagraphs(extracted))
	}

	merged := deduplicateAndJoinChunks(cleanedParts)
	return normalizeMarkdownParagraphs(merged), nil
}

// buildTimestampedInputBlocks groups raw segments into readable timestamped
// paragraphs (or splits RawText if no segments exist).
func buildTimestampedInputBlocks(bundle *contracts.TranscriptBundle) []string {
	if len(bundle.Segments) > 0 {
		var blocks []string
		var curText strings.Builder
		var curStart float64
		hasCur := false

		flush := func() {
			if !hasCur {
				return
			}
			body := strings.TrimSpace(curText.String())
			if body != "" {
				blocks = append(blocks, fmt.Sprintf("%s %s", FormatTimestamp(curStart), body))
			}
			curText.Reset()
			hasCur = false
		}

		for _, seg := range bundle.Segments {
			txt := strings.TrimSpace(seg.Text)
			if txt == "" {
				continue
			}
			if !hasCur {
				curStart = seg.Start
				curText.WriteString(txt)
				hasCur = true
				continue
			}
			sep := " "
			if looksMostlyCJK(txt) || looksMostlyCJK(curText.String()) {
				sep = ""
			}
			// Start a new timestamped block roughly every ~260 runes or >35s jump.
			if len([]rune(curText.String()))+len([]rune(txt)) > 260 || (seg.Start-curStart) > 35 {
				flush()
				curStart = seg.Start
				curText.WriteString(txt)
				hasCur = true
			} else {
				curText.WriteString(sep)
				curText.WriteString(txt)
			}
		}
		flush()
		if len(blocks) > 0 {
			return blocks
		}
	}

	raw := strings.ReplaceAll(strings.TrimSpace(bundle.RawText), "\r\n", "\n")
	if raw == "" {
		return nil
	}
	rawParas := regexp.MustCompile(`\n\s*\n`).Split(raw, -1)
	var blocks []string
	for _, p := range rawParas {
		p = strings.TrimSpace(p)
		if p != "" {
			blocks = append(blocks, p)
		}
	}
	return blocks
}

// chunkBlocks groups timestamped blocks into chunks no larger than maxRunes,
// splitting oversized single blocks safely on sentence or whitespace boundaries.
func chunkBlocks(blocks []string, maxRunes int) []string {
	var chunks []string
	var cur strings.Builder

	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			chunks = append(chunks, s)
		}
		cur.Reset()
	}

	for _, blk := range blocks {
		blk = strings.TrimSpace(blk)
		if blk == "" {
			continue
		}
		if len([]rune(blk)) > maxRunes {
			flush()
			chunks = append(chunks, splitOversizedBlock(blk, maxRunes)...)
			continue
		}
		if cur.Len() > 0 && len([]rune(cur.String()))+2+len([]rune(blk)) > maxRunes {
			flush()
		}
		if cur.Len() > 0 {
			cur.WriteString("\n\n")
		}
		cur.WriteString(blk)
	}
	flush()
	return chunks
}

func splitOversizedBlock(text string, maxRunes int) []string {
	runes := []rune(text)
	var parts []string
	pos := 0
	for pos < len(runes) {
		end := pos + maxRunes
		if end >= len(runes) {
			if s := strings.TrimSpace(string(runes[pos:])); s != "" {
				parts = append(parts, s)
			}
			break
		}
		// Prefer a sentence boundary in the latter 35% of the chunk.
		cut := -1
		minSentence := pos + int(float64(maxRunes)*0.65)
		for i := end - 1; i >= minSentence; i-- {
			switch runes[i] {
			case '。', '！', '？', '.', '!', '?':
				cut = i + 1
			}
			if cut > 0 {
				break
			}
		}
		// Secondary preference: whitespace boundary.
		if cut < 0 {
			minSpace := pos + int(float64(maxRunes)*0.75)
			for i := end - 1; i >= minSpace; i-- {
				if unicode.IsSpace(runes[i]) {
					cut = i + 1
					break
				}
			}
		}
		if cut <= pos {
			cut = end
		}
		if s := strings.TrimSpace(string(runes[pos:cut])); s != "" {
			parts = append(parts, s)
		}
		pos = cut
	}
	return parts
}

func deduplicateAndJoinChunks(parts []string) string {
	var out []string
	for _, p := range parts {
		cur := strings.TrimSpace(p)
		if cur == "" {
			continue
		}
		if len(out) > 0 {
			prev := out[len(out)-1]
			if overlap := findBoundaryOverlap(prev, cur); overlap != "" {
				cur = strings.TrimSpace(strings.TrimPrefix(cur, overlap))
				if cur == "" {
					continue
				}
			}
		}
		out = append(out, cur)
	}
	return strings.Join(out, "\n\n")
}

func findBoundaryOverlap(prev, cur string) string {
	prevRunes := []rune(prev)
	curRunes := []rune(cur)
	maxWindow := 160
	if len(prevRunes) > maxWindow {
		prevRunes = prevRunes[len(prevRunes)-maxWindow:]
	}
	if len(curRunes) > maxWindow {
		curRunes = curRunes[:maxWindow]
	}
	maxLen := len(prevRunes)
	if len(curRunes) < maxLen {
		maxLen = len(curRunes)
	}
	for l := maxLen; l >= 20; l-- {
		if string(prevRunes[len(prevRunes)-l:]) == string(curRunes[:l]) {
			return string(curRunes[:l])
		}
	}
	return ""
}

var (
	transcriptHeadingRe = regexp.MustCompile(`(?i)^#{1,6}\s*(?:transcript|transcription|转录|优化).*$`)
	continuityPrefixRe  = regexp.MustCompile(`(?s)^\[(?:上文|Previous context|Context continued)[^\]]*\]\s*`)
)

func stripTranscriptMetaHeadings(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	for _, ln := range lines {
		if transcriptHeadingRe.MatchString(strings.TrimSpace(ln)) {
			continue
		}
		kept = append(kept, ln)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func stripContinuityEcho(text string) string {
	return strings.TrimSpace(continuityPrefixRe.ReplaceAllString(text, ""))
}

func normalizeMarkdownParagraphs(text string) string {
	text = strings.ReplaceAll(strings.TrimSpace(text), "\r\n", "\n")
	text = multiNewlineRe.ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(text)
}

func looksMostlyCJK(s string) bool {
	var total, cjk int
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		total++
		if (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3040 && r <= 0x30FF) || (r >= 0xAC00 && r <= 0xD7AF) {
			cjk++
		}
	}
	if total == 0 {
		return false
	}
	return cjk*4 >= total
}

func tailRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[len(r)-n:])
}

func fastCleanerEffort(spec contracts.LLMModelInfo) string {
	if !spec.Reasoning || len(spec.ReasoningEfforts) == 0 {
		return ""
	}
	for _, preferred := range []string{"none", "minimal", "low"} {
		for _, supported := range spec.ReasoningEfforts {
			if strings.EqualFold(supported, preferred) {
				return supported
			}
		}
	}
	return ""
}
