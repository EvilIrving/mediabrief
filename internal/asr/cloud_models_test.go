package asr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCloudOpenAIBackend_MultipartVerboseJSON(t *testing.T) {
	wavPath := filepath.Join(t.TempDir(), "clip.wav")
	if err := os.WriteFile(wavPath, []byte("RIFFmockwavpayload"), 0o644); err != nil {
		t.Fatal(err)
	}

	var gotAuth, gotModel, gotFormat, gotLang, gotPrompt, gotFilename, gotFileBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/audio/transcriptions" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			t.Errorf("ParseMultipartForm: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		gotModel = r.FormValue("model")
		gotFormat = r.FormValue("response_format")
		gotLang = r.FormValue("language")
		gotPrompt = r.FormValue("prompt")

		f, hdr, err := r.FormFile("file")
		if err != nil {
			t.Errorf("FormFile(file): %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer f.Close()
		gotFilename = hdr.Filename
		b, _ := io.ReadAll(f)
		gotFileBody = string(b)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"language": "english",
			"duration": 8.5,
			"text": "Hello cloud. Welcome home.",
			"segments": [
				{"start": 0.0, "end": 4.0, "text": "Hello cloud."},
				{"start": 4.2, "end": 8.5, "text": "Welcome home."}
			]
		}`))
	}))
	defer srv.Close()

	cloud := NewCloudOpenAIBackend(srv.URL+"/v1", "sk-secret-token", "whisper-1")
	cloud.HTTPClient = srv.Client()

	res, err := cloud.Transcribe(context.Background(), wavPath, TranscribeOptions{
		Language: "en",
		Prompt:   "MediaBrief",
	}, nil)
	if err != nil {
		t.Fatalf("CloudOpenAIBackend.Transcribe error: %v", err)
	}

	if gotAuth != "Bearer sk-secret-token" || gotModel != "whisper-1" || gotFormat != "verbose_json" || gotLang != "en" || gotPrompt != "MediaBrief" {
		t.Errorf("unexpected multipart headers/fields: auth=%q model=%q fmt=%q lang=%q prompt=%q", gotAuth, gotModel, gotFormat, gotLang, gotPrompt)
	}
	if gotFilename != "clip.wav" || gotFileBody != "RIFFmockwavpayload" {
		t.Errorf("unexpected uploaded file: name=%q body=%q", gotFilename, gotFileBody)
	}
	if res.EngineID != EngineCloudOpenAI || res.DurationSec != 8.5 || len(res.Segments) != 2 || res.Segments[1].Text != "Welcome home." {
		t.Errorf("unexpected Cloud TranscribeResult: %+v", res)
	}

	unconfigured := NewCloudOpenAIBackend(srv.URL+"/v1", "", "")
	info := unconfigured.Info(context.Background())
	if info.Available || info.Installed {
		t.Errorf("unconfigured cloud backend should report Available=false and Installed=false, got %+v", info)
	}
	if _, err := unconfigured.Transcribe(context.Background(), wavPath, TranscribeOptions{}, nil); err == nil {
		t.Errorf("expected error when API key is empty")
	}
}

func TestCloudOpenAIBackend_InfoReadiness(t *testing.T) {
	ctx := context.Background()

	empty := NewCloudOpenAIBackend("", "", "")
	infoEmpty := empty.Info(ctx)
	if infoEmpty.Available || infoEmpty.Installed {
		t.Fatalf("empty API key must report Available=false, Installed=false; got %+v", infoEmpty)
	}
	if infoEmpty.Detail != "API key required" {
		t.Errorf("empty API key Detail = %q, want %q", infoEmpty.Detail, "API key required")
	}

	blank := NewCloudOpenAIBackend("", "   ", "")
	infoBlank := blank.Info(ctx)
	if infoBlank.Available || infoBlank.Installed {
		t.Fatalf("whitespace API key must report Available=false, Installed=false; got %+v", infoBlank)
	}

	configured := NewCloudOpenAIBackend("", "sk-live-key", "whisper-1")
	infoReady := configured.Info(ctx)
	if !infoReady.Available || !infoReady.Installed {
		t.Fatalf("configured API key must report Available=true, Installed=true; got %+v", infoReady)
	}
	if infoReady.Detail != "Cloud API configured" {
		t.Errorf("configured API key Detail = %q, want %q", infoReady.Detail, "Cloud API configured")
	}
}

func TestModelManager_IsInstalled(t *testing.T) {
	modelsDir := t.TempDir()
	mgr := NewModelManager(modelsDir)

	if mgr.IsInstalled(ModelSmallQ5) {
		t.Fatalf("expected missing model %q to report IsInstalled=false", ModelSmallQ5)
	}
	if mgr.IsInstalled("nonexistent-model") {
		t.Fatalf("expected unknown model to report IsInstalled=false")
	}

	modelPath := filepath.Join(modelsDir, "ggml-small-q5_1.bin")
	if err := os.WriteFile(modelPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if mgr.IsInstalled(ModelSmallQ5) {
		t.Fatalf("expected zero-byte model file to report IsInstalled=false")
	}

	if err := os.WriteFile(modelPath, []byte("weights"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mgr.IsInstalled(ModelSmallQ5) || !mgr.IsInstalled("small-q5_0") {
		t.Fatalf("expected downloaded model %q and legacy alias to report IsInstalled=true", ModelSmallQ5)
	}
}

func TestDefaultCatalog_AllSpecsHaveVerifiedSHA256AndURLs(t *testing.T) {
	for _, spec := range append(DefaultCatalog(), DefaultVADSpec(), FallbackVADSpec()) {
		if len(strings.TrimSpace(spec.SHA256)) != 64 {
			t.Errorf("model %q missing 64-hex SHA256: %q", spec.ID, spec.SHA256)
		}
		if spec.HuggingFaceURL == "" {
			t.Errorf("model %q missing HuggingFaceURL", spec.ID)
		}
		if !strings.HasPrefix(spec.HFMirrorURL, "https://hf-mirror.com/") {
			t.Errorf("model %q missing hf-mirror URL: %q", spec.ID, spec.HFMirrorURL)
		}
		if spec.Filename == "" || spec.SizeMB <= 0 {
			t.Errorf("model %q invalid Filename/SizeMB: %+v", spec.ID, spec)
		}
	}
}

func TestModelManager_ModelScopeFallbackToHuggingFaceAndSHA256(t *testing.T) {
	weights := []byte("GGML-FAKE-WEIGHTS-PAYLOAD-1234567890")
	sum := sha256.Sum256(weights)
	validSHA := hex.EncodeToString(sum[:])

	var hitModelScope, hitHuggingFace int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ms/ggml-small-q5_0.bin":
			hitModelScope++
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/hf/ggml-small-q5_0.bin":
			hitHuggingFace++
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(weights)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	modelsDir := t.TempDir()
	mgr := &ModelManager{
		ModelsDir:  modelsDir,
		HTTPClient: srv.Client(),
		Catalog: []ModelSpec{
			{
				ID:             ModelSmallQ5,
				Name:           "Small Q5",
				Filename:       "ggml-small-q5_0.bin",
				SizeMB:         190,
				SHA256:         validSHA,
				ModelScopeURL:  srv.URL + "/ms/ggml-small-q5_0.bin",
				HuggingFaceURL: srv.URL + "/hf/ggml-small-q5_0.bin",
			},
		},
	}

	var mirrorsSeen []string
	gotPath, err := mgr.Ensure(context.Background(), ModelSmallQ5, MirrorModelScope, func(p ModelDownloadProgress) {
		mirrorsSeen = append(mirrorsSeen, p.Mirror)
	})
	if err != nil {
		t.Fatalf("ModelManager.Ensure fallback error: %v", err)
	}
	if hitModelScope != 1 || hitHuggingFace != 1 {
		t.Errorf("expected 1 ModelScope attempt then 1 HuggingFace fallback, got ms=%d hf=%d", hitModelScope, hitHuggingFace)
	}
	if !strings.Contains(strings.Join(mirrorsSeen, ","), MirrorHuggingFace) {
		t.Errorf("expected huggingface mirror in progress callbacks, got %v", mirrorsSeen)
	}
	data, err := os.ReadFile(gotPath)
	if err != nil || string(data) != string(weights) {
		t.Fatalf("downloaded model content mismatch: err=%v", err)
	}

	cachedPath, err := mgr.Ensure(context.Background(), ModelSmallQ5, MirrorModelScope, nil)
	if err != nil || cachedPath != gotPath || hitHuggingFace != 1 {
		t.Fatalf("expected cached Ensure hit without extra HTTP requests, got path=%q hf=%d err=%v", cachedPath, hitHuggingFace, err)
	}

	badMgr := &ModelManager{
		ModelsDir:  t.TempDir(),
		HTTPClient: srv.Client(),
		Catalog: []ModelSpec{
			{
				ID:             ModelSmallQ5,
				Filename:       "ggml-small-q5_0.bin",
				SHA256:         strings.Repeat("f", 64),
				ModelScopeURL:  srv.URL + "/hf/ggml-small-q5_0.bin",
				HuggingFaceURL: srv.URL + "/hf/ggml-small-q5_0.bin",
			},
		},
	}
	if _, err := badMgr.Download(context.Background(), ModelSmallQ5, MirrorModelScope, nil); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected sha256 mismatch error, got %v", err)
	}
	if _, ok := badMgr.ResolvePath(ModelSmallQ5); ok {
		t.Fatalf("corrupted model should not be installed")
	}
}

func TestModelManager_HFMirrorOrderAndConcurrentDedup(t *testing.T) {
	weights := []byte("GGUF-SENSEVOICE-WEIGHTS-OK")
	sum := sha256.Sum256(weights)
	validSHA := hex.EncodeToString(sum[:])

	spec := ModelSpec{
		ID:             ModelSenseVoiceSmallQ8,
		Filename:       "sensevoice-small-q8_0.gguf",
		SHA256:         validSHA,
		ModelScopeURL:  "https://modelscope.cn/example",
		HFMirrorURL:    "https://hf-mirror.com/example",
		HuggingFaceURL: "https://huggingface.co/example",
	}
	msOrder := orderedMirrorTargets(spec, MirrorModelScope)
	if len(msOrder) != 3 || msOrder[0].name != MirrorModelScope || msOrder[1].name != MirrorHFMirror || msOrder[2].name != MirrorHuggingFace {
		t.Fatalf("unexpected modelscope order: %+v", msOrder)
	}
	hfOrder := orderedMirrorTargets(spec, MirrorHuggingFace)
	if len(hfOrder) != 3 || hfOrder[0].name != MirrorHuggingFace || hfOrder[1].name != MirrorHFMirror || hfOrder[2].name != MirrorModelScope {
		t.Fatalf("unexpected huggingface order: %+v", hfOrder)
	}

	var mu sync.Mutex
	var visited []string
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		visited = append(visited, r.URL.Path)
		mu.Unlock()
		hits.Add(1)
		switch r.URL.Path {
		case "/hfmirror-ok":
			time.Sleep(30 * time.Millisecond)
			_, _ = w.Write(weights)
		case "/hfmirror-bad":
			_, _ = w.Write([]byte("corrupt"))
		case "/hf-ok":
			_, _ = w.Write(weights)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Without ModelScopeURL, default domestic mode hits hf-mirror first without touching huggingface.co.
	mgr := NewModelManager(t.TempDir())
	mgr.HTTPClient = srv.Client()
	mgr.Catalog = []ModelSpec{{
		ID:             ModelSenseVoiceSmallQ8,
		Filename:       "sensevoice-small-q8_0.gguf",
		SHA256:         validSHA,
		HFMirrorURL:    srv.URL + "/hfmirror-ok",
		HuggingFaceURL: srv.URL + "/hf-ok",
	}}

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := mgr.Ensure(context.Background(), ModelSenseVoiceSmallQ8, MirrorModelScope, nil)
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
		t.Fatalf("expected 1 deduplicated hf-mirror download, got %d (%v)", got, visited)
	}
	if strings.Join(visited, ",") != "/hfmirror-ok" {
		t.Fatalf("expected only /hfmirror-ok, got %v", visited)
	}

	// Bad SHA256 on hf-mirror falls back to huggingface.
	visited = nil
	fbMgr := NewModelManager(t.TempDir())
	fbMgr.HTTPClient = srv.Client()
	fbMgr.Catalog = []ModelSpec{{
		ID:             ModelSenseVoiceSmallQ8,
		Filename:       "sensevoice-small-q8_0.gguf",
		SHA256:         validSHA,
		HFMirrorURL:    srv.URL + "/hfmirror-bad",
		HuggingFaceURL: srv.URL + "/hf-ok",
	}}
	if _, err := fbMgr.Ensure(context.Background(), ModelSenseVoiceSmallQ8, MirrorModelScope, nil); err != nil {
		t.Fatalf("expected fallback to huggingface after hf-mirror sha mismatch: %v", err)
	}
	if got := strings.Join(visited, ","); got != "/hfmirror-bad,/hf-ok" {
		t.Fatalf("expected /hfmirror-bad,/hf-ok, got %q", got)
	}
}
