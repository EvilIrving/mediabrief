package contracts

import (
	"maps"
	"slices"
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

type AgioSessionRef struct {
	Tool   string `json:"tool"`
	Cursor string `json:"cursor"`
}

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
	AgioModel      string            `json:"agio_model,omitempty"`
	AgioEffort     string            `json:"agio_effort,omitempty"`
	AgioTier       string            `json:"agio_tier,omitempty"`
	AgioCursor     string            `json:"agio_cursor,omitempty"`
	AgioEarlier    []AgioSessionRef  `json:"agio_earlier,omitempty"`
	PendingAction  *ActionRequest    `json:"pending_action,omitempty"`
	Messages       []ChatMessage     `json:"messages,omitempty"`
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
	Protocol        string   `yaml:"protocol,omitempty" json:"protocol,omitempty"`
	BaseURL         string   `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	APIKey          string   `yaml:"api_key,omitempty" json:"api_key,omitempty"`
	Model           string   `yaml:"model,omitempty" json:"model,omitempty"`
	Models          []string `yaml:"models,omitempty" json:"models,omitempty"`
	ReasoningEffort string   `yaml:"reasoning_effort,omitempty" json:"reasoning_effort,omitempty"`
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

	AgentBackend       string   `yaml:"agent_backend" json:"agent_backend"`
	AgioLastModel      string   `yaml:"agio_last_model,omitempty" json:"agio_last_model,omitempty"`
	AgioLastEffort     string   `yaml:"agio_last_effort,omitempty" json:"agio_last_effort,omitempty"`
	AgioDisabledAgents []string `yaml:"agio_disabled_agents,omitempty" json:"agio_disabled_agents,omitempty"`
	AgioDisabledModels []string `yaml:"agio_disabled_models,omitempty" json:"agio_disabled_models,omitempty"`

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
	if s.AgioDisabledAgents != nil {
		cp.AgioDisabledAgents = slices.Clone(s.AgioDisabledAgents)
	}
	if s.AgioDisabledModels != nil {
		cp.AgioDisabledModels = slices.Clone(s.AgioDisabledModels)
	}
	if s.LLMProviders != nil {
		cp.LLMProviders = make(map[string]LLMProviderProfile, len(s.LLMProviders))
		for k, v := range s.LLMProviders {
			vcp := v
			if v.Models != nil {
				vcp.Models = slices.Clone(v.Models)
			}
			cp.LLMProviders[k] = vcp
		}
	}
	if s.SearchProviders != nil {
		cp.SearchProviders = maps.Clone(s.SearchProviders)
	}
	return cp
}

func BuiltinProviderPresets() []LLMProviderSpec {
	return []LLMProviderSpec{
		{
			ID:           "deepseek",
			NameZH:       "DeepSeek",
			NameEN:       "DeepSeek",
			Region:       "cn",
			Protocol:     "openai-chat",
			BaseURL:      "https://api.deepseek.com",
			DefaultModel: "deepseek-flash",
			Models:       []string{"deepseek-flash", "deepseek-v4-pro"},
		},
		{
			ID:           "qwen",
			NameZH:       "通义千问",
			NameEN:       "Qwen",
			Region:       "cn",
			Protocol:     "openai-chat",
			BaseURL:      "https://dashscope.aliyuncs.com/compatible-mode/v1",
			DefaultModel: "qwen4-max",
			Models:       []string{"qwen4-max", "qwen4-35b-a3b", "qwen3.8-flash"},
		},
		{
			ID:           "doubao",
			NameZH:       "豆包方舟",
			NameEN:       "Doubao Ark",
			Region:       "cn",
			Protocol:     "openai-chat",
			BaseURL:      "https://ark.cn-beijing.volces.com/api/v3",
			DefaultModel: "doubao-seed-2-2-turbo-261215",
			Models:       []string{"doubao-seed-2-2-turbo-261215", "doubao-seed-2-1-lite-260915", "doubao-seed-evolving"},
		},
		{
			ID:           "zhipu",
			NameZH:       "智谱 GLM",
			NameEN:       "Zhipu GLM",
			Region:       "cn",
			Protocol:     "openai-chat",
			BaseURL:      "https://open.bigmodel.cn/api/paas/v4",
			DefaultModel: "glm-5.4",
			Models:       []string{"glm-5.4", "glm-5.3-flashx", "glm-5.3-flash"},
		},
		{
			ID:           "kimi",
			NameZH:       "Kimi",
			NameEN:       "Kimi",
			Region:       "cn",
			Protocol:     "openai-chat",
			BaseURL:      "https://api.moonshot.cn/v1",
			DefaultModel: "kimi-k3.1-pro",
			Models:       []string{"kimi-k3.1-pro", "kimi-k3.1-pro-highspeed", "kimi-k3"},
		},
		{
			ID:           "minimax",
			NameZH:       "MiniMax",
			NameEN:       "MiniMax",
			Region:       "cn",
			Protocol:     "openai-chat",
			BaseURL:      "https://api.minimaxi.com/v1",
			DefaultModel: "MiniMax-M4",
			Models:       []string{"MiniMax-M4", "MiniMax-M4-Highspeed", "MiniMax-M3.1-Flash"},
		},
		{
			ID:           "openai",
			NameZH:       "OpenAI",
			NameEN:       "OpenAI",
			Region:       "global",
			Protocol:     "openai-responses",
			BaseURL:      "https://api.openai.com/v1",
			DefaultModel: "gpt-6.3-astra",
			Models:       []string{"gpt-6.3-astra", "gpt-6.2-sol", "gpt-6.2-astra"},
		},
		{
			ID:           "anthropic",
			NameZH:       "Anthropic",
			NameEN:       "Anthropic",
			Region:       "global",
			Protocol:     "anthropic",
			BaseURL:      "https://api.anthropic.com",
			DefaultModel: "claude-sonnet-5-5",
			Models:       []string{"claude-sonnet-5-5", "claude-fable-5-2", "claude-haiku-5-5"},
		},
		{
			ID:           "gemini",
			NameZH:       "Google Gemini",
			NameEN:       "Google Gemini",
			Region:       "global",
			Protocol:     "openai-chat",
			BaseURL:      "https://generativelanguage.googleapis.com/v1beta/openai",
			DefaultModel: "gemini-4-hydrogen",
			Models:       []string{"gemini-helium", "gemini-4-neon", "gemini-4-hydrogen"},
		},
		{
			ID:           "xai",
			NameZH:       "xAI Grok",
			NameEN:       "xAI Grok",
			Region:       "global",
			Protocol:     "openai-chat",
			BaseURL:      "https://api.x.ai/v1",
			DefaultModel: "grok-4.7",
			Models:       []string{"grok-4.7", "grok-4.6", "grok-4.5"},
		},
		{
			ID:           "mistral",
			NameZH:       "Mistral",
			NameEN:       "Mistral",
			Region:       "global",
			Protocol:     "openai-chat",
			BaseURL:      "https://api.mistral.ai/v1",
			DefaultModel: "mistral-5-flash",
			Models:       []string{"mistral-5-flash", "mistral-5-nano", "mistral-large-latest"},
		},
		{
			ID:           "custom",
			NameZH:       "自定义网关",
			NameEN:       "Custom Gateway",
			Region:       "global",
			Protocol:     "gateway",
			BaseURL:      "",
			DefaultModel: "",
			Models:       nil,
		},
	}
}

func BuiltinPresetByID(id string) (LLMProviderSpec, bool) {
	clean := strings.ToLower(strings.TrimSpace(id))
	for _, p := range BuiltinProviderPresets() {
		if p.ID == clean {
			return p, true
		}
	}
	return LLMProviderSpec{}, false
}

func inferBuiltinProviderID(protocol, baseURL string) string {
	lowerURL := strings.ToLower(strings.TrimSpace(baseURL))
	switch {
	case strings.Contains(lowerURL, "deepseek.com"):
		return "deepseek"
	case strings.Contains(lowerURL, "dashscope.aliyuncs.com"):
		return "qwen"
	case strings.Contains(lowerURL, "volces.com"):
		return "doubao"
	case strings.Contains(lowerURL, "bigmodel.cn"):
		return "zhipu"
	case strings.Contains(lowerURL, "moonshot.cn") || strings.Contains(lowerURL, "moonshot.ai"):
		return "kimi"
	case strings.Contains(lowerURL, "minimaxi.com") || strings.Contains(lowerURL, "minimax.chat"):
		return "minimax"
	case strings.Contains(lowerURL, "anthropic.com"):
		return "anthropic"
	case strings.Contains(lowerURL, "api.openai.com"):
		return "openai"
	case strings.Contains(lowerURL, "generativelanguage.googleapis.com"):
		return "gemini"
	case strings.Contains(lowerURL, "api.x.ai"):
		return "xai"
	case strings.Contains(lowerURL, "mistral.ai"):
		return "mistral"
	}
	if strings.EqualFold(strings.TrimSpace(protocol), "anthropic") {
		return "anthropic"
	}
	if lowerURL != "" {
		return "custom"
	}
	return "deepseek"
}

func NormalizeLLMSettings(s *Settings) {
	if s == nil {
		return
	}
	pid := strings.ToLower(strings.TrimSpace(s.LLMProvider))
	if pid == "" {
		pid = inferBuiltinProviderID(s.LLMProtocol, s.LLMBaseURL)
	}
	preset, ok := BuiltinPresetByID(pid)
	if !ok {
		if strings.TrimSpace(s.LLMBaseURL) != "" || strings.TrimSpace(s.LLMAPIKey) != "" {
			pid = "custom"
			preset, _ = BuiltinPresetByID("custom")
		} else {
			pid = "deepseek"
			preset, _ = BuiltinPresetByID("deepseek")
		}
	}
	s.LLMProvider = pid
	if s.LLMProviders != nil {
		if prof, exists := s.LLMProviders[pid]; exists {
			if strings.TrimSpace(s.LLMAPIKey) == "" && prof.APIKey != "" {
				s.LLMAPIKey = prof.APIKey
			}
			if strings.TrimSpace(s.LLMBaseURL) == "" && prof.BaseURL != "" {
				s.LLMBaseURL = prof.BaseURL
			}
			if strings.TrimSpace(s.LLMProtocol) == "" && prof.Protocol != "" {
				s.LLMProtocol = prof.Protocol
			}
			if strings.TrimSpace(s.LLMModel) == "" && prof.Model != "" {
				s.LLMModel = prof.Model
			}
			if strings.TrimSpace(s.LLMReasoningEffort) == "" && prof.ReasoningEffort != "" {
				s.LLMReasoningEffort = prof.ReasoningEffort
			}
		}
	}
	trimmedBase := strings.ToLower(strings.TrimSpace(s.LLMBaseURL))
	isOfficialOpenAI := trimmedBase == "" || strings.Contains(trimmedBase, "api.openai.com")
	switch strings.ToLower(strings.TrimSpace(s.LLMProtocol)) {
	case "openai-chat":
		s.LLMProtocol = "openai-chat"
	case "openai":
		if preset.Protocol == "openai-responses" && isOfficialOpenAI {
			s.LLMProtocol = "openai-responses"
		} else {
			s.LLMProtocol = "openai-chat"
		}
	case "openai-responses", "responses":
		s.LLMProtocol = "openai-responses"
	case "anthropic":
		s.LLMProtocol = "anthropic"
	case "gateway":
		s.LLMProtocol = "gateway"
	case "gemini":
		s.LLMProtocol = "openai-chat"
		if strings.TrimRight(strings.TrimSpace(s.LLMBaseURL), "/") == "https://generativelanguage.googleapis.com/v1beta" {
			s.LLMBaseURL = preset.BaseURL
		}
	default:
		if preset.Protocol == "openai-responses" && !isOfficialOpenAI {
			s.LLMProtocol = "openai-chat"
		} else if preset.Protocol != "" {
			s.LLMProtocol = preset.Protocol
		} else {
			s.LLMProtocol = "openai-chat"
		}
	}
	s.LLMModel = stripLeadingModelsPrefix(s.LLMModel)
	if s.LLMProviders != nil {
		for k, prof := range s.LLMProviders {
			prof.Model = stripLeadingModelsPrefix(prof.Model)
			for i := range prof.Models {
				prof.Models[i] = stripLeadingModelsPrefix(prof.Models[i])
			}
			s.LLMProviders[k] = prof
		}
	}
	if strings.TrimSpace(s.LLMBaseURL) == "" && preset.BaseURL != "" {
		s.LLMBaseURL = preset.BaseURL
	}
	if strings.TrimSpace(s.LLMModel) == "" && preset.DefaultModel != "" {
		s.LLMModel = preset.DefaultModel
	}
}

func stripLeadingModelsPrefix(raw string) string {
	v := strings.TrimSpace(raw)
	if len(v) >= len("models/") && strings.EqualFold(v[:len("models/")], "models/") {
		return strings.TrimSpace(v[len("models/"):])
	}
	return v
}

func (s *Settings) SyncActiveProfiles() {
	if s == nil {
		return
	}
	if pid := strings.ToLower(strings.TrimSpace(s.LLMProvider)); pid != "" {
		var existingModels []string
		if s.LLMProviders != nil {
			existingModels = slices.Clone(s.LLMProviders[pid].Models)
		}
		prof := LLMProviderProfile{
			Protocol:        strings.TrimSpace(s.LLMProtocol),
			BaseURL:         strings.TrimSpace(s.LLMBaseURL),
			APIKey:          strings.TrimSpace(s.LLMAPIKey),
			Model:           strings.TrimSpace(s.LLMModel),
			Models:          existingModels,
			ReasoningEffort: strings.TrimSpace(s.LLMReasoningEffort),
		}
		if prof.Protocol == "" && prof.BaseURL == "" && prof.APIKey == "" && prof.Model == "" && len(prof.Models) == 0 && prof.ReasoningEffort == "" {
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
		AgentBackend:   "auto",
		LLMProvider:    "deepseek",
		LLMProtocol:    "openai-chat",
		LLMBaseURL:     "https://api.deepseek.com",
		LLMModel:       "deepseek-flash",
		ASREngine:      "auto",
		ASRModel:       "sensevoice-small-q8_0",
		ModelMirror:    "modelscope",
		CloudASRModel:  "whisper-1",
		SearchProvider: "anysearch",
		SearchBaseURL:  "https://api.anysearch.com",
	}
}
