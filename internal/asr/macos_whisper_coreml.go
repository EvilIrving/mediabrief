package asr

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/media"
)

// MacOSWhisperCoreMLBackend is the Zero-Python built-in local ASR default on
// macOS, executing `whisper-cli` with CoreML Apple Neural Engine + Metal GPU
// acceleration and GGML Whisper models.
type MacOSWhisperCoreMLBackend struct {
	GOOS       string
	GOARCH     string
	ToolsDir   string
	Models     *ModelManager
	LookPathFn func(string) (string, error)
	RunFn      CommandRunner
}

// NewMacOSWhisperCoreMLBackend creates a macOS whisper-cli CoreML + Metal backend.
func NewMacOSWhisperCoreMLBackend(toolsDir string, models *ModelManager) *MacOSWhisperCoreMLBackend {
	if models == nil {
		models = NewModelManager("")
	}
	return &MacOSWhisperCoreMLBackend{
		GOOS:     runtime.GOOS,
		GOARCH:   runtime.GOARCH,
		ToolsDir: toolsDir,
		Models:   models,
	}
}

func (b *MacOSWhisperCoreMLBackend) goos() string {
	if b != nil && b.GOOS != "" {
		return b.GOOS
	}
	return runtime.GOOS
}

func (b *MacOSWhisperCoreMLBackend) goarch() string {
	if b != nil && b.GOARCH != "" {
		return b.GOARCH
	}
	return runtime.GOARCH
}

func (b *MacOSWhisperCoreMLBackend) models() *ModelManager {
	if b != nil && b.Models != nil {
		return b.Models
	}
	return NewModelManager("")
}

func (b *MacOSWhisperCoreMLBackend) run(ctx context.Context, name string, args []string, opts media.ExecOptions) (media.ExecResult, error) {
	if b != nil && b.RunFn != nil {
		return b.RunFn(ctx, name, args, opts)
	}
	return media.RunCommand(ctx, name, args, opts)
}

func (b *MacOSWhisperCoreMLBackend) findBinary() string {
	if b.goos() != "darwin" {
		return ""
	}
	dirs := []string{}
	if b.ToolsDir != "" {
		dirs = append(dirs,
			filepath.Join(b.ToolsDir, "whisper-cli"),
			filepath.Join(b.ToolsDir, "whisper-cpp"),
			b.ToolsDir,
		)
	}
	if b.LookPathFn == nil {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dirs = append(dirs, filepath.Join(home, ".local", "bin"))
		}
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	names := []string{"whisper-cli", "whisper-cpp"}
	if p := findBinaryInDirs(dirs, names); p != "" {
		return p
	}
	for _, n := range names {
		if p, err := lookPathOrDefault(b.LookPathFn, n); err == nil && p != "" {
			return p
		}
	}
	return ""
}

// Info reports availability, acceleration, and model options for macOS whisper-cli.
func (b *MacOSWhisperCoreMLBackend) Info(_ context.Context) contracts.ASREngineInfo {
	accel := "CoreML+Metal"
	if b.goarch() == "amd64" {
		accel = "Metal GPU"
	}
	info := contracts.ASREngineInfo{
		ID:           EngineMacOSWhisperCoreML,
		Name:         "Whisper.cpp (CoreML + Metal)",
		Platform:     "darwin",
		Accelerator:  accel,
		QualityTier:  "Best (Zero-Python macOS)",
		DefaultModel: ModelLargeV3TurboQ5,
		Models:       b.models().ModelIDs(),
	}

	if b.goos() != "darwin" {
		info.Detail = "Available on macOS only."
		return info
	}

	bin := b.findBinary()
	if bin == "" {
		info.Available = false
		info.Installed = false
		if b.ToolsDir != "" {
			info.Detail = fmt.Sprintf("whisper-cli not found in %s or system PATH.", b.ToolsDir)
		} else {
			info.Detail = "whisper-cli not found."
		}
		return info
	}

	info.Available = true
	info.Installed = true
	if b.models().HasAnyInstalled() {
		info.Detail = fmt.Sprintf("Ready with %s acceleration (%s).", accel, bin)
	} else {
		info.Detail = fmt.Sprintf("whisper-cli found (%s); GGML model downloads on first run.", bin)
	}
	return info
}

// Transcribe runs `whisper-cli -oj` on wavPath with CoreML + Metal acceleration.
func (b *MacOSWhisperCoreMLBackend) Transcribe(ctx context.Context, wavPath string, opts TranscribeOptions, onProgress func(Progress)) (TranscribeResult, error) {
	if !isFile(wavPath) {
		return TranscribeResult{}, fmt.Errorf("wav file not found: %s", wavPath)
	}
	bin := b.findBinary()
	if bin == "" {
		return TranscribeResult{}, fmt.Errorf("whisper-cli binary not found on macOS")
	}

	modelID := opts.Model
	if modelID == "" {
		modelID = ModelLargeV3TurboQ5
	}
	emitProgress(onProgress, "loading_model", 5, fmt.Sprintf("Preparing GGML model %s", modelID))
	modelPath, ok := b.models().ResolvePath(modelID)
	if !ok {
		return TranscribeResult{}, fmt.Errorf("GGML model %q is not installed at %s (download via ModelManager.Ensure)", modelID, modelPath)
	}

	return runWhisperCLI(ctx, b.run, EngineMacOSWhisperCoreML, bin, modelID, modelPath, wavPath, opts, nil, onProgress)
}

func runWhisperCLI(
	ctx context.Context,
	runner CommandRunner,
	engineID, bin, modelID, modelPath, wavPath string,
	opts TranscribeOptions,
	extraFlags []string,
	onProgress func(Progress),
) (TranscribeResult, error) {
	tmpDir, err := os.MkdirTemp("", "mediabrief-whisper-*")
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("create temp whisper dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	outPrefix := filepath.Join(tmpDir, "transcript")
	args := []string{
		"-m", modelPath,
		"-f", wavPath,
		"-oj",
		"-of", outPrefix,
		"-pp",
	}
	if opts.Language != "" && !strings.EqualFold(opts.Language, "auto") {
		args = append(args, "-l", opts.Language)
	} else {
		args = append(args, "-l", "auto")
	}
	if opts.Threads > 0 {
		args = append(args, "-t", strconv.Itoa(opts.Threads))
	}
	if opts.Prompt != "" {
		args = append(args, "--prompt", opts.Prompt)
	}
	if opts.TranslateToEnglish {
		args = append(args, "-tr")
	}
	if len(extraFlags) > 0 {
		args = append(args, extraFlags...)
	}

	emitProgress(onProgress, "transcribing", 10, "Running whisper-cli transcription")
	_, err = runner(ctx, bin, args, media.ExecOptions{
		Timeout: 45 * time.Minute,
		OnStderrLine: func(line string) {
			if pct, ok := parseWhisperProgressLine(line); ok {
				scaled := 10.0 + pct*0.85
				emitProgress(onProgress, "transcribing", scaled, fmt.Sprintf("Transcribing (%.0f%%)", pct))
			}
		},
	})
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("whisper-cli (%s) failed: %w", engineID, err)
	}

	emitProgress(onProgress, "finalizing", 96, "Parsing whisper-cli JSON output")
	jsonPath := outPrefix + ".json"
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("read whisper-cli JSON output %s: %w", jsonPath, err)
	}

	lang, segs, err := ParseWhisperCLIJSON(data)
	if err != nil {
		return TranscribeResult{}, err
	}
	if lang == "" && opts.Language != "" && !strings.EqualFold(opts.Language, "auto") {
		lang = opts.Language
	}

	emitProgress(onProgress, "done", 100, "Transcription complete")
	return TranscribeResult{
		EngineID:    engineID,
		Model:       modelID,
		Language:    lang,
		Segments:    segs,
		RawText:     BuildRawText(segs),
		DurationSec: maxSegmentEnd(segs),
	}, nil
}
