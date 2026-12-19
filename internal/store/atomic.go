package store

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// WriteFileAtomic writes data to path via a temporary file in the same
// directory, fsyncing before renaming into place.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create parent dir %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(perm); err != nil {
			_ = tmp.Close()
			return fmt.Errorf("chmod temp file: %w", err)
		}
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}

	if err := renameWithRetry(tmpPath, path); err != nil {
		return fmt.Errorf("atomic rename to %s: %w", path, err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(path, perm)
	}
	cleanup = false
	return nil
}

// renameWithRetry absorbs transient Windows Defender / indexer locks during rename.
func renameWithRetry(src, dst string) error {
	var lastErr error
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 5
	}
	for i := 0; i < attempts; i++ {
		if err := os.Rename(src, dst); err == nil {
			return nil
		} else {
			lastErr = err
			if i+1 < attempts {
				time.Sleep(time.Duration(i+1) * 20 * time.Millisecond)
			}
		}
	}
	return lastErr
}

func validateID(id string) error {
	if id == "" {
		return fmt.Errorf("id must not be empty")
	}
	if id == "." || id == ".." || strings.ContainsAny(id, `/\:`+"\x00") || strings.Contains(id, "..") {
		return fmt.Errorf("invalid id %q", id)
	}
	return nil
}
