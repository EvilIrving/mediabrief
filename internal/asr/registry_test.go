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

	tools4 := t.TempDir()
	touchFile(t, filepath.Join(tools4, "crispasr", "crispasr"))
	reg4 := NewRegistry(RegistryConfig{
		GOOS:      "darwin",
		GOARCH:    "arm64",
		ToolsDir:  tools4,
		ModelsDir: t.TempDir(),
		LookPathFn: func(name string) (string, error) {
			if name == "uvx" {
				return "/opt/homebrew/bin/uvx", nil
			}
			return "", errors.New("not found")
		},
	})
	_, info4, err := reg4.Resolve(ctx, "auto")
	if err != nil {
		t.Fatalf("Resolve(auto) with crispAsr + uvx error: %v", err)
	}
	if info4.ID != EngineMacOSWhisperCoreML || !info4.Recommended {
		t.Fatalf("expected native crispAsr (macos-whisper-coreml) preferred over bare uvx, got %+v", info4)
	}

	reg5 := NewRegistry(RegistryConfig{
		GOOS:      "darwin",
		GOARCH:    "arm64",
		ToolsDir:  t.TempDir(),
		ModelsDir: t.TempDir(),
		LookPathFn: func(name string) (string, error) {
			if name == "uvx" {
				return "/opt/homebrew/bin/uvx", nil
			}
			return "", errors.New("not found")
		},
	})
	var rec5 string
	for _, e := range reg5.List(ctx) {
		if e.Recommended {
			rec5 = e.ID
		}
	}
	if rec5 != EngineMacOSWhisperCoreML {
		t.Fatalf("expected bare uvx without crispAsr to still recommend %q, got %q", EngineMacOSWhisperCoreML, rec5)
	}
	_, info5, err := reg5.Resolve(ctx, "auto")
	if err != nil || info5.ID != EngineMacOSMLX {
		t.Fatalf("expected Resolve(auto) without crispAsr to fall back to uvx macos-mlx, got info=%+v err=%v", info5, err)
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

	if _, _, err := reg3.Resolve(ctx, "nonexistent"); err == nil {
		t.Errorf("expected error for unknown engine")
	}
	if _, _, err := reg3.Resolve(ctx, EngineWindowsWhisperCUDA); err == nil {
		t.Errorf("expected error for unavailable windows-whisper-cuda")
	}
}
