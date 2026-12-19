package llm

import (
	"net/url"
	"strings"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

var builtInProviders = []contracts.LLMProviderSpec{
	{
		ID:           "deepseek",
		NameZH:       "DeepSeek",
		NameEN:       "DeepSeek",
		Region:       "cn",
		Protocol:     "openai",
		BaseURL:      "https://api.deepseek.com/v1",
		DefaultModel: "deepseek-flash",
		Models:       []string{"deepseek-flash", "deepseek-v4-pro"},
	},
	{
		ID:           "qwen",
		NameZH:       "通义千问",
		NameEN:       "Qwen",
		Region:       "cn",
		Protocol:     "openai",
		BaseURL:      "https://dashscope.aliyuncs.com/compatible-mode/v1",
		DefaultModel: "qwen-plus",
		Models:       []string{"qwen-plus", "qwen4-max", "qwen3.7-plus", "qwen3.8-flash"},
	},
	{
		ID:           "doubao",
		NameZH:       "豆包方舟",
		NameEN:       "Doubao Ark",
		Region:       "cn",
		Protocol:     "openai",
		BaseURL:      "https://ark.cn-beijing.volces.com/api/v3",
		DefaultModel: "doubao-seed-evolving",
		Models: []string{
			"doubao-seed-evolving",
			"doubao-seed-2-2-turbo-261215",
			"doubao-seed-2-1-pro-260915",
			"doubao-seed-2-1-lite-260915",
		},
	},
	{
		ID:           "zhipu",
		NameZH:       "智谱 GLM",
		NameEN:       "Zhipu GLM",
		Region:       "cn",
		Protocol:     "openai",
		BaseURL:      "https://open.bigmodel.cn/api/paas/v4",
		DefaultModel: "glm-5.4",
		Models:       []string{"glm-5.4", "glm-5.3", "glm-5.3-flash"},
	},
	{
		ID:           "kimi",
		NameZH:       "Kimi",
		NameEN:       "Kimi",
		Region:       "cn",
		Protocol:     "openai",
		BaseURL:      "https://api.moonshot.cn/v1",
		DefaultModel: "kimi-k3.1-pro",
		Models:       []string{"kimi-k3.1-pro", "kimi-k3.1-pro-highspeed", "kimi-k3"},
	},
	{
		ID:           "minimax",
		NameZH:       "MiniMax",
		NameEN:       "MiniMax",
		Region:       "cn",
		Protocol:     "openai",
		BaseURL:      "https://api.minimaxi.com/v1",
		DefaultModel: "MiniMax-M4",
		Models:       []string{"MiniMax-M4", "MiniMax-M4-Highspeed", "MiniMax-M3.1-Flash"},
	},
	{
		ID:           "openai",
		NameZH:       "OpenAI",
		NameEN:       "OpenAI",
		Region:       "global",
		Protocol:     "openai",
		BaseURL:      "https://api.openai.com/v1",
		DefaultModel: "gpt-6.1-sol",
		Models:       []string{"gpt-6.1-sol", "gpt-6.3-astra", "gpt-6-luna"},
	},
	{
		ID:           "anthropic",
		NameZH:       "Anthropic",
		NameEN:       "Anthropic",
		Region:       "global",
		Protocol:     "anthropic",
		BaseURL:      "https://api.anthropic.com",
		DefaultModel: "claude-sonnet-5-5",
		Models:       []string{"claude-sonnet-5-5", "claude-opus-5-5", "claude-haiku-5-5", "claude-fable-5-2"},
	},
	{
		ID:           "gemini",
		NameZH:       "Google Gemini",
		NameEN:       "Google Gemini",
		Region:       "global",
		Protocol:     "gemini",
		BaseURL:      "https://generativelanguage.googleapis.com/v1beta",
		DefaultModel: "gemini-4-hydrogen",
		Models:       []string{"gemini-4-hydrogen", "gemini-4-neon", "gemini-4-carbon", "gemini-3.5-flash-lite"},
	},
	{
		ID:           "xai",
		NameZH:       "xAI Grok",
		NameEN:       "xAI Grok",
		Region:       "global",
		Protocol:     "openai",
		BaseURL:      "https://api.x.ai/v1",
		DefaultModel: "grok-4.7",
		Models:       []string{"grok-4.7", "grok-4.3", "grok-4.20-0309-reasoning"},
	},
	{
		ID:           "mistral",
		NameZH:       "Mistral",
		NameEN:       "Mistral",
		Region:       "global",
		Protocol:     "openai",
		BaseURL:      "https://api.mistral.ai/v1",
		DefaultModel: "mistral-large-latest",
		Models:       []string{"mistral-large-latest", "mistral-medium-latest", "mistral-small-latest", "codestral-latest"},
	},
}

func cloneProviderSpec(p contracts.LLMProviderSpec) contracts.LLMProviderSpec {
	models := make([]string, len(p.Models))
	copy(models, p.Models)
	p.Models = models
	return p
}

// Providers returns a deep copy of all built-in domestic and global LLM provider presets.
func Providers() []contracts.LLMProviderSpec {
	out := make([]contracts.LLMProviderSpec, len(builtInProviders))
	for i, p := range builtInProviders {
		out[i] = cloneProviderSpec(p)
	}
	return out
}

// ProvidersByRegion returns all built-in providers for region ("cn" or "global").
func ProvidersByRegion(region string) []contracts.LLMProviderSpec {
	target := strings.ToLower(strings.TrimSpace(region))
	var out []contracts.LLMProviderSpec
	for _, p := range builtInProviders {
		if p.Region == target {
			out = append(out, cloneProviderSpec(p))
		}
	}
	return out
}

// ProviderByID looks up a built-in provider preset by case-insensitive ID.
func ProviderByID(id string) (contracts.LLMProviderSpec, bool) {
	target := strings.ToLower(strings.TrimSpace(id))
	if target == "" {
		return contracts.LLMProviderSpec{}, false
	}
	for _, p := range builtInProviders {
		if p.ID == target {
			return cloneProviderSpec(p), true
		}
	}
	return contracts.LLMProviderSpec{}, false
}

// DetectProviderID infers the built-in provider ID from protocol and baseURL,
// recognizing official domestic and international endpoints, or returns "custom".
func DetectProviderID(protocol, baseURL string) string {
	proto := strings.ToLower(strings.TrimSpace(protocol))
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		switch proto {
		case "gemini":
			return "gemini"
		case "anthropic":
			return "anthropic"
		case "openai":
			return "openai"
		default:
			return "custom"
		}
	}

	candidate := raw
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil {
		return "custom"
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "custom"
	}

	switch {
	case host == "api.deepseek.com" || strings.HasSuffix(host, ".deepseek.com"):
		return "deepseek"
	case host == "dashscope.aliyuncs.com" ||
		host == "dashscope-intl.aliyuncs.com" ||
		strings.HasSuffix(host, ".dashscope.aliyuncs.com") ||
		strings.HasSuffix(host, ".maas.aliyuncs.com"):
		return "qwen"
	case host == "ark.cn-beijing.volces.com" || strings.HasSuffix(host, ".volces.com"):
		return "doubao"
	case host == "open.bigmodel.cn" || strings.HasSuffix(host, ".bigmodel.cn"):
		return "zhipu"
	case host == "api.moonshot.cn" ||
		host == "api.moonshot.ai" ||
		strings.HasSuffix(host, ".moonshot.cn") ||
		strings.HasSuffix(host, ".moonshot.ai"):
		return "kimi"
	case host == "api.minimaxi.com" ||
		host == "api.minimax.io" ||
		host == "api-us.minimax.io" ||
		host == "api.minimax.chat" ||
		strings.HasSuffix(host, ".minimaxi.com") ||
		strings.HasSuffix(host, ".minimax.io"):
		return "minimax"
	case host == "api.openai.com":
		return "openai"
	case host == "api.anthropic.com":
		return "anthropic"
	case host == "generativelanguage.googleapis.com":
		return "gemini"
	case host == "api.x.ai" || host == "api.grok.com":
		return "xai"
	case host == "api.mistral.ai":
		return "mistral"
	default:
		return "custom"
	}
}

// DefaultBaseURLForProtocol returns the canonical base URL for a wire protocol.
func DefaultBaseURLForProtocol(protocol string) string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "anthropic":
		return "https://api.anthropic.com"
	case "gemini":
		return "https://generativelanguage.googleapis.com/v1beta"
	default:
		return "https://api.openai.com/v1"
	}
}

// DefaultModelForProtocol returns the canonical 2026 default model for a wire protocol.
func DefaultModelForProtocol(protocol string) string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "anthropic":
		return "claude-sonnet-5-5"
	case "gemini":
		return "gemini-4-hydrogen"
	default:
		return "gpt-6.1-sol"
	}
}

// NormalizeSettings canonicalizes LLMProvider, LLMProtocol, LLMBaseURL, and LLMModel
// on cfg, filling omitted fields from the matching built-in provider or protocol defaults.
func NormalizeSettings(cfg *contracts.Settings) {
	if cfg == nil {
		return
	}
	cfg.LLMProvider = strings.ToLower(strings.TrimSpace(cfg.LLMProvider))
	cfg.LLMProtocol = strings.ToLower(strings.TrimSpace(cfg.LLMProtocol))
	cfg.LLMBaseURL = strings.TrimSpace(cfg.LLMBaseURL)
	cfg.LLMModel = strings.TrimSpace(cfg.LLMModel)

	if cfg.LLMProvider == "" {
		if cfg.LLMProtocol == "" && cfg.LLMBaseURL == "" {
			cfg.LLMProvider = "openai"
		} else {
			cfg.LLMProvider = DetectProviderID(cfg.LLMProtocol, cfg.LLMBaseURL)
		}
	}

	if spec, ok := ProviderByID(cfg.LLMProvider); ok {
		cfg.LLMProvider = spec.ID
		if cfg.LLMProtocol == "" {
			cfg.LLMProtocol = spec.Protocol
		}
		if cfg.LLMBaseURL == "" {
			cfg.LLMBaseURL = spec.BaseURL
		}
		if cfg.LLMModel == "" {
			cfg.LLMModel = spec.DefaultModel
		}
		return
	}

	if cfg.LLMProvider != "custom" {
		cfg.LLMProvider = DetectProviderID(cfg.LLMProtocol, cfg.LLMBaseURL)
		if spec, ok := ProviderByID(cfg.LLMProvider); ok {
			if cfg.LLMProtocol == "" {
				cfg.LLMProtocol = spec.Protocol
			}
			if cfg.LLMBaseURL == "" {
				cfg.LLMBaseURL = spec.BaseURL
			}
			if cfg.LLMModel == "" {
				cfg.LLMModel = spec.DefaultModel
			}
			return
		}
	}

	if cfg.LLMProtocol == "" {
		cfg.LLMProtocol = "openai"
	}
	if cfg.LLMBaseURL == "" {
		cfg.LLMBaseURL = DefaultBaseURLForProtocol(cfg.LLMProtocol)
	}
	if cfg.LLMModel == "" {
		cfg.LLMModel = DefaultModelForProtocol(cfg.LLMProtocol)
	}
}

var alternateOfficialBaseURLs = []string{
	"https://api.deepseek.com",
	"https://dashscope-intl.aliyuncs.com/compatible-mode/v1",
	"https://api.moonshot.ai/v1",
	"https://api.minimax.io/v1",
	"https://api-us.minimax.io/v1",
	"https://api.openai.com",
	"https://api.anthropic.com/v1",
	"https://generativelanguage.googleapis.com",
	"https://api.grok.com/v1",
}

func normalizeBaseURLKey(raw string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
}

// IsPresetBaseURL reports whether raw is empty or matches a built-in provider's official BaseURL.
func IsPresetBaseURL(raw string) bool {
	norm := normalizeBaseURLKey(raw)
	if norm == "" {
		return true
	}
	for _, p := range builtInProviders {
		if norm == normalizeBaseURLKey(p.BaseURL) {
			return true
		}
	}
	for _, alt := range alternateOfficialBaseURLs {
		if norm == normalizeBaseURLKey(alt) {
			return true
		}
	}
	return false
}

// IsPresetModel reports whether raw is empty or matches a built-in provider's preset model ID.
func IsPresetModel(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	for _, p := range builtInProviders {
		if strings.EqualFold(trimmed, p.DefaultModel) {
			return true
		}
		for _, m := range p.Models {
			if strings.EqualFold(trimmed, m) {
				return true
			}
		}
	}
	return false
}
