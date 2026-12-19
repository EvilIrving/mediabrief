package asr

import (
	"context"
	"fmt"
	"runtime"
	"strings"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/media"
)

// RegistryConfig wires platform, tool/model directories, cloud settings, and
// optional test hooks into a Registry.
type RegistryConfig struct {
	GOOS           string
	GOARCH         string
	ToolsDir       string
	ModelsDir      string
	CloudURL       string
	CloudAPIKey    string
	CloudModel     string
	ModelManager   *ModelManager
	LookPathFn     func(string) (string, error)
	HasNvidiaGPUFn func(ctx context.Context) bool
	RunFn          CommandRunner
}

// Registry discovers platform-appropriate speech-to-text backends and resolves
// `"auto"` to the highest-quality available local (or cloud) engine for the
// active OS and CPU/GPU architecture.
type Registry struct {
	goos    string
	goarch  string
	order   []string
	engines map[string]Transcriber
}

// NewRegistry creates a platform-aware ASR Registry containing every relevant
// engine for cfg.GOOS/cfg.GOARCH (defaulting to runtime.GOOS/runtime.GOARCH).
func NewRegistry(cfg RegistryConfig) *Registry {
	goos := cfg.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := cfg.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	toolsDir := cfg.ToolsDir
	if toolsDir == "" {
		toolsDir = media.DefaultToolsDir()
	}
	models := cfg.ModelManager
	if models == nil {
		models = NewModelManager(cfg.ModelsDir)
	}

	r := &Registry{
		goos:    goos,
		goarch:  goarch,
		engines: make(map[string]Transcriber),
	}

	switch goos {
	case "darwin":
		if goarch == "arm64" {
			mlx := &MacOSMLXBackend{
				GOOS:       goos,
				GOARCH:     goarch,
				ToolsDir:   toolsDir,
				LookPathFn: cfg.LookPathFn,
				RunFn:      cfg.RunFn,
			}
			r.Register(mlx)
		}
		coreml := &MacOSWhisperCoreMLBackend{
			GOOS:       goos,
			GOARCH:     goarch,
			ToolsDir:   toolsDir,
			Models:     models,
			LookPathFn: cfg.LookPathFn,
			RunFn:      cfg.RunFn,
		}
		r.Register(coreml)

	case "windows":
		cuda := &WindowsWhisperCUDABackend{
			GOOS:           goos,
			GOARCH:         goarch,
			ToolsDir:       toolsDir,
			Models:         models,
			LookPathFn:     cfg.LookPathFn,
			HasNvidiaGPUFn: cfg.HasNvidiaGPUFn,
			RunFn:          cfg.RunFn,
		}
		vulkan := &WindowsWhisperVulkanBackend{
			GOOS:       goos,
			GOARCH:     goarch,
			ToolsDir:   toolsDir,
			Models:     models,
			LookPathFn: cfg.LookPathFn,
			RunFn:      cfg.RunFn,
		}
		onnx := &WindowsONNXDirectMLBackend{
			GOOS:       goos,
			GOARCH:     goarch,
			ToolsDir:   toolsDir,
			ModelsDir:  models.dir(),
			LookPathFn: cfg.LookPathFn,
			RunFn:      cfg.RunFn,
		}
		r.Register(cuda)
		r.Register(vulkan)
		r.Register(onnx)
	}

	cloud := NewCloudOpenAIBackend(cfg.CloudURL, cfg.CloudAPIKey, cfg.CloudModel)
	r.Register(cloud)
	return r
}

// NewRegistryFromSettings builds a Registry directly from contracts.Settings.
func NewRegistryFromSettings(s contracts.Settings, toolsDir, modelsDir string) *Registry {
	return NewRegistry(RegistryConfig{
		ToolsDir:    toolsDir,
		ModelsDir:   modelsDir,
		CloudURL:    s.CloudASRURL,
		CloudAPIKey: s.CloudASRKey,
		CloudModel:  s.CloudASRModel,
	})
}

// Register adds or replaces an engine in the registry while preserving priority order.
func (r *Registry) Register(t Transcriber) {
	if t == nil {
		return
	}
	id := t.Info(context.Background()).ID
	if id == "" {
		return
	}
	if _, exists := r.engines[id]; !exists {
		r.order = append(r.order, id)
	}
	r.engines[id] = t
}

// Get looks up a Transcriber by its canonical engine ID.
func (r *Registry) Get(id string) (Transcriber, bool) {
	t, ok := r.engines[id]
	return t, ok
}

// List returns metadata for every engine relevant to the current platform,
// marking the highest-priority platform-best engine with Recommended = true.
func (r *Registry) List(ctx context.Context) []contracts.ASREngineInfo {
	if ctx == nil {
		ctx = context.Background()
	}
	infos := make([]contracts.ASREngineInfo, 0, len(r.order))
	for _, id := range r.order {
		t := r.engines[id]
		info := t.Info(ctx)
		info.Recommended = false
		infos = append(infos, info)
	}

	recIdx := r.chooseRecommendedIndex(infos)
	if recIdx >= 0 && recIdx < len(infos) {
		infos[recIdx].Recommended = true
	}
	return infos
}

// Resolve picks the requested engine by ID, or when requestedID is "" or "auto",
// selects the highest-quality available engine on the active OS/architecture.
func (r *Registry) Resolve(ctx context.Context, requestedID string) (Transcriber, contracts.ASREngineInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req := strings.TrimSpace(requestedID)
	infos := r.List(ctx)

	if req != "" && !strings.EqualFold(req, "auto") {
		t, ok := r.engines[req]
		if !ok {
			return nil, contracts.ASREngineInfo{}, fmt.Errorf("unknown ASR engine %q for %s/%s", req, r.goos, r.goarch)
		}
		var matched contracts.ASREngineInfo
		for _, info := range infos {
			if info.ID == req {
				matched = info
				break
			}
		}
		if !matched.Available {
			return nil, matched, fmt.Errorf("ASR engine %q is not available: %s", req, matched.Detail)
		}
		return t, matched, nil
	}

	// Pass 1: highest-priority engine that is BOTH available and locally installed.
	for _, info := range infos {
		if info.Available && info.Installed {
			return r.engines[info.ID], info, nil
		}
	}
	// Pass 2: highest-priority engine that is available on demand (e.g., uvx MLX or configured Cloud API).
	for _, info := range infos {
		if info.Available {
			return r.engines[info.ID], info, nil
		}
	}

	return nil, contracts.ASREngineInfo{}, fmt.Errorf("no ASR engine is currently available on %s/%s (install a local backend or configure Cloud ASR)", r.goos, r.goarch)
}

func (r *Registry) chooseRecommendedIndex(infos []contracts.ASREngineInfo) int {
	// 1. If a local engine is already available & installed, recommend the top-priority one.
	for i, info := range infos {
		if info.ID != EngineCloudOpenAI && info.Available && info.Installed {
			return i
		}
	}
	// 2. Otherwise recommend the platform's best zero-Python / native default.
	switch r.goos {
	case "darwin":
		if idx := indexOfEngine(infos, EngineMacOSWhisperCoreML); idx >= 0 {
			return idx
		}
	case "windows":
		// If an NVIDIA GPU is detected, recommend CUDA; otherwise recommend Vulkan (zero-Python default).
		if idx := indexOfEngine(infos, EngineWindowsWhisperCUDA); idx >= 0 && infos[idx].Available {
			return idx
		}
		if idx := indexOfEngine(infos, EngineWindowsWhisperVulkan); idx >= 0 {
			return idx
		}
	}
	// 3. Fallback to first available engine (e.g., Cloud API).
	for i, info := range infos {
		if info.Available {
			return i
		}
	}
	if len(infos) > 0 {
		return 0
	}
	return -1
}

func indexOfEngine(infos []contracts.ASREngineInfo, id string) int {
	for i, info := range infos {
		if info.ID == id {
			return i
		}
	}
	return -1
}
