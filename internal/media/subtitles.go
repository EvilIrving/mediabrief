package media

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

var (
	reInlineTag    = regexp.MustCompile(`<[^>]+>`)
	reASSTag       = regexp.MustCompile(`\{\\[^}]+\}`)
	reMultiSpace   = regexp.MustCompile(`[ \t]+`)
	reTimestampCue = regexp.MustCompile(`^\s*(\d{1,2}:)?\d{2}:\d{2}[.,]\d{3}\s*-->\s*(\d{1,2}:)?\d{2}:\d{2}[.,]\d{3}`)
)

// ParseSubtitleFile reads and parses a .json3, .vtt, or .srt subtitle file into
// normalized, deduplicated segments.
func ParseSubtitleFile(path string) ([]contracts.Segment, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read subtitle file %s: %w", path, err)
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".json3", ".json":
		return ParseJSON3(data)
	case ".vtt":
		return ParseVTT(data)
	case ".srt":
		return ParseSRT(data)
	default:
		trimmed := strings.TrimSpace(stripBOM(string(data)))
		if strings.HasPrefix(trimmed, "{") {
			return ParseJSON3(data)
		}
		if strings.HasPrefix(trimmed, "WEBVTT") {
			return ParseVTT(data)
		}
		return ParseSRT(data)
	}
}

// ParseVTT parses WebVTT subtitles (including YouTube rolling auto-captions)
// into clean, deduplicated timestamped segments.
func ParseVTT(data []byte) ([]contracts.Segment, error) {
	text := normalizeLineEndings(stripBOM(string(data)))
	lines := strings.Split(text, "\n")

	var raw []contracts.Segment
	i := 0
	for i < len(lines) {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			i++
			continue
		}
		// Skip header/metadata/NOTE/STYLE/REGION blocks.
		upper := strings.ToUpper(line)
		if strings.HasPrefix(upper, "WEBVTT") ||
			strings.HasPrefix(upper, "NOTE") ||
			strings.HasPrefix(upper, "STYLE") ||
			strings.HasPrefix(upper, "REGION") {
			i++
			for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
				i++
			}
			continue
		}
		if strings.HasPrefix(line, "Kind:") || strings.HasPrefix(line, "Language:") {
			i++
			continue
		}

		// Optional cue identifier line preceding the timestamp line.
		if !reTimestampCue.MatchString(line) {
			if i+1 < len(lines) && reTimestampCue.MatchString(strings.TrimSpace(lines[i+1])) {
				i++
				line = strings.TrimSpace(lines[i])
			} else {
				i++
				continue
			}
		}

		start, end, ok := parseCueRange(line)
		i++
		if !ok {
			continue
		}

		var cueLines []string
		for i < len(lines) {
			cur := lines[i]
			if strings.TrimSpace(cur) == "" {
				i++
				break
			}
			cleaned := cleanCaptionLine(cur)
			if cleaned != "" {
				cueLines = append(cueLines, cleaned)
			}
			i++
		}
		if len(cueLines) == 0 {
			continue
		}
		raw = append(raw, contracts.Segment{
			Start: start,
			End:   end,
			Text:  strings.Join(cueLines, "\n"),
		})
	}

	return DeduplicateSegments(raw), nil
}

// ParseSRT parses SubRip (.srt) subtitles into clean, deduplicated segments.
func ParseSRT(data []byte) ([]contracts.Segment, error) {
	text := normalizeLineEndings(stripBOM(string(data)))
	lines := strings.Split(text, "\n")

	var raw []contracts.Segment
	i := 0
	for i < len(lines) {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			i++
			continue
		}
		if !reTimestampCue.MatchString(line) {
			if i+1 < len(lines) && reTimestampCue.MatchString(strings.TrimSpace(lines[i+1])) {
				i++
				line = strings.TrimSpace(lines[i])
			} else {
				i++
				continue
			}
		}

		start, end, ok := parseCueRange(line)
		i++
		if !ok {
			continue
		}

		var cueLines []string
		for i < len(lines) {
			cur := lines[i]
			if strings.TrimSpace(cur) == "" {
				i++
				break
			}
			cleaned := cleanCaptionLine(cur)
			if cleaned != "" {
				cueLines = append(cueLines, cleaned)
			}
			i++
		}
		if len(cueLines) == 0 {
			continue
		}
		raw = append(raw, contracts.Segment{
			Start: start,
			End:   end,
			Text:  strings.Join(cueLines, "\n"),
		})
	}

	return DeduplicateSegments(raw), nil
}

type json3Document struct {
	Events []json3Event `json:"events"`
}

type json3Event struct {
	TStartMs    int64          `json:"tStartMs"`
	DDurationMs int64          `json:"dDurationMs"`
	Segs        []json3Segment `json:"segs"`
}

type json3Segment struct {
	UTF8 string `json:"utf8"`
}

// ParseJSON3 parses YouTube's json3 subtitle format into clean, deduplicated segments.
func ParseJSON3(data []byte) ([]contracts.Segment, error) {
	cleaned := strings.TrimSpace(stripBOM(string(data)))
	if cleaned == "" {
		return nil, nil
	}
	var doc json3Document
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return nil, fmt.Errorf("parse json3: %w", err)
	}

	var raw []contracts.Segment
	for _, ev := range doc.Events {
		if len(ev.Segs) == 0 {
			continue
		}
		var sb strings.Builder
		for _, s := range ev.Segs {
			sb.WriteString(s.UTF8)
		}
		text := cleanCaptionBlock(sb.String())
		if text == "" {
			continue
		}
		start := float64(ev.TStartMs) / 1000.0
		end := start
		if ev.DDurationMs > 0 {
			end = float64(ev.TStartMs+ev.DDurationMs) / 1000.0
		}
		raw = append(raw, contracts.Segment{
			Start: start,
			End:   end,
			Text:  text,
		})
	}

	return DeduplicateSegments(raw), nil
}

// DeduplicateSegments removes YouTube rolling auto-caption overlap and adjacent
// duplicate snapshots while preserving accurate timestamps.
func DeduplicateSegments(raw []contracts.Segment) []contracts.Segment {
	if len(raw) == 0 {
		return nil
	}

	out := make([]contracts.Segment, 0, len(raw))
	var recentLines []string // rolling window of recently emitted lines

	for _, seg := range raw {
		lines := splitCleanLines(seg.Text)
		if len(lines) == 0 {
			continue
		}

		// Strip leading lines that duplicate the tail of recentLines (YouTube 2-line rolling window).
		lines = stripLeadingOverlap(lines, recentLines)
		if len(lines) == 0 {
			if len(out) > 0 && seg.End > out[len(out)-1].End {
				out[len(out)-1].End = seg.End
			}
			continue
		}

		// Also remove lines that duplicate an earlier line inside the same cue.
		dedupCue := make([]string, 0, len(lines))
		for _, l := range lines {
			if len(dedupCue) > 0 && normCompare(dedupCue[len(dedupCue)-1]) == normCompare(l) {
				continue
			}
			dedupCue = append(dedupCue, l)
		}

		joined := strings.Join(dedupCue, " ")
		if len(out) > 0 {
			prev := &out[len(out)-1]
			prevNorm := normCompare(prev.Text)
			curNorm := normCompare(joined)

			// Exact duplicate or tiny freeze snapshot already contained in previous segment.
			if curNorm == prevNorm || (seg.End-seg.Start <= 0.15 && strings.HasSuffix(prevNorm, curNorm)) {
				if seg.End > prev.End {
					prev.End = seg.End
				}
				continue
			}

			// Incremental extension: YouTube progressive cue grows word-by-word on the same line.
			// Example: prev="hello world", cur="hello world this is" -> replace prev text if overlapping closely,
			// or strip the repeated prefix so RawText never stutters.
			if strings.HasPrefix(curNorm, prevNorm) && len(prevNorm) > 0 {
				suffix := trimMatchingPrefix(joined, prev.Text)
				if suffix == "" {
					if seg.End > prev.End {
						prev.End = seg.End
					}
					continue
				}
				if seg.Start-prev.Start <= 1.2 && len(prev.Text) < len(joined) {
					prev.Text = joined
					if seg.End > prev.End {
						prev.End = seg.End
					}
					recentLines = appendRecent(recentLines, dedupCue...)
					continue
				}
				joined = suffix
			}
		}

		if seg.End < seg.Start {
			seg.End = seg.Start
		}
		out = append(out, contracts.Segment{
			Start: seg.Start,
			End:   seg.End,
			Text:  joined,
		})
		recentLines = appendRecent(recentLines, dedupCue...)
	}

	return out
}

// BuildRawText joins segment texts into a clean, readable plain-text transcript.
func BuildRawText(segments []contracts.Segment) string {
	lines := make([]string, 0, len(segments))
	for _, s := range segments {
		t := strings.TrimSpace(s.Text)
		if t != "" {
			lines = append(lines, t)
		}
	}
	return strings.Join(lines, "\n")
}

// ExtractTextFile reads a local .txt, .md, .srt, .vtt, or .json3 file dropped
// directly into MediaBrief and produces a canonical TranscriptBundle.
func ExtractTextFile(path string) (*contracts.TranscriptBundle, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat text file %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory, expected a file", path)
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	base := strings.TrimSuffix(filepath.Base(absPath), filepath.Ext(absPath))

	var (
		segments []contracts.Segment
		rawText  string
		duration float64
	)

	switch ext {
	case ".srt", ".vtt", ".json3":
		segments, err = ParseSubtitleFile(absPath)
		if err != nil {
			return nil, err
		}
		rawText = BuildRawText(segments)
		if len(segments) > 0 {
			duration = segments[len(segments)-1].End
		}
	case ".txt", ".md", ".markdown":
		data, err := os.ReadFile(absPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", absPath, err)
		}
		rawText = strings.TrimSpace(normalizeLineEndings(stripBOM(string(data))))
		for _, para := range strings.Split(rawText, "\n") {
			p := strings.TrimSpace(para)
			if p != "" {
				segments = append(segments, contracts.Segment{Text: p})
			}
		}
	default:
		return nil, fmt.Errorf("unsupported text/subtitle extension %q (supported: .txt, .md, .srt, .vtt, .json3)", ext)
	}

	sum := sha256.Sum256([]byte(absPath))
	id := "local-" + hex.EncodeToString(sum[:6])

	return &contracts.TranscriptBundle{
		Meta: contracts.MediaMeta{
			ID:           id,
			LocalPath:    absPath,
			Platform:     "local",
			Title:        base,
			DurationSec:  duration,
			SourceMethod: "text-file",
			CreatedAt:    time.Now().UTC(),
		},
		RawText:  rawText,
		Segments: segments,
	}, nil
}

func parseCueRange(line string) (float64, float64, bool) {
	idx := strings.Index(line, "-->")
	if idx < 0 {
		return 0, 0, false
	}
	left := strings.TrimSpace(line[:idx])
	rightFields := strings.Fields(strings.TrimSpace(line[idx+3:]))
	if len(rightFields) == 0 {
		return 0, 0, false
	}
	start, ok1 := parseTimestamp(left)
	end, ok2 := parseTimestamp(rightFields[0])
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	return start, end, true
}

func parseTimestamp(raw string) (float64, bool) {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, ",", "."))
	parts := strings.Split(raw, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var hours, mins float64
	var secsStr string
	if len(parts) == 3 {
		h, err := strconv.Atoi(parts[0])
		if err != nil {
			return 0, false
		}
		m, err := strconv.Atoi(parts[1])
		if err != nil {
			return 0, false
		}
		hours = float64(h)
		mins = float64(m)
		secsStr = parts[2]
	} else {
		m, err := strconv.Atoi(parts[0])
		if err != nil {
			return 0, false
		}
		mins = float64(m)
		secsStr = parts[1]
	}
	s, err := strconv.ParseFloat(secsStr, 64)
	if err != nil {
		return 0, false
	}
	return hours*3600 + mins*60 + s, true
}

func cleanCaptionLine(line string) string {
	s := reInlineTag.ReplaceAllString(line, "")
	s = reASSTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = reMultiSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func cleanCaptionBlock(block string) string {
	block = normalizeLineEndings(block)
	var kept []string
	for _, line := range strings.Split(block, "\n") {
		c := cleanCaptionLine(line)
		if c != "" {
			kept = append(kept, c)
		}
	}
	return strings.Join(kept, "\n")
}

func splitCleanLines(text string) []string {
	var lines []string
	for _, l := range strings.Split(normalizeLineEndings(text), "\n") {
		t := strings.TrimSpace(l)
		if t != "" {
			lines = append(lines, t)
		}
	}
	return lines
}

func stripLeadingOverlap(lines []string, recent []string) []string {
	if len(lines) == 0 || len(recent) == 0 {
		return lines
	}
	// Check the largest suffix of recent that matches a prefix of lines.
	maxOverlap := len(lines)
	if len(recent) < maxOverlap {
		maxOverlap = len(recent)
	}
	for k := maxOverlap; k >= 1; k-- {
		match := true
		for j := 0; j < k; j++ {
			if normCompare(recent[len(recent)-k+j]) != normCompare(lines[j]) {
				match = false
				break
			}
		}
		if match {
			return lines[k:]
		}
	}
	// Also strip a single leading line if it matches any of the last 2 committed lines.
	start := len(recent) - 2
	if start < 0 {
		start = 0
	}
	firstNorm := normCompare(lines[0])
	for _, r := range recent[start:] {
		if normCompare(r) == firstNorm {
			return lines[1:]
		}
	}
	return lines
}

func appendRecent(recent []string, added ...string) []string {
	recent = append(recent, added...)
	if len(recent) > 6 {
		recent = recent[len(recent)-6:]
	}
	return recent
}

func normCompare(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = reMultiSpace.ReplaceAllString(s, " ")
	return s
}

func trimMatchingPrefix(full, prefix string) string {
	fRunes := []rune(strings.TrimSpace(full))
	pRunes := []rune(strings.TrimSpace(prefix))
	if len(pRunes) >= len(fRunes) {
		return ""
	}
	if strings.EqualFold(string(fRunes[:len(pRunes)]), string(pRunes)) {
		return strings.TrimSpace(string(fRunes[len(pRunes):]))
	}
	return strings.TrimSpace(full)
}

func stripBOM(s string) string {
	return strings.TrimPrefix(s, "\ufeff")
}

func normalizeLineEndings(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}
