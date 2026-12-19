package media

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	ToolYTDLP  = "yt-dlp"
	ToolFFmpeg = "ffmpeg"
	ToolDeno   = "deno"
)

// ToolStatus describes the discovery state of a single CLI binary tool.
type ToolStatus struct {
	ID        string `json:"id"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
	Installed bool   `json:"installed"`
	Source    string `json:"source"` // private, path, homebrew, missing
}

// DownloadProgress reports streaming download/verification/extraction state.
type DownloadProgress struct {
	ToolID     string  `json:"tool_id"`
	Downloaded int64   `json:"downloaded"`
	Total      int64   `json:"total"`
	Percent    float64 `json:"percent"`
	Stage      string  `json:"stage"` // downloading, verifying, extracting, done
}

// DownloadSpec describes how to fetch and unpack a standalone binary tool.
type DownloadSpec struct {
	URL         string
	SHA256      string // Optional lowercase hex digest; verified strictly when non-empty.
	ArchiveType string // "", "zip", "tar.gz"
	BinaryName  string // Target binary name (e.g., "yt-dlp", "ffmpeg.exe")
}

// Toolkit manages MediaBrief's private cross-platform media binaries
// (~/.mediabrief/tools/<id>/) with fallback to system PATH / Homebrew.
type Toolkit struct {
	ToolsDir            string
	GOOS                string
	GOARCH              string
	HTTPClient          *http.Client
	Specs               map[string]DownloadSpec // Optional per-tool override (used by tests or custom mirrors)
	DisableSystemLookup bool                    // When true, only inspects ToolsDir
	LookPathFn          func(string) (string, error)
}

// DefaultToolsDir returns ~/.mediabrief/tools.
func DefaultToolsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".", ".mediabrief", "tools")
	}
	return filepath.Join(home, ".mediabrief", "tools")
}

// NewToolkit creates a Toolkit rooted at toolsDir (or DefaultToolsDir when empty).
func NewToolkit(toolsDir string) *Toolkit {
	if toolsDir == "" {
		toolsDir = DefaultToolsDir()
	}
	return &Toolkit{
		ToolsDir: toolsDir,
		GOOS:     runtime.GOOS,
		GOARCH:   runtime.GOARCH,
		HTTPClient: &http.Client{
			Timeout: 15 * time.Minute,
		},
	}
}

func (t *Toolkit) goos() string {
	if t != nil && t.GOOS != "" {
		return t.GOOS
	}
	return runtime.GOOS
}

func (t *Toolkit) goarch() string {
	if t != nil && t.GOARCH != "" {
		return t.GOARCH
	}
	return runtime.GOARCH
}

func (t *Toolkit) toolsDir() string {
	if t != nil && t.ToolsDir != "" {
		return t.ToolsDir
	}
	return DefaultToolsDir()
}

func (t *Toolkit) httpClient() *http.Client {
	if t != nil && t.HTTPClient != nil {
		return t.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Minute}
}

func (t *Toolkit) lookPath(name string) (string, error) {
	if t != nil && t.LookPathFn != nil {
		return t.LookPathFn(name)
	}
	return exec.LookPath(name)
}

func (t *Toolkit) binaryFilename(toolID string) string {
	if t.goos() == "windows" {
		if !strings.HasSuffix(strings.ToLower(toolID), ".exe") {
			return toolID + ".exe"
		}
	}
	return toolID
}

// PrivateBinaryPath returns the canonical private installation path for toolID.
func (t *Toolkit) PrivateBinaryPath(toolID string) string {
	return filepath.Join(t.toolsDir(), toolID, t.binaryFilename(toolID))
}

// Lookup resolves toolID without invoking subprocesses.
// Lookup priority: private ToolsDir -> system PATH -> macOS Homebrew dirs.
func (t *Toolkit) Lookup(toolID string) ToolStatus {
	status := ToolStatus{
		ID:     toolID,
		Source: "missing",
	}

	privatePath := t.PrivateBinaryPath(toolID)
	if isRegularFile(privatePath) {
		status.Path = privatePath
		status.Installed = true
		status.Source = "private"
		return status
	}

	if t != nil && t.DisableSystemLookup {
		return status
	}

	exeName := t.binaryFilename(toolID)
	if p, err := t.lookPath(exeName); err == nil && p != "" {
		status.Path = p
		status.Installed = true
		status.Source = "path"
		return status
	}

	if t.goos() == "darwin" {
		for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
			candidate := filepath.Join(dir, exeName)
			if isRegularFile(candidate) {
				status.Path = candidate
				status.Installed = true
				status.Source = "homebrew"
				return status
			}
		}
	}

	return status
}

// Status resolves toolID and probes its version string if installed.
func (t *Toolkit) Status(ctx context.Context, toolID string) ToolStatus {
	st := t.Lookup(toolID)
	if !st.Installed {
		return st
	}
	st.Version = probeToolVersion(ctx, toolID, st.Path)
	return st
}

// StatusAll returns the status of all core media binaries (yt-dlp, ffmpeg, deno).
func (t *Toolkit) StatusAll(ctx context.Context) []ToolStatus {
	ids := []string{ToolYTDLP, ToolFFmpeg, ToolDeno}
	out := make([]ToolStatus, 0, len(ids))
	for _, id := range ids {
		out = append(out, t.Status(ctx, id))
	}
	return out
}

// DownloadSpecFor returns the platform-appropriate standalone download descriptor
// for yt-dlp, ffmpeg, or deno on darwin (arm64/amd64) and windows (amd64/arm64).
func (t *Toolkit) DownloadSpecFor(toolID string) (DownloadSpec, error) {
	if t != nil && t.Specs != nil {
		if spec, ok := t.Specs[toolID]; ok {
			if spec.BinaryName == "" {
				spec.BinaryName = t.binaryFilename(toolID)
			}
			return spec, nil
		}
	}

	osName := t.goos()
	arch := t.goarch()

	switch toolID {
	case ToolYTDLP:
		switch {
		case osName == "darwin" && (arch == "arm64" || arch == "amd64"):
			return DownloadSpec{
				URL:        "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp_macos",
				BinaryName: "yt-dlp",
			}, nil
		case osName == "windows" && arch == "amd64":
			return DownloadSpec{
				URL:        "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp.exe",
				BinaryName: "yt-dlp.exe",
			}, nil
		case osName == "windows" && arch == "arm64":
			return DownloadSpec{
				URL:        "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp_arm64.exe",
				BinaryName: "yt-dlp.exe",
			}, nil
		}
	case ToolDeno:
		switch {
		case osName == "darwin" && arch == "arm64":
			return DownloadSpec{
				URL:         "https://github.com/denoland/deno/releases/latest/download/deno-aarch64-apple-darwin.zip",
				ArchiveType: "zip",
				BinaryName:  "deno",
			}, nil
		case osName == "darwin" && arch == "amd64":
			return DownloadSpec{
				URL:         "https://github.com/denoland/deno/releases/latest/download/deno-x86_64-apple-darwin.zip",
				ArchiveType: "zip",
				BinaryName:  "deno",
			}, nil
		case osName == "windows" && arch == "amd64":
			return DownloadSpec{
				URL:         "https://github.com/denoland/deno/releases/latest/download/deno-x86_64-pc-windows-msvc.zip",
				ArchiveType: "zip",
				BinaryName:  "deno.exe",
			}, nil
		case osName == "windows" && arch == "arm64":
			return DownloadSpec{
				URL:         "https://github.com/denoland/deno/releases/latest/download/deno-aarch64-pc-windows-msvc.zip",
				ArchiveType: "zip",
				BinaryName:  "deno.exe",
			}, nil
		}
	case ToolFFmpeg:
		switch {
		case osName == "darwin" && arch == "arm64":
			return DownloadSpec{
				URL:         "https://ffmpeg.martin-riedl.de/redirect/latest/macos/arm64/release/ffmpeg.zip",
				ArchiveType: "zip",
				BinaryName:  "ffmpeg",
			}, nil
		case osName == "darwin" && arch == "amd64":
			return DownloadSpec{
				URL:         "https://evermeet.cx/ffmpeg/getrelease/zip",
				ArchiveType: "zip",
				BinaryName:  "ffmpeg",
			}, nil
		case osName == "windows" && arch == "amd64":
			return DownloadSpec{
				URL:         "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/ffmpeg-master-latest-win64-gpl.zip",
				ArchiveType: "zip",
				BinaryName:  "ffmpeg.exe",
			}, nil
		case osName == "windows" && arch == "arm64":
			return DownloadSpec{
				URL:         "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/ffmpeg-master-latest-winarm64-gpl.zip",
				ArchiveType: "zip",
				BinaryName:  "ffmpeg.exe",
			}, nil
		}
	}

	return DownloadSpec{}, fmt.Errorf("no download spec for tool %q on %s/%s", toolID, osName, arch)
}

// Ensure returns an installed ToolStatus, downloading into ToolsDir on demand if missing.
func (t *Toolkit) Ensure(ctx context.Context, toolID string, onProgress func(DownloadProgress)) (ToolStatus, error) {
	st := t.Lookup(toolID)
	if st.Installed {
		return st, nil
	}
	return t.Install(ctx, toolID, onProgress)
}

// Install downloads, SHA-256 verifies (when configured), extracts (when archived),
// and atomically installs toolID into ToolsDir/<toolID>/.
func (t *Toolkit) Install(ctx context.Context, toolID string, onProgress func(DownloadProgress)) (ToolStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	spec, err := t.DownloadSpecFor(toolID)
	if err != nil {
		return ToolStatus{ID: toolID, Source: "missing"}, err
	}

	toolDir := filepath.Join(t.toolsDir(), toolID)
	if err := os.MkdirAll(toolDir, 0o755); err != nil {
		return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("create tool dir: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URL, nil)
	if err != nil {
		return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("build request for %s: %w", toolID, err)
	}
	req.Header.Set("User-Agent", "MediaBrief/1.0")

	resp, err := t.httpClient().Do(req)
	if err != nil {
		return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("download %s: %w", toolID, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("download %s: HTTP %d", toolID, resp.StatusCode)
	}

	tmpDownload := filepath.Join(toolDir, fmt.Sprintf(".download-%s.part", randomHex(6)))
	f, err := os.OpenFile(tmpDownload, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("create temp download file: %w", err)
	}
	cleanupDownload := true
	defer func() {
		if cleanupDownload {
			_ = os.Remove(tmpDownload)
		}
	}()

	hasher := sha256.New()
	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 64*1024)
	lastReport := time.Time{}

	emit := func(stage string, force bool) {
		if onProgress == nil {
			return
		}
		if !force && time.Since(lastReport) < 100*time.Millisecond {
			return
		}
		lastReport = time.Now()
		var pct float64
		if total > 0 {
			pct = float64(downloaded) * 100.0 / float64(total)
			if pct > 100 {
				pct = 100
			}
		}
		onProgress(DownloadProgress{
			ToolID:     toolID,
			Downloaded: downloaded,
			Total:      total,
			Percent:    pct,
			Stage:      stage,
		})
	}

	emit("downloading", true)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("write %s download: %w", toolID, werr)
			}
			_, _ = hasher.Write(buf[:n])
			downloaded += int64(n)
			emit("downloading", false)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = f.Close()
			return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("read %s download: %w", toolID, readErr)
		}
	}

	if err := f.Sync(); err != nil {
		_ = f.Close()
		return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("sync %s download: %w", toolID, err)
	}
	if err := f.Close(); err != nil {
		return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("close %s download: %w", toolID, err)
	}

	emit("verifying", true)
	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if expected := strings.ToLower(strings.TrimSpace(spec.SHA256)); expected != "" {
		if gotSHA != expected {
			return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("sha256 mismatch for %s: got %s, want %s", toolID, gotSHA, expected)
		}
	}

	destName := spec.BinaryName
	if destName == "" {
		destName = t.binaryFilename(toolID)
	}
	destPath := filepath.Join(toolDir, destName)

	switch strings.ToLower(spec.ArchiveType) {
	case "":
		if err := os.Chmod(tmpDownload, 0o755); err != nil {
			return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("chmod %s: %w", toolID, err)
		}
		if err := os.Rename(tmpDownload, destPath); err != nil {
			return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("install %s: %w", toolID, err)
		}
		cleanupDownload = false
	case "zip":
		emit("extracting", true)
		if err := extractBinaryFromZip(tmpDownload, destName, destPath); err != nil {
			return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("extract %s zip: %w", toolID, err)
		}
	case "tar.gz", "tgz":
		emit("extracting", true)
		if err := extractBinaryFromTarGz(tmpDownload, destName, destPath); err != nil {
			return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("extract %s tar.gz: %w", toolID, err)
		}
	default:
		return ToolStatus{ID: toolID, Source: "missing"}, fmt.Errorf("unsupported archive type %q for %s", spec.ArchiveType, toolID)
	}

	emit("done", true)
	return ToolStatus{
		ID:        toolID,
		Path:      destPath,
		Installed: true,
		Source:    "private",
	}, nil
}

// UpdateYTDLP runs `yt-dlp -U` in place to refresh extractors without reinstalling MediaBrief.
func (t *Toolkit) UpdateYTDLP(ctx context.Context) (string, error) {
	st := t.Lookup(ToolYTDLP)
	if !st.Installed {
		return "", &MediaError{
			Kind:    ErrKindToolMissing,
			Message: "yt-dlp is not installed",
			Hint:    "Install yt-dlp via Toolkit.Ensure before updating.",
		}
	}
	res, err := RunCommand(ctx, st.Path, []string{"-U"}, ExecOptions{Timeout: 3 * time.Minute})
	combined := strings.TrimSpace(strings.Join([]string{strings.TrimSpace(res.Stdout), strings.TrimSpace(res.Stderr)}, "\n"))
	if err != nil {
		return combined, fmt.Errorf("yt-dlp -U failed: %w", err)
	}
	return combined, nil
}

func extractBinaryFromZip(zipPath, targetBase, destPath string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	wantLower := strings.ToLower(targetBase)
	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		clean := path.Clean(strings.ReplaceAll(entry.Name, "\\", "/"))
		if strings.HasPrefix(clean, "..") || strings.Contains(clean, "/../") {
			continue
		}
		if strings.ToLower(path.Base(clean)) != wantLower {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return err
		}
		err = writeReaderAtomic(destPath, rc, 0o755)
		_ = rc.Close()
		return err
	}
	return fmt.Errorf("binary %q not found in zip archive", targetBase)
}

func extractBinaryFromTarGz(tgzPath, targetBase, destPath string) error {
	f, err := os.Open(tgzPath)
	if err != nil {
		return err
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	wantLower := strings.ToLower(targetBase)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		clean := path.Clean(strings.ReplaceAll(hdr.Name, "\\", "/"))
		if strings.HasPrefix(clean, "..") || strings.Contains(clean, "/../") {
			continue
		}
		if strings.ToLower(path.Base(clean)) != wantLower {
			continue
		}
		return writeReaderAtomic(destPath, tr, 0o755)
	}
	return fmt.Errorf("binary %q not found in tar.gz archive", targetBase)
}

func writeReaderAtomic(destPath string, r io.Reader, perm os.FileMode) error {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpPath := filepath.Join(dir, fmt.Sprintf(".%s.tmp-%s", filepath.Base(destPath), randomHex(6)))
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(out, r); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func probeToolVersion(ctx context.Context, toolID, binPath string) string {
	var args []string
	switch toolID {
	case ToolFFmpeg:
		args = []string{"-version"}
	default:
		args = []string{"--version"}
	}
	res, err := RunCommand(ctx, binPath, args, ExecOptions{Timeout: 5 * time.Second})
	if err != nil && res.Stdout == "" {
		return ""
	}
	firstLine := strings.TrimSpace(strings.Split(strings.TrimSpace(res.Stdout), "\n")[0])
	return firstLine
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}
