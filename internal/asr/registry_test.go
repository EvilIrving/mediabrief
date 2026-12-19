package asr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func noPath(_ string) (string, error) {
	return "", errors.New("not found")
}

func touchFile(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestRegistry_DarwinArm64Selection(t *testing.T) {
	ctx := context.Background()

	// Case 1: Both MLX (sensevoice-asr) and whisper-cli available -> auto selects macos-mlx.
	tools1 := t.TempDir()
	touchFile(t, filepath.Join(tools1, "whisper-cli", "whisper-cli"))
	reg1 := NewRegistry(RegistryConfig{
		GOOS:      "darwin",
		GOARCH:    "arm64",
		ToolsDir:  tools1,
		ModelsDir: t.TempDir(),
		LookPathFn: func(name string) (string, error) {
			if name == "sensevoice-asr" {
				return "/opt/homebrew/bin/sensevoice-asr", nil
			}
			return "", errors.New("not found")
		},
	})
	_, info1, err := reg1.Resolve(ctx, "auto")
	if err != nil {
		t.Fatalf("Resolve(auto) error: %v", err)
	}
	if info1.ID != EngineMacOSMLX || !info1.Recommended {
		t.Fatalf("expected macos-mlx recommended on Apple Silicon with sensevoice-asr, got %+v", info1)
	}

	// Case 2: No MLX, whisper-cli installed -> auto selects macos-whisper-coreml (Zero-Python default).
	tools2 := t.TempDir()
	touchFile(t, filepath.Join(tools2, "whisper-cli", "whisper-cli"))
	reg2 := NewRegistry(RegistryConfig{
		GOOS:       "darwin",
		GOARCH:     "arm64",
		ToolsDir:   tools2,
		ModelsDir:  t.TempDir(),
		LookPathFn: noPath,
	})
	_, info2, err := reg2.Resolve(ctx, "auto")
	if err != nil {
		t.Fatalf("Resolve(auto) error: %v", err)
	}
	if info2.ID != EngineMacOSWhisperCoreML || info2.Accelerator != "CoreML+Metal" || !info2.Recommended {
		t.Fatalf("expected macos-whisper-coreml on Apple Silicon without MLX, got %+v", info2)
	}

	// Case 3: No local tools installed, Cloud API configured -> auto falls back to cloud-openai,
	// while List() still recommends macos-whisper-coreml as the Zero-Python local default.
	reg3 := NewRegistry(RegistryConfig{
		GOOS:        "darwin",
		GOARCH:      "arm64",
		ToolsDir:    t.TempDir(),
		ModelsDir:   t.TempDir(),
		CloudAPIKey: "sk-test-key",
		LookPathFn:  noPath,
	})
	_, info3, err := reg3.Resolve(ctx, "auto")
	if err != nil {
		t.Fatalf("Resolve(auto) cloud fallback error: %v", err)
	}
	if info3.ID != EngineCloudOpenAI {
		t.Fatalf("expected cloud-openai fallback, got %+v", info3)
	}
	list3 := reg3.List(ctx)
	if len(list3) != 3 {
		t.Fatalf("expected 3 engines on darwin/arm64, got %d", len(list3))
	}
	var recID string
	for _, e := range list3 {
		if e.Recommended {
			recID = e.ID
		}
	}
	if recID != EngineMacOSWhisperCoreML {
		t.Errorf("expected List() Recommended=%q when no local tool installed, got %q", EngineMacOSWhisperCoreML, recID)
	}
}

func TestRegistry_DarwinAmd64ExcludesMLX(t *testing.T) {
	reg := NewRegistry(RegistryConfig{
		GOOS:       "darwin",
		GOARCH:     "amd64",
		ToolsDir:   t.TempDir(),
		ModelsDir:  t.TempDir(),
		LookPathFn: noPath,
	})
	infos := reg.List(context.Background())
	if len(infos) != 2 {
		t.Fatalf("expected 2 engines on darwin/amd64, got %d: %+v", len(infos), infos)
	}
	if infos[0].ID != EngineMacOSWhisperCoreML || infos[0].Accelerator != "Metal GPU" {
		t.Errorf("unexpected darwin/amd64 primary engine: %+v", infos[0])
	}
}

func TestRegistry_WindowsAmd64Selection(t *testing.T) {
	ctx := context.Background()

	// Case 1: NVIDIA GPU + CUDA whisper-cli installed -> auto picks windows-whisper-cuda.
	tools1 := t.TempDir()
	touchFile(t, filepath.Join(tools1, "whisper-cuda", "whisper-cli.exe"))
	touchFile(t, filepath.Join(tools1, "whisper-vulkan", "whisper-cli.exe"))
	reg1 := NewRegistry(RegistryConfig{
		GOOS:           "windows",
		GOARCH:         "amd64",
		ToolsDir:       tools1,
		ModelsDir:      t.TempDir(),
		LookPathFn:     noPath,
		HasNvidiaGPUFn: func(context.Context) bool { return true },
	})
	_, info1, err := reg1.Resolve(ctx, "auto")
	if err != nil {
		t.Fatalf("Resolve(auto) error: %v", err)
	}
	if info1.ID != EngineWindowsWhisperCUDA || !info1.Recommended {
		t.Fatalf("expected windows-whisper-cuda on NVIDIA Windows PC, got %+v", info1)
	}

	// Case 2: AMD/Intel Windows PC (no NVIDIA GPU) + Vulkan whisper-cli installed -> auto picks windows-whisper-vulkan.
	tools2 := t.TempDir()
	touchFile(t, filepath.Join(tools2, "whisper-vulkan", "whisper-cli.exe"))
	reg2 := NewRegistry(RegistryConfig{
		GOOS:           "windows",
		GOARCH:         "amd64",
		ToolsDir:       tools2,
		ModelsDir:      t.TempDir(),
		LookPathFn:     noPath,
		HasNvidiaGPUFn: func(context.Context) bool { return false },
	})
	_, info2, err := reg2.Resolve(ctx, "auto")
	if err != nil {
		t.Fatalf("Resolve(auto) error: %v", err)
	}
	if info2.ID != EngineWindowsWhisperVulkan || !info2.Recommended {
		t.Fatalf("expected windows-whisper-vulkan on non-NVIDIA Windows PC, got %+v", info2)
	}

	// Case 3: Only sherpa-onnx DirectML installed -> auto picks windows-onnx-directml.
	tools3 := t.TempDir()
	touchFile(t, filepath.Join(tools3, "sherpa-onnx", "sherpa-onnx-offline.exe"))
	reg3 := NewRegistry(RegistryConfig{
		GOOS:           "windows",
		GOARCH:         "amd64",
		ToolsDir:       tools3,
		ModelsDir:      t.TempDir(),
		LookPathFn:     noPath,
		HasNvidiaGPUFn: func(context.Context) bool { return false },
	})
	_, info3, err := reg3.Resolve(ctx, "auto")
	if err != nil {
		t.Fatalf("Resolve(auto) error: %v", err)
	}
	if info3.ID != EngineWindowsONNXDirectML {
		t.Fatalf("expected windows-onnx-directml, got %+v", info3)
	}

	// Case 4: Explicit unknown or unavailable engine returns clear error.
	if _, _, err := reg3.Resolve(ctx, "nonexistent"); err == nil {
		t.Errorf("expected error for unknown engine")
	}
	if _, _, err := reg3.Resolve(ctx, EngineWindowsWhisperCUDA); err == nil {
		t.Errorf("expected error for unavailable windows-whisper-cuda")
	}
}
