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
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	ToolYTDLP       = "yt-dlp"
	ToolFFmpeg      = "ffmpeg"
	ToolDeno        = "deno"
	ToolCrispASR    = "crispasr"
	ToolCrispASRCPU = "crispasr-cpu"
)

type ToolStatus struct {
	ID        string `json:"id"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
	Installed bool   `json:"installed"`
	Source    string `json:"source"`
}

type DownloadProgress struct {
	ToolID     string  `json:"tool_id"`
	Downloaded int64   `json:"downloaded"`
	Total      int64   `json:"total"`
	Percent    float64 `json:"percent"`
	Stage      string  `json:"stage"`
}

type DownloadSpec struct {
	URL         string
	SHA256      string
	ArchiveType string
	BinaryName  string
}

type Toolkit struct {
	ToolsDir            string
	GOOS                string
	GOARCH              string
	ProxyURL            string
	HTTPClient          *http.Client
	Specs               map[string]DownloadSpec
	DisableSystemLookup bool
	LookPathFn          func(string) (string, error)
}

func DefaultToolsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".", ".mediabrief", "tools")
	}
	return filepath.Join(home, ".mediabrief", "tools")
}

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
		if strings.TrimSpace(t.ProxyURL) == "" {
			return t.HTTPClient
		}
	}
	if t != nil && strings.TrimSpace(t.ProxyURL) != "" {
		if u, err := url.Parse(strings.TrimSpace(t.ProxyURL)); err == nil {
			tr := http.DefaultTransport.(*http.Transport).Clone()
			tr.Proxy = http.ProxyURL(u)
			return &http.Client{Transport: tr, Timeout: 15 * time.Minute}
		}
	}
	if t != nil && t.HTTPClient != nil {
		return t.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Minute}
}

func (t *Toolkit) SetProxyURL(proxyURL string) {
	if t != nil {
		t.ProxyURL = strings.TrimSpace(proxyURL)
	}
}

func (t *Toolkit) lookPath(name string) (string, error) {
	if t != nil && t.LookPathFn != nil {
		return t.LookPathFn(name)
	}
	return exec.LookPath(name)
}

func (t *Toolkit) binaryFilename(toolID string) string {
	base := toolID
	if toolID == ToolCrispASRCPU {
		base = ToolCrispASR
	}
	if t.goos() == "windows" {
		if !strings.HasSuffix(strings.ToLower(base), ".exe") {
			return base + ".exe"
		}
	}
	return base
}

func (t *Toolkit) PrivateBinaryPath(toolID string) string {
	return filepath.Join(t.toolsDir(), toolID, t.binaryFilename(toolID))
}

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

func (t *Toolkit) Status(ctx context.Context, toolID string) ToolStatus {
	st := t.Lookup(toolID)
	if !st.Installed {
		return st
	}
	st.Version = probeToolVersion(ctx, toolID, st.Path)
	return st
}

func (t *Toolkit) StatusAll(ctx context.Context) []ToolStatus {
	ids := []string{ToolYTDLP, ToolFFmpeg, ToolDeno, ToolCrispASR}
	out := make([]ToolStatus, 0, len(ids))
	for _, id := range ids {
		out = append(out, t.Status(ctx, id))
	}
	return out
}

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
	case ToolCrispASR:
		switch {
		case osName == "darwin" && arch == "arm64":
			return DownloadSpec{
				URL:         "https://github.com/CrispStrobe/CrispASR/releases/download/v0.8.61/crispasr-macos-arm64.tar.gz",
				SHA256:      "d01952d298a0e9f865b0bb73fb83996acc9e54119445e6582405fdc6068f3e5e",
				ArchiveType: "tar.gz",
				BinaryName:  "crispasr",
			}, nil
		case osName == "darwin" && arch == "amd64":
			return DownloadSpec{
				URL:         "https://github.com/CrispStrobe/CrispASR/releases/download/v0.8.61/crispasr-macos-x86_64.tar.gz",
				SHA256:      "d6b3e562658f5e87e3ca7925cce2685f22867e7545665e671523013403de6409",
				ArchiveType: "tar.gz",
				BinaryName:  "crispasr",
			}, nil
		case osName == "windows" && arch == "amd64":
			return DownloadSpec{
				URL:         "https://github.com/CrispStrobe/CrispASR/releases/download/v0.8.61/crispasr-windows-x86_64-vulkan.zip",
				SHA256:      "528de6bcf1c98691a7c6900ab2599c194725b62613b77429ea534b43b70a8071",
				ArchiveType: "zip",
				BinaryName:  "crispasr.exe",
			}, nil
		case osName == "windows" && arch == "arm64":
			return DownloadSpec{
				URL:         "https://github.com/CrispStrobe/CrispASR/releases/download/v0.8.61/crispasr-windows-x86_64-cpu.zip",
				SHA256:      "35dcb2920a5b0f8f2f9c4f70245baa3ba02b3ad67658e6415273898bb9ae7dee",
				ArchiveType: "zip",
				BinaryName:  "crispasr.exe",
			}, nil
		}
	case ToolCrispASRCPU:
		if osName == "windows" && (arch == "amd64" || arch == "arm64") {
			return DownloadSpec{
				URL:         "https://github.com/CrispStrobe/CrispASR/releases/download/v0.8.61/crispasr-windows-x86_64-cpu.zip",
				SHA256:      "35dcb2920a5b0f8f2f9c4f70245baa3ba02b3ad67658e6415273898bb9ae7dee",
				ArchiveType: "zip",
				BinaryName:  "crispasr.exe",
			}, nil
		}
	}

	return DownloadSpec{}, fmt.Errorf("no download spec for tool %q on %s/%s", toolID, osName, arch)
}

func (t *Toolkit) Ensure(ctx context.Context, toolID string, onProgress func(DownloadProgress)) (ToolStatus, error) {
	st := t.Lookup(toolID)
	if st.Installed {
		return st, nil
	}
	return t.Install(ctx, toolID, onProgress)
}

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

func isCompanionRuntimeAsset(base string) bool {
	lower := strings.ToLower(base)
	return strings.HasSuffix(lower, ".dll") ||
		strings.HasSuffix(lower, ".dylib") ||
		strings.HasSuffix(lower, ".so") ||
		strings.Contains(lower, ".so.") ||
		lower == "license" ||
		lower == "license.txt" ||
		lower == "third_party_notices.txt"
}

func extractBinaryFromZip(zipPath, targetBase, destPath string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	wantLower := strings.ToLower(targetBase)
	destDir := filepath.Dir(destPath)

	var targetEntry *zip.File
	var targetArchiveDir string
	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		clean := path.Clean(strings.ReplaceAll(entry.Name, "\\", "/"))
		if strings.HasPrefix(clean, "..") || strings.Contains(clean, "/../") {
			continue
		}
		if strings.ToLower(path.Base(clean)) == wantLower {
			targetEntry = entry
			targetArchiveDir = path.Dir(clean)
			break
		}
	}
	if targetEntry == nil {
		return fmt.Errorf("binary %q not found in zip archive", targetBase)
	}

	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() || entry == targetEntry {
			continue
		}
		clean := path.Clean(strings.ReplaceAll(entry.Name, "\\", "/"))
		if strings.HasPrefix(clean, "..") || strings.Contains(clean, "/../") {
			continue
		}
		if path.Dir(clean) != targetArchiveDir {
			continue
		}
		base := path.Base(clean)
		if !isCompanionRuntimeAsset(base) {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return err
		}
		err = writeReaderAtomic(filepath.Join(destDir, base), rc, 0o755)
		_ = rc.Close()
		if err != nil {
			return err
		}
	}

	rc, err := targetEntry.Open()
	if err != nil {
		return err
	}
	err = writeReaderAtomic(destPath, rc, 0o755)
	_ = rc.Close()
	return err
}

func extractBinaryFromTarGz(tgzPath, targetBase, destPath string) error {
	wantLower := strings.ToLower(targetBase)
	destDir := filepath.Dir(destPath)

	targetArchiveDir, found, err := scanTarGz(tgzPath, func(clean string, r io.Reader) (bool, error) {
		if strings.ToLower(path.Base(clean)) == wantLower {
			return true, writeReaderAtomic(destPath, r, 0o755)
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("binary %q not found in tar.gz archive", targetBase)
	}

	_, _, err = scanTarGz(tgzPath, func(clean string, r io.Reader) (bool, error) {
		base := path.Base(clean)
		if strings.ToLower(base) == wantLower || path.Dir(clean) != targetArchiveDir {
			return false, nil
		}
		if !isCompanionRuntimeAsset(base) {
			return false, nil
		}
		return false, writeReaderAtomic(filepath.Join(destDir, base), r, 0o755)
	})
	return err
}

func scanTarGz(tgzPath string, visit func(clean string, r io.Reader) (stop bool, err error)) (matchedDir string, stopped bool, err error) {
	f, err := os.Open(tgzPath)
	if err != nil {
		return "", false, err
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return "", false, err
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", false, err
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		clean := path.Clean(strings.ReplaceAll(hdr.Name, "\\", "/"))
		if strings.HasPrefix(clean, "..") || strings.Contains(clean, "/../") {
			continue
		}
		stop, verr := visit(clean, tr)
		if verr != nil {
			return "", false, verr
		}
		if stop {
			return path.Dir(clean), true, nil
		}
	}
	return "", false, nil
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
	raw := strings.TrimSpace(res.Stdout)
	if raw == "" {
		raw = strings.TrimSpace(res.Stderr)
	}
	if err != nil && raw == "" {
		return ""
	}
	return parseToolVersionOutput(toolID, raw)
}

func parseToolVersionOutput(toolID, raw string) string {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if toolID == ToolCrispASR || toolID == ToolCrispASRCPU {
		for _, line := range lines {
			k, v, ok := strings.Cut(line, ":")
			if ok && strings.EqualFold(strings.TrimSpace(k), "version") {
				if ver := strings.TrimSpace(v); ver != "" {
					return ver
				}
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[0])
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}
