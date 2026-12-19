package runtimekit

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

const (
	// TraceSchemaVersion is the current JSON schema version for RunTrace.
	TraceSchemaVersion = 1
	// CheckpointSchemaVersion is the current JSON schema version for Checkpoint.
	CheckpointSchemaVersion = 1
)

var (
	// ErrInvalidLedgerTransition indicates an illegal 5-state ToolLedger transition.
	ErrInvalidLedgerTransition = errors.New("runtimekit: invalid ledger state transition")
	// ErrLedgerEntryNotFound indicates a referenced tool call ID was not recorded in the ledger.
	ErrLedgerEntryNotFound = errors.New("runtimekit: ledger entry not found")
	// ErrDuplicateLedgerEntry indicates a tool call ID was already recorded.
	ErrDuplicateLedgerEntry = errors.New("runtimekit: duplicate ledger entry")
	// ErrInvalidID indicates a session_id or run_id contains unsafe path characters.
	ErrInvalidID = errors.New("runtimekit: invalid identifier")
	// ErrUnsupportedCheckpointVersion indicates an incompatible checkpoint schema_version.
	ErrUnsupportedCheckpointVersion = errors.New("runtimekit: unsupported checkpoint schema version")
)

// LedgerState represents the five-state lifecycle of an Agent tool call.
type LedgerState string

const (
	LedgerPending     LedgerState = "pending"
	LedgerRunning     LedgerState = "running"
	LedgerWaitingHITL LedgerState = "waiting_hitl"
	LedgerDone        LedgerState = "done"
	LedgerFailed      LedgerState = "failed"
)

// ToolAccess classifies whether a tool performs read-only inspection or mutating/external write actions.
type ToolAccess string

const (
	ToolAccessRead  ToolAccess = "read"
	ToolAccessWrite ToolAccess = "write"
)

// LedgerEntry records one write-ahead tool call inside a five-state ToolLedger.
type LedgerEntry struct {
	ID            string      `json:"id"`
	Tool          string      `json:"tool"`
	Access        ToolAccess  `json:"access"`
	State         LedgerState `json:"state"`
	TaintedInput  bool        `json:"tainted_input,omitempty"`
	ArgsSummary   string      `json:"args_summary,omitempty"`
	ResultSummary string      `json:"result_summary,omitempty"`
	Error         string      `json:"error,omitempty"`
	StartedAt     time.Time   `json:"started_at"`
	EndedAt       *time.Time  `json:"ended_at,omitempty"`
}

// ToolLedger maintains an ordered, thread-safe five-state ledger of tool executions.
type ToolLedger struct {
	mu      sync.RWMutex
	order   []string
	entries map[string]*LedgerEntry
	now     func() time.Time
}

// NewToolLedger constructs an empty five-state ToolLedger.
func NewToolLedger() *ToolLedger {
	return &ToolLedger{
		entries: make(map[string]*LedgerEntry),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

// ClassifyToolAccess returns ToolAccessWrite for mutating/external-command tools
// and ToolAccessRead for read-only inspection tools.
func ClassifyToolAccess(toolName string) ToolAccess {
	name := strings.ToLower(strings.TrimSpace(toolName))
	switch name {
	case "update_ytdlp",
		"run_ytdlp_custom",
		"install_tool",
		"download_model",
		"download_media",
		"extract_audio",
		"write_file",
		"delete_file",
		"save_artifact",
		"apply_transcript_edits":
		return ToolAccessWrite
	}
	if strings.HasPrefix(name, "write_") ||
		strings.HasPrefix(name, "update_") ||
		strings.HasPrefix(name, "install_") ||
		strings.HasPrefix(name, "delete_") ||
		strings.HasPrefix(name, "run_") {
		return ToolAccessWrite
	}
	return ToolAccessRead
}

// RecordPending writes a write-ahead pending ledger entry before executing or gating a tool call.
func (l *ToolLedger) RecordPending(id, tool string, access ToolAccess, taintedInput bool, argsSummary string) error {
	id = strings.TrimSpace(id)
	tool = strings.TrimSpace(tool)
	if id == "" || tool == "" {
		return fmt.Errorf("%w: id and tool are required", ErrInvalidID)
	}
	if access == "" {
		access = ClassifyToolAccess(tool)
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.entries[id]; exists {
		return fmt.Errorf("%w: %q", ErrDuplicateLedgerEntry, id)
	}
	l.order = append(l.order, id)
	l.entries[id] = &LedgerEntry{
		ID:           id,
		Tool:         tool,
		Access:       access,
		State:        LedgerPending,
		TaintedInput: taintedInput,
		ArgsSummary:  RedactString(argsSummary),
		StartedAt:    l.now().UTC(),
	}
	return nil
}

// MarkWaitingHITL transitions a pending entry into waiting_hitl while paused for user input.
func (l *ToolLedger) MarkWaitingHITL(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[id]
	if !ok {
		return fmt.Errorf("%w: %q", ErrLedgerEntryNotFound, id)
	}
	if e.State != LedgerPending {
		return fmt.Errorf("%w: %s -> %s for %q", ErrInvalidLedgerTransition, e.State, LedgerWaitingHITL, id)
	}
	e.State = LedgerWaitingHITL
	return nil
}

// MarkRunning transitions a pending or waiting_hitl entry into running.
func (l *ToolLedger) MarkRunning(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[id]
	if !ok {
		return fmt.Errorf("%w: %q", ErrLedgerEntryNotFound, id)
	}
	if e.State != LedgerPending && e.State != LedgerWaitingHITL {
		return fmt.Errorf("%w: %s -> %s for %q", ErrInvalidLedgerTransition, e.State, LedgerRunning, id)
	}
	e.State = LedgerRunning
	return nil
}

// MarkDone transitions a running entry into terminal state done.
func (l *ToolLedger) MarkDone(id, resultSummary string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[id]
	if !ok {
		return fmt.Errorf("%w: %q", ErrLedgerEntryNotFound, id)
	}
	if e.State != LedgerRunning {
		return fmt.Errorf("%w: %s -> %s for %q", ErrInvalidLedgerTransition, e.State, LedgerDone, id)
	}
	ended := l.now().UTC()
	e.State = LedgerDone
	e.ResultSummary = RedactString(resultSummary)
	e.EndedAt = &ended
	return nil
}

// MarkFailed transitions a pending, waiting_hitl, or running entry into terminal state failed.
func (l *ToolLedger) MarkFailed(id, errMsg string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[id]
	if !ok {
		return fmt.Errorf("%w: %q", ErrLedgerEntryNotFound, id)
	}
	if e.State == LedgerDone || e.State == LedgerFailed {
		return fmt.Errorf("%w: %s -> %s for %q", ErrInvalidLedgerTransition, e.State, LedgerFailed, id)
	}
	ended := l.now().UTC()
	e.State = LedgerFailed
	e.Error = RedactString(errMsg)
	e.EndedAt = &ended
	return nil
}

// IsSettled reports whether id has reached a terminal state (done or failed) so resumed runs
// never re-execute already-settled tool calls.
func (l *ToolLedger) IsSettled(id string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	e, ok := l.entries[id]
	return ok && (e.State == LedgerDone || e.State == LedgerFailed)
}

// HasTaint reports whether any recorded tool call carried tainted external input.
func (l *ToolLedger) HasTaint() bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	for _, e := range l.entries {
		if e.TaintedInput {
			return true
		}
	}
	return false
}

// Get returns a defensive copy of the ledger entry for id.
func (l *ToolLedger) Get(id string) (LedgerEntry, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	e, ok := l.entries[id]
	if !ok {
		return LedgerEntry{}, false
	}
	return cloneLedgerEntry(*e), true
}

// Entries returns an ordered snapshot of all ledger entries.
func (l *ToolLedger) Entries() []LedgerEntry {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]LedgerEntry, 0, len(l.order))
	for _, id := range l.order {
		if e, ok := l.entries[id]; ok {
			out = append(out, cloneLedgerEntry(*e))
		}
	}
	return out
}

func cloneLedgerEntry(e LedgerEntry) LedgerEntry {
	if e.EndedAt != nil {
		t := *e.EndedAt
		e.EndedAt = &t
	}
	return e
}

// ComputeSystemPrefixHash returns the deterministic SHA-256 hex digest of the frozen
// system prompt and tool schemas so runs can verify prompt-cache prefix stability.
func ComputeSystemPrefixHash(systemPrompt string, toolSchemas ...string) string {
	h := sha256.New()
	writeFramed := func(s string) {
		var lenBuf [8]byte
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(s)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write([]byte(s))
	}
	writeFramed(systemPrompt)
	for _, schema := range toolSchemas {
		writeFramed(schema)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// RunTrace captures the L1 execution trace for a single Agent run.
type RunTrace struct {
	SchemaVersion    int           `json:"schema_version"`
	RunID            string        `json:"run_id"`
	SessionID        string        `json:"session_id"`
	Backend          string        `json:"backend"`
	Model            string        `json:"model"`
	StartedAt        time.Time     `json:"started_at"`
	EndedAt          *time.Time    `json:"ended_at,omitempty"`
	SystemPrefixHash string        `json:"system_prefix_hash"`
	Status           string        `json:"status"`
	Ledger           []LedgerEntry `json:"ledger"`
	ErrorClass       ErrorClass    `json:"error_class,omitempty"`
}

// Checkpoint persists versioned JSON run state so HITL pauses (such as Cookie requests)
// survive application restarts with lease and prefix-hash verification.
type Checkpoint struct {
	SchemaVersion    int                      `json:"schema_version"`
	SessionID        string                   `json:"session_id"`
	RunID            string                   `json:"run_id"`
	LeaseID          string                   `json:"lease_id"`
	SystemPrefixHash string                   `json:"system_prefix_hash"`
	Tainted          bool                     `json:"tainted"`
	PendingAction    *contracts.ActionRequest `json:"pending_action,omitempty"`
	Ledger           []LedgerEntry            `json:"ledger,omitempty"`
	SavedAt          time.Time                `json:"saved_at"`
}

// SaveTrace redacts sensitive fields in tr and atomically writes <tracesDir>/<runID>.json.
func SaveTrace(tracesDir string, tr RunTrace) (string, error) {
	tracesDir = strings.TrimSpace(tracesDir)
	if tracesDir == "" {
		return "", errors.New("runtimekit: tracesDir is required")
	}
	runID, err := validateSafeID(tr.RunID)
	if err != nil {
		return "", fmt.Errorf("runtimekit: invalid run_id: %w", err)
	}

	clean := redactRunTrace(tr)
	if clean.SchemaVersion == 0 {
		clean.SchemaVersion = TraceSchemaVersion
	}
	if clean.Ledger == nil {
		clean.Ledger = []LedgerEntry{}
	}

	raw, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return "", fmt.Errorf("runtimekit: marshal trace: %w", err)
	}
	raw = append(raw, '\n')

	destPath := filepath.Join(tracesDir, runID+".json")
	if err := writeFileAtomic(destPath, raw, 0o600); err != nil {
		return "", err
	}
	return destPath, nil
}

// SaveCheckpoint atomically persists cp as versioned JSON under checkpointsDir.
func SaveCheckpoint(checkpointsDir string, cp Checkpoint) error {
	checkpointsDir = strings.TrimSpace(checkpointsDir)
	if checkpointsDir == "" {
		return errors.New("runtimekit: checkpointsDir is required")
	}
	sessionID, err := validateSafeID(cp.SessionID)
	if err != nil {
		return fmt.Errorf("runtimekit: invalid session_id: %w", err)
	}
	if cp.SchemaVersion == 0 {
		cp.SchemaVersion = CheckpointSchemaVersion
	} else if cp.SchemaVersion != CheckpointSchemaVersion {
		return fmt.Errorf("%w: got %d, want %d", ErrUnsupportedCheckpointVersion, cp.SchemaVersion, CheckpointSchemaVersion)
	}
	if cp.SavedAt.IsZero() {
		cp.SavedAt = time.Now().UTC()
	}

	raw, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return fmt.Errorf("runtimekit: marshal checkpoint: %w", err)
	}
	raw = append(raw, '\n')

	destPath := checkpointPath(checkpointsDir, sessionID)
	return writeFileAtomic(destPath, raw, 0o600)
}

// LoadCheckpoint loads and validates a persisted Checkpoint for sessionID.
// If no checkpoint exists, it returns nil and an error wrapping os.ErrNotExist.
func LoadCheckpoint(checkpointsDir, sessionID string) (*Checkpoint, error) {
	checkpointsDir = strings.TrimSpace(checkpointsDir)
	if checkpointsDir == "" {
		return nil, errors.New("runtimekit: checkpointsDir is required")
	}
	safeID, err := validateSafeID(sessionID)
	if err != nil {
		return nil, fmt.Errorf("runtimekit: invalid session_id: %w", err)
	}

	raw, err := os.ReadFile(checkpointPath(checkpointsDir, safeID))
	if err != nil {
		return nil, fmt.Errorf("runtimekit: load checkpoint %q: %w", safeID, err)
	}
	var cp Checkpoint
	if err := json.Unmarshal(raw, &cp); err != nil {
		return nil, fmt.Errorf("runtimekit: decode checkpoint %q: %w", safeID, err)
	}
	if cp.SchemaVersion != CheckpointSchemaVersion {
		return nil, fmt.Errorf("%w: got %d, want %d", ErrUnsupportedCheckpointVersion, cp.SchemaVersion, CheckpointSchemaVersion)
	}
	return &cp, nil
}

// ClearCheckpoint removes the checkpoint file for sessionID (idempotent if already absent).
func ClearCheckpoint(checkpointsDir, sessionID string) error {
	checkpointsDir = strings.TrimSpace(checkpointsDir)
	if checkpointsDir == "" {
		return errors.New("runtimekit: checkpointsDir is required")
	}
	safeID, err := validateSafeID(sessionID)
	if err != nil {
		return fmt.Errorf("runtimekit: invalid session_id: %w", err)
	}
	err = os.Remove(checkpointPath(checkpointsDir, safeID))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("runtimekit: clear checkpoint %q: %w", safeID, err)
	}
	return nil
}

func checkpointPath(checkpointsDir, safeSessionID string) string {
	return filepath.Join(checkpointsDir, safeSessionID+".checkpoint.json")
}

func validateSafeID(id string) (string, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, `/\:*?"<>|`) || strings.Contains(trimmed, "..") {
		return "", fmt.Errorf("%w: %q", ErrInvalidID, id)
	}
	return trimmed, nil
}

func redactRunTrace(tr RunTrace) RunTrace {
	out := tr
	out.Backend = RedactString(tr.Backend)
	out.Model = RedactString(tr.Model)
	out.Status = RedactString(tr.Status)
	if tr.EndedAt != nil {
		t := *tr.EndedAt
		out.EndedAt = &t
	}
	if len(tr.Ledger) > 0 {
		out.Ledger = make([]LedgerEntry, len(tr.Ledger))
		for i, entry := range tr.Ledger {
			e := cloneLedgerEntry(entry)
			e.ArgsSummary = RedactString(e.ArgsSummary)
			e.ResultSummary = RedactString(e.ResultSummary)
			e.Error = RedactString(e.Error)
			out.Ledger[i] = e
		}
	}
	return out
}

func writeFileAtomic(destPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("runtimekit: create parent dir %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("runtimekit: create temp file in %q: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("runtimekit: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("runtimekit: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("runtimekit: close temp file: %w", err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmpPath, perm)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("runtimekit: commit atomic file %q: %w", destPath, err)
	}
	cleanup = false
	return nil
}
