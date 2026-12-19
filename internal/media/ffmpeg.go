package media

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// NormalizeToWAV16k converts any local video or audio file into 16 kHz mono
// 16-bit PCM WAV suitable for local and cloud ASR engines, using atomic rename
// so interrupted conversions never leave partial WAV files behind.
func NormalizeToWAV16k(ctx context.Context, inputPath, outWAV string) error {
	return defaultClient.NormalizeToWAV16k(ctx, inputPath, outWAV)
}

// NormalizeToWAV16k converts inputPath into 16 kHz mono PCM WAV via this Client's ffmpeg.
func (c *Client) NormalizeToWAV16k(ctx context.Context, inputPath, outWAV string) error {
	if inputPath == "" || outWAV == "" {
		return fmt.Errorf("inputPath and outWAV are required")
	}
	if _, err := os.Stat(inputPath); err != nil {
		return fmt.Errorf("stat input media %s: %w", inputPath, err)
	}

	st := c.toolkit().Lookup(ToolFFmpeg)
	if !st.Installed {
		return &MediaError{
			Kind:    ErrKindToolMissing,
			Message: "ffmpeg binary is not installed",
			Hint:    "Run Toolkit.Ensure(ctx, media.ToolFFmpeg, ...) to download the standalone ffmpeg binary.",
		}
	}

	outDir := filepath.Dir(outWAV)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("create output wav dir %s: %w", outDir, err)
	}

	tmpWAV := filepath.Join(outDir, fmt.Sprintf(".%s.tmp-%s.wav", filepath.Base(outWAV), randomHex(6)))
	defer func() {
		_ = os.Remove(tmpWAV)
	}()

	args := []string{
		"-y",
		"-hide_banner",
		"-loglevel", "error",
		"-i", inputPath,
		"-vn",
		"-ac", "1",
		"-ar", "16000",
		"-c:a", "pcm_s16le",
		tmpWAV,
	}

	if _, err := c.run(ctx, st.Path, args, ExecOptions{Timeout: 10 * time.Minute}); err != nil {
		return fmt.Errorf("ffmpeg normalize to 16k wav failed: %w", err)
	}
	if err := os.Rename(tmpWAV, outWAV); err != nil {
		return fmt.Errorf("atomic rename wav to %s: %w", outWAV, err)
	}
	return nil
}
