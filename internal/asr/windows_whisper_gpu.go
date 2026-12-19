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

// WindowsWhisperCUDABackend runs whisper-cli with NVIDIA CUDA GPU acceleration
// on Windows PCs equipped with an NVIDIA GPU.
type WindowsWhisperCUDABackend struct {
	GOOS           string
	GOARCH         string
	ToolsDir       string
	Models         *ModelManager
	LookPathFn     func(string) (string, error)
	HasNvidiaGPUFn func(ctx context.Context) bool
	RunFn          CommandRunner
}

// NewWindowsWhisperCUDABackend creates a Windows NVIDIA CUDA whisper-cli backend.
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
			filepath.Join(b.ToolsDir, "whisper-cuda"),
			filepath.Join(b.ToolsDir, "whisper-cli-cuda"),
		}, []string{"whisper-cli.exe", "whisper-cli-cuda.exe"}); p != "" {
			return p
		}
		// Detect CUDA-enabled build in shared whisper-cli dir via adjacent CUDA DLLs.
		sharedDir := filepath.Join(b.ToolsDir, "whisper-cli")
		sharedBin := filepath.Join(sharedDir, "whisper-cli.exe")
		if isFile(sharedBin) && hasAdjacentCUDADLL(sharedDir) {
			return sharedBin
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

// Info reports NVIDIA CUDA GPU detection and binary installation status on Windows.
func (b *WindowsWhisperCUDABackend) Info(ctx context.Context) contracts.ASREngineInfo {
	info := contracts.ASREngineInfo{
		ID:           EngineWindowsWhisperCUDA,
		Name:         "Whisper.cpp (NVIDIA CUDA)",
		Platform:     "windows",
		Accelerator:  "NVIDIA CUDA",
		QualityTier:  "Best (Windows GPU)",
		DefaultModel: ModelLargeV3TurboQ5,
		Models:       b.models().ModelIDs(),
	}

	if b.goos() != "windows" {
		info.Detail = "Available on Windows with NVIDIA GPU."
		return info
	}

	hasGPU := b.hasNvidiaGPU(ctx)
	bin := b.findCUDABinary()
	switch {
	case hasGPU && bin != "":
		info.Available = true
		info.Installed = true
		info.Detail = fmt.Sprintf("NVIDIA GPU detected; CUDA whisper-cli ready (%s).", bin)
	case hasGPU:
		info.Available = true
		info.Installed = false
		info.Detail = "NVIDIA GPU detected via nvidia-smi; CUDA whisper-cli build can be installed for fastest transcription."
	default:
		info.Available = false
		info.Installed = false
		info.Detail = "No NVIDIA CUDA GPU detected (use Vulkan GPU engine instead)."
	}
	return info
}

// Transcribe runs CUDA-accelerated whisper-cli on Windows.
func (b *WindowsWhisperCUDABackend) Transcribe(ctx context.Context, wavPath string, opts TranscribeOptions, onProgress func(Progress)) (TranscribeResult, error) {
	if !isFile(wavPath) {
		return TranscribeResult{}, fmt.Errorf("wav file not found: %s", wavPath)
	}
	bin := b.findCUDABinary()
	if bin == "" {
		return TranscribeResult{}, fmt.Errorf("CUDA whisper-cli.exe not installed")
	}

	modelID := opts.Model
	if modelID == "" {
		modelID = ModelLargeV3TurboQ5
	}
	emitProgress(onProgress, "loading_model", 5, fmt.Sprintf("Preparing GGML model %s for NVIDIA CUDA", modelID))
	modelPath, ok := b.models().ResolvePath(modelID)
	if !ok {
		return TranscribeResult{}, fmt.Errorf("GGML model %q is not installed at %s", modelID, modelPath)
	}

	return runWhisperCLI(ctx, b.run, EngineWindowsWhisperCUDA, bin, modelID, modelPath, wavPath, opts, nil, onProgress)
}

// WindowsWhisperVulkanBackend is the Zero-Python default local ASR engine on
// Windows: runs whisper-cli with Vulkan GPU acceleration across NVIDIA, AMD,
// and Intel GPUs without requiring a 3 GB CUDA Toolkit, with automatic AVX2 CPU
// fallback (`-ng`) when a GPU driver cannot initialize Vulkan.
type WindowsWhisperVulkanBackend struct {
	GOOS       string
	GOARCH     string
	ToolsDir   string
	Models     *ModelManager
	LookPathFn func(string) (string, error)
	RunFn      CommandRunner
}

// NewWindowsWhisperVulkanBackend creates a Windows Vulkan GPU (+ AVX2 CPU fallback) backend.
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
			filepath.Join(b.ToolsDir, "whisper-vulkan"),
			filepath.Join(b.ToolsDir, "whisper-cli"),
			b.ToolsDir,
		}, []string{"whisper-cli.exe", "whisper-cli-vulkan.exe"}); p != "" {
			return p
		}
	}
	for _, name := range []string{"whisper-cli-vulkan.exe", "whisper-cli.exe"} {
		if p, err := lookPathOrDefault(b.LookPathFn, name); err == nil && p != "" {
			return p
		}
	}
	return ""
}

// Info reports availability and capabilities for Windows Vulkan GPU + AVX2 CPU fallback.
func (b *WindowsWhisperVulkanBackend) Info(_ context.Context) contracts.ASREngineInfo {
	info := contracts.ASREngineInfo{
		ID:           EngineWindowsWhisperVulkan,
		Name:         "Whisper.cpp (Vulkan GPU / AVX2)",
		Platform:     "windows",
		Accelerator:  "Vulkan GPU",
		QualityTier:  "Best (Windows GPU)",
		DefaultModel: ModelLargeV3TurboQ5,
		Models:       b.models().ModelIDs(),
	}

	if b.goos() != "windows" {
		info.Detail = "Available on Windows (NVIDIA, AMD, and Intel GPUs with AVX2 CPU fallback)."
		return info
	}

	bin := b.findVulkanBinary()
	if bin == "" {
		info.Available = false
		info.Installed = false
		if b.ToolsDir != "" {
			info.Detail = fmt.Sprintf("whisper-cli.exe not found in %s or system PATH.", b.ToolsDir)
		} else {
			info.Detail = "whisper-cli.exe not found."
		}
		return info
	}

	info.Available = true
	info.Installed = true
	info.Detail = fmt.Sprintf("Vulkan GPU + automatic AVX2 CPU fallback ready (%s).", bin)
	return info
}

// Transcribe runs Vulkan-accelerated whisper-cli, automatically retrying with
// `-ng` (AVX2 CPU mode) if GPU initialization fails on unsupported drivers.
func (b *WindowsWhisperVulkanBackend) Transcribe(ctx context.Context, wavPath string, opts TranscribeOptions, onProgress func(Progress)) (TranscribeResult, error) {
	if !isFile(wavPath) {
		return TranscribeResult{}, fmt.Errorf("wav file not found: %s", wavPath)
	}
	bin := b.findVulkanBinary()
	if bin == "" {
		return TranscribeResult{}, fmt.Errorf("Vulkan whisper-cli.exe not installed")
	}

	modelID := opts.Model
	if modelID == "" {
		modelID = ModelLargeV3TurboQ5
	}
	emitProgress(onProgress, "loading_model", 5, fmt.Sprintf("Preparing GGML model %s for Vulkan GPU", modelID))
	modelPath, ok := b.models().ResolvePath(modelID)
	if !ok {
		return TranscribeResult{}, fmt.Errorf("GGML model %q is not installed at %s", modelID, modelPath)
	}

	res, err := runWhisperCLI(ctx, b.run, EngineWindowsWhisperVulkan, bin, modelID, modelPath, wavPath, opts, nil, onProgress)
	if err != nil && ctx.Err() == nil && isVulkanGPUInitError(err) {
		emitProgress(onProgress, "preparing", 8, "Vulkan GPU unavailable; falling back to AVX2 CPU")
		return runWhisperCLI(ctx, b.run, EngineWindowsWhisperVulkan, bin, modelID, modelPath, wavPath, opts, []string{"-ng"}, onProgress)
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
