package media

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestToolkit_DownloadSpecMatrix(t *testing.T) {
	platforms := [][2]string{
		{"darwin", "arm64"},
		{"darwin", "amd64"},
		{"windows", "amd64"},
		{"windows", "arm64"},
	}
	tools := []string{ToolYTDLP, ToolFFmpeg, ToolDeno, ToolCrispASR}

	for _, p := range platforms {
		tk := &Toolkit{GOOS: p[0], GOARCH: p[1]}
		for _, id := range tools {
			spec, err := tk.DownloadSpecFor(id)
			if err != nil {
				t.Errorf("DownloadSpecFor(%s) on %s/%s failed: %v", id, p[0], p[1], err)
				continue
			}
			if spec.URL == "" || spec.BinaryName == "" {
				t.Errorf("incomplete spec for %s on %s/%s: %+v", id, p[0], p[1], spec)
			}
			if p[0] == "windows" && !strings.HasSuffix(spec.BinaryName, ".exe") {
				t.Errorf("windows binary %s should end with .exe, got %q", id, spec.BinaryName)
			}
		}
	}
}

func TestToolkit_LookupPriority(t *testing.T) {
	toolsDir := t.TempDir()
	tk := NewToolkit(toolsDir)
	tk.GOOS = "darwin"
	tk.GOARCH = "arm64"
	tk.LookPathFn = func(name string) (string, error) {
		if name == "yt-dlp" {
			return "/usr/local/custom/yt-dlp", nil
		}
		return "", errors.New("not found")
	}

	st := tk.Lookup(ToolYTDLP)
	if !st.Installed || st.Source != "path" || st.Path != "/usr/local/custom/yt-dlp" {
		t.Fatalf("expected PATH lookup, got %+v", st)
	}

	priv := tk.PrivateBinaryPath(ToolYTDLP)
	if err := WriteFileAtomic(priv, []byte("private-ytdlp"), 0o755); err != nil {
		t.Fatal(err)
	}
	st = tk.Lookup(ToolYTDLP)
	if !st.Installed || st.Source != "private" || st.Path != priv {
		t.Fatalf("expected private lookup precedence, got %+v", st)
	}

	tk.DisableSystemLookup = true
	st = tk.Lookup(ToolDeno)
	if st.Installed || st.Source != "missing" {
		t.Fatalf("expected missing status, got %+v", st)
	}
}

func TestToolkit_InstallRawAndSHA256Verification(t *testing.T) {
	payload := []byte("#!/bin/sh\necho 2026.12.18\n")
	sum := sha256.Sum256(payload)
	validSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	toolsDir := t.TempDir()
	tk := NewToolkit(toolsDir)
	tk.DisableSystemLookup = true
	tk.HTTPClient = srv.Client()
	tk.Specs = map[string]DownloadSpec{
		ToolYTDLP: {
			URL:        srv.URL + "/yt-dlp",
			SHA256:     validSHA,
			BinaryName: tk.binaryFilename(ToolYTDLP),
		},
	}

	var stages []string
	st, err := tk.Ensure(context.Background(), ToolYTDLP, func(p DownloadProgress) {
		stages = append(stages, p.Stage)
	})
	if err != nil {
		t.Fatalf("Ensure(yt-dlp) failed: %v", err)
	}
	if !st.Installed || st.Source != "private" {
		t.Fatalf("unexpected status: %+v", st)
	}
	gotBytes, err := os.ReadFile(st.Path)
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("installed bytes mismatch: err=%v", err)
	}
	stageStr := strings.Join(stages, ",")
	for _, wantStage := range []string{"downloading", "verifying", "done"} {
		if !strings.Contains(stageStr, wantStage) {
			t.Errorf("missing progress stage %q in %v", wantStage, stages)
		}
	}

	badDir := t.TempDir()
	badTk := NewToolkit(badDir)
	badTk.DisableSystemLookup = true
	badTk.HTTPClient = srv.Client()
	badTk.Specs = map[string]DownloadSpec{
		ToolYTDLP: {
			URL:        srv.URL + "/yt-dlp",
			SHA256:     strings.Repeat("0", 64),
			BinaryName: badTk.binaryFilename(ToolYTDLP),
		},
	}
	if _, err := badTk.Install(context.Background(), ToolYTDLP, nil); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected sha256 mismatch error, got %v", err)
	}
	if badTk.Lookup(ToolYTDLP).Installed {
		t.Fatalf("corrupted binary should not be installed")
	}
}

func TestToolkit_InstallZipAndTarGzArchives(t *testing.T) {
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	fEvil, _ := zw.Create("../evil-binary")
	_, _ = fEvil.Write([]byte("malicious"))
	fBin, _ := zw.Create("ffmpeg-release/bin/ffmpeg")
	_, _ = fBin.Write([]byte("fake-ffmpeg-elf"))
	fDll, _ := zw.Create("ffmpeg-release/bin/ggml-vulkan.dll")
	_, _ = fDll.Write([]byte("fake-vulkan-dll"))
	_ = zw.Close()
	zipBytes := zipBuf.Bytes()
	zipSum := sha256.Sum256(zipBytes)

	var tgzBuf bytes.Buffer
	gw := gzip.NewWriter(&tgzBuf)
	tw := tar.NewWriter(gw)
	denoData := []byte("fake-deno-bin")
	_ = tw.WriteHeader(&tar.Header{Name: "bin/deno", Mode: 0o755, Size: int64(len(denoData))})
	_, _ = tw.Write(denoData)
	dylibData := []byte("fake-c2pa-dylib")
	_ = tw.WriteHeader(&tar.Header{Name: "bin/libc2pa_c.dylib", Mode: 0o755, Size: int64(len(dylibData))})
	_, _ = tw.Write(dylibData)
	_ = tw.Close()
	_ = gw.Close()
	tgzBytes := tgzBuf.Bytes()
	tgzSum := sha256.Sum256(tgzBytes)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ffmpeg.zip":
			_, _ = w.Write(zipBytes)
		case "/deno.tar.gz":
			_, _ = w.Write(tgzBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	toolsDir := t.TempDir()
	tk := NewToolkit(toolsDir)
	tk.GOOS = "darwin"
	tk.GOARCH = "arm64"
	tk.DisableSystemLookup = true
	tk.HTTPClient = srv.Client()
	tk.Specs = map[string]DownloadSpec{
		ToolFFmpeg: {
			URL:         srv.URL + "/ffmpeg.zip",
			SHA256:      hex.EncodeToString(zipSum[:]),
			ArchiveType: "zip",
			BinaryName:  "ffmpeg",
		},
		ToolDeno: {
			URL:         srv.URL + "/deno.tar.gz",
			SHA256:      hex.EncodeToString(tgzSum[:]),
			ArchiveType: "tar.gz",
			BinaryName:  "deno",
		},
	}

	stFF, err := tk.Install(context.Background(), ToolFFmpeg, nil)
	if err != nil {
		t.Fatalf("Install(ffmpeg zip) error: %v", err)
	}
	gotFF, _ := os.ReadFile(stFF.Path)
	if string(gotFF) != "fake-ffmpeg-elf" {
		t.Errorf("unexpected extracted ffmpeg content: %q", string(gotFF))
	}
	if _, err := os.Stat(filepath.Join(toolsDir, "evil-binary")); !os.IsNotExist(err) {
		t.Errorf("zip-slip decoy file should not exist")
	}

	stDeno, err := tk.Install(context.Background(), ToolDeno, nil)
	if err != nil {
		t.Fatalf("Install(deno tar.gz) error: %v", err)
	}
	gotDeno, _ := os.ReadFile(stDeno.Path)
	if string(gotDeno) != "fake-deno-bin" {
		t.Errorf("unexpected extracted deno content: %q", string(gotDeno))
	}
	gotDll, err := os.ReadFile(filepath.Join(filepath.Dir(stFF.Path), "ggml-vulkan.dll"))
	if err != nil || string(gotDll) != "fake-vulkan-dll" {
		t.Errorf("expected companion ggml-vulkan.dll extracted next to binary, err=%v data=%q", err, string(gotDll))
	}
	gotDylib, err := os.ReadFile(filepath.Join(filepath.Dir(stDeno.Path), "libc2pa_c.dylib"))
	if err != nil || string(gotDylib) != "fake-c2pa-dylib" {
		t.Errorf("expected companion libc2pa_c.dylib extracted next to binary, err=%v data=%q", err, string(gotDylib))
	}
}

func TestToolkit_CrispASRMirrorsAndFallbackAndDedup(t *testing.T) {
	platforms := [][2]string{
		{"darwin", "arm64"},
		{"darwin", "amd64"},
		{"windows", "amd64"},
		{"windows", "arm64"},
	}
	for _, p := range platforms {
		tk := &Toolkit{GOOS: p[0], GOARCH: p[1]}
		spec, err := tk.DownloadSpecFor(ToolCrispASR)
		if err != nil {
			t.Fatalf("DownloadSpecFor(crispasr) %s/%s: %v", p[0], p[1], err)
		}
		if len(spec.SHA256) != 64 || len(spec.MirrorURLs) == 0 {
			t.Fatalf("expected pinned sha256 and MirrorURLs for crispasr on %s/%s, got %+v", p[0], p[1], spec)
		}
		for _, toolID := range []string{ToolYTDLP, ToolFFmpeg, ToolDeno} {
			s, err := tk.DownloadSpecFor(toolID)
			if err != nil {
				t.Fatalf("DownloadSpecFor(%s) %s/%s: %v", toolID, p[0], p[1], err)
			}
			if len(s.MirrorURLs) != 0 {
				t.Fatalf("unpinned tool %s should not use third-party mirrors, got %v", toolID, s.MirrorURLs)
			}
		}
	}

	payload := []byte("#!/bin/sh\necho v0.8.61\n")
	sum := sha256.Sum256(payload)
	validSHA := hex.EncodeToString(sum[:])

	var mu sync.Mutex
	var order []string
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		order = append(order, r.URL.Path)
		mu.Unlock()
		hits.Add(1)
		switch r.URL.Path {
		case "/m1":
			w.WriteHeader(http.StatusBadGateway)
		case "/m2":
			_, _ = w.Write([]byte("tampered"))
		case "/origin":
			time.Sleep(30 * time.Millisecond)
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	spec := DownloadSpec{
		URL:        srv.URL + "/origin",
		MirrorURLs: []string{srv.URL + "/m1", srv.URL + "/m2"},
		SHA256:     validSHA,
		BinaryName: "crispasr",
	}

	// Domestic default prefers mirrors first, rejects HTTP error and bad SHA256, then falls back to origin.
	tk := NewToolkit(t.TempDir())
	tk.GOOS = "darwin"
	tk.GOARCH = "arm64"
	tk.DisableSystemLookup = true
	tk.HTTPClient = srv.Client()
	tk.PreferredMirror = "modelscope"
	tk.Specs = map[string]DownloadSpec{ToolCrispASR: spec}

	st, err := tk.Ensure(context.Background(), ToolCrispASR, nil)
	if err != nil || !st.Installed {
		t.Fatalf("Ensure(crispasr) failed: st=%+v err=%v", st, err)
	}
	wantOrder := "/m1,/m2,/origin"
	if got := strings.Join(order, ","); got != wantOrder {
		t.Fatalf("expected mirror fallback order %q, got %q", wantOrder, got)
	}

	// Overseas mirror setting and proxy both try official origin first.
	tkHF := &Toolkit{GOOS: "darwin", GOARCH: "arm64", PreferredMirror: "huggingface"}
	if got := tkHF.downloadURLsForSpec(spec); got[0] != spec.URL {
		t.Fatalf("expected origin first for huggingface mode, got %v", got)
	}
	tkProxy := &Toolkit{GOOS: "darwin", GOARCH: "arm64", PreferredMirror: "modelscope", ProxyURL: "http://127.0.0.1:7890"}
	if got := tkProxy.downloadURLsForSpec(spec); got[0] != spec.URL {
		t.Fatalf("expected origin first when proxy is set, got %v", got)
	}

	// Concurrent Ensure calls for the same tool deduplicate to a single download.
	hits.Store(0)
	tkDedup := NewToolkit(t.TempDir())
	tkDedup.GOOS = "darwin"
	tkDedup.GOARCH = "arm64"
	tkDedup.DisableSystemLookup = true
	tkDedup.HTTPClient = srv.Client()
	tkDedup.PreferredMirror = "huggingface"
	tkDedup.Specs = map[string]DownloadSpec{ToolCrispASR: {
		URL:        srv.URL + "/origin",
		SHA256:     validSHA,
		BinaryName: "crispasr",
	}}
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := tkDedup.Ensure(context.Background(), ToolCrispASR, nil)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Ensure error: %v", err)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected 1 deduplicated download, got %d", got)
	}
}

func TestRunCommand_LineCallbackAndCancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix sh test")
	}

	var lines []string
	res, err := RunCommand(context.Background(), "/bin/sh", []string{"-c", "echo line1; echo line2"}, ExecOptions{
		OnStdoutLine: func(l string) { lines = append(lines, l) },
	})
	if err != nil {
		t.Fatalf("RunCommand error: %v", err)
	}
	if len(lines) != 2 || lines[0] != "line1" || lines[1] != "line2" {
		t.Errorf("unexpected stdout lines: %v (raw=%q)", lines, res.Stdout)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = RunCommand(ctx, "/bin/sh", []string{"-c", "sleep 30"}, ExecOptions{})
	if err == nil {
		t.Fatalf("expected cancellation error")
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("process group cancellation took too long: %v", time.Since(start))
	}
}
