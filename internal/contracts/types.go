package contracts

import (
	"maps"
	"strings"
	"time"
)

type Segment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

type MediaMeta struct {
	ID           string    `json:"id"`
	URL          string    `json:"url,omitempty"`
	LocalPath    string    `json:"local_path,omitempty"`
	Platform     string    `json:"platform"`
	Title        string    `json:"title"`
	Channel      string    `json:"channel,omitempty"`
	DurationSec  float64   `json:"duration_sec,omitempty"`
	Language     string    `json:"language,omitempty"`
	SourceMethod string    `json:"source_method"`
	CreatedAt    time.Time `json:"created_at"`
}

type GlossaryEntry struct {
	Term         string `json:"term"`
	Canonical    string `json:"canonical"`
	Translation  string `json:"translation,omitempty"`
	Note         string `json:"note,omitempty"`
	ReferenceURL string `json:"reference_url,omitempty"`
}

type TranscriptBundle struct {
	Meta        MediaMeta       `json:"meta"`
	RawText     string          `json:"raw_text"`
	Segments    []Segment       `json:"segments"`
	Glossary    []GlossaryEntry `json:"glossary,omitempty"`
	ArtifactDir string          `json:"artifact_dir"`
	AudioPath   string          `json:"audio_path,omitempty"`
}

type SummaryResult struct {
	SessionID       string    `json:"session_id"`
	ArtifactDir     string    `json:"artifact_dir"`
	OutputLanguage  string    `json:"output_language"`
	Mode            string    `json:"mode"`
	SummaryMarkdown string    `json:"summary_markdown"`
	CleanTranscript string    `json:"clean_transcript"`
	PromptDraft     string    `json:"prompt_draft,omitempty"`
	Model           string    `json:"model"`
	GeneratedAt     time.Time `json:"generated_at"`
}

type ToolCallState string

const (
	ToolRunning ToolCallState = "running"
	ToolDone    ToolCallState = "done"
	ToolFailed  ToolCallState = "failed"
)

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

type ActionKind string

const (
	ActionNeedCookie   ActionKind = "need_cookie"
	ActionChooseFormat ActionKind = "choose_format"
	ActionConfirmTool  ActionKind = "confirm_tool"
)

type ActionOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Primary     bool   `json:"primary,omitempty"`
}

type ActionRequest struct {
	ID        string         `json:"id"`
	Kind      ActionKind     `json:"kind"`
	Title     string         `json:"title"`
	Detail    string         `json:"detail"`
	Platform  string         `json:"platform,omitempty"`
	Options   []ActionOption `json:"options"`
	Resolved  bool           `json:"resolved"`
	ChosenID  string         `json:"chosen_id,omitempty"`
	UserInput string         `json:"user_input,omitempty"`
}

type MessageRole string

const (
	RoleUser      MessageRole = "user"
	RoleAssistant MessageRole = "assistant"
	RoleSystem    MessageRole = "system"
)

type ChatMessage struct {
	ID        string         `json:"id"`
	Role      MessageRole    `json:"role"`
	Content   string         `json:"content"`
	Tools     []ToolEvent    `json:"tools,omitempty"`
	Action    *ActionRequest `json:"action,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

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

type ASREngineInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Platform     string   `json:"platform"`
	Accelerator  string   `json:"accelerator"`
	QualityTier  string   `json:"quality_tier"`
	Available    bool     `json:"available"`
	Installed    bool     `json:"installed"`
	Detail       string   `json:"detail"`
	Recommended  bool     `json:"recommended"`
	DefaultModel string   `json:"default_model"`
	Models       []string `json:"models,omitempty"`
}

type LLMModelInfo struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name,omitempty"`
	Provider            string   `json:"provider,omitempty"`
	Family              string   `json:"family,omitempty"`
	ReleaseDate         string   `json:"release_date,omitempty"`
	ContextWindow       int      `json:"context_window,omitempty"`
	MaxInputTokens      int      `json:"max_input_tokens,omitempty"`
	MaxOutputTokens     int      `json:"max_output_tokens,omitempty"`
	ToolCall            bool     `json:"tool_call,omitempty"`
	StructuredOutput    bool     `json:"structured_output,omitempty"`
	SupportsAttachment  bool     `json:"supports_attachment,omitempty"`
	SupportsTemperature bool     `json:"supports_temperature,omitempty"`
	Reasoning           bool     `json:"reasoning,omitempty"`
	ReasoningToggle     bool     `json:"reasoning_toggle,omitempty"`
	ReasoningEfforts    []string `json:"reasoning_efforts,omitempty"`
	ReasoningMinBudget  int      `json:"reasoning_min_budget,omitempty"`
	ReasoningMaxBudget  int      `json:"reasoning_max_budget,omitempty"`
	ReasoningField      string   `json:"reasoning_field,omitempty"`
	CreatedAt           int64    `json:"created_at,omitempty"`
}

type LLMProviderSpec struct {
	ID            string   `json:"id"`
	NameZH        string   `json:"name_zh"`
	NameEN        string   `json:"name_en"`
	Region        string   `json:"region"`
	Protocol      string   `json:"protocol"`
	BaseURL       string   `json:"base_url"`
	DefaultModel  string   `json:"default_model"`
	Models        []string `json:"models"`
	ModelsDevKeys []string `json:"models_dev_keys,omitempty"`
}

type SearchProviderSpec struct {
	ID              string `json:"id"`
	NameZH          string `json:"name_zh"`
	NameEN          string `json:"name_en"`
	Region          string `json:"region"`
	BaseURL         string `json:"base_url"`
	RequiresAPIKey  bool   `json:"requires_api_key"`
	SupportsExtract bool   `json:"supports_extract"`
	SupportsDomains bool   `json:"supports_domains"`
	EnvKey          string `json:"env_key,omitempty"`
}

type LLMProviderProfile struct {
	Protocol        string `yaml:"protocol,omitempty" json:"protocol,omitempty"`
	BaseURL         string `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	APIKey          string `yaml:"api_key,omitempty" json:"api_key,omitempty"`
	Model           string `yaml:"model,omitempty" json:"model,omitempty"`
	ReasoningEffort string `yaml:"reasoning_effort,omitempty" json:"reasoning_effort,omitempty"`
}

type SearchProviderProfile struct {
	BaseURL string `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	APIKey  string `yaml:"api_key,omitempty" json:"api_key,omitempty"`
}

type Settings struct {
	Theme          string `yaml:"theme" json:"theme"`
	UILanguage     string `yaml:"ui_language" json:"ui_language"`
	OutputLanguage string `yaml:"output_language" json:"output_language"`
	SummaryMode    string `yaml:"summary_mode" json:"summary_mode"`

	AgentBackend       string                        `yaml:"agent_backend" json:"agent_backend"`
	LLMProvider        string                        `yaml:"llm_provider" json:"llm_provider"`
	LLMProtocol        string                        `yaml:"llm_protocol" json:"llm_protocol"`
	LLMBaseURL         string                        `yaml:"llm_base_url" json:"llm_base_url"`
	LLMAPIKey          string                        `yaml:"llm_api_key" json:"llm_api_key"`
	LLMModel           string                        `yaml:"llm_model" json:"llm_model"`
	LLMReasoningEffort string                        `yaml:"llm_reasoning_effort,omitempty" json:"llm_reasoning_effort,omitempty"`
	LLMProviders       map[string]LLMProviderProfile `yaml:"llm_providers,omitempty" json:"llm_providers,omitempty"`

	ASREngine     string `yaml:"asr_engine" json:"asr_engine"`
	ASRModel      string `yaml:"asr_model" json:"asr_model"`
	ModelMirror   string `yaml:"model_mirror" json:"model_mirror"`
	CloudASRURL   string `yaml:"cloud_asr_url" json:"cloud_asr_url"`
	CloudASRKey   string `yaml:"cloud_asr_key" json:"cloud_asr_key"`
	CloudASRModel string `yaml:"cloud_asr_model" json:"cloud_asr_model"`

	CookieBrowser string `yaml:"cookie_browser" json:"cookie_browser"`
	CookieFile    string `yaml:"cookie_file" json:"cookie_file"`
	ProxyURL      string `yaml:"proxy_url" json:"proxy_url"`

	SearchProvider  string                           `yaml:"search_provider" json:"search_provider"`
	SearchBaseURL   string                           `yaml:"search_base_url" json:"search_base_url"`
	SearchAPIKey    string                           `yaml:"search_api_key" json:"search_api_key"`
	SearchProviders map[string]SearchProviderProfile `yaml:"search_providers,omitempty" json:"search_providers,omitempty"`
}

func (s Settings) Clone() Settings {
	cp := s
	if s.LLMProviders != nil {
		cp.LLMProviders = maps.Clone(s.LLMProviders)
	}
	if s.SearchProviders != nil {
		cp.SearchProviders = maps.Clone(s.SearchProviders)
	}
	return cp
}

func (s *Settings) SyncActiveProfiles() {
	if s == nil {
		return
	}
	if pid := strings.ToLower(strings.TrimSpace(s.LLMProvider)); pid != "" {
		prof := LLMProviderProfile{
			Protocol:        strings.TrimSpace(s.LLMProtocol),
			BaseURL:         strings.TrimSpace(s.LLMBaseURL),
			APIKey:          strings.TrimSpace(s.LLMAPIKey),
			Model:           strings.TrimSpace(s.LLMModel),
			ReasoningEffort: strings.TrimSpace(s.LLMReasoningEffort),
		}
		if prof == (LLMProviderProfile{}) {
			delete(s.LLMProviders, pid)
		} else {
			if s.LLMProviders == nil {
				s.LLMProviders = make(map[string]LLMProviderProfile)
			}
			s.LLMProviders[pid] = prof
		}
	}
	if sid := strings.ToLower(strings.TrimSpace(s.SearchProvider)); sid != "" {
		prof := SearchProviderProfile{
			BaseURL: strings.TrimSpace(s.SearchBaseURL),
			APIKey:  strings.TrimSpace(s.SearchAPIKey),
		}
		if prof == (SearchProviderProfile{}) {
			delete(s.SearchProviders, sid)
		} else {
			if s.SearchProviders == nil {
				s.SearchProviders = make(map[string]SearchProviderProfile)
			}
			s.SearchProviders[sid] = prof
		}
	}
}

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
		ASRModel:       "sensevoice-small-q8_0",
		ModelMirror:    "modelscope",
		CloudASRModel:  "whisper-1",
		SearchProvider: "anysearch",
		SearchBaseURL:  "https://api.anysearch.com",
	}
}
