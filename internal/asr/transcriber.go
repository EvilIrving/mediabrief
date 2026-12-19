package asr

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/media"
)

const (
	EngineMacOSMLX             = "macos-mlx"
	EngineMacOSWhisperCoreML   = "macos-whisper-coreml"
	EngineWindowsWhisperCUDA   = "windows-whisper-cuda"
	EngineWindowsWhisperVulkan = "windows-whisper-vulkan"
	EngineWindowsONNXDirectML  = "windows-onnx-directml"
	EngineCloudOpenAI          = "cloud-openai"
)

type Progress struct {
	Stage   string  `json:"stage"`
	Percent float64 `json:"percent"`
	Message string  `json:"message,omitempty"`
}

type TranscribeOptions struct {
	Language           string
	Model              string
	Prompt             string
	Threads            int
	WordTimestamps     bool
	TranslateToEnglish bool
	Mirror             string
}

type TranscribeResult struct {
	EngineID    string              `json:"engine_id"`
	Model       string              `json:"model"`
	Language    string              `json:"language,omitempty"`
	Segments    []contracts.Segment `json:"segments"`
	RawText     string              `json:"raw_text"`
	DurationSec float64             `json:"duration_sec,omitempty"`
}

type Transcriber interface {
	Info(ctx context.Context) contracts.ASREngineInfo
	Transcribe(ctx context.Context, wavPath string, opts TranscribeOptions, onProgress func(Progress)) (TranscribeResult, error)
}

type CommandRunner func(ctx context.Context, name string, args []string, opts media.ExecOptions) (media.ExecResult, error)

type whisperCLIJSON struct {
	Result struct {
		Language string `json:"language"`
	} `json:"result"`
	CrispASR struct {
		Backend  string `json:"backend"`
		Language string `json:"language"`
	} `json:"crispasr"`
	Transcription []struct {
		Timestamps struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"timestamps"`
		Offsets struct {
			From *int64 `json:"from"`
			To   *int64 `json:"to"`
		} `json:"offsets"`
		Text     string `json:"text"`
		Language string `json:"language"`
	} `json:"transcription"`
}

var reASRControlTag = regexp.MustCompile(`<\|[^|>]+?\|>`)

func ParseWhisperCLIJSON(data []byte) (string, []contracts.Segment, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	if trimmed == "" {
		return "", nil, fmt.Errorf("empty whisper-cli JSON output")
	}

	var doc whisperCLIJSON
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return "", nil, fmt.Errorf("parse whisper-cli JSON: %w", err)
	}

	detectedLang := strings.TrimSpace(doc.Result.Language)
	if detectedLang == "" && !strings.EqualFold(strings.TrimSpace(doc.CrispASR.Language), "auto") {
		detectedLang = strings.TrimSpace(doc.CrispASR.Language)
	}

	segments := make([]contracts.Segment, 0, len(doc.Transcription))
	for _, item := range doc.Transcription {
		text := strings.TrimSpace(reASRControlTag.ReplaceAllString(item.Text, " "))
		if text == "" || isBlankWhisperMarker(text) {
			continue
		}
		if detectedLang == "" && item.Language != "" && !strings.EqualFold(item.Language, "auto") {
			detectedLang = strings.Trim(strings.TrimSpace(item.Language), "<|>")
		}
		var start, end float64
		if item.Offsets.From != nil && item.Offsets.To != nil {
			start = float64(*item.Offsets.From) / 1000.0
			end = float64(*item.Offsets.To) / 1000.0
		} else {
			start = parseClockTimestamp(item.Timestamps.From)
			end = parseClockTimestamp(item.Timestamps.To)
		}
		if end < start {
			end = start
		}
		segments = append(segments, contracts.Segment{
			Start: start,
			End:   end,
			Text:  text,
		})
	}

	return detectedLang, dedupeRunawayLoops(segments), nil
}

func dedupeRunawayLoops(segments []contracts.Segment) []contracts.Segment {
	if len(segments) < 3 {
		return segments
	}
	out := make([]contracts.Segment, 0, len(segments))
	repeatCount := 0
	var prevNorm string
	for _, seg := range segments {
		norm := strings.ToLower(strings.TrimSpace(seg.Text))
		if norm != "" && norm == prevNorm {
			repeatCount++
			if repeatCount >= 2 {
				continue
			}
		} else {
			prevNorm = norm
			repeatCount = 0
		}
		out = append(out, seg)
	}
	return out
}

func isBlankWhisperMarker(text string) bool {
	upper := strings.ToUpper(strings.TrimSpace(text))
	return upper == "[BLANK_AUDIO]" || upper == "(BLANK_AUDIO)" || upper == "[SILENCE]"
}

var reWhisperProgress = regexp.MustCompile(`progress\s*=\s*(\d{1,3})\s*%`)

func parseWhisperProgressLine(line string) (float64, bool) {
	m := reWhisperProgress.FindStringSubmatch(line)
	if len(m) != 2 {
		return 0, false
	}
	v, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	if v < 0 {
		v = 0
	}
	if v > 100 {
		v = 100
	}
	return float64(v), true
}

func parseClockTimestamp(ts string) float64 {
	ts = strings.TrimSpace(strings.ReplaceAll(ts, ",", "."))
	parts := strings.Split(ts, ":")
	if len(parts) == 3 {
		h, err1 := strconv.Atoi(parts[0])
		m, err2 := strconv.Atoi(parts[1])
		s, err3 := strconv.ParseFloat(parts[2], 64)
		if err1 == nil && err2 == nil && err3 == nil {
			return float64(h*3600+m*60) + s
		}
	}
	if len(parts) == 2 {
		m, err1 := strconv.Atoi(parts[0])
		s, err2 := strconv.ParseFloat(parts[1], 64)
		if err1 == nil && err2 == nil {
			return float64(m*60) + s
		}
	}
	return 0
}

func BuildRawText(segments []contracts.Segment) string {
	return media.BuildRawText(segments)
}

func maxSegmentEnd(segments []contracts.Segment) float64 {
	var maxEnd float64
	for _, s := range segments {
		if s.End > maxEnd {
			maxEnd = s.End
		}
	}
	return maxEnd
}

func emitProgress(fn func(Progress), stage string, pct float64, msg string) {
	if fn != nil {
		fn(Progress{Stage: stage, Percent: pct, Message: msg})
	}
}

func isFile(p string) bool {
	if p == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func lookPathOrDefault(fn func(string) (string, error), name string) (string, error) {
	if fn != nil {
		return fn(name)
	}
	return exec.LookPath(name)
}

func findBinaryInDirs(dirs []string, names []string) string {
	for _, d := range dirs {
		if d == "" {
			continue
		}
		for _, n := range names {
			p := filepath.Join(d, n)
			if isFile(p) {
				return p
			}
		}
	}
	return ""
}
