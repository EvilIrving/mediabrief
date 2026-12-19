package contracts

import "time"

// Segment represents one timestamped caption or speech recognition segment.
type Segment struct {
	Start float64 `json:"start"` // seconds
	End   float64 `json:"end"`   // seconds
	Text  string  `json:"text"`
}

// MediaMeta captures source metadata for a video, podcast, or local file.
type MediaMeta struct {
	ID           string    `json:"id"`
	URL          string    `json:"url,omitempty"`
	LocalPath    string    `json:"local_path,omitempty"`
	Platform     string    `json:"platform"` // youtube, bilibili, xiaoyuzhou, local, generic
	Title        string    `json:"title"`
	Channel      string    `json:"channel,omitempty"`
	DurationSec  float64   `json:"duration_sec,omitempty"`
	Language     string    `json:"language,omitempty"`
	SourceMethod string    `json:"source_method"` // subtitles, asr:<engine>, text-file
	CreatedAt    time.Time `json:"created_at"`
}

// TranscriptBundle is the canonical handoff artifact produced by the Agent
// exploration stage and consumed by the deterministic Summary pipeline (and
// future Phase-2 Brief deep-reading/QC pipeline).
type TranscriptBundle struct {
	Meta        MediaMeta `json:"meta"`
	RawText     string    `json:"raw_text"`     // written to source.txt
	Segments    []Segment `json:"segments"`     // written to segments.json
	ArtifactDir string    `json:"artifact_dir"` // ~/.mediabrief/artifacts/<id>
	AudioPath   string    `json:"audio_path,omitempty"`
}

// SummaryResult holds the outputs of the deterministic summarization and
// transcript-cleaning pipeline.
type SummaryResult struct {
	SessionID       string    `json:"session_id"`
	ArtifactDir     string    `json:"artifact_dir"`
	OutputLanguage  string    `json:"output_language"` // zh, en, ja, ko
	Mode            string    `json:"mode"`            // standard, two_step, brief_reading (Phase 2)
	SummaryMarkdown string    `json:"summary_markdown"`
	CleanTranscript string    `json:"clean_transcript"`
	PromptDraft     string    `json:"prompt_draft,omitempty"`
	Model           string    `json:"model"`
	GeneratedAt     time.Time `json:"generated_at"`
}

// ToolCallState tracks the lifecycle of one tool call inside an Agent session.
type ToolCallState string

const (
	ToolRunning ToolCallState = "running"
	ToolDone    ToolCallState = "done"
	ToolFailed  ToolCallState = "failed"
)

// ToolEvent describes a single collapsible Agent tool step rendered in chat.
type ToolEvent struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Summary   string        `json:"summary"`
	ArgsJSON  string        `json:"args_json,omitempty"`
	Output    string        `json:"output,omitempty"`
	Error     string        `json:"error,omitempty"`
	State     ToolCallState `json:"state"`
	StartedAt time.Time     `json:"started_at"`
	EndedAt   *time.Time    `json:"ended_at,omitempty"`
}

// ActionKind classifies an inline human-in-the-loop prompt from the Agent.
type ActionKind string

const (
	ActionNeedCookie   ActionKind = "need_cookie"
	ActionChooseFormat ActionKind = "choose_format"
	ActionConfirmTool  ActionKind = "confirm_tool"
)

// ActionOption is one clickable choice in an inline Agent action card.
type ActionOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Primary     bool   `json:"primary,omitempty"`
}

// ActionRequest pauses the Agent turn cleanly and asks the user for help
// (for example supplying browser cookies or choosing a fallback path).
type ActionRequest struct {
	ID        string         `json:"id"`
	Kind      ActionKind     `json:"kind"`
	Title     string         `json:"title"`
	Detail    string         `json:"detail"`
	Platform  string         `json:"platform,omitempty"`
	Options   []ActionOption `json:"options"`
	Resolved  bool           `json:"resolved"`
	ChosenID  string         `json:"chosen_id,omitempty"`
	UserInput string         `json:"user_input,omitempty"` // e.g., cookie file path or browser name
}

// MessageRole identifies the speaker of a chat timeline entry.
type MessageRole string

const (
	RoleUser      MessageRole = "user"
	RoleAssistant MessageRole = "assistant"
	RoleSystem    MessageRole = "system"
)

// ChatMessage is a single persisted turn in a MediaBrief Agent session.
type ChatMessage struct {
	ID        string         `json:"id"`
	Role      MessageRole    `json:"role"`
	Content   string         `json:"content"`
	Tools     []ToolEvent    `json:"tools,omitempty"`
	Action    *ActionRequest `json:"action,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

// SessionStatus summarizes where a session currently stands.
type SessionStatus string

const (
	StatusIdle         SessionStatus = "idle"
	StatusExploring    SessionStatus = "exploring"
	StatusWaitingUser  SessionStatus = "waiting_user"
	StatusTranscribing SessionStatus = "transcribing"
	StatusSummarizing  SessionStatus = "summarizing"
	StatusReady        SessionStatus = "ready"
	StatusFailed       SessionStatus = "failed"
)

// Session is the root record persisted per conversation/media item.
type Session struct {
	ID             string            `json:"id"`
	Title          string            `json:"title"`
	SourceURL      string            `json:"source_url,omitempty"`
	LocalFile      string            `json:"local_file,omitempty"`
	Platform       string            `json:"platform,omitempty"`
	Status         SessionStatus     `json:"status"`
	StageNote      string            `json:"stage_note,omitempty"`
	OutputLanguage string            `json:"output_language"`
	SummaryMode    string            `json:"summary_mode"`
	Messages       []ChatMessage     `json:"messages"`
	Bundle         *TranscriptBundle `json:"bundle,omitempty"`
	Summary        *SummaryResult    `json:"summary,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

// ASREngineInfo describes one platform-appropriate local or cloud speech-to-text backend.
type ASREngineInfo struct {
	ID           string   `json:"id"`           // e.g., macos-mlx, macos-whisper-coreml, windows-whisper-vulkan, windows-whisper-cuda, windows-onnx-directml, cloud-openai
	Name         string   `json:"name"`         // Human display name
	Platform     string   `json:"platform"`     // darwin, windows, all
	Accelerator  string   `json:"accelerator"`  // Apple MLX, CoreML+Metal, Vulkan GPU, NVIDIA CUDA, DirectML, Cloud API
	QualityTier  string   `json:"quality_tier"` // Best (Apple Silicon), Best (Windows GPU), Fast Bilingual, Cloud Fallback
	Available    bool     `json:"available"`
	Installed    bool     `json:"installed"`
	Detail       string   `json:"detail"`
	Recommended  bool     `json:"recommended"`
	DefaultModel string   `json:"default_model"`
	Models       []string `json:"models,omitempty"`
}

// LLMModelInfo describes one chat/reasoning LLM returned by live model discovery or presets.
type LLMModelInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	Provider      string `json:"provider,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
	CreatedAt     int64  `json:"created_at,omitempty"`
}

// LLMProviderSpec defines a built-in domestic or global LLM vendor preset.
type LLMProviderSpec struct {
	ID           string   `json:"id"`
	NameZH       string   `json:"name_zh"`
	NameEN       string   `json:"name_en"`
	Region       string   `json:"region"`   // "cn" or "global"
	Protocol     string   `json:"protocol"` // "openai", "anthropic", "gemini"
	BaseURL      string   `json:"base_url"`
	DefaultModel string   `json:"default_model"`
	Models       []string `json:"models"`
}

// Settings holds all user preferences persisted in ~/.mediabrief/settings.yaml.
type Settings struct {
	Theme          string `yaml:"theme" json:"theme"`                     // dark, light, system
	UILanguage     string `yaml:"ui_language" json:"ui_language"`         // zh, en
	OutputLanguage string `yaml:"output_language" json:"output_language"` // zh, en, ja, ko
	SummaryMode    string `yaml:"summary_mode" json:"summary_mode"`       // standard, two_step

	// Agent Backend configuration
	AgentBackend string `yaml:"agent_backend" json:"agent_backend"` // builtin, claude, codex, pi, opencode
	LLMProvider  string `yaml:"llm_provider" json:"llm_provider"`   // deepseek, qwen, doubao, zhipu, kimi, minimax, openai, anthropic, gemini, xai, mistral, custom
	LLMProtocol  string `yaml:"llm_protocol" json:"llm_protocol"`   // openai, anthropic, gemini
	LLMBaseURL   string `yaml:"llm_base_url" json:"llm_base_url"`
	LLMAPIKey    string `yaml:"llm_api_key" json:"llm_api_key"`
	LLMModel     string `yaml:"llm_model" json:"llm_model"`

	// Platform-best ASR configuration
	ASREngine     string `yaml:"asr_engine" json:"asr_engine"`     // auto or specific ASREngineInfo.ID
	ASRModel      string `yaml:"asr_model" json:"asr_model"`       // e.g., large-v3-turbo-q5_0
	ModelMirror   string `yaml:"model_mirror" json:"model_mirror"` // modelscope, huggingface
	CloudASRURL   string `yaml:"cloud_asr_url" json:"cloud_asr_url"`
	CloudASRKey   string `yaml:"cloud_asr_key" json:"cloud_asr_key"`
	CloudASRModel string `yaml:"cloud_asr_model" json:"cloud_asr_model"`

	// Media Tools & Cookies
	CookieBrowser string `yaml:"cookie_browser" json:"cookie_browser"` // "", chrome, edge, firefox, safari, brave
	CookieFile    string `yaml:"cookie_file" json:"cookie_file"`
	ProxyURL      string `yaml:"proxy_url" json:"proxy_url"`
}

// DefaultSettings returns safe, warm-dark defaults.
func DefaultSettings() Settings {
	return Settings{
		Theme:          "dark",
		UILanguage:     "zh",
		OutputLanguage: "zh",
		SummaryMode:    "standard",
		AgentBackend:   "builtin",
		LLMProvider:    "openai",
		LLMProtocol:    "openai",
		LLMBaseURL:     "https://api.openai.com/v1",
		LLMModel:       "gpt-6.1-sol",
		ASREngine:      "auto",
		ASRModel:       "large-v3-turbo-q5_0",
		ModelMirror:    "modelscope",
		CloudASRModel:  "whisper-1",
	}
}
