package asr

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/media"
)

// MacOSMLXBackend runs Apple Silicon native MLX / SenseVoice speech recognition
// (`sensevoice-asr`, `parakeet-mlx`, `mlx_whisper`, or `uvx mlx-whisper`) on
// Apple Unified Memory GPU for maximum speed and accuracy on darwin/arm64.
type MacOSMLXBackend struct {
	GOOS       string
	GOARCH     string
	ToolsDir   string
	LookPathFn func(string) (string, error)
	RunFn      CommandRunner
}

// NewMacOSMLXBackend creates an Apple Silicon MLX / SenseVoice backend.
func NewMacOSMLXBackend(toolsDir string) *MacOSMLXBackend {
	return &MacOSMLXBackend{
		GOOS:     runtime.GOOS,
		GOARCH:   runtime.GOARCH,
		ToolsDir: toolsDir,
	}
}

type mlxRunner struct {
	kind      string // sensevoice-asr, parakeet-mlx, mlx_whisper, uvx
	path      string
	installed bool
}

func (b *MacOSMLXBackend) goos() string {
	if b != nil && b.GOOS != "" {
		return b.GOOS
	}
	return runtime.GOOS
}

func (b *MacOSMLXBackend) goarch() string {
	if b != nil && b.GOARCH != "" {
		return b.GOARCH
	}
	return runtime.GOARCH
}

func (b *MacOSMLXBackend) run(ctx context.Context, name string, args []string, opts media.ExecOptions) (media.ExecResult, error) {
	if b != nil && b.RunFn != nil {
		return b.RunFn(ctx, name, args, opts)
	}
	return media.RunCommand(ctx, name, args, opts)
}

func (b *MacOSMLXBackend) detectRunner() mlxRunner {
	if b.goos() != "darwin" || b.goarch() != "arm64" {
		return mlxRunner{}
	}

	searchDirs := []string{}
	if b.ToolsDir != "" {
		searchDirs = append(searchDirs,
			filepath.Join(b.ToolsDir, "mlx"),
			filepath.Join(b.ToolsDir, "sensevoice-asr"),
			b.ToolsDir,
		)
	}
	if b.LookPathFn == nil {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			searchDirs = append(searchDirs, filepath.Join(home, ".local", "bin"))
		}
		searchDirs = append(searchDirs, "/opt/homebrew/bin", "/usr/local/bin")
	}

	directBins := []string{"sensevoice-asr", "parakeet-mlx", "mlx_whisper"}
	for _, bin := range directBins {
		if p := findBinaryInDirs(searchDirs, []string{bin}); p != "" {
			return mlxRunner{kind: bin, path: p, installed: true}
		}
		if p, err := lookPathOrDefault(b.LookPathFn, bin); err == nil && p != "" {
			return mlxRunner{kind: bin, path: p, installed: true}
		}
	}

	if p := findBinaryInDirs(searchDirs, []string{"uvx"}); p != "" {
		return mlxRunner{kind: "uvx", path: p, installed: true}
	}
	if p, err := lookPathOrDefault(b.LookPathFn, "uvx"); err == nil && p != "" {
		return mlxRunner{kind: "uvx", path: p, installed: true}
	}
	return mlxRunner{}
}

// Info reports availability and capabilities for Apple Silicon MLX / SenseVoice.
func (b *MacOSMLXBackend) Info(_ context.Context) contracts.ASREngineInfo {
	info := contracts.ASREngineInfo{
		ID:           EngineMacOSMLX,
		Name:         "Apple MLX / SenseVoice",
		Platform:     "darwin",
		Accelerator:  "Apple MLX",
		QualityTier:  "Best (Apple Silicon)",
		DefaultModel: "mlx-community/whisper-large-v3-turbo",
		Models: []string{
			"mlx-community/whisper-large-v3-turbo",
			"mlx-community/parakeet-tdt-0.6b-v2",
			"sensevoice-small",
		},
	}

	if b.goos() != "darwin" || b.goarch() != "arm64" {
		info.Detail = "Requires Apple Silicon macOS (darwin/arm64)."
		return info
	}

	r := b.detectRunner()
	switch r.kind {
	case "sensevoice-asr", "parakeet-mlx", "mlx_whisper":
		info.Available = true
		info.Installed = true
		info.Detail = fmt.Sprintf("Native Apple Silicon GPU via %s (%s).", r.kind, r.path)
	case "uvx":
		info.Available = true
		info.Installed = true
		info.Detail = fmt.Sprintf("Apple Silicon MLX ready via uvx mlx-whisper (%s).", r.path)
	default:
		info.Available = false
		info.Installed = false
		info.Detail = "Install sensevoice-asr, parakeet-mlx, or mlx_whisper (or uvx) to enable native Apple Silicon MLX."
	}
	return info
}

// Transcribe runs the detected Apple Silicon MLX / SenseVoice CLI and parses
// JSON, SRT, or plain-text output into normalized segments.
func (b *MacOSMLXBackend) Transcribe(ctx context.Context, wavPath string, opts TranscribeOptions, onProgress func(Progress)) (TranscribeResult, error) {
	if !isFile(wavPath) {
		return TranscribeResult{}, fmt.Errorf("audio file not found: %s", wavPath)
	}
	r := b.detectRunner()
	if r.kind == "" {
		return TranscribeResult{}, fmt.Errorf("macos-mlx runner not available on %s/%s (install sensevoice-asr, parakeet-mlx, mlx_whisper, or uvx)", b.goos(), b.goarch())
	}

	tmpDir, err := os.MkdirTemp("", "mediabrief-mlx-*")
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("create temp mlx output dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	emitProgress(onProgress, "preparing", 5, fmt.Sprintf("Launching %s on Apple Silicon", r.kind))

	model := opts.Model
	if model == "" {
		switch r.kind {
		case "sensevoice-asr":
			model = "sensevoice-small"
		case "parakeet-mlx":
			model = "mlx-community/parakeet-tdt-0.6b-v2"
		default:
			model = "mlx-community/whisper-large-v3-turbo"
		}
	}

	var bin string
	var args []string
	switch r.kind {
	case "sensevoice-asr":
		bin = r.path
		args = []string{wavPath, "--format", "json"}
		if opts.Language != "" && !strings.EqualFold(opts.Language, "auto") {
			args = append(args, "--language", opts.Language)
		}
	case "parakeet-mlx":
		bin = r.path
		args = []string{wavPath, "--output-dir", tmpDir, "--output-format", "json"}
		if opts.Model != "" {
			args = append(args, "--model", opts.Model)
		}
	case "mlx_whisper":
		bin = r.path
		args = []string{wavPath, "--model", model, "--output-dir", tmpDir, "--output-format", "json"}
		if opts.Language != "" && !strings.EqualFold(opts.Language, "auto") {
			args = append(args, "--language", opts.Language)
		}
		if opts.Prompt != "" {
			args = append(args, "--initial-prompt", opts.Prompt)
		}
	case "uvx":
		bin = r.path
		args = []string{"--from", "mlx-whisper", "mlx_whisper", wavPath, "--model", model, "--output-dir", tmpDir, "--output-format", "json"}
		if opts.Language != "" && !strings.EqualFold(opts.Language, "auto") {
			args = append(args, "--language", opts.Language)
		}
	}

	emitProgress(onProgress, "transcribing", 25, "Running Apple Silicon MLX inference")
	res, err := b.run(ctx, bin, args, media.ExecOptions{Timeout: 30 * time.Minute})
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("%s failed: %w", r.kind, err)
	}

	emitProgress(onProgress, "finalizing", 90, "Parsing MLX output")
	lang, segs, err := parseMLXOutput(tmpDir, res.Stdout)
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("parse %s output: %w", r.kind, err)
	}
	if lang == "" {
		lang = opts.Language
	}

	emitProgress(onProgress, "done", 100, "Transcription complete")
	return TranscribeResult{
		EngineID:    EngineMacOSMLX,
		Model:       model,
		Language:    lang,
		Segments:    segs,
		RawText:     BuildRawText(segs),
		DurationSec: maxSegmentEnd(segs),
	}, nil
}

type mlxJSONOutput struct {
	Language string `json:"language"`
	Text     string `json:"text"`
	Segments []struct {
		Start float64 `json:"start"`
		End   float64 `json:"end"`
		Text  string  `json:"text"`
	} `json:"segments"`
	Sentences []struct {
		Start float64 `json:"start"`
		End   float64 `json:"end"`
		Text  string  `json:"text"`
	} `json:"sentences"`
}

// ParseMLXOutputBytes parses JSON, SRT, or plain-text output produced by
// mlx_whisper, parakeet-mlx, or sensevoice-asr into normalized segments.
func ParseMLXOutputBytes(data []byte) (string, []contracts.Segment, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	if trimmed == "" {
		return "", nil, fmt.Errorf("empty MLX output")
	}

	if strings.HasPrefix(trimmed, "{") {
		var doc mlxJSONOutput
		if err := json.Unmarshal([]byte(trimmed), &doc); err == nil {
			var segs []contracts.Segment
			for _, s := range doc.Segments {
				t := strings.TrimSpace(s.Text)
				if t == "" {
					continue
				}
				segs = append(segs, contracts.Segment{Start: s.Start, End: s.End, Text: t})
			}
			if len(segs) == 0 {
				for _, s := range doc.Sentences {
					t := strings.TrimSpace(s.Text)
					if t == "" {
						continue
					}
					segs = append(segs, contracts.Segment{Start: s.Start, End: s.End, Text: t})
				}
			}
			if len(segs) == 0 && strings.TrimSpace(doc.Text) != "" {
				segs = append(segs, contracts.Segment{Text: strings.TrimSpace(doc.Text)})
			}
			return strings.TrimSpace(doc.Language), segs, nil
		}
	}

	if strings.Contains(trimmed, "-->") {
		segs, err := media.ParseSRT([]byte(trimmed))
		if err == nil && len(segs) > 0 {
			return "", segs, nil
		}
	}

	// Plain-text fallback
	var segs []contracts.Segment
	for _, line := range strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t != "" {
			segs = append(segs, contracts.Segment{Text: t})
		}
	}
	return "", segs, nil
}

func parseMLXOutput(outDir, stdout string) (string, []contracts.Segment, error) {
	// Prefer JSON or SRT files written to outDir, falling back to stdout.
	entries, err := os.ReadDir(outDir)
	if err == nil {
		for _, ext := range []string{".json", ".srt", ".vtt", ".txt"} {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				if strings.EqualFold(filepath.Ext(e.Name()), ext) {
					data, rerr := os.ReadFile(filepath.Join(outDir, e.Name()))
					if rerr != nil {
						return "", nil, rerr
					}
					if ext == ".vtt" {
						segs, perr := media.ParseVTT(data)
						return "", segs, perr
					}
					return ParseMLXOutputBytes(data)
				}
			}
		}
	}
	return ParseMLXOutputBytes([]byte(stdout))
}
