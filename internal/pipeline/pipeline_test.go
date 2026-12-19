package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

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
		Glossary: []contracts.GlossaryEntry{
			{
				Term:         "恩斯够",
				Canonical:    "NSGo",
				Translation:  "NSGo 原生桌面框架",
				ReferenceURL: "https://nsgo.dev",
			},
		},
		ArtifactDir: artDir,
	}

	summary := &contracts.SummaryResult{
		SessionID:       "sess-ep001",
		ArtifactDir:     artDir,
		OutputLanguage:  "ko",
		Mode:            "standard",
		SummaryMarkdown: "## TL;DR\nAgent-first desktop architecture.\n\n## Key Takeaways\n- [01:15] Brief-compatible artifacts.",
		CleanTranscript: FormatTimestampedTranscript(bundle),
		Model:           "claude:claude-sonnet-4-6",
		GeneratedAt:     now.Add(10 * time.Second),
	}

	if err := WriteArtifacts(artDir, bundle, summary); err != nil {
		t.Fatalf("WriteArtifacts failed: %v", err)
	}

	srcBytes, err := os.ReadFile(filepath.Join(artDir, "source.txt"))
	if err != nil {
		t.Fatalf("read source.txt: %v", err)
	}
	if string(srcBytes) != bundle.RawText {
		t.Fatalf("source.txt mismatch: got %q", string(srcBytes))
	}

	segBytes, err := os.ReadFile(filepath.Join(artDir, "segments.json"))
	if err != nil {
		t.Fatalf("read segments.json: %v", err)
	}
	var segs []contracts.Segment
	if err := json.Unmarshal(segBytes, &segs); err != nil || len(segs) != 2 {
		t.Fatalf("segments.json parse failed: len=%d err=%v", len(segs), err)
	}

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
	if len(meta.Glossary) != 1 || meta.Glossary[0].Canonical != "NSGo" {
		t.Fatalf("expected glossary persisted in meta.json, got %+v", meta.Glossary)
	}

	sumBytes, err := os.ReadFile(filepath.Join(artDir, "summary.md"))
	if err != nil {
		t.Fatalf("read summary.md: %v", err)
	}
	sumStr := string(sumBytes)
	if !strings.HasPrefix(sumStr, "---\n") || !strings.Contains(sumStr, "brief_schema_version: 1") || !strings.Contains(sumStr, "## TL;DR") {
		t.Fatalf("unexpected summary.md: %q", sumStr)
	}

	trBytes, err := os.ReadFile(filepath.Join(artDir, "transcript.md"))
	if err != nil {
		t.Fatalf("read transcript.md: %v", err)
	}
	if !strings.Contains(string(trBytes), "[00:00]") || !strings.Contains(string(trBytes), "[01:15]") {
		t.Fatalf("unexpected transcript.md: %q", string(trBytes))
	}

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
	if FormatTimestamp(0) != "[00:00]" || FormatTimestamp(75) != "[01:15]" || FormatTimestamp(3661) != "[01:01:01]" {
		t.Fatalf("unexpected FormatTimestamp values")
	}
}
