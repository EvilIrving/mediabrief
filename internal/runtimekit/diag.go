package runtimekit

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultDiagMaxBytes is the default active diag.jsonl rotation threshold (5 MiB).
	DefaultDiagMaxBytes int64 = 5 * 1024 * 1024
	// MaxDiagRotatedFiles caps rotated diagnostic files (diag.1.jsonl .. diag.5.jsonl).
	MaxDiagRotatedFiles = 5
	// maxBundleTraces caps the number of recent trace files embedded in a support bundle.
	maxBundleTraces = 20
)

// LogLevel classifies diagnostic journal entries.
type LogLevel string

const (
	LevelDebug LogLevel = "debug"
	LevelInfo  LogLevel = "info"
	LevelWarn  LogLevel = "warn"
	LevelError LogLevel = "error"
)

// DiagEntry is one redacted JSONL line written to diag.jsonl.
type DiagEntry struct {
	SchemaVersion int            `json:"schema_version"`
	TS            string         `json:"ts"`
	Level         LogLevel       `json:"level"`
	Subsystem     string         `json:"subsystem"`
	Event         string         `json:"event"`
	SessionID     string         `json:"session_id,omitempty"`
	Fields        map[string]any `json:"fields,omitempty"`
}

// TraceSummary is a compact, redacted overview included in support bundles.
type TraceSummary struct {
	File             string     `json:"file"`
	RunID            string     `json:"run_id"`
	SessionID        string     `json:"session_id"`
	Backend          string     `json:"backend"`
	Model            string     `json:"model"`
	Status           string     `json:"status"`
	ErrorClass       ErrorClass `json:"error_class,omitempty"`
	SystemPrefixHash string     `json:"system_prefix_hash,omitempty"`
	LedgerCount      int        `json:"ledger_count"`
	StartedAt        time.Time  `json:"started_at"`
	EndedAt          *time.Time `json:"ended_at,omitempty"`
}

// DiagJournal writes redacted structured JSONL entries with size-based log rotation
// and exports redacted support bundles.
type DiagJournal struct {
	mu         sync.Mutex
	logsDir    string
	tracesDir  string
	maxBytes   int64
	maxRotated int
	now        func() time.Time
}

// NewDiagJournal initializes a rolling diagnostic journal in logsDir.
// If maxBytes <= 0, DefaultDiagMaxBytes is used.
func NewDiagJournal(logsDir string, maxBytes int64) (*DiagJournal, error) {
	logsDir = strings.TrimSpace(logsDir)
	if logsDir == "" {
		return nil, errors.New("runtimekit: logsDir is required")
	}
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		return nil, fmt.Errorf("runtimekit: create logsDir %q: %w", logsDir, err)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultDiagMaxBytes
	}
	return &DiagJournal{
		logsDir:    logsDir,
		maxBytes:   maxBytes,
		maxRotated: MaxDiagRotatedFiles,
		now:        func() time.Time { return time.Now().UTC() },
	}, nil
}

// SetTracesDir configures the trace directory included by ExportSupportBundle.
func (j *DiagJournal) SetTracesDir(tracesDir string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.tracesDir = strings.TrimSpace(tracesDir)
}

// LogPath returns the path to the active diag.jsonl file.
func (j *DiagJournal) LogPath() string {
	return filepath.Join(j.logsDir, "diag.jsonl")
}

// Log writes one redacted structured JSONL record, rotating if maxBytes would be exceeded.
func (j *DiagJournal) Log(level LogLevel, subsystem, event, sessionID string, fields map[string]any) error {
	if level == "" {
		level = LevelInfo
	}
	entry := DiagEntry{
		SchemaVersion: 1,
		TS:            j.now().UTC().Format(time.RFC3339Nano),
		Level:         level,
		Subsystem:     RedactString(strings.TrimSpace(subsystem)),
		Event:         RedactString(strings.TrimSpace(event)),
		SessionID:     RedactString(strings.TrimSpace(sessionID)),
		Fields:        redactFields(fields),
	}

	raw, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("runtimekit: marshal diag entry: %w", err)
	}
	raw = append(raw, '\n')

	j.mu.Lock()
	defer j.mu.Unlock()

	if err := os.MkdirAll(j.logsDir, 0o700); err != nil {
		return fmt.Errorf("runtimekit: ensure logsDir: %w", err)
	}

	activePath := j.LogPath()
	if info, err := os.Stat(activePath); err == nil {
		if info.Size() > 0 && info.Size()+int64(len(raw)) > j.maxBytes {
			if err := j.rotateLocked(); err != nil {
				return err
			}
		}
	}

	f, err := os.OpenFile(activePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("runtimekit: open diag journal: %w", err)
	}
	_, writeErr := f.Write(raw)
	closeErr := f.Close()
	if writeErr != nil {
		return fmt.Errorf("runtimekit: write diag entry: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("runtimekit: close diag journal: %w", closeErr)
	}
	return nil
}

// Debug logs a debug-level diagnostic event.
func (j *DiagJournal) Debug(subsystem, event, sessionID string, fields map[string]any) error {
	return j.Log(LevelDebug, subsystem, event, sessionID, fields)
}

// Info logs an info-level diagnostic event.
func (j *DiagJournal) Info(subsystem, event, sessionID string, fields map[string]any) error {
	return j.Log(LevelInfo, subsystem, event, sessionID, fields)
}

// Warn logs a warn-level diagnostic event.
func (j *DiagJournal) Warn(subsystem, event, sessionID string, fields map[string]any) error {
	return j.Log(LevelWarn, subsystem, event, sessionID, fields)
}

// Error logs an error-level diagnostic event.
func (j *DiagJournal) Error(subsystem, event, sessionID string, fields map[string]any) error {
	return j.Log(LevelError, subsystem, event, sessionID, fields)
}

func (j *DiagJournal) rotatedPath(index int) string {
	return filepath.Join(j.logsDir, fmt.Sprintf("diag.%d.jsonl", index))
}

func (j *DiagJournal) rotateLocked() error {
	// Drop the oldest rotated file so rotated count never exceeds maxRotated.
	oldest := j.rotatedPath(j.maxRotated)
	if err := os.Remove(oldest); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("runtimekit: remove oldest diag file %q: %w", oldest, err)
	}

	for i := j.maxRotated - 1; i >= 1; i-- {
		src := j.rotatedPath(i)
		dst := j.rotatedPath(i + 1)
		if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("runtimekit: clear rotation slot %q: %w", dst, err)
		}
		if err := os.Rename(src, dst); err != nil {
			return fmt.Errorf("runtimekit: rotate %q -> %q: %w", src, dst, err)
		}
	}

	active := j.LogPath()
	firstRotated := j.rotatedPath(1)
	if err := os.Remove(firstRotated); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("runtimekit: clear rotation slot %q: %w", firstRotated, err)
	}
	if err := os.Rename(active, firstRotated); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("runtimekit: rotate active diag log: %w", err)
	}
	return nil
}

func (j *DiagJournal) resolvedTracesDirLocked() string {
	if j.tracesDir != "" {
		return j.tracesDir
	}
	// Default sibling <DataDir>/traces next to <DataDir>/logs.
	return filepath.Join(filepath.Dir(j.logsDir), "traces")
}

// ExportSupportBundle packages redacted diag*.jsonl files and recent trace summaries
// into an atomically written ZIP archive at destZipPath.
func (j *DiagJournal) ExportSupportBundle(destZipPath string) error {
	destZipPath = strings.TrimSpace(destZipPath)
	if destZipPath == "" {
		return errors.New("runtimekit: destZipPath is required")
	}

	j.mu.Lock()
	logsDir := j.logsDir
	tracesDir := j.resolvedTracesDirLocked()
	generatedAt := j.now().UTC()
	j.mu.Unlock()

	logFiles, err := collectDiagFiles(logsDir)
	if err != nil {
		return err
	}
	traceFiles := collectRecentTraceFiles(tracesDir, maxBundleTraces)

	destDir := filepath.Dir(destZipPath)
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return fmt.Errorf("runtimekit: create bundle dir %q: %w", destDir, err)
	}

	tmpFile, err := os.CreateTemp(destDir, ".mediabrief-support-*.zip.tmp")
	if err != nil {
		return fmt.Errorf("runtimekit: create temp bundle: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	zw := zip.NewWriter(tmpFile)

	includedLogs := make([]string, 0, len(logFiles))
	for _, lf := range logFiles {
		redactedBytes, err := readAndRedactLines(lf.path)
		if err != nil {
			_ = zw.Close()
			_ = tmpFile.Close()
			return fmt.Errorf("runtimekit: read diag file %q: %w", lf.name, err)
		}
		if err := writeZipEntry(zw, "logs/"+lf.name, redactedBytes, lf.modTime); err != nil {
			_ = zw.Close()
			_ = tmpFile.Close()
			return err
		}
		includedLogs = append(includedLogs, lf.name)
	}

	summaries := make([]TraceSummary, 0, len(traceFiles))
	for _, tf := range traceFiles {
		raw, err := os.ReadFile(tf.path)
		if err != nil {
			continue
		}
		var tr RunTrace
		if err := json.Unmarshal(raw, &tr); err != nil {
			continue
		}
		redactedTrace := redactRunTrace(tr)
		summaries = append(summaries, TraceSummary{
			File:             tf.name,
			RunID:            redactedTrace.RunID,
			SessionID:        redactedTrace.SessionID,
			Backend:          redactedTrace.Backend,
			Model:            redactedTrace.Model,
			Status:           redactedTrace.Status,
			ErrorClass:       redactedTrace.ErrorClass,
			SystemPrefixHash: redactedTrace.SystemPrefixHash,
			LedgerCount:      len(redactedTrace.Ledger),
			StartedAt:        redactedTrace.StartedAt,
			EndedAt:          redactedTrace.EndedAt,
		})
		if pretty, err := json.MarshalIndent(redactedTrace, "", "  "); err == nil {
			if err := writeZipEntry(zw, "traces/"+tf.name, pretty, tf.modTime); err != nil {
				_ = zw.Close()
				_ = tmpFile.Close()
				return err
			}
		}
	}

	summaryBytes, err := json.MarshalIndent(summaries, "", "  ")
	if err != nil {
		_ = zw.Close()
		_ = tmpFile.Close()
		return fmt.Errorf("runtimekit: marshal trace summaries: %w", err)
	}
	if err := writeZipEntry(zw, "traces/summary.json", summaryBytes, generatedAt); err != nil {
		_ = zw.Close()
		_ = tmpFile.Close()
		return err
	}

	meta := map[string]any{
		"schema_version":    1,
		"generated_at":      generatedAt.Format(time.RFC3339),
		"goos":              runtime.GOOS,
		"goarch":            runtime.GOARCH,
		"redaction_applied": true,
		"log_files":         includedLogs,
		"trace_count":       len(summaries),
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		_ = zw.Close()
		_ = tmpFile.Close()
		return fmt.Errorf("runtimekit: marshal bundle metadata: %w", err)
	}
	if err := writeZipEntry(zw, "bundle_meta.json", metaBytes, generatedAt); err != nil {
		_ = zw.Close()
		_ = tmpFile.Close()
		return err
	}

	if err := zw.Close(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("runtimekit: finalize zip: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("runtimekit: sync zip: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("runtimekit: close temp zip: %w", err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmpPath, 0o600)
	}
	if err := os.Rename(tmpPath, destZipPath); err != nil {
		return fmt.Errorf("runtimekit: commit support bundle %q: %w", destZipPath, err)
	}
	cleanupTmp = false
	return nil
}

type namedFile struct {
	name    string
	path    string
	modTime time.Time
	rank    int
}

func collectDiagFiles(logsDir string) ([]namedFile, error) {
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("runtimekit: read logsDir %q: %w", logsDir, err)
	}
	var files []namedFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "diag") || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		rank := 0
		if name != "diag.jsonl" {
			mid := strings.TrimSuffix(strings.TrimPrefix(name, "diag."), ".jsonl")
			if n, err := strconv.Atoi(mid); err == nil {
				rank = n
			} else {
				rank = 999
			}
		}
		files = append(files, namedFile{
			name:    name,
			path:    filepath.Join(logsDir, name),
			modTime: info.ModTime().UTC(),
			rank:    rank,
		})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].rank != files[j].rank {
			return files[i].rank < files[j].rank
		}
		return files[i].name < files[j].name
	})
	return files, nil
}

func collectRecentTraceFiles(tracesDir string, limit int) []namedFile {
	if tracesDir == "" {
		return nil
	}
	entries, err := os.ReadDir(tracesDir)
	if err != nil {
		return nil
	}
	var files []namedFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, namedFile{
			name:    e.Name(),
			path:    filepath.Join(tracesDir, e.Name()),
			modTime: info.ModTime().UTC(),
		})
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].modTime.Equal(files[j].modTime) {
			return files[i].modTime.After(files[j].modTime)
		}
		return files[i].name > files[j].name
	})
	if limit > 0 && len(files) > limit {
		files = files[:limit]
	}
	return files
}

func readAndRedactLines(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var buf bytes.Buffer
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		buf.WriteString(RedactString(scanner.Text()))
		buf.WriteByte('\n')
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeZipEntry(zw *zip.Writer, name string, content []byte, modTime time.Time) error {
	hdr := &zip.FileHeader{
		Name:     name,
		Method:   zip.Deflate,
		Modified: modTime,
	}
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return fmt.Errorf("runtimekit: create zip entry %q: %w", name, err)
	}
	if _, err := w.Write(content); err != nil {
		return fmt.Errorf("runtimekit: write zip entry %q: %w", name, err)
	}
	return nil
}

var (
	reBearerToken  = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=:-]+`)
	reSecretKey    = regexp.MustCompile(`\b(?:sk(?:-[A-Za-z0-9_-]{6,}|_(?:live|test)_[A-Za-z0-9_-]{6,})|AIza[A-Za-z0-9_-]{12,}|AQ\.[A-Za-z0-9_.-]{16,}|tvly-[A-Za-z0-9_-]{6,}|bsa_[A-Za-z0-9_-]{6,})`)
	reKeyValueAuth = regexp.MustCompile(`(?i)\b((?:search[_-]?)?api[_-]?key|access_token|refresh_token|client_secret)("?\s*[=:]\s*"?)([^\s&;,"'}\]]+)("?)`)
	reCookieHeader = regexp.MustCompile(`(?i)\b(set-cookie|cookie)\s*:\s*([^\r\n"]+)`)
	reCookieParam  = regexp.MustCompile(`(?i)\b(cookie)\s*=\s*([^\s&;,"'}\]]+)`)
	reSessionToken = regexp.MustCompile(`(?i)\b(SESSDATA|bili_jct|DedeUserID__ckMd5)\s*=\s*([^\s&;,"'}\]]+)`)
	reMacHomeDir   = regexp.MustCompile(`/Users/[^/\s"'\\,;)\]}]+`)
	reLinuxHomeDir = regexp.MustCompile(`/home/[^/\s"'\\,;)\]}]+`)
	reWinHomeBack  = regexp.MustCompile(`[A-Za-z]:\\Users\\[^\\\s"'/,;)\]}]+`)
	reWinHomeFwd   = regexp.MustCompile(`[A-Za-z]:/Users/[^/\s"'\\,;)\]}]+`)
)

// RedactString masks API keys, Bearer tokens, cookie/SESSDATA credentials, and raw user home directories.
func RedactString(s string) string {
	if s == "" {
		return ""
	}
	out := reBearerToken.ReplaceAllString(s, "Bearer [REDACTED]")
	out = reSecretKey.ReplaceAllString(out, "[REDACTED_KEY]")
	out = reKeyValueAuth.ReplaceAllString(out, "${1}${2}[REDACTED]${4}")
	out = reCookieHeader.ReplaceAllString(out, "${1}: [REDACTED]")
	out = reCookieParam.ReplaceAllString(out, "${1}=[REDACTED]")
	out = reSessionToken.ReplaceAllString(out, "${1}=[REDACTED]")

	if home, err := os.UserHomeDir(); err == nil {
		out = replaceHomePath(out, home)
		if strings.Contains(home, `\`) {
			out = replaceHomePath(out, strings.ReplaceAll(home, `\`, "/"))
		}
	}
	out = reMacHomeDir.ReplaceAllString(out, "~")
	out = reLinuxHomeDir.ReplaceAllString(out, "~")
	out = reWinHomeBack.ReplaceAllString(out, "~")
	out = reWinHomeFwd.ReplaceAllString(out, "~")
	return out
}

func replaceHomePath(s, home string) string {
	home = strings.TrimRight(strings.TrimSpace(home), `/\`)
	if home == "" || home == "/" || home == `\` {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		idx := strings.Index(s[i:], home)
		if idx < 0 {
			b.WriteString(s[i:])
			break
		}
		matchStart := i + idx
		matchEnd := matchStart + len(home)
		b.WriteString(s[i:matchStart])
		if matchEnd == len(s) || isPathBoundary(s[matchEnd]) {
			b.WriteByte('~')
		} else {
			b.WriteString(home)
		}
		i = matchEnd
	}
	return b.String()
}

func isPathBoundary(ch byte) bool {
	switch ch {
	case '/', '\\', ' ', '\t', '\n', '\r', '"', '\'', ',', ';', ')', ']', '}', ':':
		return true
	default:
		return false
	}
}

func isSensitiveKey(k string) bool {
	lower := strings.ToLower(strings.TrimSpace(k))
	return strings.Contains(lower, "api_key") ||
		strings.Contains(lower, "apikey") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "password") ||
		strings.Contains(lower, "cookie") ||
		strings.Contains(lower, "sessdata") ||
		strings.Contains(lower, "authorization") ||
		strings.Contains(lower, "asr_key")
}

func redactFields(fields map[string]any) map[string]any {
	if len(fields) == 0 {
		return nil
	}
	out := make(map[string]any, len(fields))
	for k, v := range fields {
		if isSensitiveKey(k) {
			out[k] = "[REDACTED]"
			continue
		}
		out[k] = redactAny(v)
	}
	return out
}

func redactAny(v any) any {
	switch val := v.(type) {
	case string:
		return RedactString(val)
	case []string:
		cp := make([]string, len(val))
		for i, item := range val {
			cp[i] = RedactString(item)
		}
		return cp
	case map[string]any:
		return redactFields(val)
	case []any:
		cp := make([]any, len(val))
		for i, item := range val {
			cp[i] = redactAny(item)
		}
		return cp
	default:
		return v
	}
}
