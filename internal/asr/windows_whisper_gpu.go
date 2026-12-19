package asr

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/media"
)

type WindowsWhisperCUDABackend struct {
	GOOS           string
	GOARCH         string
	ToolsDir       string
	Models         *ModelManager
	LookPathFn     func(string) (string, error)
	HasNvidiaGPUFn func(ctx context.Context) bool
	RunFn          CommandRunner
}

func NewWindowsWhisperCUDABackend(toolsDir string, models *ModelManager) *WindowsWhisperCUDABackend {
	if models == nil {
		models = NewModelManager("")
	}
	return &WindowsWhisperCUDABackend{
		GOOS:     runtime.GOOS,
		GOARCH:   runtime.GOARCH,
		ToolsDir: toolsDir,
		Models:   models,
	}
}

func (b *WindowsWhisperCUDABackend) goos() string {
	if b != nil && b.GOOS != "" {
		return b.GOOS
	}
	return runtime.GOOS
}

func (b *WindowsWhisperCUDABackend) models() *ModelManager {
	if b != nil && b.Models != nil {
		return b.Models
	}
	return NewModelManager("")
}

func (b *WindowsWhisperCUDABackend) run(ctx context.Context, name string, args []string, opts media.ExecOptions) (media.ExecResult, error) {
	if b != nil && b.RunFn != nil {
		return b.RunFn(ctx, name, args, opts)
	}
	return media.RunCommand(ctx, name, args, opts)
}

func (b *WindowsWhisperCUDABackend) hasNvidiaGPU(ctx context.Context) bool {
	if b.goos() != "windows" {
		return false
	}
	if b != nil && b.HasNvidiaGPUFn != nil {
		return b.HasNvidiaGPUFn(ctx)
	}
	return detectNvidiaGPU(ctx, b.LookPathFn, b.run)
}

func (b *WindowsWhisperCUDABackend) findCUDABinary() string {
	if b.goos() != "windows" {
		return ""
	}
	if b.ToolsDir != "" {
		if p := findBinaryInDirs([]string{
			filepath.Join(b.ToolsDir, "crispasr-cuda"),
			filepath.Join(b.ToolsDir, "whisper-cuda"),
			filepath.Join(b.ToolsDir, "whisper-cli-cuda"),
		}, []string{"crispasr.exe", "whisper-cli.exe", "whisper-cli-cuda.exe"}); p != "" {
			return p
		}
		for _, sub := range []string{"crispasr", "whisper-cli"} {
			sharedDir := filepath.Join(b.ToolsDir, sub)
			for _, exe := range []string{"crispasr.exe", "whisper-cli.exe"} {
				sharedBin := filepath.Join(sharedDir, exe)
				if isFile(sharedBin) && hasAdjacentCUDADLL(sharedDir) {
					return sharedBin
				}
			}
		}
	}
	if p, err := lookPathOrDefault(b.LookPathFn, "whisper-cli-cuda.exe"); err == nil && p != "" {
		return p
	}
	return ""
}

func hasAdjacentCUDADLL(dir string) bool {
	if isFile(filepath.Join(dir, "ggml-cuda.dll")) {
		return true
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "cublas64_*.dll"))
	return len(matches) > 0
}

func (b *WindowsWhisperCUDABackend) Info(ctx context.Context) contracts.ASREngineInfo {
	bin := b.findCUDABinary()
	info := contracts.ASREngineInfo{
		ID:           EngineWindowsWhisperCUDA,
		Name:         "CrispASR / Whisper.cpp (NVIDIA CUDA)",
		Platform:     "windows",
		Accelerator:  "NVIDIA CUDA",
		QualityTier:  "Best (Windows GPU)",
		DefaultModel: defaultModelForBinary(bin),
		Models:       supportedModelsForBinary(b.models(), bin),
	}

	if b.goos() != "windows" {
		info.Detail = "Available on Windows with NVIDIA GPU."
		return info
	}

	hasGPU := b.hasNvidiaGPU(ctx)
	switch {
	case hasGPU && bin != "":
		info.Available = true
		info.Installed = true
		info.Detail = fmt.Sprintf("NVIDIA GPU detected; CUDA ASR ready (%s).", bin)
	case hasGPU:
		info.Available = true
		info.Installed = false
		info.Detail = "NVIDIA GPU detected via nvidia-smi; CUDA ASR build can be installed for fastest transcription."
	default:
		info.Available = false
		info.Installed = false
		info.Detail = "No NVIDIA CUDA GPU detected (use Vulkan GPU engine instead)."
	}
	return info
}

func (b *WindowsWhisperCUDABackend) Transcribe(ctx context.Context, wavPath string, opts TranscribeOptions, onProgress func(Progress)) (TranscribeResult, error) {
	if !isFile(wavPath) {
		return TranscribeResult{}, fmt.Errorf("wav file not found: %s", wavPath)
	}
	bin := b.findCUDABinary()
	if bin == "" {
		return TranscribeResult{}, fmt.Errorf("CUDA ASR binary not installed")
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
	emitProgress(onProgress, "loading_model", 5, fmt.Sprintf("Preparing ASR model %s for NVIDIA CUDA", modelID))
	modelPath, ok := b.models().ResolvePath(modelID)
	if !ok {
		return TranscribeResult{}, fmt.Errorf("ASR model %q is not installed at %s", modelID, modelPath)
	}

	return runNativeASRCLI(ctx, b.run, b.models(), EngineWindowsWhisperCUDA, bin, modelID, spec, hasSpec, modelPath, wavPath, opts, nil, onProgress)
}

type WindowsWhisperVulkanBackend struct {
	GOOS       string
	GOARCH     string
	ToolsDir   string
	Models     *ModelManager
	LookPathFn func(string) (string, error)
	RunFn      CommandRunner
}

func NewWindowsWhisperVulkanBackend(toolsDir string, models *ModelManager) *WindowsWhisperVulkanBackend {
	if models == nil {
		models = NewModelManager("")
	}
	return &WindowsWhisperVulkanBackend{
		GOOS:     runtime.GOOS,
		GOARCH:   runtime.GOARCH,
		ToolsDir: toolsDir,
		Models:   models,
	}
}

func (b *WindowsWhisperVulkanBackend) goos() string {
	if b != nil && b.GOOS != "" {
		return b.GOOS
	}
	return runtime.GOOS
}

func (b *WindowsWhisperVulkanBackend) models() *ModelManager {
	if b != nil && b.Models != nil {
		return b.Models
	}
	return NewModelManager("")
}

func (b *WindowsWhisperVulkanBackend) run(ctx context.Context, name string, args []string, opts media.ExecOptions) (media.ExecResult, error) {
	if b != nil && b.RunFn != nil {
		return b.RunFn(ctx, name, args, opts)
	}
	return media.RunCommand(ctx, name, args, opts)
}

func (b *WindowsWhisperVulkanBackend) findVulkanBinary() string {
	if b.goos() != "windows" {
		return ""
	}
	if b.ToolsDir != "" {
		if p := findBinaryInDirs([]string{
			filepath.Join(b.ToolsDir, "crispasr"),
			filepath.Join(b.ToolsDir, "crispasr-cpu"),
			filepath.Join(b.ToolsDir, "whisper-vulkan"),
			filepath.Join(b.ToolsDir, "whisper-cli"),
			b.ToolsDir,
		}, []string{"crispasr.exe", "whisper-cli.exe", "whisper-cli-vulkan.exe"}); p != "" {
			return p
		}
	}
	for _, name := range []string{"crispasr.exe", "whisper-cli-vulkan.exe", "whisper-cli.exe"} {
		if p, err := lookPathOrDefault(b.LookPathFn, name); err == nil && p != "" {
			return p
		}
	}
	return ""
}

func (b *WindowsWhisperVulkanBackend) findCPUBinary() string {
	if b.goos() != "windows" || b.ToolsDir == "" {
		return ""
	}
	return findBinaryInDirs([]string{filepath.Join(b.ToolsDir, "crispasr-cpu")}, []string{"crispasr.exe"})
}

func (b *WindowsWhisperVulkanBackend) Info(_ context.Context) contracts.ASREngineInfo {
	bin := b.findVulkanBinary()
	accel := "Vulkan GPU"
	if bin != "" && strings.Contains(strings.ToLower(bin), "crispasr-cpu") {
		accel = "OpenBLAS CPU"
	}
	info := contracts.ASREngineInfo{
		ID:           EngineWindowsWhisperVulkan,
		Name:         "CrispASR / Whisper.cpp (Vulkan GPU / AVX2)",
		Platform:     "windows",
		Accelerator:  accel,
		QualityTier:  "Best (Windows GPU)",
		DefaultModel: defaultModelForBinary(bin),
		Models:       supportedModelsForBinary(b.models(), bin),
	}

	if b.goos() != "windows" {
		info.Detail = "Available on Windows (NVIDIA, AMD, and Intel GPUs with AVX2 CPU fallback)."
		return info
	}

	if bin == "" {
		info.Available = false
		info.Installed = false
		if b.ToolsDir != "" {
			info.Detail = fmt.Sprintf("crispasr.exe / whisper-cli.exe not found in %s or system PATH.", b.ToolsDir)
		} else {
			info.Detail = "crispasr.exe / whisper-cli.exe not found."
		}
		return info
	}

	info.Available = true
	info.Installed = true
	info.Detail = fmt.Sprintf("Vulkan GPU + automatic AVX2 CPU fallback ready (%s).", bin)
	return info
}

func (b *WindowsWhisperVulkanBackend) Transcribe(ctx context.Context, wavPath string, opts TranscribeOptions, onProgress func(Progress)) (TranscribeResult, error) {
	if !isFile(wavPath) {
		return TranscribeResult{}, fmt.Errorf("wav file not found: %s", wavPath)
	}
	bin := b.findVulkanBinary()
	if bin == "" {
		return TranscribeResult{}, fmt.Errorf("Vulkan ASR binary not installed")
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
	emitProgress(onProgress, "loading_model", 5, fmt.Sprintf("Preparing ASR model %s for Vulkan GPU", modelID))
	modelPath, ok := b.models().ResolvePath(modelID)
	if !ok {
		return TranscribeResult{}, fmt.Errorf("ASR model %q is not installed at %s", modelID, modelPath)
	}

	res, err := runNativeASRCLI(ctx, b.run, b.models(), EngineWindowsWhisperVulkan, bin, modelID, spec, hasSpec, modelPath, wavPath, opts, nil, onProgress)
	if err != nil && ctx.Err() == nil && isVulkanGPUInitError(err) {
		emitProgress(onProgress, "preparing", 8, "Vulkan GPU unavailable; falling back to AVX2 CPU")
		if cpuBin := b.findCPUBinary(); cpuBin != "" && cpuBin != bin {
			return runNativeASRCLI(ctx, b.run, b.models(), EngineWindowsWhisperVulkan, cpuBin, modelID, spec, hasSpec, modelPath, wavPath, opts, nil, onProgress)
		}
		return runNativeASRCLI(ctx, b.run, b.models(), EngineWindowsWhisperVulkan, bin, modelID, spec, hasSpec, modelPath, wavPath, opts, []string{"-ng"}, onProgress)
	}
	return res, err
}

func isVulkanGPUInitError(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "vulkan") ||
		strings.Contains(low, "vk::") ||
		strings.Contains(low, "failed to initialize gpu") ||
		strings.Contains(low, "no gpu devices")
}

func detectNvidiaGPU(ctx context.Context, lookPathFn func(string) (string, error), runner CommandRunner) bool {
	smi, err := lookPathOrDefault(lookPathFn, "nvidia-smi")
	if err != nil || smi == "" {
		smi, err = lookPathOrDefault(lookPathFn, "nvidia-smi.exe")
		if err != nil || smi == "" {
			return false
		}
	}
	res, err := runner(ctx, smi, []string{"-L"}, media.ExecOptions{Timeout: 3 * time.Second})
	if err != nil {
		return false
	}
	return strings.Contains(res.Stdout, "GPU ")
}
