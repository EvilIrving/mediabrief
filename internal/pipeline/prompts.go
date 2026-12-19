package pipeline

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
)

// LanguageDisplayName maps supported MediaBrief output language codes (zh, en, ja, ko)
// to human-readable names used in LLM prompts.
func LanguageDisplayName(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "en":
		return "English"
	case "ja":
		return "日本語"
	case "ko":
		return "한국어"
	default:
		return "中文（简体）"
	}
}

// NormalizeOutputLanguage clamps unknown codes to "zh".
func NormalizeOutputLanguage(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "zh", "en", "ja", "ko":
		return strings.ToLower(strings.TrimSpace(code))
	default:
		return "zh"
	}
}

// FormatGlossaryPromptSection renders search-verified proper nouns and translation
// decisions into a compact prompt section, or returns "" when glossary is empty.
func FormatGlossaryPromptSection(glossary []contracts.GlossaryEntry, isCJK bool) string {
	if len(glossary) == 0 {
		return ""
	}
	var lines []string
	for _, g := range glossary {
		term := strings.TrimSpace(g.Term)
		canonical := strings.TrimSpace(g.Canonical)
		translation := strings.TrimSpace(g.Translation)
		note := strings.TrimSpace(g.Note)
		if term == "" && canonical == "" {
			continue
		}
		if canonical == "" {
			canonical = term
		}
		var item strings.Builder
		item.WriteString("- ")
		if term != "" && !strings.EqualFold(term, canonical) {
			item.WriteString(term)
			item.WriteString(" -> ")
			item.WriteString(canonical)
		} else {
			item.WriteString(canonical)
		}
		if isCJK {
			var extras []string
			if translation != "" {
				extras = append(extras, "标准译名："+translation)
			}
			if note != "" {
				extras = append(extras, "备注："+note)
			}
			if len(extras) > 0 {
				item.WriteString("（")
				item.WriteString(strings.Join(extras, "；"))
				item.WriteString("）")
			}
		} else {
			var extras []string
			if translation != "" {
				extras = append(extras, "translation: "+translation)
			}
			if note != "" {
				extras = append(extras, "note: "+note)
			}
			if len(extras) > 0 {
				item.WriteString(" (")
				item.WriteString(strings.Join(extras, "; "))
				item.WriteString(")")
			}
		}
		lines = append(lines, item.String())
	}
	if len(lines) == 0 {
		return ""
	}
	if isCJK {
		return "已检索核实的专有名词与标准译名表（修正同音误识、整理正文或撰写/翻译摘要时必须严格采用以下写法，不得自行臆造）：\n" + strings.Join(lines, "\n")
	}
	return "Search-verified glossary of proper nouns and canonical translations (strictly use these exact spellings and translations when fixing ASR homophones, cleaning transcript text, or writing/translating summaries):\n" + strings.Join(lines, "\n")
}

func appendGlossaryToMessages(msgs []llm.Message, glossary []contracts.GlossaryEntry, isCJK bool) []llm.Message {
	section := FormatGlossaryPromptSection(glossary, isCJK)
	if section == "" || len(msgs) == 0 {
		return msgs
	}
	out := make([]llm.Message, len(msgs))
	copy(out, msgs)
	out[0].Content = strings.TrimSpace(out[0].Content) + "\n\n" + section
	return out
}

// BuildStandardSummaryMessages constructs the high-signal structured summary prompt
// (TL;DR, key takeaways with timestamps, notable quotes).
func BuildStandardSummaryMessages(transcript, title, outputLang string) []llm.Message {
	langName := LanguageDisplayName(outputLang)
	sys := fmt.Sprintf(`You are an expert MediaBrief editor. Write a crisp, high-signal executive summary in %s.

Structure:
- ## TL;DR — 2–4 sentences capturing the core thesis and outcome.
- ## Key Takeaways — 4–8 concise bullets with [MM:SS] timestamps whenever timestamps exist in the source; highlight critical facts, numbers, and arguments.
- ## Notable Quotes — 2–4 short verbatim or closely faithful high-impact quotes (with [MM:SS] when available). Skip this section if the source has no notable quotes.

Hard rules:
- Write headings and body naturally in %s.
- Keep it tight and executive (roughly 200–550 words depending on source length). Never rewrite the transcript sentence by sentence.
- Do NOT add preamble ("Here is the summary...") or closings ("Let me know if...").
- Wrap the final Markdown summary between <summary> and </summary> tags and output nothing outside the tags.`, langName, langName)

	titleLine := ""
	if strings.TrimSpace(title) != "" {
		titleLine = fmt.Sprintf("Title: %s\n\n", strings.TrimSpace(title))
	}
	user := fmt.Sprintf("Summarize the following transcript in %s:\n\n%s%s", langName, titleLine, transcript)
	return []llm.Message{
		{Role: "system", Content: sys},
		{Role: "user", Content: user},
	}
}

// BuildStandardSummaryMessagesWithGlossary constructs the standard summary prompt
// enriched with search-verified proper nouns and canonical translations.
func BuildStandardSummaryMessagesWithGlossary(transcript, title, outputLang string, glossary []contracts.GlossaryEntry) []llm.Message {
	outLang := NormalizeOutputLanguage(outputLang)
	return appendGlossaryToMessages(BuildStandardSummaryMessages(transcript, title, outLang), glossary, outLang != "en")
}

// BuildSectionSummaryMessages constructs a section summary prompt for oversized transcripts.
func BuildSectionSummaryMessages(chunk, outputLang string, part, total int) []llm.Message {
	langName := LanguageDisplayName(outputLang)
	sys := fmt.Sprintf(`You are a summarization expert. Write a compact section summary in %s for part %d of %d of a long transcript.

Rules:
- Keep it to 80–160 words in %s; preserve key facts, numbers, and [MM:SS] timestamps.
- Do NOT repeat the transcript verbatim and do NOT include [Part N] labels.
- Wrap the output between <summary> and </summary> tags; output nothing outside the tags.`, langName, part, total, langName)

	user := fmt.Sprintf("[Part %d/%d] Summarize in %s:\n\n%s", part, total, langName, chunk)
	return []llm.Message{
		{Role: "system", Content: sys},
		{Role: "user", Content: user},
	}
}

// BuildIntegrateSummaryMessages merges chunk summaries into one cohesive executive summary.
func BuildIntegrateSummaryMessages(combinedSummaries, title, outputLang string) []llm.Message {
	langName := LanguageDisplayName(outputLang)
	sys := fmt.Sprintf(`You integrate partial section summaries into ONE cohesive executive summary in %s.

Structure:
- ## TL;DR
- ## Key Takeaways (with [MM:SS] timestamps when present)
- ## Notable Quotes (optional, concise)

Rules:
- Remove duplication across parts; target 280–650 words in %s.
- Never include [Part N] labels, chunk numbers, preambles, or closings.
- Wrap the final Markdown summary between <summary> and </summary> tags; output nothing outside the tags.`, langName, langName)

	titleLine := ""
	if strings.TrimSpace(title) != "" {
		titleLine = fmt.Sprintf("Title: %s\n\n", strings.TrimSpace(title))
	}
	user := fmt.Sprintf("Merge the following partial summaries into one executive summary in %s:\n\n%s%s", langName, titleLine, combinedSummaries)
	return []llm.Message{
		{Role: "system", Content: sys},
		{Role: "user", Content: user},
	}
}

// BuildTwoStepDraftMessages builds Step 1 of two-step summarization: drafting a
// tailored summary prompt/outline matched to the content's genre and density.
func BuildTwoStepDraftMessages(preview, title, outputLang string) []llm.Message {
	langName := LanguageDisplayName(outputLang)
	sys := fmt.Sprintf(`You are an editorial prompt designer for MediaBrief. Read the transcript and craft a tailored summarization instruction (Prompt) specifically optimized for this material.

Consider:
- Content type (technical tutorial, interview/podcast, lecture, product launch, news commentary, narrative).
- Most valuable dimensions to extract (core arguments, data/metrics, step-by-step workflow, speaker disagreements, timeline).
- Best Markdown structure (TL;DR, timestamped takeaways, comparison points, quotes).
- Target output language: %s.

Output format:
- Output ONLY the tailored prompt addressed directly to the summary writer.
- Do NOT include preambles like "Here is the prompt:".`, langName)

	titleLine := ""
	if strings.TrimSpace(title) != "" {
		titleLine = fmt.Sprintf("Title: %s\n\n", strings.TrimSpace(title))
	}
	user := fmt.Sprintf("Design a tailored summary prompt in %s for the following content:\n\n%s---\n%s\n---", langName, titleLine, preview)
	return []llm.Message{
		{Role: "system", Content: sys},
		{Role: "user", Content: user},
	}
}

// BuildTwoStepExecuteMessages builds Step 2 of two-step summarization using the
// custom prompt drafted in Step 1.
func BuildTwoStepExecuteMessages(customPrompt, transcript, outputLang string) []llm.Message {
	langName := LanguageDisplayName(outputLang)
	sys := fmt.Sprintf(`%s

Hard output rules:
- Output language: %s.
- Preserve [MM:SS] timestamps on key takeaways whenever timestamps appear in the source.
- Do not reproduce the full transcript or write sentence-by-sentence rewrites.
- Wrap the final Markdown summary between <summary> and </summary> tags; output nothing outside the tags.`, strings.TrimSpace(customPrompt), langName)

	user := fmt.Sprintf("Follow the system instructions strictly to summarize the following content in %s:\n\n%s", langName, transcript)
	return []llm.Message{
		{Role: "system", Content: sys},
		{Role: "user", Content: user},
	}
}

// BuildCleanTranscriptMessages constructs the prompt for cleaning one transcript chunk
// while preserving speaker perspective and [MM:SS] timestamp anchors.
func BuildCleanTranscriptMessages(chunkText string, isCJK bool, prevTail string, glossary ...contracts.GlossaryEntry) []llm.Message {
	var sys string
	if isCJK {
		sys = `你是专业的音视频转录文本校对与排版助手。请修正错别字、同音误识和标点，并按语义分段，同时保持说话原意。

严格要求：
1. 绝对不要改变人称代词（我/你/他、I/you）和说话人视角。
2. 不要删减实质内容或擅自概括；保留自然表达，仅修正明显识别错误并补全标点。
3. 保留每个段落开头的 [MM:SS]（或 [HH:MM:SS]）时间戳标记，使读者能对应回原视频时间点。
4. 按主题逻辑分段，每段约 2–6 句、尽量不超过 400 字符，段落之间用空行分隔。
5. 只输出校对后的正文，放在 <transcript> 和 </transcript> 标签之间；标签外不要输出任何解释、元信息或标题。`
	} else {
		sys = `You are a professional transcript copy-editor. Fix ASR typos, homophones, and punctuation, and group spoken text into readable paragraphs without altering meaning.

Strict rules:
1. NEVER change pronouns (I, you, he, she, we) or speaker perspective.
2. Do NOT summarize or omit spoken content; preserve details while improving punctuation and clarity.
3. Preserve [MM:SS] (or [HH:MM:SS]) timestamp markers at the start of each paragraph whenever timestamps exist in the input.
4. Group 2–6 related sentences per paragraph (under ~400 characters when practical), separated by blank lines.
5. Put ONLY the cleaned transcript between <transcript> and </transcript> tags; output nothing outside the tags and no markdown headings.`
	}

	if glossarySection := FormatGlossaryPromptSection(glossary, isCJK); glossarySection != "" {
		sys += "\n\n" + glossarySection
	}

	userContent := chunkText
	if strings.TrimSpace(prevTail) != "" {
		if isCJK {
			userContent = fmt.Sprintf("[上文末尾供衔接参考，不要重复输出：%s]\n\n%s", prevTail, chunkText)
		} else {
			userContent = fmt.Sprintf("[Previous context for continuity only — do NOT repeat: %s]\n\n%s", prevTail, chunkText)
		}
	}

	return []llm.Message{
		{Role: "system", Content: sys},
		{Role: "user", Content: userContent},
	}
}

// ── Tag extraction & streaming tag filter ────────────────────────────────────

var (
	partMarkerLineRe   = regexp.MustCompile(`(?im)^\s*\[Part\s+\d+(?:\s*/\s*\d+)?\]\s*$`)
	partMarkerPrefixRe = regexp.MustCompile(`(?im)^\[Part\s+\d+(?:\s*/\s*\d+)?\]\s*`)
	multiNewlineRe     = regexp.MustCompile(`\n{3,}`)
)

// ExtractTagged extracts the content inside <tag>...</tag> (case-insensitive).
// If no matching tags are present, returns the trimmed input stripped of stray code fences.
func ExtractTagged(raw, tag string) string {
	text := strings.ReplaceAll(strings.TrimSpace(raw), "\r\n", "\n")
	if text == "" {
		return ""
	}
	openTag := "<" + strings.ToLower(tag) + ">"
	closeTag := "</" + strings.ToLower(tag) + ">"
	lower := strings.ToLower(text)

	start := strings.Index(lower, openTag)
	if start >= 0 {
		bodyStart := start + len(openTag)
		end := strings.Index(lower[bodyStart:], closeTag)
		if end >= 0 {
			return strings.TrimSpace(text[bodyStart : bodyStart+end])
		}
		return strings.TrimSpace(text[bodyStart:])
	}

	// Strip accidental closing tag only.
	if end := strings.Index(lower, closeTag); end >= 0 {
		return strings.TrimSpace(text[:end])
	}
	return strings.TrimSpace(stripOuterCodeFence(text))
}

// StripSummaryScaffolding removes stray [Part N] markers and normalizes spacing.
func StripSummaryScaffolding(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = partMarkerLineRe.ReplaceAllString(text, "")
	text = partMarkerPrefixRe.ReplaceAllString(text, "")
	text = multiNewlineRe.ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(text)
}

func stripOuterCodeFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	lines := strings.Split(s, "\n")
	if len(lines) >= 2 && strings.TrimSpace(lines[len(lines)-1]) == "```" {
		return strings.TrimSpace(strings.Join(lines[1:len(lines)-1], "\n"))
	}
	return s
}

// tagStreamFilter strips <tag> and </tag> wrapper tags on the fly during SSE
// streaming so callers receive clean Markdown deltas with minimal latency.
type tagStreamFilter struct {
	openTag  string
	closeTag string
	onEmit   func(string)

	state   int // 0: detecting open tag, 1: streaming body, 2: finished (after close tag)
	buf     string
	emitted strings.Builder
}

func newTagStreamFilter(tag string, onEmit func(string)) *tagStreamFilter {
	return &tagStreamFilter{
		openTag:  "<" + strings.ToLower(tag) + ">",
		closeTag: "</" + strings.ToLower(tag) + ">",
		onEmit:   onEmit,
	}
}

func (f *tagStreamFilter) Write(delta string) {
	if delta == "" || f.state == 2 {
		return
	}
	f.buf += delta

	if f.state == 0 {
		trimmedLeft := strings.TrimLeft(f.buf, " \t\r\n")
		if trimmedLeft == "" {
			return
		}
		lower := strings.ToLower(trimmedLeft)
		if strings.HasPrefix(lower, f.openTag) {
			after := trimmedLeft[len(f.openTag):]
			after = strings.TrimLeft(after, "\r\n")
			f.buf = after
			f.state = 1
		} else if strings.HasPrefix(f.openTag, lower) {
			// Still accumulating potential opening tag.
			return
		} else {
			// Model is emitting plain markdown without tags.
			f.state = 1
		}
	}

	if f.state == 1 {
		f.drainBody(false)
	}
}

func (f *tagStreamFilter) Flush() string {
	if f.state == 0 && f.buf != "" {
		f.state = 1
	}
	if f.state == 1 {
		f.drainBody(true)
	}
	return strings.TrimSpace(f.emitted.String())
}

func (f *tagStreamFilter) drainBody(eof bool) {
	if f.buf == "" {
		return
	}
	lower := strings.ToLower(f.buf)
	if idx := strings.Index(lower, f.closeTag); idx >= 0 {
		f.emit(f.buf[:idx])
		f.buf = ""
		f.state = 2
		return
	}
	if eof {
		f.emit(f.buf)
		f.buf = ""
		f.state = 2
		return
	}

	// Only hold back a small suffix if a '<' could be the start of closeTag.
	ltIdx := strings.LastIndexByte(f.buf, '<')
	if ltIdx >= 0 && len(f.buf)-ltIdx < len(f.closeTag) {
		tailLower := strings.ToLower(f.buf[ltIdx:])
		if strings.HasPrefix(f.closeTag, tailLower) {
			if ltIdx > 0 {
				f.emit(f.buf[:ltIdx])
				f.buf = f.buf[ltIdx:]
			}
			return
		}
	}
	f.emit(f.buf)
	f.buf = ""
}

func (f *tagStreamFilter) emit(s string) {
	if s == "" {
		return
	}
	f.emitted.WriteString(s)
	if f.onEmit != nil {
		f.onEmit(s)
	}
}
