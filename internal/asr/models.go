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
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/media"
)

const (
	ModelSenseVoiceSmallQ8 = "sensevoice-small-q8_0"
	ModelQwen3ASR06BQ4K    = "qwen3-asr-0.6b-q4_k"
	ModelXASRZhenQ8        = "x-asr-zh-en-q8_0"
	ModelLargeV3TurboQ5    = "large-v3-turbo-q5_0"
	ModelSmallQ5_1         = "small-q5_1"
	ModelSmallQ5           = ModelSmallQ5_1
	ModelMediumQ5          = "medium-q5_0"
	ModelSileroVAD         = "silero-vad-v6.3.0"
	ModelSileroVADV5       = "silero-vad-v5.1.2"

	DefaultPrimaryModel = ModelSenseVoiceSmallQ8

	MirrorModelScope  = "modelscope"
	MirrorHFMirror    = "hf-mirror"
	MirrorHuggingFace = "huggingface"
)

type ModelSpec struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Backend        string `json:"backend,omitempty"`
	Filename       string `json:"filename"`
	SizeMB         int    `json:"size_mb"`
	SHA256         string `json:"sha256,omitempty"`
	ModelScopeURL  string `json:"modelscope_url,omitempty"`
	HFMirrorURL    string `json:"hf_mirror_url,omitempty"`
	HuggingFaceURL string `json:"huggingface_url"`
	Description    string `json:"description"`
	RequiresCrisp  bool   `json:"requires_crisp,omitempty"`
}

type ModelStatus struct {
	ModelSpec
	Path      string `json:"path,omitempty"`
	Installed bool   `json:"installed"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

type ModelDownloadProgress struct {
	ModelID    string  `json:"model_id"`
	Mirror     string  `json:"mirror"`
	Downloaded int64   `json:"downloaded"`
	Total      int64   `json:"total"`
	Percent    float64 `json:"percent"`
	Stage      string  `json:"stage"`
}

type ModelManager struct {
	ModelsDir  string
	ProxyURL   string
	Catalog    []ModelSpec
	HTTPClient *http.Client

	mu         sync.Mutex
	ensureLock media.KeyedLock
}

func hfMirrorURL(hfURL string) string {
	const prefix = "https://huggingface.co/"
	if !strings.HasPrefix(hfURL, prefix) {
		return ""
	}
	return "https://hf-mirror.com/" + strings.TrimPrefix(hfURL, prefix)
}

func DefaultModelsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".", ".mediabrief", "models")
	}
	return filepath.Join(home, ".mediabrief", "models")
}

func DefaultVADSpec() ModelSpec {
	hfURL := "https://huggingface.co/cstr/silero-vad-GGUF/resolve/baa429e63d02402131ff3ed4369e9b40d4981627/ggml-silero-v6.3.0.bin"
	return ModelSpec{
		ID:             ModelSileroVAD,
		Name:           "Silero VAD v6.3.0 (GGML)",
		Filename:       "ggml-silero-v6.3.0.bin",
		SizeMB:         1,
		SHA256:         "93ecafbf3a42360a17ae2149ed24745587ce599d981c386ea48ab6fabcffdbd1",
		HFMirrorURL:    hfMirrorURL(hfURL),
		HuggingFaceURL: hfURL,
		Description:    "Voice activity detection companion model preserving utterance onsets and preventing silence hallucinations.",
	}
}

func FallbackVADSpec() ModelSpec {
	hfURL := "https://huggingface.co/ggml-org/whisper-vad/resolve/main/ggml-silero-v5.1.2.bin"
	return ModelSpec{
		ID:             ModelSileroVADV5,
		Name:           "Silero VAD v5.1.2 (GGML)",
		Filename:       "ggml-silero-v5.1.2.bin",
		SizeMB:         1,
		SHA256:         "29940d98d42b91fbd05ce489f3ecf7c72f0a42f027e4875919a28fb4c04ea2cf",
		ModelScopeURL:  "https://modelscope.cn/models/ggml-org/silero-v5.1.2/resolve/master/ggml-silero-v5.1.2.bin",
		HFMirrorURL:    hfMirrorURL(hfURL),
		HuggingFaceURL: hfURL,
		Description:    "ModelScope-mirrored fallback VAD companion model.",
	}
}

func DefaultCatalog() []ModelSpec {
	senseVoiceHF := "https://huggingface.co/cstr/sensevoice-small-GGUF/resolve/main/sensevoice-small-q8_0.gguf"
	qwen3HF := "https://huggingface.co/cstr/qwen3-asr-0.6b-GGUF/resolve/0ad0cd8fb1ac09d2b76233443afd7a2982ec7d1c/qwen3-asr-0.6b-q4_k.gguf"
	xasrHF := "https://huggingface.co/cstr/x-asr-zh-en-GGUF/resolve/acb1a95eac809719a2c86d1048471f96fc6444ad/x-asr-zh-en-q8_0.gguf"
	turboHF := "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-turbo-q5_0.bin"
	smallHF := "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small-q5_1.bin"
	return []ModelSpec{
		{
			ID:             ModelSenseVoiceSmallQ8,
			Name:           "SenseVoice Small (Q8_0)",
			Backend:        "sensevoice",
			Filename:       "sensevoice-small-q8_0.gguf",
			SizeMB:         240,
			SHA256:         "6b84003db9da214c129bcdbb1c471d25b211775a905aecb253dd23aebf18b7f4",
			HFMirrorURL:    hfMirrorURL(senseVoiceHF),
			HuggingFaceURL: senseVoiceHF,
			Description:    "Fastest 5-language (zh/en/ja/ko/yue) model: 10.40% 1000-clip 5-lang error, 4.46% Korean CER, 65.7x GPU / 20.2x CPU realtime.",
			RequiresCrisp:  true,
		},
		{
			ID:             ModelQwen3ASR06BQ4K,
			Name:           "Qwen3-ASR 0.6B (Q4_K)",
			Backend:        "qwen3",
			Filename:       "qwen3-asr-0.6b-q4_k.gguf",
			SizeMB:         638,
			SHA256:         "968e5695eaa8a6cafa2da1e080869072fdba8f3509c4b8dc1f489d519629bc91",
			HFMirrorURL:    hfMirrorURL(qwen3HF),
			HuggingFaceURL: qwen3HF,
			Description:    "Highest zh/en/code-switching accuracy (7.94% 700-clip error, 8.31% long-form) with full native punctuation (36.4x GPU / 7.65x CPU).",
			RequiresCrisp:  true,
		},
		{
			ID:             ModelXASRZhenQ8,
			Name:           "X-ASR zh-en (Q8_0)",
			Backend:        "xasr",
			Filename:       "x-asr-zh-en-q8_0.gguf",
			SizeMB:         160,
			SHA256:         "1ca120084a1517cf02d96e44cdd9a9544f0c887f6d0149c9f85d151be6833a61",
			HFMirrorURL:    hfMirrorURL(xasrHF),
			HuggingFaceURL: xasrHF,
			Description:    "Compact 160 MB Chinese-English Zipformer2 transducer: 8.43% 700-clip zh/en error, 11.84% code-switching MER, streaming-capable.",
			RequiresCrisp:  true,
		},
		{
			ID:             ModelLargeV3TurboQ5,
			Name:           "Whisper Large v3 Turbo (Q5_0)",
			Backend:        "whisper",
			Filename:       "ggml-large-v3-turbo-q5_0.bin",
			SizeMB:         547,
			SHA256:         "394221709cd5ad1f40c46e6031ca61bce88931e6e088c188294c6d5a55ffa7e2",
			ModelScopeURL:  "https://modelscope.cn/models/lihuoo/whisper.cpp-asr-model-collection/resolve/master/large-v3-turbo-q5_0.bin",
			HFMirrorURL:    hfMirrorURL(turboHF),
			HuggingFaceURL: turboHF,
			Description:    "Universal 99-language Whisper Turbo (12.55% Japanese broadcast CER) with verified ModelScope, hf-mirror, and HuggingFace mirrors.",
		},
		{
			ID:             ModelSmallQ5_1,
			Name:           "Whisper Small (Q5_1)",
			Backend:        "whisper",
			Filename:       "ggml-small-q5_1.bin",
			SizeMB:         181,
			SHA256:         "ae85e4a935d7a567bd102fe55afc16bb595bdb618e11b2fc7591bc08120411bb",
			ModelScopeURL:  "https://modelscope.cn/models/cjc1887415157/whisper.cpp/resolve/master/ggml-small-q5_1.bin",
			HFMirrorURL:    hfMirrorURL(smallHF),
			HuggingFaceURL: smallHF,
			Description:    "Lightweight 181 MB 99-language fallback with ModelScope, hf-mirror, and HuggingFace mirrors.",
		},
	}
}

func NewModelManager(modelsDir string) *ModelManager {
	if modelsDir == "" {
		modelsDir = DefaultModelsDir()
	}
	return &ModelManager{
		ModelsDir:  modelsDir,
		Catalog:    DefaultCatalog(),
		HTTPClient: media.NewDownloadHTTPClient("", 30*time.Minute),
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

func (m *ModelManager) proxyURL() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.TrimSpace(m.ProxyURL)
}

func (m *ModelManager) httpClient() *http.Client {
	proxy := m.proxyURL()
	if m != nil && m.HTTPClient != nil && proxy == "" {
		return m.HTTPClient
	}
	if proxy != "" {
		return media.NewDownloadHTTPClient(proxy, 30*time.Minute)
	}
	if m != nil && m.HTTPClient != nil {
		return m.HTTPClient
	}
	return media.NewDownloadHTTPClient("", 30*time.Minute)
}

func (m *ModelManager) SetProxyURL(proxyURL string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.ProxyURL = strings.TrimSpace(proxyURL)
	m.mu.Unlock()
}

func normalizeLegacyModelID(modelID string) string {
	switch strings.TrimSpace(modelID) {
	case "small-q5_0":
		return ModelSmallQ5_1
	default:
		return strings.TrimSpace(modelID)
	}
}

func (m *ModelManager) LookupSpec(modelID string) (ModelSpec, bool) {
	raw := strings.TrimSpace(modelID)
	for _, spec := range m.catalog() {
		if spec.ID == raw {
			return spec, true
		}
	}
	norm := normalizeLegacyModelID(raw)
	for _, spec := range m.catalog() {
		if spec.ID == norm {
			return spec, true
		}
	}
	if norm == ModelSileroVAD {
		return DefaultVADSpec(), true
	}
	if norm == ModelSileroVADV5 {
		return FallbackVADSpec(), true
	}
	return ModelSpec{}, false
}

func (m *ModelManager) ModelIDs() []string {
	cat := m.catalog()
	ids := make([]string, 0, len(cat))
	for _, s := range cat {
		ids = append(ids, s.ID)
	}
	return ids
}

func (m *ModelManager) WhisperOnlyModelIDs() []string {
	cat := m.catalog()
	ids := make([]string, 0, len(cat))
	for _, s := range cat {
		if !s.RequiresCrisp {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

func (m *ModelManager) ResolveVADPath() (string, bool) {
	primary := filepath.Join(m.dir(), DefaultVADSpec().Filename)
	if info, err := os.Stat(primary); err == nil && !info.IsDir() && info.Size() > 0 {
		return primary, true
	}
	fallback := filepath.Join(m.dir(), FallbackVADSpec().Filename)
	if info, err := os.Stat(fallback); err == nil && !info.IsDir() && info.Size() > 0 {
		return fallback, true
	}
	return primary, false
}

func (m *ModelManager) EnsureVAD(ctx context.Context, preferredMirror string, onProgress func(ModelDownloadProgress)) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	primaryPath := filepath.Join(m.dir(), DefaultVADSpec().Filename)
	if info, err := os.Stat(primaryPath); err == nil && !info.IsDir() && info.Size() > 0 {
		return primaryPath, nil
	}
	release, err := m.ensureLock.Acquire(ctx, "vad")
	if err != nil {
		return "", err
	}
	defer release()
	if info, err := os.Stat(primaryPath); err == nil && !info.IsDir() && info.Size() > 0 {
		return primaryPath, nil
	}
	if p, err := m.downloadSpec(ctx, DefaultVADSpec(), preferredMirror, onProgress); err == nil {
		return p, nil
	} else if ctx.Err() != nil {
		return "", err
	}
	if p, ok := m.ResolveVADPath(); ok {
		return p, nil
	}
	return m.downloadSpec(ctx, FallbackVADSpec(), preferredMirror, onProgress)
}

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

func (m *ModelManager) IsInstalled(modelID string) bool {
	_, ok := m.ResolvePath(modelID)
	return ok
}

func (m *ModelManager) HasAnyInstalled() bool {
	for _, st := range m.List() {
		if st.Installed {
			return true
		}
	}
	return false
}

func (m *ModelManager) Ensure(ctx context.Context, modelID, preferredMirror string, onProgress func(ModelDownloadProgress)) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(modelID) == "" {
		modelID = DefaultPrimaryModel
	}
	if p, ok := m.ResolvePath(modelID); ok {
		return p, nil
	}
	spec, ok := m.LookupSpec(modelID)
	if !ok {
		return "", fmt.Errorf("unknown ASR model %q", modelID)
	}
	release, err := m.ensureLock.Acquire(ctx, spec.ID)
	if err != nil {
		return "", err
	}
	defer release()
	if p, ok := m.ResolvePath(spec.ID); ok {
		return p, nil
	}
	return m.downloadSpec(ctx, spec, preferredMirror, onProgress)
}

func (m *ModelManager) Download(ctx context.Context, modelID, preferredMirror string, onProgress func(ModelDownloadProgress)) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(modelID) == "" {
		modelID = DefaultPrimaryModel
	}
	spec, ok := m.LookupSpec(modelID)
	if !ok {
		return "", fmt.Errorf("unknown ASR model %q", modelID)
	}
	release, err := m.ensureLock.Acquire(ctx, spec.ID)
	if err != nil {
		return "", err
	}
	defer release()
	return m.downloadSpec(ctx, spec, preferredMirror, onProgress)
}

type mirrorTarget struct {
	name string
	url  string
}

func orderedMirrorTargets(spec ModelSpec, preferredMirror string) []mirrorTarget {
	var targets []mirrorTarget
	seen := make(map[string]bool, 3)
	add := func(name, raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || seen[raw] {
			return
		}
		seen[raw] = true
		targets = append(targets, mirrorTarget{name: name, url: raw})
	}

	if strings.EqualFold(preferredMirror, MirrorHuggingFace) {
		add(MirrorHuggingFace, spec.HuggingFaceURL)
		add(MirrorHFMirror, spec.HFMirrorURL)
		add(MirrorModelScope, spec.ModelScopeURL)
		return targets
	}
	add(MirrorModelScope, spec.ModelScopeURL)
	add(MirrorHFMirror, spec.HFMirrorURL)
	add(MirrorHuggingFace, spec.HuggingFaceURL)
	return targets
}

func (m *ModelManager) downloadSpec(ctx context.Context, spec ModelSpec, preferredMirror string, onProgress func(ModelDownloadProgress)) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := os.MkdirAll(m.dir(), 0o755); err != nil {
		return "", fmt.Errorf("create models dir: %w", err)
	}

	targets := orderedMirrorTargets(spec, preferredMirror)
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
