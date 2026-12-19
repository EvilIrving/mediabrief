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

type MacOSWhisperCoreMLBackend struct {
	GOOS       string
	GOARCH     string
	ToolsDir   string
	Models     *ModelManager
	LookPathFn func(string) (string, error)
	RunFn      CommandRunner
}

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

func isCrispASRBinary(binPath string) bool {
	return strings.Contains(strings.ToLower(filepath.Base(binPath)), "crispasr")
}

func defaultModelForBinary(binPath string) string {
	if binPath != "" && !isCrispASRBinary(binPath) {
		return ModelLargeV3TurboQ5
	}
	return DefaultPrimaryModel
}

func supportedModelsForBinary(models *ModelManager, binPath string) []string {
	if binPath != "" && !isCrispASRBinary(binPath) {
		return models.WhisperOnlyModelIDs()
	}
	return models.ModelIDs()
}

func (b *MacOSWhisperCoreMLBackend) findBinary() string {
	if b.goos() != "darwin" {
		return ""
	}
	dirs := []string{}
	if b.ToolsDir != "" {
		dirs = append(dirs,
			filepath.Join(b.ToolsDir, "crispasr"),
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
	names := []string{"crispasr", "whisper-cli", "whisper-cpp"}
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

func (b *MacOSWhisperCoreMLBackend) Info(_ context.Context) contracts.ASREngineInfo {
	accel := "CoreML+Metal"
	if b.goarch() == "amd64" {
		accel = "Metal GPU"
	}
	bin := b.findBinary()
	info := contracts.ASREngineInfo{
		ID:           EngineMacOSWhisperCoreML,
		Name:         "CrispASR / Whisper.cpp (Metal)",
		Platform:     "darwin",
		Accelerator:  accel,
		QualityTier:  "Best (Zero-Python macOS)",
		DefaultModel: defaultModelForBinary(bin),
		Models:       supportedModelsForBinary(b.models(), bin),
	}

	if b.goos() != "darwin" {
		info.Detail = "Available on macOS only."
		return info
	}

	if bin == "" {
		info.Available = false
		info.Installed = false
		if b.ToolsDir != "" {
			info.Detail = fmt.Sprintf("crispasr / whisper-cli not found in %s or system PATH.", b.ToolsDir)
		} else {
			info.Detail = "crispasr / whisper-cli not found."
		}
		return info
	}

	info.Available = true
	info.Installed = true
	if b.models().HasAnyInstalled() {
		info.Detail = fmt.Sprintf("Ready with %s acceleration (%s).", accel, bin)
	} else {
		info.Detail = fmt.Sprintf("%s found (%s); ASR model downloads on first run.", filepath.Base(bin), bin)
	}
	return info
}

func (b *MacOSWhisperCoreMLBackend) Transcribe(ctx context.Context, wavPath string, opts TranscribeOptions, onProgress func(Progress)) (TranscribeResult, error) {
	if !isFile(wavPath) {
		return TranscribeResult{}, fmt.Errorf("wav file not found: %s", wavPath)
	}
	bin := b.findBinary()
	if bin == "" {
		return TranscribeResult{}, fmt.Errorf("crispasr / whisper-cli binary not found on macOS")
	}

	modelID := strings.TrimSpace(opts.Model)
	if modelID == "" {
		modelID = defaultModelForBinary(bin)
	}
	spec, hasSpec := b.models().LookupSpec(modelID)
	if hasSpec && spec.RequiresCrisp && !isCrispASRBinary(bin) {
		modelID = ModelLargeV3TurboQ5
		spec, hasSpec = b.models().LookupSpec(modelID)
	}

	emitProgress(onProgress, "loading_model", 5, fmt.Sprintf("Preparing ASR model %s", modelID))
	modelPath, ok := b.models().ResolvePath(modelID)
	if !ok {
		return TranscribeResult{}, fmt.Errorf("ASR model %q is not installed at %s (download via ModelManager.Ensure)", modelID, modelPath)
	}

	return runNativeASRCLI(ctx, b.run, b.models(), EngineMacOSWhisperCoreML, bin, modelID, spec, hasSpec, modelPath, wavPath, opts, nil, onProgress)
}

func runNativeASRCLI(
	ctx context.Context,
	runner CommandRunner,
	models *ModelManager,
	engineID, bin, modelID string,
	spec ModelSpec,
	hasSpec bool,
	modelPath, wavPath string,
	opts TranscribeOptions,
	extraFlags []string,
	onProgress func(Progress),
) (TranscribeResult, error) {
	tmpDir, err := os.MkdirTemp("", "mediabrief-whisper-*")
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("create temp whisper dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	isCrisp := isCrispASRBinary(bin)
	backendName := strings.TrimSpace(spec.Backend)
	if !hasSpec || backendName == "" {
		if strings.HasSuffix(strings.ToLower(modelPath), ".bin") {
			backendName = "whisper"
		}
	}

	outPrefix := filepath.Join(tmpDir, "transcript")
	var args []string
	if isCrisp && backendName != "" {
		args = append(args, "--backend", backendName)
	}
	args = append(args,
		"-m", modelPath,
		"-f", wavPath,
		"-oj",
		"-of", outPrefix,
	)

	if isCrisp {
		if vadPath, ok := models.ResolveVADPath(); ok {
			args = append(args, "--vad", "-vm", vadPath, "-ck", "8", "-vmsd", "12", "-sp")
		}
		if backendName == "whisper" {
			args = append(args, "-pp", "-mc", "0", "-nth", "0.65")
		}
	} else {
		args = append(args, "-pp", "-mc", "0", "-nth", "0.65")
	}

	if opts.Language != "" && !strings.EqualFold(opts.Language, "auto") {
		args = append(args, "-l", opts.Language)
	} else {
		args = append(args, "-l", "auto")
	}
	if opts.Threads > 0 {
		args = append(args, "-t", strconv.Itoa(opts.Threads))
	}
	prompt := strings.TrimSpace(opts.Prompt)
	if prompt == "" && backendName == "whisper" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(opts.Language)), "zh") {
		prompt = "以下是普通话的句子。"
	}
	if prompt != "" && (!isCrisp || backendName == "whisper") {
		args = append(args, "--prompt", prompt)
	}
	if opts.TranslateToEnglish && (!isCrisp || backendName == "whisper") {
		args = append(args, "-tr")
	}
	if len(extraFlags) > 0 {
		args = append(args, extraFlags...)
	}

	var execEnv []string
	if isCrisp && backendName == "xasr" {
		execEnv = append(os.Environ(), "CRISPASR_XASR_CHUNK_MS=1920")
	}

	binName := filepath.Base(bin)
	emitProgress(onProgress, "transcribing", 10, fmt.Sprintf("Running %s transcription", binName))
	_, err = runner(ctx, bin, args, media.ExecOptions{
		Env:     execEnv,
		Timeout: 45 * time.Minute,
		OnStderrLine: func(line string) {
			if pct, ok := parseWhisperProgressLine(line); ok {
				scaled := 10.0 + pct*0.85
				emitProgress(onProgress, "transcribing", scaled, fmt.Sprintf("Transcribing (%.0f%%)", pct))
			}
		},
	})
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("%s (%s) failed: %w", binName, engineID, err)
	}

	emitProgress(onProgress, "finalizing", 96, fmt.Sprintf("Parsing %s JSON output", binName))
	jsonPath := outPrefix + ".json"
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("read %s JSON output %s: %w", binName, jsonPath, err)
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
