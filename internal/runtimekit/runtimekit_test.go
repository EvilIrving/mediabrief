package runtimekit

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

func TestResolveDirsForOS_Darwin(t *testing.T) {
	dirs, err := ResolveDirsForOS(
		"darwin",
		"/Users/alice",
		"",
		"",
		"/Applications/MediaBrief.app/Contents/MacOS",
		"MediaBrief",
	)
	if err != nil {
		t.Fatalf("ResolveDirsForOS(darwin) error: %v", err)
	}

	wantBase := "/Users/alice/Library/Application Support/MediaBrief"
	if dirs.ConfigDir != wantBase {
		t.Errorf("ConfigDir = %q, want %q", dirs.ConfigDir, wantBase)
	}
	if dirs.DataDir != wantBase {
		t.Errorf("DataDir = %q, want %q", dirs.DataDir, wantBase)
	}
	checks := map[string]string{
		"SessionsDir":    dirs.SessionsDir,
		"ArtifactsDir":   dirs.ArtifactsDir,
		"ToolsDir":       dirs.ToolsDir,
		"ModelsDir":      dirs.ModelsDir,
		"LogsDir":        dirs.LogsDir,
		"TracesDir":      dirs.TracesDir,
		"CheckpointsDir": dirs.CheckpointsDir,
	}
	expectedSuffix := map[string]string{
		"SessionsDir":    wantBase + "/sessions",
		"ArtifactsDir":   wantBase + "/artifacts",
		"ToolsDir":       wantBase + "/tools",
		"ModelsDir":      wantBase + "/models",
		"LogsDir":        wantBase + "/logs",
		"TracesDir":      wantBase + "/traces",
		"CheckpointsDir": wantBase + "/checkpoints",
	}
	for name, got := range checks {
		if got != expectedSuffix[name] {
			t.Errorf("%s = %q, want %q", name, got, expectedSuffix[name])
		}
	}
}

func TestResolveDirsForOS_Windows(t *testing.T) {
	dirs, err := ResolveDirsForOS(
		"windows",
		`C:\Users\Alice`,
		`C:\Users\Alice\AppData\Roaming`,
		`C:\Users\Alice\AppData\Local`,
		`C:\Program Files\MediaBrief`,
		"MediaBrief",
	)
	if err != nil {
		t.Fatalf("ResolveDirsForOS(windows) error: %v", err)
	}

	wantCfg := `C:\Users\Alice\AppData\Roaming\MediaBrief`
	wantData := `C:\Users\Alice\AppData\Local\MediaBrief`
	if dirs.ConfigDir != wantCfg {
		t.Errorf("ConfigDir = %q, want %q", dirs.ConfigDir, wantCfg)
	}
	if dirs.DataDir != wantData {
		t.Errorf("DataDir = %q, want %q", dirs.DataDir, wantData)
	}
	if dirs.SessionsDir != wantData+`\sessions` {
		t.Errorf("SessionsDir = %q, want %q", dirs.SessionsDir, wantData+`\sessions`)
	}
	if dirs.LogsDir != wantData+`\logs` {
		t.Errorf("LogsDir = %q, want %q", dirs.LogsDir, wantData+`\logs`)
	}
	if dirs.TracesDir != wantData+`\traces` {
		t.Errorf("TracesDir = %q, want %q", dirs.TracesDir, wantData+`\traces`)
	}
	if dirs.CheckpointsDir != wantData+`\checkpoints` {
		t.Errorf("CheckpointsDir = %q, want %q", dirs.CheckpointsDir, wantData+`\checkpoints`)
	}

	// Fallback to home when APPDATA/LOCALAPPDATA env vars are omitted.
	fallback, err := ResolveDirsForOS("windows", `C:\Users\Bob`, "", "", `C:\Program Files\MediaBrief`, "")
	if err != nil {
		t.Fatalf("ResolveDirsForOS(windows fallback) error: %v", err)
	}
	if fallback.ConfigDir != `C:\Users\Bob\AppData\Roaming\MediaBrief` {
		t.Errorf("fallback ConfigDir = %q", fallback.ConfigDir)
	}
	if fallback.DataDir != `C:\Users\Bob\AppData\Local\MediaBrief` {
		t.Errorf("fallback DataDir = %q", fallback.DataDir)
	}

	// Missing all base directories must fail.
	if _, err := ResolveDirsForOS("windows", "", "", "", "", "MediaBrief"); !errors.Is(err, ErrMissingBaseDir) {
		t.Errorf("expected ErrMissingBaseDir, got %v", err)
	}
}

func TestResolveDirsForOS_Linux(t *testing.T) {
	dirs, err := ResolveDirsForOS("linux", "/home/alice", "", "", "/usr/local/bin", "MediaBrief")
	if err != nil {
		t.Fatalf("ResolveDirsForOS(linux default) error: %v", err)
	}
	if dirs.ConfigDir != "/home/alice/.config/mediabrief" {
		t.Errorf("ConfigDir = %q", dirs.ConfigDir)
	}
	if dirs.DataDir != "/home/alice/.local/share/mediabrief" {
		t.Errorf("DataDir = %q", dirs.DataDir)
	}
	if dirs.CheckpointsDir != "/home/alice/.local/share/mediabrief/checkpoints" {
		t.Errorf("CheckpointsDir = %q", dirs.CheckpointsDir)
	}

	custom, err := ResolveDirsForOS("linux", "/home/alice", "/srv/xdg/cfg", "/srv/xdg/data", "/usr/bin", "MediaBrief")
	if err != nil {
		t.Fatalf("ResolveDirsForOS(linux custom XDG) error: %v", err)
	}
	if custom.ConfigDir != "/srv/xdg/cfg/mediabrief" {
		t.Errorf("custom ConfigDir = %q", custom.ConfigDir)
	}
	if custom.DataDir != "/srv/xdg/data/mediabrief" {
		t.Errorf("custom DataDir = %q", custom.DataDir)
	}
}

func TestValidateNotInExecDir(t *testing.T) {
	blocked := []struct {
		name   string
		target string
		exec   string
	}{
		{"windows exact", `C:\Program Files\MediaBrief`, `C:\Program Files\MediaBrief`},
		{"windows subdir case-insensitive", `c:\program files\mediabrief\logs`, `C:\Program Files\MediaBrief`},
		{"windows traversal back inside", `C:\Program Files\MediaBrief\..\MediaBrief\data`, `C:\Program Files\MediaBrief`},
		{"macos exact MacOS dir", "/Applications/MediaBrief.app/Contents/MacOS", "/Applications/MediaBrief.app/Contents/MacOS"},
		{"macos inside MacOS dir", "/Applications/MediaBrief.app/Contents/MacOS/sessions", "/Applications/MediaBrief.app/Contents/MacOS"},
		{"macos inside .app bundle", "/Applications/MediaBrief.app/Contents/Resources/data", "/Applications/MediaBrief.app/Contents/MacOS"},
		{"linux traversal", "/opt/mediabrief/../mediabrief/data", "/opt/mediabrief"},
		{"empty target", "", "/opt/mediabrief"},
	}
	for _, tc := range blocked {
		t.Run("block/"+tc.name, func(t *testing.T) {
			err := ValidateNotInExecDir(tc.target, tc.exec)
			if !errors.Is(err, ErrExecDirWriteBlocked) {
				t.Errorf("ValidateNotInExecDir(%q, %q) = %v, want ErrExecDirWriteBlocked", tc.target, tc.exec, err)
			}
		})
	}

	allowed := []struct {
		name   string
		target string
		exec   string
	}{
		{"windows localappdata", `C:\Users\Alice\AppData\Local\MediaBrief`, `C:\Program Files\MediaBrief`},
		{"windows sibling prefix", `C:\Program Files\MediaBriefData`, `C:\Program Files\MediaBrief`},
		{"macos app support", "/Users/alice/Library/Application Support/MediaBrief", "/Applications/MediaBrief.app/Contents/MacOS"},
		{"unix sibling prefix", "/opt/mediabrief-data", "/opt/mediabrief"},
		{"empty execDir", "/tmp/data", ""},
	}
	for _, tc := range allowed {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if err := ValidateNotInExecDir(tc.target, tc.exec); err != nil {
				t.Errorf("ValidateNotInExecDir(%q, %q) unexpected error: %v", tc.target, tc.exec, err)
			}
		})
	}

	// ResolveDirsForOS must reject when resolved paths fall inside execDir.
	_, err := ResolveDirsForOS(
		"windows",
		`C:\Program Files\MediaBrief`,
		`C:\Program Files\MediaBrief`,
		`C:\Users\Alice\AppData\Local`,
		`C:\Program Files\MediaBrief`,
		"MediaBrief",
	)
	if !errors.Is(err, ErrExecDirWriteBlocked) {
		t.Errorf("ResolveDirsForOS inside execDir = %v, want ErrExecDirWriteBlocked", err)
	}

	// Invalid appName traversal must be rejected.
	if _, err := ResolveDirsForOS("darwin", "/Users/alice", "", "", "", "../evil"); !errors.Is(err, ErrInvalidAppName) {
		t.Errorf("invalid appName error = %v, want ErrInvalidAppName", err)
	}
}

func TestAppDirsEnsureAll(t *testing.T) {
	root := t.TempDir()
	dirs, err := ResolveDirsForOS("linux", root, filepath.Join(root, "cfg"), filepath.Join(root, "data"), "", "MediaBrief")
	if err != nil {
		t.Fatalf("ResolveDirsForOS error: %v", err)
	}
	if err := dirs.EnsureAll(); err != nil {
		t.Fatalf("EnsureAll error: %v", err)
	}
	for _, p := range []string{
		dirs.ConfigDir, dirs.DataDir, dirs.SessionsDir, dirs.ArtifactsDir,
		dirs.ToolsDir, dirs.ModelsDir, dirs.LogsDir, dirs.TracesDir, dirs.CheckpointsDir,
	} {
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() {
			t.Errorf("expected dir %q to exist, err=%v", p, err)
		}
	}
}

func TestRedactString(t *testing.T) {
	home, _ := os.UserHomeDir()
	cases := []struct {
		name        string
		in          string
		mustContain []string
		mustNotHave []string
	}{
		{
			name:        "openai and anthropic sk keys",
			in:          "using sk-proj-abc1234567890 and sk-ant-api03-XYZ987654321",
			mustContain: []string{"[REDACTED_KEY]"},
			mustNotHave: []string{"abc1234567890", "XYZ987654321"},
		},
		{
			name:        "tavily and brave search keys",
			in:          "tavily=tvly-dev-AbCdEf123456 brave=bsa_ZyXwVu987654321 search_api_key=customSearchSecret77",
			mustContain: []string{"[REDACTED_KEY]", "search_api_key=[REDACTED]"},
			mustNotHave: []string{"AbCdEf123456", "ZyXwVu987654321", "customSearchSecret77"},
		},
		{
			name:        "bearer token",
			in:          "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.secretpayload.sig123",
			mustContain: []string{"Bearer [REDACTED]"},
			mustNotHave: []string{"eyJhbGciOiJIUzI1NiJ9", "secretpayload"},
		},
		{
			name:        "api_key query and json",
			in:          `url=https://api.example.com?api_key=myTopSecret99&ok=1 body={"api_key":"otherSecret88"}`,
			mustContain: []string{"api_key=[REDACTED]", `"api_key":"[REDACTED]"`, "ok=1"},
			mustNotHave: []string{"myTopSecret99", "otherSecret88"},
		},
		{
			name:        "cookie and SESSDATA",
			in:          "cookie=rawcookieval; SESSDATA=biliSecretToken999; bili_jct=csrfSecret77",
			mustContain: []string{"cookie=[REDACTED]", "SESSDATA=[REDACTED]", "bili_jct=[REDACTED]"},
			mustNotHave: []string{"rawcookieval", "biliSecretToken999", "csrfSecret77"},
		},
		{
			name:        "cookie header",
			in:          "Cookie: SESSDATA=abc12345; sid=xyz987",
			mustContain: []string{"Cookie: [REDACTED]"},
			mustNotHave: []string{"abc12345", "xyz987"},
		},
		{
			name:        "cross-platform home paths",
			in:          `mac=/Users/alice/Movies/clip.mp4 linux=/home/bob/audio.wav win=C:\Users\Charlie\AppData\Local\MediaBrief`,
			mustContain: []string{"~/Movies/clip.mp4", "~/audio.wav", `~\AppData\Local\MediaBrief`},
			mustNotHave: []string{"/Users/alice", "/home/bob", `C:\Users\Charlie`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactString(tc.in)
			for _, want := range tc.mustContain {
				if !strings.Contains(got, want) {
					t.Errorf("RedactString(%q) = %q, missing %q", tc.in, got, want)
				}
			}
			for _, forbid := range tc.mustNotHave {
				if strings.Contains(got, forbid) {
					t.Errorf("RedactString(%q) = %q, leaked %q", tc.in, got, forbid)
				}
			}
		})
	}

	if home != "" && home != "/" {
		sample := filepath.Join(home, "secret-dir", "file.txt")
		redacted := RedactString(sample)
		if strings.Contains(redacted, home) || !strings.HasPrefix(redacted, "~") {
			t.Errorf("current home path not redacted: in=%q out=%q", sample, redacted)
		}
	}
}

func TestDiagJournal_RedactionRotationAndSupportBundle(t *testing.T) {
	root := t.TempDir()
	logsDir := filepath.Join(root, "logs")
	tracesDir := filepath.Join(root, "traces")

	// Small maxBytes to force > 5 rotations deterministically.
	j, err := NewDiagJournal(logsDir, 300)
	if err != nil {
		t.Fatalf("NewDiagJournal error: %v", err)
	}
	j.SetTracesDir(tracesDir)

	// Log an entry containing secrets in both event and fields.
	err = j.Error("llm", "request failed with Bearer superSecretBearer123", "sess-1", map[string]any{
		"detail":         "key=sk-test-secret999999 cookie=myCookieVal SESSDATA=biliSecret42 path=/Users/alice/video.mp4",
		"api_key":        "should-be-masked-by-key-name",
		"search_api_key": "search-key-masked-by-name",
		"status":         429,
		"retryable":      true,
	})
	if err != nil {
		t.Fatalf("j.Error failed: %v", err)
	}

	// Verify the active diag.jsonl contains valid JSONL with zero leaked secrets.
	rawActive, err := os.ReadFile(j.LogPath())
	if err != nil {
		t.Fatalf("read diag.jsonl: %v", err)
	}
	text := string(rawActive)
	for _, secret := range []string{"superSecretBearer123", "secret999999", "myCookieVal", "biliSecret42", "should-be-masked-by-key-name", "search-key-masked-by-name", "/Users/alice"} {
		if strings.Contains(text, secret) {
			t.Fatalf("diag.jsonl leaked secret %q: %s", secret, text)
		}
	}
	var parsed DiagEntry
	if err := json.Unmarshal(bytes.TrimSpace(rawActive), &parsed); err != nil {
		t.Fatalf("unmarshal DiagEntry: %v", err)
	}
	if parsed.Level != LevelError || parsed.Subsystem != "llm" || parsed.SessionID != "sess-1" {
		t.Errorf("unexpected parsed entry: %+v", parsed)
	}
	if parsed.Fields["api_key"] != "[REDACTED]" {
		t.Errorf("api_key field = %v, want [REDACTED]", parsed.Fields["api_key"])
	}
	if parsed.Fields["search_api_key"] != "[REDACTED]" {
		t.Errorf("search_api_key field = %v, want [REDACTED]", parsed.Fields["search_api_key"])
	}

	// Write enough entries concurrently to trigger more than 5 rotations and verify race safety.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 12; i++ {
				_ = j.Info("agent", fmt.Sprintf("step-%d-%d payload=%s", worker, i, strings.Repeat("x", 80)), "sess-rot", map[string]any{
					"worker": worker,
					"iter":   i,
				})
			}
		}(g)
	}
	wg.Wait()

	// Verify rotated files are capped at MaxDiagRotatedFiles (5): diag.5.jsonl exists, diag.6.jsonl does NOT.
	if _, err := os.Stat(filepath.Join(logsDir, "diag.1.jsonl")); err != nil {
		t.Errorf("expected diag.1.jsonl to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(logsDir, "diag.5.jsonl")); err != nil {
		t.Errorf("expected diag.5.jsonl to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(logsDir, "diag.6.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected diag.6.jsonl NOT to exist, got err=%v", err)
	}

	// Save a RunTrace with secrets in ledger to test support bundle trace summaries + redaction.
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	ended := now.Add(3 * time.Second)
	_, err = SaveTrace(tracesDir, RunTrace{
		RunID:            "run-bundle-1",
		SessionID:        "sess-1",
		Backend:          "builtin",
		Model:            "gpt-6.1-sol",
		StartedAt:        now,
		EndedAt:          &ended,
		SystemPrefixHash: ComputeSystemPrefixHash("sys prompt", `{"tool":"probe"}`),
		Status:           "completed",
		Ledger: []LedgerEntry{
			{
				ID:            "call-1",
				Tool:          "probe_url",
				Access:        ToolAccessRead,
				State:         LedgerDone,
				TaintedInput:  true,
				ArgsSummary:   "url=https://bilibili.com/video/BV1xx SESSDATA=traceSecret88",
				ResultSummary: "saved to /Users/alice/file.txt",
				StartedAt:     now,
				EndedAt:       &ended,
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveTrace failed: %v", err)
	}

	zipPath := filepath.Join(root, "out", "support.zip")
	if err := j.ExportSupportBundle(zipPath); err != nil {
		t.Fatalf("ExportSupportBundle failed: %v", err)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open support zip: %v", err)
	}
	defer zr.Close()

	filesInZip := make(map[string]string)
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open zip entry %q: %v", f.Name, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read zip entry %q: %v", f.Name, err)
		}
		filesInZip[f.Name] = string(data)
	}

	for _, required := range []string{"bundle_meta.json", "logs/diag.jsonl", "logs/diag.1.jsonl", "traces/summary.json", "traces/run-bundle-1.json"} {
		if _, ok := filesInZip[required]; !ok {
			t.Errorf("support bundle missing %q; present keys: %v", required, mapKeys(filesInZip))
		}
	}

	// Every file in ZIP must be free of leaked secrets.
	for name, content := range filesInZip {
		for _, secret := range []string{"superSecretBearer123", "secret999999", "traceSecret88", "/Users/alice"} {
			if strings.Contains(content, secret) {
				t.Errorf("zip entry %q leaked secret %q", name, secret)
			}
		}
	}

	// Verify traces/summary.json decodes cleanly.
	var summaries []TraceSummary
	if err := json.Unmarshal([]byte(filesInZip["traces/summary.json"]), &summaries); err != nil {
		t.Fatalf("unmarshal traces/summary.json: %v", err)
	}
	if len(summaries) != 1 || summaries[0].RunID != "run-bundle-1" || summaries[0].LedgerCount != 1 {
		t.Errorf("unexpected trace summaries: %+v", summaries)
	}

	// Verify logs/diag.jsonl lines are valid JSON.
	scanner := bufio.NewScanner(strings.NewReader(filesInZip["logs/diag.jsonl"]))
	lineCount := 0
	for scanner.Scan() {
		var e DiagEntry
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil {
			t.Fatalf("invalid JSONL in zipped diag.jsonl: %v", err)
		}
		lineCount++
	}
	if lineCount == 0 {
		t.Errorf("expected non-empty logs/diag.jsonl in bundle")
	}
}

func TestToolLedger_FiveStateTransitions(t *testing.T) {
	ledger := NewToolLedger()

	if got := ClassifyToolAccess("update_ytdlp"); got != ToolAccessWrite {
		t.Errorf("ClassifyToolAccess(update_ytdlp) = %q, want write", got)
	}
	if got := ClassifyToolAccess("run_ytdlp_custom"); got != ToolAccessWrite {
		t.Errorf("ClassifyToolAccess(run_ytdlp_custom) = %q, want write", got)
	}
	if got := ClassifyToolAccess("probe_url"); got != ToolAccessRead {
		t.Errorf("ClassifyToolAccess(probe_url) = %q, want read", got)
	}
	if got := ClassifyToolAccess("apply_transcript_edits"); got != ToolAccessWrite {
		t.Errorf("ClassifyToolAccess(apply_transcript_edits) = %q, want write", got)
	}
	for _, readTool := range []string{"web_search", "web_batch_search", "web_extract", "search_sub_domains", "read_transcript"} {
		if got := ClassifyToolAccess(readTool); got != ToolAccessRead {
			t.Errorf("ClassifyToolAccess(%q) = %q, want read", readTool, got)
		}
	}

	// 1. pending -> running -> done (read tool with tainted input from external webpage)
	if err := ledger.RecordPending("c1", "probe_url", ToolAccessRead, true, "url=https://example.com SESSDATA=abc123"); err != nil {
		t.Fatalf("RecordPending(c1): %v", err)
	}
	if ledger.IsSettled("c1") {
		t.Fatal("c1 should not be settled while pending")
	}
	if err := ledger.MarkRunning("c1"); err != nil {
		t.Fatalf("MarkRunning(c1): %v", err)
	}
	if err := ledger.MarkDone("c1", "fetched metadata from /Users/alice/cache"); err != nil {
		t.Fatalf("MarkDone(c1): %v", err)
	}
	if !ledger.IsSettled("c1") {
		t.Fatal("c1 should be settled after done")
	}
	if !ledger.HasTaint() {
		t.Fatal("ledger should report HasTaint() == true")
	}
	c1, ok := ledger.Get("c1")
	if !ok || c1.State != LedgerDone || c1.EndedAt == nil {
		t.Fatalf("unexpected c1 entry: %+v", c1)
	}
	if strings.Contains(c1.ArgsSummary, "abc123") || strings.Contains(c1.ResultSummary, "/Users/alice") {
		t.Errorf("ledger did not redact c1 summaries: args=%q res=%q", c1.ArgsSummary, c1.ResultSummary)
	}

	// 2. pending -> waiting_hitl -> running -> done (write tool gated by HITL)
	if err := ledger.RecordPending("c2", "run_ytdlp_custom", ToolAccessWrite, false, "flags=--cookies-from-browser chrome"); err != nil {
		t.Fatalf("RecordPending(c2): %v", err)
	}
	if err := ledger.MarkWaitingHITL("c2"); err != nil {
		t.Fatalf("MarkWaitingHITL(c2): %v", err)
	}
	if err := ledger.MarkDone("c2", "should fail"); !errors.Is(err, ErrInvalidLedgerTransition) {
		t.Fatalf("waiting_hitl -> done must fail with ErrInvalidLedgerTransition, got %v", err)
	}
	if err := ledger.MarkRunning("c2"); err != nil {
		t.Fatalf("MarkRunning(c2) after HITL approve: %v", err)
	}
	if err := ledger.MarkDone("c2", "downloaded audio"); err != nil {
		t.Fatalf("MarkDone(c2): %v", err)
	}

	// 3. pending -> waiting_hitl -> failed (HITL rejected)
	if err := ledger.RecordPending("c3", "update_ytdlp", "", false, ""); err != nil {
		t.Fatalf("RecordPending(c3): %v", err)
	}
	if err := ledger.MarkWaitingHITL("c3"); err != nil {
		t.Fatalf("MarkWaitingHITL(c3): %v", err)
	}
	if err := ledger.MarkFailed("c3", "user rejected with Bearer secretTok123"); err != nil {
		t.Fatalf("MarkFailed(c3): %v", err)
	}
	if !ledger.IsSettled("c3") {
		t.Fatal("c3 should be settled after failed")
	}
	c3, _ := ledger.Get("c3")
	if c3.Access != ToolAccessWrite || c3.State != LedgerFailed || strings.Contains(c3.Error, "secretTok123") {
		t.Errorf("unexpected c3 entry: %+v", c3)
	}

	// 4. pending -> failed (policy denied)
	if err := ledger.RecordPending("c4", "write_file", ToolAccessWrite, false, ""); err != nil {
		t.Fatalf("RecordPending(c4): %v", err)
	}
	if err := ledger.MarkFailed("c4", "policy_denied"); err != nil {
		t.Fatalf("MarkFailed(c4): %v", err)
	}

	// Terminal state immutability + error cases
	if err := ledger.MarkRunning("c1"); !errors.Is(err, ErrInvalidLedgerTransition) {
		t.Errorf("done -> running got %v, want ErrInvalidLedgerTransition", err)
	}
	if err := ledger.MarkFailed("c1", "late"); !errors.Is(err, ErrInvalidLedgerTransition) {
		t.Errorf("done -> failed got %v, want ErrInvalidLedgerTransition", err)
	}
	if err := ledger.RecordPending("c1", "probe_url", ToolAccessRead, false, ""); !errors.Is(err, ErrDuplicateLedgerEntry) {
		t.Errorf("duplicate id got %v, want ErrDuplicateLedgerEntry", err)
	}
	if err := ledger.MarkRunning("nonexistent"); !errors.Is(err, ErrLedgerEntryNotFound) {
		t.Errorf("unknown id got %v, want ErrLedgerEntryNotFound", err)
	}

	entries := ledger.Entries()
	if len(entries) != 4 || entries[0].ID != "c1" || entries[1].ID != "c2" || entries[2].ID != "c3" || entries[3].ID != "c4" {
		t.Errorf("unexpected ledger ordering: %+v", entries)
	}
}

func TestCheckpointRoundTripAndClear(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "checkpoints")
	prefixHash := ComputeSystemPrefixHash("You are MediaBrief.", `{"name":"probe_url"}`, `{"name":"run_ytdlp_custom"}`)
	if len(prefixHash) != 64 {
		t.Fatalf("expected 64-char sha256 hex, got %q", prefixHash)
	}
	// Collision resistance across boundary splits.
	if ComputeSystemPrefixHash("ab", "c") == ComputeSystemPrefixHash("a", "bc") {
		t.Fatal("ComputeSystemPrefixHash collided across frame boundary")
	}

	savedAt := time.Date(2026, 12, 18, 19, 0, 0, 0, time.UTC)
	cp := Checkpoint{
		SchemaVersion:    CheckpointSchemaVersion,
		SessionID:        "sess-bili-42",
		RunID:            "run-001",
		LeaseID:          "lease-abc",
		SystemPrefixHash: prefixHash,
		Tainted:          true,
		PendingAction: &contracts.ActionRequest{
			ID:       "act-cookie-1",
			Kind:     contracts.ActionNeedCookie,
			Title:    "Bilibili requires login cookies",
			Detail:   "Select a browser profile or cookie file to continue downloading.",
			Platform: "bilibili",
			Options: []contracts.ActionOption{
				{ID: "chrome", Label: "Use Chrome Cookies", Primary: true},
				{ID: "file", Label: "Import cookies.txt"},
			},
			Resolved: false,
		},
		SavedAt: savedAt,
	}

	if err := SaveCheckpoint(dir, cp); err != nil {
		t.Fatalf("SaveCheckpoint error: %v", err)
	}

	loaded, err := LoadCheckpoint(dir, "sess-bili-42")
	if err != nil {
		t.Fatalf("LoadCheckpoint error: %v", err)
	}
	if loaded.SchemaVersion != 1 ||
		loaded.SessionID != cp.SessionID ||
		loaded.RunID != cp.RunID ||
		loaded.LeaseID != cp.LeaseID ||
		loaded.SystemPrefixHash != cp.SystemPrefixHash ||
		!loaded.Tainted ||
		!loaded.SavedAt.Equal(savedAt) {
		t.Fatalf("loaded checkpoint mismatch: got %+v, want %+v", loaded, cp)
	}
	if loaded.PendingAction == nil ||
		loaded.PendingAction.ID != "act-cookie-1" ||
		loaded.PendingAction.Kind != contracts.ActionNeedCookie ||
		len(loaded.PendingAction.Options) != 2 ||
		!loaded.PendingAction.Options[0].Primary {
		t.Fatalf("loaded PendingAction mismatch: %+v", loaded.PendingAction)
	}

	// ClearCheckpoint removes file and is idempotent.
	if err := ClearCheckpoint(dir, "sess-bili-42"); err != nil {
		t.Fatalf("ClearCheckpoint error: %v", err)
	}
	if err := ClearCheckpoint(dir, "sess-bili-42"); err != nil {
		t.Fatalf("second ClearCheckpoint should be idempotent, got: %v", err)
	}
	if _, err := LoadCheckpoint(dir, "sess-bili-42"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("LoadCheckpoint after clear = %v, want os.ErrNotExist", err)
	}

	// Unsupported schema version rejected on both save and load.
	bad := cp
	bad.SchemaVersion = 99
	if err := SaveCheckpoint(dir, bad); !errors.Is(err, ErrUnsupportedCheckpointVersion) {
		t.Errorf("SaveCheckpoint bad version = %v, want ErrUnsupportedCheckpointVersion", err)
	}
	badRaw := `{"schema_version":99,"session_id":"badver","run_id":"r1","lease_id":"l1"}`
	if err := os.WriteFile(filepath.Join(dir, "badver.checkpoint.json"), []byte(badRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCheckpoint(dir, "badver"); !errors.Is(err, ErrUnsupportedCheckpointVersion) {
		t.Errorf("LoadCheckpoint bad version = %v, want ErrUnsupportedCheckpointVersion", err)
	}

	// Path traversal sessionID rejected.
	if err := SaveCheckpoint(dir, Checkpoint{SessionID: "../escape"}); !errors.Is(err, ErrInvalidID) {
		t.Errorf("SaveCheckpoint traversal = %v, want ErrInvalidID", err)
	}
}

func TestSaveTrace_AtomicAndRedacted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "traces")
	started := time.Date(2026, 12, 18, 19, 30, 0, 0, time.UTC)
	ended := started.Add(1500 * time.Millisecond)

	path, err := SaveTrace(dir, RunTrace{
		RunID:            "run-atomic-1",
		SessionID:        "sess-9",
		Backend:          "builtin",
		Model:            "claude-sonnet-5-5",
		StartedAt:        started,
		EndedAt:          &ended,
		SystemPrefixHash: ComputeSystemPrefixHash("frozen system"),
		Status:           "failed",
		ErrorClass:       ErrClassRateLimit,
		Ledger: []LedgerEntry{
			{
				ID:          "c1",
				Tool:        "probe_url",
				Access:      ToolAccessRead,
				State:       LedgerFailed,
				ArgsSummary: "Authorization: Bearer secret-bearer-999",
				Error:       "failed with sk-live-secret99999 in /Users/alice/tmp",
				StartedAt:   started,
				EndedAt:     &ended,
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveTrace error: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved trace: %v", err)
	}
	rawStr := string(data)
	for _, secret := range []string{"secret-bearer-999", "secret99999", "/Users/alice"} {
		if strings.Contains(rawStr, secret) {
			t.Errorf("saved trace leaked %q: %s", secret, rawStr)
		}
	}

	var decoded RunTrace
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal saved trace: %v", err)
	}
	if decoded.SchemaVersion != TraceSchemaVersion || decoded.ErrorClass != ErrClassRateLimit || len(decoded.Ledger) != 1 {
		t.Errorf("unexpected decoded trace: %+v", decoded)
	}

	// Ensure no leftover .tmp-* files remain after atomic rename.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "run-atomic-1.json" {
		t.Errorf("unexpected files in traces dir: %d", len(entries))
	}
}

func TestClassifyError(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		err       error
		want      ErrorClass
		retryable bool
	}{
		{
			name:      "http 429 rate limit",
			status:    429,
			body:      `{"error":{"type":"rate_limit_error","message":"Too many requests"}}`,
			want:      ErrClassRateLimit,
			retryable: true,
		},
		{
			name:      "gemini resource exhausted",
			status:    0,
			body:      `{"error":{"status":"RESOURCE_EXHAUSTED"}}`,
			want:      ErrClassRateLimit,
			retryable: true,
		},
		{
			name:      "http 503 transient",
			status:    503,
			body:      "Service Unavailable",
			want:      ErrClassTransient,
			retryable: true,
		},
		{
			name:      "anthropic 529 overloaded",
			status:    529,
			body:      `{"type":"error","error":{"type":"overloaded_error"}}`,
			want:      ErrClassTransient,
			retryable: true,
		},
		{
			name:      "unexpected eof transport error",
			status:    0,
			err:       io.ErrUnexpectedEOF,
			want:      ErrClassTransient,
			retryable: true,
		},
		{
			name:      "http 401 unauthorized",
			status:    401,
			body:      `{"error":{"message":"Incorrect API key provided"}}`,
			want:      ErrClassAuth,
			retryable: false,
		},
		{
			name:      "http 403 forbidden",
			status:    403,
			body:      "Forbidden",
			want:      ErrClassAuth,
			retryable: false,
		},
		{
			name:      "openai context overflow",
			status:    400,
			body:      `{"error":{"code":"context_length_exceeded","message":"This model's maximum context length is 128000 tokens"}}`,
			want:      ErrClassContextOverflow,
			retryable: false,
		},
		{
			name:      "anthropic context overflow",
			status:    400,
			body:      `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`,
			want:      ErrClassContextOverflow,
			retryable: false,
		},
		{
			name:      "http 413 payload too large",
			status:    413,
			body:      "Payload Too Large",
			want:      ErrClassContextOverflow,
			retryable: false,
		},
		{
			name:      "openai content filter",
			status:    400,
			body:      `{"error":{"code":"content_filter","message":"response filtered"}}`,
			want:      ErrClassContentFiltered,
			retryable: false,
		},
		{
			name:      "gemini safety block",
			status:    200,
			body:      `{"candidates":[{"finishReason":"SAFETY"}]}`,
			want:      ErrClassContentFiltered,
			retryable: false,
		},
		{
			name:      "http 400 invalid request does not false-match max_tokens",
			status:    400,
			body:      `{"error":{"type":"invalid_request_error","message":"max_tokens: must be >= 1"}}`,
			want:      ErrClassInvalidRequest,
			retryable: false,
		},
		{
			name:      "context canceled",
			status:    0,
			err:       fmt.Errorf("stream aborted: %w", context.Canceled),
			want:      ErrClassCancelled,
			retryable: false,
		},
		{
			name:      "context deadline exceeded",
			status:    0,
			err:       context.DeadlineExceeded,
			want:      ErrClassCancelled,
			retryable: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyError(tc.status, tc.body, tc.err)
			if got != tc.want {
				t.Errorf("ClassifyError(%d, %q, %v) = %q, want %q", tc.status, tc.body, tc.err, got, tc.want)
			}
			if got.Retryable() != tc.retryable {
				t.Errorf("ErrorClass(%q).Retryable() = %v, want %v", got, got.Retryable(), tc.retryable)
			}
		})
	}
}

func mapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
