package media

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const defaultMaxOutputBytes = 4 * 1024 * 1024 // 4 MiB per stream

// ExecOptions configures cross-platform subprocess execution.
type ExecOptions struct {
	Dir            string
	Env            []string
	Timeout        time.Duration
	OnStdoutLine   func(string)
	OnStderrLine   func(string)
	MaxOutputBytes int
}

// ExecResult holds bounded output and metadata from a subprocess run.
type ExecResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Duration time.Duration
}

// RunCommand executes a subprocess with cross-platform window hiding, process-group
// cancellation, bounded output capture, and optional streaming line callbacks.
func RunCommand(ctx context.Context, name string, args []string, opts ExecOptions) (ExecResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	maxBytes := opts.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxOutputBytes
	}

	cmd := exec.CommandContext(ctx, name, args...)
	ConfigureCmd(cmd)
	if opts.Dir != "" {
		cmd.Dir = opts.Dir
	}
	if len(opts.Env) > 0 {
		cmd.Env = opts.Env
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return ExecResult{}, fmt.Errorf("create stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return ExecResult{}, fmt.Errorf("create stderr pipe: %w", err)
	}

	started := time.Now()
	if err := cmd.Start(); err != nil {
		return ExecResult{ExitCode: -1, Duration: time.Since(started)}, fmt.Errorf("start %s: %w", name, err)
	}

	var stdoutBuf, stderrBuf cappedBuffer
	stdoutBuf.limit = maxBytes
	stderrBuf.limit = maxBytes

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		drainPipe(stdoutPipe, &stdoutBuf, opts.OnStdoutLine)
	}()
	go func() {
		defer wg.Done()
		drainPipe(stderrPipe, &stderrBuf, opts.OnStderrLine)
	}()

	wg.Wait()
	waitErr := cmd.Wait()
	elapsed := time.Since(started)

	res := ExecResult{
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		ExitCode: 0,
		Duration: elapsed,
	}

	if waitErr != nil {
		res.ExitCode = -1
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		}
		if ctx.Err() != nil {
			return res, fmt.Errorf("%s cancelled (%w)", filepath.Base(name), ctx.Err())
		}
		snippet := strings.TrimSpace(res.Stderr)
		if len(snippet) > 400 {
			snippet = snippet[len(snippet)-400:]
		}
		if snippet != "" {
			return res, fmt.Errorf("%s failed (exit %d): %s", filepath.Base(name), res.ExitCode, snippet)
		}
		return res, fmt.Errorf("%s failed (exit %d): %w", filepath.Base(name), res.ExitCode, waitErr)
	}

	return res, nil
}

type cappedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		return len(p), nil
	}
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			b.buf.Write(p)
		} else {
			b.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func drainPipe(r io.Reader, dst *cappedBuffer, onLine func(string)) {
	if onLine == nil {
		_, _ = io.Copy(dst, r)
		return
	}
	br := bufio.NewReaderSize(r, 32*1024)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			_, _ = dst.Write([]byte(line))
			clean := strings.TrimRight(line, "\r\n")
			onLine(clean)
		}
		if err != nil {
			break
		}
	}
}

// WriteFileAtomic writes data to a temporary sibling file, flushes to disk, and
// atomically renames it into place so interrupted writes never corrupt files.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create parent dir %s: %w", dir, err)
	}
	tmpPath := filepath.Join(dir, fmt.Sprintf(".%s.tmp-%s", filepath.Base(path), randomHex(6)))
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("atomic rename to %s: %w", path, err)
	}
	cleanup = false
	return nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
