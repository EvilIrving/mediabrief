package media

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseVTT_RollingAutoCaptionsDedup(t *testing.T) {
	vtt := "\ufeffWEBVTT\r\n" +
		"Kind: captions\r\n" +
		"Language: en\r\n\r\n" +
		"NOTE This is a comment block\r\n\r\n" +
		"STYLE\r\n::cue { color: white; }\r\n\r\n" +
		"00:00:00.000 --> 00:00:02.000 align:start position:0%\r\n" +
		"Hello<00:00:00.500><c> world</c> &amp; welcome\r\n\r\n" +
		"00:00:02.000 --> 00:00:02.010 align:start position:0%\r\n" +
		"Hello world &amp; welcome\r\n\r\n" +
		"00:00:02.010 --> 00:00:04.500 align:start position:0%\r\n" +
		"Hello world &amp; welcome\r\n" +
		"This is MediaBrief&#39;s pure Go parser\r\n\r\n" +
		"00:00:04.500 --> 00:00:04.510 align:start position:0%\r\n" +
		"This is MediaBrief&#39;s pure Go parser\r\n\r\n" +
		"00:00:04.510 --> 00:00:07.000 align:start position:0%\r\n" +
		"This is MediaBrief&#39;s pure Go parser\r\n" +
		"Zero Python dependencies required.\r\n"

	segs, err := ParseVTT([]byte(vtt))
	if err != nil {
		t.Fatalf("ParseVTT error: %v", err)
	}
	if len(segs) != 3 {
		t.Fatalf("expected 3 deduplicated segments, got %d: %+v", len(segs), segs)
	}

	wantTexts := []string{
		"Hello world & welcome",
		"This is MediaBrief's pure Go parser",
		"Zero Python dependencies required.",
	}
	for i, want := range wantTexts {
		if segs[i].Text != want {
			t.Errorf("segment[%d].Text = %q, want %q", i, segs[i].Text, want)
		}
	}
	if segs[0].Start != 0 || segs[0].End < 2.0 {
		t.Errorf("unexpected segment[0] timestamps: %+v", segs[0])
	}
	if segs[2].End != 7.0 {
		t.Errorf("segment[2].End = %v, want 7.0", segs[2].End)
	}

	raw := BuildRawText(segs)
	if strings.Count(raw, "Hello world & welcome") != 1 {
		t.Errorf("expected single occurrence of first line in RawText, got:\n%s", raw)
	}
	if strings.Count(raw, "This is MediaBrief's pure Go parser") != 1 {
		t.Errorf("expected single occurrence of second line in RawText, got:\n%s", raw)
	}
}

func TestParseSRT_TagsAndTimestamps(t *testing.T) {
	srt := "\ufeff1\r\n" +
		"00:00:01,250 --> 00:00:03,750\r\n" +
		"{\\an8}<i>第一行字幕</i>\r\n\r\n" +
		"2\r\n" +
		"00:00:04,000 --> 00:00:06,500\r\n" +
		"Second line &quot;quoted&quot;\r\n" +
		"with continuation\r\n"

	segs, err := ParseSRT([]byte(srt))
	if err != nil {
		t.Fatalf("ParseSRT error: %v", err)
	}
	if len(segs) != 2 {
		t.Fatalf("expected 2 segments, got %d: %+v", len(segs), segs)
	}
	if segs[0].Start != 1.25 || segs[0].End != 3.75 || segs[0].Text != "第一行字幕" {
		t.Errorf("unexpected segment[0]: %+v", segs[0])
	}
	if segs[1].Text != `Second line "quoted" with continuation` {
		t.Errorf("unexpected segment[1].Text: %q", segs[1].Text)
	}
}

func TestParseJSON3_YouTubeFormatAndDedup(t *testing.T) {
	json3 := `{
		"events": [
			{"tStartMs": 0, "dDurationMs": 500, "segs": [{"utf8": "\n"}]},
			{"tStartMs": 1000, "dDurationMs": 2000, "segs": [{"utf8": "Welcome "}, {"utf8": "everyone"}]},
			{"tStartMs": 3000, "dDurationMs": 50, "segs": [{"utf8": "Welcome everyone"}]},
			{"tStartMs": 3100, "dDurationMs": 2400, "segs": [{"utf8": "Let's build "}, {"utf8": "MediaBrief"}]}
		]
	}`

	segs, err := ParseJSON3([]byte(json3))
	if err != nil {
		t.Fatalf("ParseJSON3 error: %v", err)
	}
	if len(segs) != 2 {
		t.Fatalf("expected 2 segments, got %d: %+v", len(segs), segs)
	}
	if segs[0].Start != 1.0 || segs[0].End != 3.05 || segs[0].Text != "Welcome everyone" {
		t.Errorf("unexpected segs[0]: %+v", segs[0])
	}
	if segs[1].Start != 3.1 || segs[1].End != 5.5 || segs[1].Text != "Let's build MediaBrief" {
		t.Errorf("unexpected segs[1]: %+v", segs[1])
	}
}

func TestExtractTextFile(t *testing.T) {
	dir := t.TempDir()

	mdPath := filepath.Join(dir, "podcast-notes.md")
	if err := os.WriteFile(mdPath, []byte("# Title\n\nParagraph one.\nParagraph two.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bundle, err := ExtractTextFile(mdPath)
	if err != nil {
		t.Fatalf("ExtractTextFile(.md) error: %v", err)
	}
	if bundle.Meta.Platform != "local" || bundle.Meta.SourceMethod != "text-file" {
		t.Errorf("unexpected meta: %+v", bundle.Meta)
	}
	if bundle.Meta.Title != "podcast-notes" {
		t.Errorf("Title = %q, want podcast-notes", bundle.Meta.Title)
	}
	if len(bundle.Segments) != 3 {
		t.Errorf("expected 3 segments from markdown lines, got %d", len(bundle.Segments))
	}

	vttPath := filepath.Join(dir, "talk.vtt")
	if err := os.WriteFile(vttPath, []byte("WEBVTT\n\n00:00.000 --> 00:05.000\nHello VTT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	vttBundle, err := ExtractTextFile(vttPath)
	if err != nil {
		t.Fatalf("ExtractTextFile(.vtt) error: %v", err)
	}
	if vttBundle.Meta.DurationSec != 5.0 || vttBundle.RawText != "Hello VTT" {
		t.Errorf("unexpected vtt bundle: %+v", vttBundle)
	}

	badPath := filepath.Join(dir, "video.mp4")
	if err := os.WriteFile(badPath, []byte("binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractTextFile(badPath); err == nil {
		t.Errorf("expected error for unsupported extension .mp4")
	}
}
