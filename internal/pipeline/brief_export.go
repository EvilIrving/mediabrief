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

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"go.yaml.in/yaml/v3"
)

// BriefSchemaVersion identifies the Phase-2 Brief-compatible artifact directory schema.
const BriefSchemaVersion = 1

// ArtifactMeta is written to meta.json inside ~/.mediabrief/artifacts/<id>/.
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

// WriteArtifacts atomically writes the canonical Brief-compatible artifact set
// into artifactDir:
//   - source.txt     (exact raw transcript — matches python-brief curated/<id>.source.txt)
//   - segments.json  (timestamped segments array)
//   - meta.json      (source metadata + brief_schema_version: 1 + SHA-256 hashes)
//   - summary.md     (final AI summary with YAML frontmatter)
//   - transcript.md  (cleaned readable transcript with [MM:SS] timestamps)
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

	// 1. source.txt — exact raw transcript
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

	// 2. segments.json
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

	// 3. transcript.md (cleaned readable transcript with [MM:SS] timestamps)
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

	// 4. summary.md (YAML frontmatter + SummaryMarkdown)
	summaryMD := buildSummaryMarkdownFile(bundle, summary)
	summaryBytes := []byte(summaryMD)
	if err := writeArtifactAtomic(filepath.Join(artifactDir, "summary.md"), summaryBytes); err != nil {
		return fmt.Errorf("write summary.md: %w", err)
	}

	// 5. meta.json (with brief_schema_version: 1 and integrity SHA-256 hashes)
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

// ExportMarkdown renders a complete standalone Markdown export for a session
// containing metadata header, summary, and cleaned timestamped transcript.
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
)

// ExportPlainText renders a clean plain-text export of a session with Markdown
// formatting markers stripped.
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

// FormatTimestamp formats seconds into [MM:SS] or [HH:MM:SS] for >= 1 hour.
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
