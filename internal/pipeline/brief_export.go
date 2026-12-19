package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"go.yaml.in/yaml/v3"
)

const BriefSchemaVersion = 1

type ArtifactMeta struct {
	BriefSchemaVersion int       `json:"brief_schema_version"`
	ID                 string    `json:"id"`
	URL                string    `json:"url,omitempty"`
	LocalPath          string    `json:"local_path,omitempty"`
	Platform           string    `json:"platform"`
	Title              string    `json:"title"`
	Channel            string    `json:"channel,omitempty"`
	DurationSec        float64   `json:"duration_sec,omitempty"`
	Language           string    `json:"language,omitempty"`
	SourceMethod       string                    `json:"source_method"`
	Glossary           []contracts.GlossaryEntry `json:"glossary,omitempty"`
	OutputLanguage     string                    `json:"output_language,omitempty"`
	SummaryMode        string    `json:"summary_mode,omitempty"`
	Model              string    `json:"model,omitempty"`
	SourceSHA256       string    `json:"source_sha256"`
	SummarySHA256      string    `json:"summary_sha256,omitempty"`
	TranscriptSHA256   string    `json:"transcript_sha256,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
	GeneratedAt        time.Time `json:"generated_at,omitempty"`
}

func WriteArtifacts(artifactDir string, bundle *contracts.TranscriptBundle, summary *contracts.SummaryResult) error {
	if strings.TrimSpace(artifactDir) == "" {
		return fmt.Errorf("artifactDir is required")
	}
	if bundle == nil {
		return fmt.Errorf("transcript bundle is nil")
	}
	if err := os.MkdirAll(artifactDir, 0o755); err != nil {
		return fmt.Errorf("create artifact dir: %w", err)
	}

	rawSource := bundle.RawText
	if strings.TrimSpace(rawSource) == "" && len(bundle.Segments) > 0 {
		parts := make([]string, 0, len(bundle.Segments))
		for _, seg := range bundle.Segments {
			if t := strings.TrimSpace(seg.Text); t != "" {
				parts = append(parts, t)
			}
		}
		rawSource = strings.Join(parts, "\n")
	}
	sourceBytes := []byte(rawSource)
	if err := writeArtifactAtomic(filepath.Join(artifactDir, "source.txt"), sourceBytes); err != nil {
		return fmt.Errorf("write source.txt: %w", err)
	}

	segments := bundle.Segments
	if segments == nil {
		segments = []contracts.Segment{}
	}
	segBytes, err := json.MarshalIndent(segments, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal segments.json: %w", err)
	}
	segBytes = append(segBytes, '\n')
	if err := writeArtifactAtomic(filepath.Join(artifactDir, "segments.json"), segBytes); err != nil {
		return fmt.Errorf("write segments.json: %w", err)
	}

	transcriptBody := ""
	if summary != nil && strings.TrimSpace(summary.CleanTranscript) != "" {
		transcriptBody = strings.TrimSpace(summary.CleanTranscript)
	} else {
		transcriptBody = normalizeMarkdownParagraphs(strings.Join(buildTimestampedInputBlocks(bundle), "\n\n"))
	}
	if transcriptBody != "" {
		transcriptBody += "\n"
	}
	transcriptBytes := []byte(transcriptBody)
	if err := writeArtifactAtomic(filepath.Join(artifactDir, "transcript.md"), transcriptBytes); err != nil {
		return fmt.Errorf("write transcript.md: %w", err)
	}

	summaryMD := buildSummaryMarkdownFile(bundle, summary)
	summaryBytes := []byte(summaryMD)
	if err := writeArtifactAtomic(filepath.Join(artifactDir, "summary.md"), summaryBytes); err != nil {
		return fmt.Errorf("write summary.md: %w", err)
	}

	meta := ArtifactMeta{
		BriefSchemaVersion: BriefSchemaVersion,
		ID:                 bundle.Meta.ID,
		URL:                bundle.Meta.URL,
		LocalPath:          bundle.Meta.LocalPath,
		Platform:           bundle.Meta.Platform,
		Title:              bundle.Meta.Title,
		Channel:            bundle.Meta.Channel,
		DurationSec:        bundle.Meta.DurationSec,
		Language:           bundle.Meta.Language,
		SourceMethod:       bundle.Meta.SourceMethod,
		Glossary:           bundle.Glossary,
		SourceSHA256:       sha256Hex(sourceBytes),
		TranscriptSHA256:   sha256Hex(transcriptBytes),
		SummarySHA256:      sha256Hex(summaryBytes),
		CreatedAt:          bundle.Meta.CreatedAt,
	}
	if summary != nil {
		meta.OutputLanguage = summary.OutputLanguage
		meta.SummaryMode = summary.Mode
		meta.Model = summary.Model
		meta.GeneratedAt = summary.GeneratedAt
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal meta.json: %w", err)
	}
	metaBytes = append(metaBytes, '\n')
	if err := writeArtifactAtomic(filepath.Join(artifactDir, "meta.json"), metaBytes); err != nil {
		return fmt.Errorf("write meta.json: %w", err)
	}

	return nil
}

type summaryFrontmatter struct {
	BriefSchemaVersion int       `yaml:"brief_schema_version"`
	ID                 string    `yaml:"id,omitempty"`
	Title              string    `yaml:"title,omitempty"`
	URL                string    `yaml:"url,omitempty"`
	Platform           string    `yaml:"platform,omitempty"`
	Channel            string    `yaml:"channel,omitempty"`
	DurationSec        float64   `yaml:"duration_sec,omitempty"`
	SourceMethod       string    `yaml:"source_method,omitempty"`
	OutputLanguage     string    `yaml:"output_language,omitempty"`
	Mode               string    `yaml:"mode,omitempty"`
	Model              string    `yaml:"model,omitempty"`
	GeneratedAt        time.Time `yaml:"generated_at,omitempty"`
}

func buildSummaryMarkdownFile(bundle *contracts.TranscriptBundle, summary *contracts.SummaryResult) string {
	fm := summaryFrontmatter{
		BriefSchemaVersion: BriefSchemaVersion,
		ID:                 bundle.Meta.ID,
		Title:              bundle.Meta.Title,
		URL:                bundle.Meta.URL,
		Platform:           bundle.Meta.Platform,
		Channel:            bundle.Meta.Channel,
		DurationSec:        bundle.Meta.DurationSec,
		SourceMethod:       bundle.Meta.SourceMethod,
	}
	body := ""
	if summary != nil {
		fm.OutputLanguage = summary.OutputLanguage
		fm.Mode = summary.Mode
		fm.Model = summary.Model
		fm.GeneratedAt = summary.GeneratedAt
		body = strings.TrimSpace(summary.SummaryMarkdown)
	}
	fmBytes, _ := yaml.Marshal(&fm)

	var sb strings.Builder
	sb.WriteString("---\n")
	sb.Write(fmBytes)
	sb.WriteString("---\n\n")
	if body != "" {
		sb.WriteString(body)
		sb.WriteString("\n")
	}
	return sb.String()
}

func ExportMarkdown(sess *contracts.Session) string {
	if sess == nil {
		return ""
	}
	title := strings.TrimSpace(sess.Title)
	if title == "" && sess.Bundle != nil {
		title = strings.TrimSpace(sess.Bundle.Meta.Title)
	}
	if title == "" {
		title = "MediaBrief Session"
	}

	var sb strings.Builder
	sb.WriteString("# ")
	sb.WriteString(title)
	sb.WriteString("\n\n")

	if sess.SourceURL != "" {
		sb.WriteString("- Source: ")
		sb.WriteString(sess.SourceURL)
		sb.WriteString("\n")
	} else if sess.LocalFile != "" {
		sb.WriteString("- File: ")
		sb.WriteString(sess.LocalFile)
		sb.WriteString("\n")
	}
	if sess.Platform != "" {
		sb.WriteString("- Platform: ")
		sb.WriteString(sess.Platform)
		sb.WriteString("\n")
	}
	if sess.Summary != nil && sess.Summary.OutputLanguage != "" {
		sb.WriteString("- Language: ")
		sb.WriteString(sess.Summary.OutputLanguage)
		sb.WriteString("\n")
	}
	sb.WriteString("\n")

	if sess.Summary != nil && strings.TrimSpace(sess.Summary.SummaryMarkdown) != "" {
		sb.WriteString("## Summary\n\n")
		sb.WriteString(strings.TrimSpace(sess.Summary.SummaryMarkdown))
		sb.WriteString("\n\n")
	}

	transcript := ""
	if sess.Summary != nil && strings.TrimSpace(sess.Summary.CleanTranscript) != "" {
		transcript = strings.TrimSpace(sess.Summary.CleanTranscript)
	} else if sess.Bundle != nil {
		transcript = normalizeMarkdownParagraphs(strings.Join(buildTimestampedInputBlocks(sess.Bundle), "\n\n"))
	}
	if transcript != "" {
		sb.WriteString("## Transcript\n\n")
		sb.WriteString(transcript)
		sb.WriteString("\n")
	}

	return strings.TrimSpace(sb.String()) + "\n"
}

var (
	mdHeadingPrefixRe = regexp.MustCompile(`(?m)^#{1,6}\s+`)
	mdBoldItalicRe    = regexp.MustCompile(`(\*\*|__|\*|_)`)
	mdCodeTickRe      = regexp.MustCompile("`+")
	multiNewlineRe    = regexp.MustCompile(`\n{3,}`)
)

func ExportPlainText(sess *contracts.Session) string {
	if sess == nil {
		return ""
	}
	title := strings.TrimSpace(sess.Title)
	if title == "" && sess.Bundle != nil {
		title = strings.TrimSpace(sess.Bundle.Meta.Title)
	}
	if title == "" {
		title = "MediaBrief Session"
	}

	var sb strings.Builder
	sb.WriteString(title)
	sb.WriteString("\n")
	if sess.SourceURL != "" {
		sb.WriteString("Source: ")
		sb.WriteString(sess.SourceURL)
		sb.WriteString("\n")
	} else if sess.LocalFile != "" {
		sb.WriteString("File: ")
		sb.WriteString(sess.LocalFile)
		sb.WriteString("\n")
	}

	if sess.Summary != nil && strings.TrimSpace(sess.Summary.SummaryMarkdown) != "" {
		sb.WriteString("\nSUMMARY\n\n")
		sb.WriteString(stripBasicMarkdown(sess.Summary.SummaryMarkdown))
		sb.WriteString("\n")
	}

	transcript := ""
	if sess.Summary != nil && strings.TrimSpace(sess.Summary.CleanTranscript) != "" {
		transcript = strings.TrimSpace(sess.Summary.CleanTranscript)
	} else if sess.Bundle != nil {
		transcript = normalizeMarkdownParagraphs(strings.Join(buildTimestampedInputBlocks(sess.Bundle), "\n\n"))
	}
	if transcript != "" {
		sb.WriteString("\nTRANSCRIPT\n\n")
		sb.WriteString(stripBasicMarkdown(transcript))
		sb.WriteString("\n")
	}

	return strings.TrimSpace(sb.String()) + "\n"
}

func stripBasicMarkdown(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\r\n", "\n")
	s = mdHeadingPrefixRe.ReplaceAllString(s, "")
	s = mdBoldItalicRe.ReplaceAllString(s, "")
	s = mdCodeTickRe.ReplaceAllString(s, "")
	s = multiNewlineRe.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

func FormatTimestampedTranscript(bundle *contracts.TranscriptBundle) string {
	if bundle == nil {
		return ""
	}
	return normalizeMarkdownParagraphs(strings.Join(buildTimestampedInputBlocks(bundle), "\n\n"))
}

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

func FormatTimestamp(sec float64) string {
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

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeArtifactAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if runtime.GOOS != "windows" {
		_ = tmp.Chmod(0o644)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
