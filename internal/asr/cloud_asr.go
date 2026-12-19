package asr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

const (
	defaultCloudBaseURL = "https://api.openai.com/v1"
	defaultCloudModel   = "whisper-1"
)

// CloudOpenAIBackend implements OpenAI-compatible multipart `/audio/transcriptions`
// (OpenAI Whisper, Groq, Qwen Audio, ElevenLabs, etc.) for thin laptops without
// local model weights.
type CloudOpenAIBackend struct {
	BaseURL    string
	APIKey     string
	Model      string
	HTTPClient *http.Client
}

// NewCloudOpenAIBackend creates a cross-platform Cloud ASR backend.
func NewCloudOpenAIBackend(baseURL, apiKey, model string) *CloudOpenAIBackend {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultCloudBaseURL
	}
	if strings.TrimSpace(model) == "" {
		model = defaultCloudModel
	}
	return &CloudOpenAIBackend{
		BaseURL: strings.TrimSpace(baseURL),
		APIKey:  strings.TrimSpace(apiKey),
		Model:   strings.TrimSpace(model),
		HTTPClient: &http.Client{
			Timeout: 10 * time.Minute,
		},
	}
}

func (b *CloudOpenAIBackend) endpointURL() string {
	base := strings.TrimRight(strings.TrimSpace(b.BaseURL), "/")
	if base == "" {
		base = defaultCloudBaseURL
	}
	if strings.HasSuffix(strings.ToLower(base), "/audio/transcriptions") {
		return base
	}
	return base + "/audio/transcriptions"
}

func (b *CloudOpenAIBackend) httpClient() *http.Client {
	if b != nil && b.HTTPClient != nil {
		return b.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

// Info reports Cloud ASR configuration readiness.
func (b *CloudOpenAIBackend) Info(_ context.Context) contracts.ASREngineInfo {
	defaultModel := b.Model
	if defaultModel == "" {
		defaultModel = defaultCloudModel
	}
	configured := strings.TrimSpace(b.APIKey) != ""
	detail := "API key required"
	if configured {
		detail = "Cloud API configured"
	}
	return contracts.ASREngineInfo{
		ID:           EngineCloudOpenAI,
		Name:         "Cloud ASR (OpenAI Compatible)",
		Platform:     "all",
		Accelerator:  "Cloud API",
		QualityTier:  "Cloud Fallback",
		Available:    configured,
		Installed:    configured,
		Detail:       detail,
		DefaultModel: defaultModel,
		Models: []string{
			"whisper-1",
			"gpt-4o-mini-transcribe",
			"whisper-large-v3-turbo",
		},
	}
}

type cloudVerboseJSON struct {
	Language string  `json:"language"`
	Duration float64 `json:"duration"`
	Text     string  `json:"text"`
	Segments []struct {
		Start float64 `json:"start"`
		End   float64 `json:"end"`
		Text  string  `json:"text"`
	} `json:"segments"`
}

// Transcribe uploads wavPath via multipart/form-data to `/audio/transcriptions`
// requesting `verbose_json` segments.
func (b *CloudOpenAIBackend) Transcribe(ctx context.Context, wavPath string, opts TranscribeOptions, onProgress func(Progress)) (TranscribeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(b.APIKey) == "" {
		return TranscribeResult{}, fmt.Errorf("cloud ASR API key is not configured")
	}

	audioFile, err := os.Open(wavPath)
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("open audio file %s: %w", wavPath, err)
	}
	defer audioFile.Close()

	model := strings.TrimSpace(opts.Model)
	if model == "" {
		model = strings.TrimSpace(b.Model)
	}
	if model == "" {
		model = defaultCloudModel
	}

	emitProgress(onProgress, "preparing", 10, "Encoding multipart audio upload")
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	part, err := mw.CreateFormFile("file", filepath.Base(wavPath))
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("create multipart file field: %w", err)
	}
	if _, err := io.Copy(part, audioFile); err != nil {
		return TranscribeResult{}, fmt.Errorf("copy audio file into multipart body: %w", err)
	}

	_ = mw.WriteField("model", model)
	_ = mw.WriteField("response_format", "verbose_json")
	if opts.Language != "" && !strings.EqualFold(opts.Language, "auto") {
		_ = mw.WriteField("language", opts.Language)
	}
	if opts.Prompt != "" {
		_ = mw.WriteField("prompt", opts.Prompt)
	}
	if err := mw.Close(); err != nil {
		return TranscribeResult{}, fmt.Errorf("finalize multipart form: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpointURL(), &body)
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("build cloud ASR request: %w", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(b.APIKey))

	emitProgress(onProgress, "transcribing", 35, "Uploading audio to Cloud ASR")
	resp, err := b.httpClient().Do(req)
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("cloud ASR request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024))
	if err != nil {
		return TranscribeResult{}, fmt.Errorf("read cloud ASR response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(respBytes))
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		return TranscribeResult{}, fmt.Errorf("cloud ASR HTTP %d: %s", resp.StatusCode, snippet)
	}

	emitProgress(onProgress, "finalizing", 90, "Parsing cloud transcription segments")
	var parsed cloudVerboseJSON
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return TranscribeResult{}, fmt.Errorf("decode cloud ASR JSON: %w", err)
	}

	segments := make([]contracts.Segment, 0, len(parsed.Segments))
	for _, s := range parsed.Segments {
		t := strings.TrimSpace(s.Text)
		if t == "" {
			continue
		}
		end := s.End
		if end < s.Start {
			end = s.Start
		}
		segments = append(segments, contracts.Segment{
			Start: s.Start,
			End:   end,
			Text:  t,
		})
	}

	rawText := strings.TrimSpace(parsed.Text)
	if len(segments) == 0 && rawText != "" {
		segments = append(segments, contracts.Segment{
			Start: 0,
			End:   parsed.Duration,
			Text:  rawText,
		})
	}
	if rawText == "" {
		rawText = BuildRawText(segments)
	}

	lang := strings.TrimSpace(parsed.Language)
	if lang == "" && opts.Language != "" && !strings.EqualFold(opts.Language, "auto") {
		lang = opts.Language
	}
	duration := parsed.Duration
	if duration == 0 {
		duration = maxSegmentEnd(segments)
	}

	emitProgress(onProgress, "done", 100, "Cloud transcription complete")
	return TranscribeResult{
		EngineID:    EngineCloudOpenAI,
		Model:       model,
		Language:    lang,
		Segments:    segments,
		RawText:     rawText,
		DurationSec: duration,
	}, nil
}
