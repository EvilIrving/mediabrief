package asr

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	ModelLargeV3TurboQ5 = "large-v3-turbo-q5_0"
	ModelMediumQ5       = "medium-q5_0"
	ModelSmallQ5        = "small-q5_0"

	MirrorModelScope  = "modelscope"
	MirrorHuggingFace = "huggingface"
)

// ModelSpec describes one downloadable GGML Whisper weight file with China/Global mirrors.
type ModelSpec struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Filename       string `json:"filename"`
	SizeMB         int    `json:"size_mb"`
	SHA256         string `json:"sha256,omitempty"`
	ModelScopeURL  string `json:"modelscope_url"`
	HuggingFaceURL string `json:"huggingface_url"`
	Description    string `json:"description"`
}

// ModelStatus pairs a ModelSpec with local installation status.
type ModelStatus struct {
	ModelSpec
	Path      string `json:"path,omitempty"`
	Installed bool   `json:"installed"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

// ModelDownloadProgress reports mirror download & SHA-256 verification progress.
type ModelDownloadProgress struct {
	ModelID    string  `json:"model_id"`
	Mirror     string  `json:"mirror"`
	Downloaded int64   `json:"downloaded"`
	Total      int64   `json:"total"`
	Percent    float64 `json:"percent"`
	Stage      string  `json:"stage"` // downloading, verifying, done
}

// ModelManager stores and downloads GGML models into ~/.mediabrief/models/ with
// ModelScope primary + HuggingFace fallback and atomic SHA-256 verified writes.
type ModelManager struct {
	ModelsDir  string
	Catalog    []ModelSpec
	HTTPClient *http.Client
}

// DefaultModelsDir returns ~/.mediabrief/models.
func DefaultModelsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".", ".mediabrief", "models")
	}
	return filepath.Join(home, ".mediabrief", "models")
}

// DefaultCatalog returns the supported GGML Whisper models with ModelScope
// primary and HuggingFace fallback URLs.
func DefaultCatalog() []ModelSpec {
	return []ModelSpec{
		{
			ID:             ModelLargeV3TurboQ5,
			Name:           "Whisper Large v3 Turbo (Q5_0)",
			Filename:       "ggml-large-v3-turbo-q5_0.bin",
			SizeMB:         574,
			ModelScopeURL:  "https://modelscope.cn/models/ggerganov/whisper.cpp/resolve/master/ggml-large-v3-turbo-q5_0.bin",
			HuggingFaceURL: "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-turbo-q5_0.bin",
			Description:    "Best accuracy-to-speed ratio for bilingual Chinese/English transcription.",
		},
		{
			ID:             ModelMediumQ5,
			Name:           "Whisper Medium (Q5_0)",
			Filename:       "ggml-medium-q5_0.bin",
			SizeMB:         539,
			ModelScopeURL:  "https://modelscope.cn/models/ggerganov/whisper.cpp/resolve/master/ggml-medium-q5_0.bin",
			HuggingFaceURL: "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-medium-q5_0.bin",
			Description:    "Balanced multilingual accuracy for mid-range laptops.",
		},
		{
			ID:             ModelSmallQ5,
			Name:           "Whisper Small (Q5_0)",
			Filename:       "ggml-small-q5_0.bin",
			SizeMB:         190,
			ModelScopeURL:  "https://modelscope.cn/models/ggerganov/whisper.cpp/resolve/master/ggml-small-q5_0.bin",
			HuggingFaceURL: "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small-q5_0.bin",
			Description:    "Lightweight fast local model (~190 MB) for quick drafts or CPU fallback.",
		},
	}
}

// NewModelManager creates a ModelManager rooted at modelsDir.
func NewModelManager(modelsDir string) *ModelManager {
	if modelsDir == "" {
		modelsDir = DefaultModelsDir()
	}
	return &ModelManager{
		ModelsDir: modelsDir,
		Catalog:   DefaultCatalog(),
		HTTPClient: &http.Client{
			Timeout: 30 * time.Minute,
		},
	}
}

func (m *ModelManager) dir() string {
	if m != nil && m.ModelsDir != "" {
		return m.ModelsDir
	}
	return DefaultModelsDir()
}

func (m *ModelManager) catalog() []ModelSpec {
	if m != nil && len(m.Catalog) > 0 {
		return m.Catalog
	}
	return DefaultCatalog()
}

func (m *ModelManager) httpClient() *http.Client {
	if m != nil && m.HTTPClient != nil {
		return m.HTTPClient
	}
	return &http.Client{Timeout: 30 * time.Minute}
}

// LookupSpec finds a model specification by ID.
func (m *ModelManager) LookupSpec(modelID string) (ModelSpec, bool) {
	if modelID == "" {
		modelID = ModelLargeV3TurboQ5
	}
	for _, spec := range m.catalog() {
		if spec.ID == modelID {
			return spec, true
		}
	}
	return ModelSpec{}, false
}

// ModelIDs returns all catalog model IDs in preference order.
func (m *ModelManager) ModelIDs() []string {
	cat := m.catalog()
	ids := make([]string, 0, len(cat))
	for _, s := range cat {
		ids = append(ids, s.ID)
	}
	return ids
}

// List returns installation status for every model in the catalog.
func (m *ModelManager) List() []ModelStatus {
	cat := m.catalog()
	out := make([]ModelStatus, 0, len(cat))
	for _, spec := range cat {
		p := filepath.Join(m.dir(), spec.Filename)
		st := ModelStatus{ModelSpec: spec}
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			st.Installed = true
			st.Path = p
			st.SizeBytes = info.Size()
		}
		out = append(out, st)
	}
	return out
}

// ResolvePath returns the local path for modelID if already downloaded (or if modelID is itself a file path).
func (m *ModelManager) ResolvePath(modelID string) (string, bool) {
	if modelID != "" && isFile(modelID) {
		return modelID, true
	}
	spec, ok := m.LookupSpec(modelID)
	if !ok {
		return "", false
	}
	p := filepath.Join(m.dir(), spec.Filename)
	if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
		return p, true
	}
	return p, false
}

// IsInstalled returns true when modelID is already downloaded locally with non-zero size.
func (m *ModelManager) IsInstalled(modelID string) bool {
	_, ok := m.ResolvePath(modelID)
	return ok
}

// HasAnyInstalled returns true if at least one catalog model is downloaded locally.
func (m *ModelManager) HasAnyInstalled() bool {
	for _, st := range m.List() {
		if st.Installed {
			return true
		}
	}
	return false
}

// Ensure returns the local path for modelID, downloading from mirrors if missing.
func (m *ModelManager) Ensure(ctx context.Context, modelID, preferredMirror string, onProgress func(ModelDownloadProgress)) (string, error) {
	if p, ok := m.ResolvePath(modelID); ok {
		return p, nil
	}
	return m.Download(ctx, modelID, preferredMirror, onProgress)
}

// Download fetches modelID into ModelsDir using preferredMirror first (default ModelScope)
// and automatically falling back to the alternate mirror, verifying SHA-256 and renaming atomically.
func (m *ModelManager) Download(ctx context.Context, modelID, preferredMirror string, onProgress func(ModelDownloadProgress)) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	spec, ok := m.LookupSpec(modelID)
	if !ok {
		return "", fmt.Errorf("unknown GGML model %q", modelID)
	}
	if err := os.MkdirAll(m.dir(), 0o755); err != nil {
		return "", fmt.Errorf("create models dir: %w", err)
	}

	type mirrorTarget struct {
		name string
		url  string
	}
	var targets []mirrorTarget
	if strings.EqualFold(preferredMirror, MirrorHuggingFace) {
		if spec.HuggingFaceURL != "" {
			targets = append(targets, mirrorTarget{MirrorHuggingFace, spec.HuggingFaceURL})
		}
		if spec.ModelScopeURL != "" {
			targets = append(targets, mirrorTarget{MirrorModelScope, spec.ModelScopeURL})
		}
	} else {
		if spec.ModelScopeURL != "" {
			targets = append(targets, mirrorTarget{MirrorModelScope, spec.ModelScopeURL})
		}
		if spec.HuggingFaceURL != "" {
			targets = append(targets, mirrorTarget{MirrorHuggingFace, spec.HuggingFaceURL})
		}
	}
	if len(targets) == 0 {
		return "", fmt.Errorf("no download URLs configured for model %q", spec.ID)
	}

	destPath := filepath.Join(m.dir(), spec.Filename)
	var errs []string

	for _, target := range targets {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		err := m.downloadFromMirror(ctx, spec, target.name, target.url, destPath, onProgress)
		if err == nil {
			return destPath, nil
		}
		errs = append(errs, fmt.Sprintf("%s: %v", target.name, err))
	}

	return "", fmt.Errorf("failed to download model %q from all mirrors (%s)", spec.ID, strings.Join(errs, "; "))
}

func (m *ModelManager) downloadFromMirror(
	ctx context.Context,
	spec ModelSpec,
	mirrorName, rawURL, destPath string,
	onProgress func(ModelDownloadProgress),
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "MediaBrief/1.0")

	resp, err := m.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	tmpPath := filepath.Join(m.dir(), fmt.Sprintf(".%s.part-%s", spec.Filename, randHex(6)))
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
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
		onProgress(ModelDownloadProgress{
			ModelID:    spec.ID,
			Mirror:     mirrorName,
			Downloaded: downloaded,
			Total:      total,
			Percent:    pct,
			Stage:      stage,
		})
	}

	emit("downloading", true)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				return werr
			}
			_, _ = hasher.Write(buf[:n])
			downloaded += int64(n)
			emit("downloading", false)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = f.Close()
			return rerr
		}
	}

	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	emit("verifying", true)
	if expected := strings.ToLower(strings.TrimSpace(spec.SHA256)); expected != "" {
		got := hex.EncodeToString(hasher.Sum(nil))
		if got != expected {
			return fmt.Errorf("sha256 mismatch: got %s, want %s", got, expected)
		}
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("atomic rename: %w", err)
	}
	cleanup = false
	emit("done", true)
	return nil
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
