package asr

import (
	"context"
	"fmt"
	"runtime"
	"strings"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/media"
)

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

type Registry struct {
	goos    string
	goarch  string
	order   []string
	engines map[string]Transcriber
}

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

func NewRegistryFromSettings(s contracts.Settings, toolsDir, modelsDir string) *Registry {
	return NewRegistry(RegistryConfig{
		ToolsDir:    toolsDir,
		ModelsDir:   modelsDir,
		CloudURL:    s.CloudASRURL,
		CloudAPIKey: s.CloudASRKey,
		CloudModel:  s.CloudASRModel,
	})
}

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

func (r *Registry) Get(id string) (Transcriber, bool) {
	t, ok := r.engines[id]
	return t, ok
}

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

	if idx := r.preferredInstalledLocalIndex(infos); idx >= 0 {
		info := infos[idx]
		return r.engines[info.ID], info, nil
	}
	for _, info := range infos {
		if info.Available && info.Installed {
			return r.engines[info.ID], info, nil
		}
	}
	for _, info := range infos {
		if info.Available {
			return r.engines[info.ID], info, nil
		}
	}

	return nil, contracts.ASREngineInfo{}, fmt.Errorf("no ASR engine is currently available on %s/%s (install a local backend or configure Cloud ASR)", r.goos, r.goarch)
}

func (r *Registry) preferredInstalledLocalIndex(infos []contracts.ASREngineInfo) int {
	for i, info := range infos {
		if info.ID == EngineCloudOpenAI || !info.Available || !info.Installed {
			continue
		}
		if info.ID == EngineMacOSMLX {
			if mlx, ok := r.engines[EngineMacOSMLX].(*MacOSMLXBackend); ok && !mlx.HasDirectRunner() {
				continue
			}
		}
		return i
	}
	return -1
}

func (r *Registry) chooseRecommendedIndex(infos []contracts.ASREngineInfo) int {
	if idx := r.preferredInstalledLocalIndex(infos); idx >= 0 {
		return idx
	}
	switch r.goos {
	case "darwin":
		if idx := indexOfEngine(infos, EngineMacOSWhisperCoreML); idx >= 0 {
			return idx
		}
	case "windows":
		if idx := indexOfEngine(infos, EngineWindowsWhisperCUDA); idx >= 0 && infos[idx].Available {
			return idx
		}
		if idx := indexOfEngine(infos, EngineWindowsWhisperVulkan); idx >= 0 {
			return idx
		}
	}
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
