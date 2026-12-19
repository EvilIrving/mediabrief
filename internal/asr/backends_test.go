package asr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/EvilIrving/mediabrief/internal/media"
)

func TestParseWhisperCLIJSON(t *testing.T) {
	raw := `{
		"result": { "language": "zh" },
		"transcription": [
			{
				"timestamps": { "from": "00:00:00,000", "to": "00:00:02,500" },
				"offsets": { "from": 0, "to": 2500 },
				"text": " 大家好，欢迎使用 MediaBrief。"
			},
			{
				"timestamps": { "from": "00:00:02,500", "to": "00:00:03,000" },
				"offsets": { "from": 2500, "to": 3000 },
				"text": "[BLANK_AUDIO]"
			},
			{
				"timestamps": { "from": "00:00:03,200", "to": "00:00:06,400" },
				"text": " Fallback clock timestamps work too."
			}
		]
	}`

	lang, segs, err := ParseWhisperCLIJSON([]byte(raw))
	if err != nil {
		t.Fatalf("ParseWhisperCLIJSON error: %v", err)
	}
	if lang != "zh" {
		t.Errorf("lang = %q, want zh", lang)
	}
	if len(segs) != 2 {
		t.Fatalf("expected 2 non-blank segments, got %d: %+v", len(segs), segs)
	}
	if segs[0].Start != 0 || segs[0].End != 2.5 || segs[0].Text != "大家好，欢迎使用 MediaBrief。" {
		t.Errorf("unexpected segs[0]: %+v", segs[0])
	}
	if segs[1].Start != 3.2 || segs[1].End != 6.4 || segs[1].Text != "Fallback clock timestamps work too." {
		t.Errorf("unexpected segs[1]: %+v", segs[1])
	}
}

func TestMacOSWhisperCoreMLBackend_Transcribe(t *testing.T) {
	toolsDir := t.TempDir()
	modelsDir := t.TempDir()
	wavPath := filepath.Join(t.TempDir(), "sample.wav")
	touchFile(t, wavPath)
	touchFile(t, filepath.Join(toolsDir, "whisper-cli", "whisper-cli"))
	touchFile(t, filepath.Join(modelsDir, "ggml-large-v3-turbo-q5_0.bin"))

	var gotArgs []string
	var progressStages []string
	backend := &MacOSWhisperCoreMLBackend{
		GOOS:       "darwin",
		GOARCH:     "arm64",
		ToolsDir:   toolsDir,
		Models:     NewModelManager(modelsDir),
		LookPathFn: noPath,
		RunFn: func(_ context.Context, _ string, args []string, opts media.ExecOptions) (media.ExecResult, error) {
			gotArgs = append([]string(nil), args...)
			if opts.OnStderrLine != nil {
				opts.OnStderrLine("whisper_print_progress_callback: progress =  50%")
			}
			var outPrefix string
			for i := 0; i < len(args)-1; i++ {
				if args[i] == "-of" {
					outPrefix = args[i+1]
				}
			}
			jsonOut := `{"result":{"language":"en"},"transcription":[{"offsets":{"from":0,"to":1800},"text":" Hello Apple Neural Engine."}]}`
			if err := os.WriteFile(outPrefix+".json", []byte(jsonOut), 0o644); err != nil {
				return media.ExecResult{}, err
			}
			return media.ExecResult{}, nil
		},
	}

	res, err := backend.Transcribe(context.Background(), wavPath, TranscribeOptions{Language: "en", Threads: 4}, func(p Progress) {
		progressStages = append(progressStages, p.Stage)
	})
	if err != nil {
		t.Fatalf("Transcribe error: %v", err)
	}
	if res.EngineID != EngineMacOSWhisperCoreML || res.Language != "en" || res.RawText != "Hello Apple Neural Engine." {
		t.Errorf("unexpected TranscribeResult: %+v", res)
	}
	joinedArgs := strings.Join(gotArgs, " ")
	if !strings.Contains(joinedArgs, "-oj") || !strings.Contains(joinedArgs, "-t 4") {
		t.Errorf("missing expected whisper-cli flags in %q", joinedArgs)
	}
	if !strings.Contains(strings.Join(progressStages, ","), "transcribing") {
		t.Errorf("expected transcribing progress callback, got %v", progressStages)
	}
}

func TestMacOSMLXBackend_TranscribeJSONAndSRT(t *testing.T) {
	wavPath := filepath.Join(t.TempDir(), "audio.wav")
	touchFile(t, wavPath)

	// 1. mlx_whisper JSON output file
	b1 := &MacOSMLXBackend{
		GOOS:   "darwin",
		GOARCH: "arm64",
		LookPathFn: func(name string) (string, error) {
			if name == "mlx_whisper" {
				return "/opt/homebrew/bin/mlx_whisper", nil
			}
			return "", errors.New("not found")
		},
		RunFn: func(_ context.Context, _ string, args []string, _ media.ExecOptions) (media.ExecResult, error) {
			var outDir string
			for i := 0; i < len(args)-1; i++ {
				if args[i] == "--output-dir" {
					outDir = args[i+1]
				}
			}
			payload := `{"language":"zh","segments":[{"start":0.0,"end":2.2,"text":"苹果芯片 MLX 极速转写"}]}`
			if err := os.WriteFile(filepath.Join(outDir, "audio.json"), []byte(payload), 0o644); err != nil {
				return media.ExecResult{}, err
			}
			return media.ExecResult{}, nil
		},
	}
	res1, err := b1.Transcribe(context.Background(), wavPath, TranscribeOptions{}, nil)
	if err != nil {
		t.Fatalf("mlx_whisper Transcribe error: %v", err)
	}
	if res1.EngineID != EngineMacOSMLX || res1.Language != "zh" || res1.RawText != "苹果芯片 MLX 极速转写" {
		t.Errorf("unexpected MLX result: %+v", res1)
	}

	// 2. SRT & plain text parser sanity
	_, srtSegs, err := ParseMLXOutputBytes([]byte("1\n00:00:00,000 --> 00:00:01,500\nHello SRT\n"))
	if err != nil || len(srtSegs) != 1 || srtSegs[0].Text != "Hello SRT" {
		t.Errorf("ParseMLXOutputBytes SRT failed: segs=%+v err=%v", srtSegs, err)
	}
}

func TestWindowsWhisperVulkanBackend_AutoAVX2Fallback(t *testing.T) {
	toolsDir := t.TempDir()
	modelsDir := t.TempDir()
	wavPath := filepath.Join(t.TempDir(), "win.wav")
	touchFile(t, wavPath)
	touchFile(t, filepath.Join(toolsDir, "whisper-vulkan", "whisper-cli.exe"))
	touchFile(t, filepath.Join(modelsDir, "ggml-small-q5_0.bin"))

	attempts := 0
	sawNoGPUFlag := false
	backend := &WindowsWhisperVulkanBackend{
		GOOS:       "windows",
		GOARCH:     "amd64",
		ToolsDir:   toolsDir,
		Models:     NewModelManager(modelsDir),
		LookPathFn: noPath,
		RunFn: func(_ context.Context, _ string, args []string, _ media.ExecOptions) (media.ExecResult, error) {
			attempts++
			if attempts == 1 {
				return media.ExecResult{Stderr: "ggml_vulkan: failed to initialize GPU"}, errors.New("whisper-cli failed: vulkan init error")
			}
			for _, a := range args {
				if a == "-ng" {
					sawNoGPUFlag = true
				}
			}
			var outPrefix string
			for i := 0; i < len(args)-1; i++ {
				if args[i] == "-of" {
					outPrefix = args[i+1]
				}
			}
			_ = os.WriteFile(outPrefix+".json", []byte(`{"result":{"language":"en"},"transcription":[{"offsets":{"from":0,"to":1000},"text":"AVX2 fallback succeeded"}]}`), 0o644)
			return media.ExecResult{}, nil
		},
	}

	res, err := backend.Transcribe(context.Background(), wavPath, TranscribeOptions{Model: ModelSmallQ5}, nil)
	if err != nil {
		t.Fatalf("Transcribe with AVX2 fallback failed: %v", err)
	}
	if attempts != 2 || !sawNoGPUFlag {
		t.Errorf("expected 2 attempts with -ng fallback, got attempts=%d sawNoGPUFlag=%v", attempts, sawNoGPUFlag)
	}
	if res.RawText != "AVX2 fallback succeeded" {
		t.Errorf("unexpected RawText: %q", res.RawText)
	}
}

func TestWindowsONNXDirectMLBackend_TranscribeAndFallback(t *testing.T) {
	toolsDir := t.TempDir()
	modelsDir := t.TempDir()
	wavPath := filepath.Join(t.TempDir(), "bilingual.wav")
	touchFile(t, wavPath)
	touchFile(t, filepath.Join(toolsDir, "sherpa-onnx", "sherpa-onnx-offline.exe"))
	touchFile(t, filepath.Join(modelsDir, "sherpa-onnx", ModelSenseVoiceONNX, "model.int8.onnx"))
	touchFile(t, filepath.Join(modelsDir, "sherpa-onnx", ModelSenseVoiceONNX, "tokens.txt"))

	attempts := 0
	var providers []string
	backend := &WindowsONNXDirectMLBackend{
		GOOS:       "windows",
		GOARCH:     "amd64",
		ToolsDir:   toolsDir,
		ModelsDir:  modelsDir,
		LookPathFn: noPath,
		RunFn: func(_ context.Context, _ string, args []string, _ media.ExecOptions) (media.ExecResult, error) {
			attempts++
			for _, a := range args {
				if strings.HasPrefix(a, "--provider=") {
					providers = append(providers, strings.TrimPrefix(a, "--provider="))
				}
			}
			if attempts == 1 {
				return media.ExecResult{}, errors.New("DirectML provider init failed")
			}
			return media.ExecResult{
				Stdout: `{"text":"中英双语 SenseVoice 测试","lang":"<|zh|>","timestamps":[0.12, 2.45]}`,
			}, nil
		},
	}

	res, err := backend.Transcribe(context.Background(), wavPath, TranscribeOptions{}, nil)
	if err != nil {
		t.Fatalf("WindowsONNXDirectMLBackend.Transcribe error: %v", err)
	}
	if len(providers) != 2 || providers[0] != "directml" || providers[1] != "cpu" {
		t.Errorf("expected [directml, cpu] fallback sequence, got %v", providers)
	}
	if res.Language != "zh" || res.RawText != "中英双语 SenseVoice 测试" || len(res.Segments) != 1 || res.Segments[0].End != 2.45 {
		t.Errorf("unexpected ONNX result: %+v", res)
	}
}

func TestMacOSMLXBackend_Info_UVXAndLocalBin(t *testing.T) {
	ctx := context.Background()

	// 1. uvx on Apple Silicon is directly executable on demand -> Available=true, Installed=true.
	uvxBackend := &MacOSMLXBackend{
		GOOS:     "darwin",
		GOARCH:   "arm64",
		ToolsDir: t.TempDir(),
		LookPathFn: func(name string) (string, error) {
			if name == "uvx" {
				return "/opt/homebrew/bin/uvx", nil
			}
			return "", errors.New("not found")
		},
	}
	uvxInfo := uvxBackend.Info(ctx)
	if !uvxInfo.Available || !uvxInfo.Installed {
		t.Fatalf("expected uvx on darwin/arm64 to report Available=true and Installed=true, got %+v", uvxInfo)
	}

	// 2. Direct binary installed under ~/.local/bin is discovered when LookPathFn is nil.
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("PATH", "")

	localBinPath := filepath.Join(fakeHome, ".local", "bin", "sensevoice-asr")
	touchFile(t, localBinPath)

	localBinBackend := &MacOSMLXBackend{
		GOOS:     "darwin",
		GOARCH:   "arm64",
		ToolsDir: t.TempDir(),
	}
	localInfo := localBinBackend.Info(ctx)
	if !localInfo.Available || !localInfo.Installed {
		t.Fatalf("expected ~/.local/bin/sensevoice-asr to report Available=true and Installed=true, got %+v", localInfo)
	}
	if !strings.Contains(localInfo.Detail, localBinPath) {
		t.Errorf("expected Detail to reference %q, got %q", localBinPath, localInfo.Detail)
	}
}

func TestLocalBackends_Info_NoStaleMediaBriefPath(t *testing.T) {
	ctx := context.Background()
	customTools := filepath.Join(t.TempDir(), "app-tools")

	coremlWithDir := &MacOSWhisperCoreMLBackend{
		GOOS:       "darwin",
		GOARCH:     "arm64",
		ToolsDir:   customTools,
		Models:     NewModelManager(t.TempDir()),
		LookPathFn: noPath,
	}
	infoWithDir := coremlWithDir.Info(ctx)
	if infoWithDir.Available || infoWithDir.Installed {
		t.Errorf("expected missing whisper-cli to be unavailable/uninstalled, got %+v", infoWithDir)
	}
	if strings.Contains(infoWithDir.Detail, "~/.mediabrief") || strings.Contains(infoWithDir.Detail, "brew install") {
		t.Errorf("MacOSWhisperCoreMLBackend.Info().Detail leaked stale path or shell command: %q", infoWithDir.Detail)
	}
	if !strings.Contains(infoWithDir.Detail, customTools) {
		t.Errorf("expected Detail to include configured ToolsDir %q, got %q", customTools, infoWithDir.Detail)
	}

	coremlEmptyDir := &MacOSWhisperCoreMLBackend{
		GOOS:       "darwin",
		GOARCH:     "arm64",
		Models:     NewModelManager(t.TempDir()),
		LookPathFn: noPath,
	}
	if detail := coremlEmptyDir.Info(ctx).Detail; strings.Contains(detail, "~/.mediabrief") || strings.Contains(detail, "brew install") {
		t.Errorf("MacOSWhisperCoreMLBackend.Info().Detail leaked stale path or shell command: %q", detail)
	}

	vulkanMissing := &WindowsWhisperVulkanBackend{
		GOOS:       "windows",
		GOARCH:     "amd64",
		ToolsDir:   customTools,
		Models:     NewModelManager(t.TempDir()),
		LookPathFn: noPath,
	}
	if detail := vulkanMissing.Info(ctx).Detail; strings.Contains(detail, "~/.mediabrief") {
		t.Errorf("WindowsWhisperVulkanBackend.Info().Detail leaked stale path: %q", detail)
	}

	onnxMissing := &WindowsONNXDirectMLBackend{
		GOOS:       "windows",
		GOARCH:     "amd64",
		ToolsDir:   customTools,
		ModelsDir:  t.TempDir(),
		LookPathFn: noPath,
	}
	if detail := onnxMissing.Info(ctx).Detail; strings.Contains(detail, "~/.mediabrief") {
		t.Errorf("WindowsONNXDirectMLBackend.Info().Detail leaked stale path: %q", detail)
	}
}
