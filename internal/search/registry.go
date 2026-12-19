package search

import (
	"net/url"
	"strings"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

var builtInProviders = []contracts.SearchProviderSpec{
	{
		ID:              "anysearch",
		NameZH:          "AnySearch",
		NameEN:          "AnySearch",
		Region:          "global",
		BaseURL:         "https://api.anysearch.com",
		RequiresAPIKey:  false,
		SupportsExtract: true,
		SupportsDomains: true,
		EnvKey:          "ANYSEARCH_API_KEY",
	},
	{
		ID:              "bocha",
		NameZH:          "博查 Bocha",
		NameEN:          "Bocha",
		Region:          "cn",
		BaseURL:         "https://api.bocha.cn",
		RequiresAPIKey:  true,
		SupportsExtract: false,
		SupportsDomains: false,
		EnvKey:          "BOCHA_API_KEY",
	},
	{
		ID:              "tavily",
		NameZH:          "Tavily",
		NameEN:          "Tavily",
		Region:          "global",
		BaseURL:         "https://api.tavily.com",
		RequiresAPIKey:  true,
		SupportsExtract: true,
		SupportsDomains: false,
		EnvKey:          "TAVILY_API_KEY",
	},
	{
		ID:              "exa",
		NameZH:          "Exa",
		NameEN:          "Exa",
		Region:          "global",
		BaseURL:         "https://api.exa.ai",
		RequiresAPIKey:  true,
		SupportsExtract: true,
		SupportsDomains: false,
		EnvKey:          "EXA_API_KEY",
	},
	{
		ID:              "brave",
		NameZH:          "Brave Search",
		NameEN:          "Brave Search",
		Region:          "global",
		BaseURL:         "https://api.search.brave.com/res/v1",
		RequiresAPIKey:  true,
		SupportsExtract: false,
		SupportsDomains: false,
		EnvKey:          "BRAVE_API_KEY",
	},
	{
		ID:              "serper",
		NameZH:          "Serper (Google)",
		NameEN:          "Serper (Google)",
		Region:          "global",
		BaseURL:         "https://google.serper.dev",
		RequiresAPIKey:  true,
		SupportsExtract: false,
		SupportsDomains: false,
		EnvKey:          "SERPER_API_KEY",
	},
	{
		ID:              "searxng",
		NameZH:          "SearXNG (自建)",
		NameEN:          "SearXNG (Self-hosted)",
		Region:          "self_hosted",
		BaseURL:         "http://127.0.0.1:8080",
		RequiresAPIKey:  false,
		SupportsExtract: false,
		SupportsDomains: false,
		EnvKey:          "SEARXNG_BASE_URL",
	},
}

var anySearchDomains = []string{
	"general",
	"resource",
	"social_media",
	"finance",
	"academic",
	"legal",
	"health",
	"business",
	"security",
	"ip",
	"code",
	"energy",
	"environment",
	"agriculture",
	"travel",
	"film",
	"gaming",
}

var alternateOfficialBaseURLs = []string{
	"https://api.bochaai.com",
	"https://api.search.brave.com",
	"http://localhost:8080",
}

// Providers returns a copy of all built-in web search provider presets.
func Providers() []contracts.SearchProviderSpec {
	out := make([]contracts.SearchProviderSpec, len(builtInProviders))
	copy(out, builtInProviders)
	return out
}

// ProviderByID looks up a built-in search provider preset by case-insensitive ID.
func ProviderByID(id string) (contracts.SearchProviderSpec, bool) {
	target := strings.ToLower(strings.TrimSpace(id))
	if target == "" {
		return contracts.SearchProviderSpec{}, false
	}
	for _, p := range builtInProviders {
		if p.ID == target {
			return p, true
		}
	}
	return contracts.SearchProviderSpec{}, false
}

// DetectProviderID infers the built-in search provider ID from baseURL, or returns "".
func DetectProviderID(baseURL string) string {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return ""
	}
	candidate := raw
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}

	switch {
	case host == "api.anysearch.com" || strings.HasSuffix(host, ".anysearch.com"):
		return "anysearch"
	case host == "api.bocha.cn" || strings.HasSuffix(host, ".bocha.cn") ||
		host == "api.bochaai.com" || strings.HasSuffix(host, ".bochaai.com"):
		return "bocha"
	case host == "api.tavily.com" || strings.HasSuffix(host, ".tavily.com"):
		return "tavily"
	case host == "api.exa.ai" || strings.HasSuffix(host, ".exa.ai"):
		return "exa"
	case host == "api.search.brave.com" || strings.HasSuffix(host, ".search.brave.com") ||
		strings.HasSuffix(host, ".brave.com"):
		return "brave"
	case host == "google.serper.dev" || strings.HasSuffix(host, ".serper.dev"):
		return "serper"
	case strings.Contains(host, "searx") || strings.Contains(strings.ToLower(u.Path), "searx") ||
		((host == "127.0.0.1" || host == "localhost" || host == "::1") && u.Port() == "8080"):
		return "searxng"
	default:
		return ""
	}
}

func normalizeBaseURLKey(raw string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
}

// IsPresetBaseURL reports whether raw is empty or matches a built-in search provider's official BaseURL.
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

// NormalizeSettings canonicalizes SearchProvider, SearchBaseURL, and SearchAPIKey on cfg,
// defaulting to AnySearch when omitted or unrecognized.
func NormalizeSettings(cfg *contracts.Settings) {
	if cfg == nil {
		return
	}
	cfg.SearchProvider = strings.ToLower(strings.TrimSpace(cfg.SearchProvider))
	cfg.SearchBaseURL = strings.TrimSpace(cfg.SearchBaseURL)
	cfg.SearchAPIKey = strings.TrimSpace(cfg.SearchAPIKey)

	if cfg.SearchProvider == "" && cfg.SearchBaseURL != "" {
		cfg.SearchProvider = DetectProviderID(cfg.SearchBaseURL)
	}
	if cfg.SearchProvider == "" {
		cfg.SearchProvider = "anysearch"
	}

	spec, ok := ProviderByID(cfg.SearchProvider)
	if !ok {
		if detected := DetectProviderID(cfg.SearchBaseURL); detected != "" {
			spec, ok = ProviderByID(detected)
		}
		if !ok {
			spec, _ = ProviderByID("anysearch")
		}
	}

	cfg.SearchProvider = spec.ID
	if cfg.SearchBaseURL == "" {
		cfg.SearchBaseURL = spec.BaseURL
		return
	}
	if IsPresetBaseURL(cfg.SearchBaseURL) {
		if detected := DetectProviderID(cfg.SearchBaseURL); detected != "" && detected != spec.ID {
			cfg.SearchBaseURL = spec.BaseURL
		}
	}
}

// AvailableAnySearchDomains returns a copy of AnySearch's 17 supported vertical domains.
func AvailableAnySearchDomains() []string {
	out := make([]string, len(anySearchDomains))
	copy(out, anySearchDomains)
	return out
}
