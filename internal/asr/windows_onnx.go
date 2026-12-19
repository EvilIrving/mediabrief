package asr

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/media"
)

const (
	ModelSenseVoiceONNX = "sensevoice-small-onnx"
	ModelParaformerONNX = "paraformer-zh-en-onnx"
)

// WindowsONNXDirectMLBackend wraps `sherpa-onnx` CLI with DirectML acceleration
// for SenseVoice and Paraformer models — delivering top bilingual Chinese +
// English accuracy and speed on Windows laptops and desktops.
type WindowsONNXDirectMLBackend struct {
	GOOS       string
	GOARCH     string
	ToolsDir   string
	ModelsDir  string
	LookPathFn func(string) (string, error)
	RunFn      CommandRunner
}

// NewWindowsONNXDirectMLBackend creates a Windows DirectML / sherpa-onnx backend.
func NewWindowsONNXDirectMLBackend(toolsDir, modelsDir string) *WindowsONNXDirectMLBackend {
	if modelsDir == "" {
		modelsDir = DefaultModelsDir()
	}
	return &WindowsONNXDirectMLBackend{
		GOOS:      runtime.GOOS,
		GOARCH:    runtime.GOARCH,
		ToolsDir:  toolsDir,
		ModelsDir: modelsDir,
	}
}

func (b *WindowsONNXDirectMLBackend) goos() string {
	if b != nil && b.GOOS != "" {
		return b.GOOS
	}
	return runtime.GOOS
}

func (b *WindowsONNXDirectMLBackend) modelsDir() string {
	if b != nil && b.ModelsDir != "" {
		return b.ModelsDir
	}
	return DefaultModelsDir()
}

func (b *WindowsONNXDirectMLBackend) run(ctx context.Context, name string, args []string, opts media.ExecOptions) (media.ExecResult, error) {
	if b != nil && b.RunFn != nil {
		return b.RunFn(ctx, name, args, opts)
	}
	return media.RunCommand(ctx, name, args, opts)
}

func (b *WindowsONNXDirectMLBackend) findBinary() string {
	if b.goos() != "windows" {
		return ""
	}
	names := []string{"sherpa-onnx-offline.exe", "sherpa-onnx-cli.exe", "sherpa-onnx-offline"}
	if b.ToolsDir != "" {
		if p := findBinaryInDirs([]string{
			filepath.Join(b.ToolsDir, "sherpa-onnx"),
			filepath.Join(b.ToolsDir, "onnx"),
			b.ToolsDir,
		}, names); p != "" {
			return p
		}
	}
	for _, n := range names {
		if p, err := lookPathOrDefault(b.LookPathFn, n); err == nil && p != "" {
			return p
		}
	}
	return ""
}

func (b *WindowsONNXDirectMLBackend) resolveONNXModelFiles(modelID string) (modelFile, tokensFile string, isSenseVoice bool, ok bool) {
	if modelID == "" {
		modelID = ModelSenseVoiceONNX
	}
	isSenseVoice = !strings.Contains(strings.ToLower(modelID), "paraformer")
	modelDir := filepath.Join(b.modelsDir(), "sherpa-onnx", modelID)
	for _, name := range []string{"model.int8.onnx", "model.onnx"} {
		cand := filepath.Join(modelDir, name)
		if isFile(cand) {
			modelFile = cand
			break
		}
	}
	tok := filepath.Join(modelDir, "tokens.txt")
	if isFile(tok) {
		tokensFile = tok
	}
	return modelFile, tokensFile, isSenseVoice, modelFile != "" && tokensFile != ""
}

// Info reports DirectML / sherpa-onnx availability on Windows.
func (b *WindowsONNXDirectMLBackend) Info(_ context.Context) contracts.ASREngineInfo {
	info := contracts.ASREngineInfo{
		ID:           EngineWindowsONNXDirectML,
		Name:         "Sherpa-ONNX (DirectML SenseVoice)",
		Platform:     "windows",
		Accelerator:  "DirectML",
		QualityTier:  "Fast Bilingual",
		DefaultModel: ModelSenseVoiceONNX,
		Models:       []string{ModelSenseVoiceONNX, ModelParaformerONNX},
	}

	if b.goos() != "windows" {
		info.Detail = "Available on Windows via DirectML / sherpa-onnx."
		return info
	}

	bin := b.findBinary()
	if bin == "" {
		info.Available = false
		info.Installed = false
		if b.ToolsDir != "" {
			info.Detail = fmt.Sprintf("sherpa-onnx-offline.exe not found in %s or system PATH.", b.ToolsDir)
		} else {
			info.Detail = "sherpa-onnx-offline.exe not found."
		}
		return info
	}

	info.Available = true
	info.Installed = true
	info.Detail = fmt.Sprintf("DirectML ONNX SenseVoice/Paraformer ready (%s).", bin)
	return info
}

// Transcribe invokes sherpa-onnx-offline with DirectML acceleration (falling
// back to CPU if DirectML provider initialization fails).
func (b *WindowsONNXDirectMLBackend) Transcribe(ctx context.Context, wavPath string, opts TranscribeOptions, onProgress func(Progress)) (TranscribeResult, error) {
	if !isFile(wavPath) {
		return TranscribeResult{}, fmt.Errorf("wav file not found: %s", wavPath)
	}
	bin := b.findBinary()
	if bin == "" {
		return TranscribeResult{}, fmt.Errorf("sherpa-onnx-offline.exe not installed")
	}

	modelID := opts.Model
	if modelID == "" {
		modelID = ModelSenseVoiceONNX
	}
	modelFile, tokensFile, isSenseVoice, ok := b.resolveONNXModelFiles(modelID)
	if !ok {
		return TranscribeResult{}, fmt.Errorf("ONNX model %q not found under %s", modelID, filepath.Join(b.modelsDir(), "sherpa-onnx", modelID))
	}

	buildArgs := func(provider string) []string {
		args := []string{
			"--tokens=" + tokensFile,
			"--provider=" + provider,
		}
		if isSenseVoice {
			args = append(args,
				"--sense-voice-model="+modelFile,
				"--sense-voice-use-itn=true",
			)
			if opts.Language != "" && !strings.EqualFold(opts.Language, "auto") {
				args = append(args, "--sense-voice-language="+opts.Language)
			}
		} else {
			args = append(args, "--paraformer="+modelFile)
		}
		if opts.Threads > 0 {
			args = append(args, "--num-threads="+strconv.Itoa(opts.Threads))
		}
		args = append(args, wavPath)
		return args
	}

	emitProgress(onProgress, "transcribing", 20, "Running DirectML ONNX bilingual ASR")
	res, err := b.run(ctx, bin, buildArgs("directml"), media.ExecOptions{Timeout: 30 * time.Minute})
	if err != nil && ctx.Err() == nil && isDirectMLError(err) {
		emitProgress(onProgress, "transcribing", 25, "DirectML unavailable; falling back to CPU ONNX")
		res, err = b.run(ctx, bin, buildArgs("cpu"), media.ExecOptions{Timeout: 30 * time.Minute})
	}
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("sherpa-onnx failed: %w", err)
	}

	emitProgress(onProgress, "finalizing", 92, "Parsing sherpa-onnx output")
	segs, lang := ParseSherpaONNXOutput(res.Stdout + "\n" + res.Stderr)
	if lang == "" && opts.Language != "" && !strings.EqualFold(opts.Language, "auto") {
		lang = opts.Language
	}

	emitProgress(onProgress, "done", 100, "Transcription complete")
	return TranscribeResult{
		EngineID:    EngineWindowsONNXDirectML,
		Model:       modelID,
		Language:    lang,
		Segments:    segs,
		RawText:     BuildRawText(segs),
		DurationSec: maxSegmentEnd(segs),
	}, nil
}

type sherpaJSONLine struct {
	Text       string    `json:"text"`
	Lang       string    `json:"lang"`
	Timestamps []float64 `json:"timestamps"`
	StartTime  float64   `json:"start_time"`
}

// ParseSherpaONNXOutput extracts segments and detected language from
// sherpa-onnx-offline JSON output lines (or plain text fallback).
func ParseSherpaONNXOutput(output string) ([]contracts.Segment, string) {
	var segs []contracts.Segment
	var detectedLang string

	for _, rawLine := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "{") || !strings.HasSuffix(line, "}") {
			continue
		}
		var item sherpaJSONLine
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			continue
		}
		text := strings.TrimSpace(item.Text)
		if text == "" {
			continue
		}
		if detectedLang == "" && item.Lang != "" {
			detectedLang = strings.Trim(strings.TrimSpace(item.Lang), "<|>")
		}
		start := item.StartTime
		end := start
		if len(item.Timestamps) > 0 {
			if start == 0 {
				start = item.Timestamps[0]
			}
			end = item.Timestamps[len(item.Timestamps)-1]
		}
		if end < start {
			end = start
		}
		segs = append(segs, contracts.Segment{
			Start: start,
			End:   end,
			Text:  text,
		})
	}
	return segs, detectedLang
}

func isDirectMLError(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "directml") || strings.Contains(low, "dml") || strings.Contains(low, "provider")
}
