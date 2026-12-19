package modelcatalog

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/nsgo-dev/nsgo-agio/agent"
)

func TestGeminiRawEndpointStripsPrefixDropsOldAndKeepsNewestThree(t *testing.T) {
	refNow := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	raw := []contracts.LLMModelInfo{
		{ID: "models/gemini-2.5-flash-preview-tts"},
		{ID: "models/gemini-2.5-pro-preview-tts"},
		{ID: "models/gemma-4-26b-a4b-it"},
		{ID: "models/gemma-4-31b-it"},
		{ID: "models/gemini-flash-latest"},
		{ID: "models/gemini-flash-lite-latest"},
		{ID: "models/gemini-pro-latest"},
		{ID: "models/gemini-2.5-pro"},
		{ID: "models/gemini-2.5-flash"},
		{ID: "models/gemini-2.5-flash-lite"},
		{ID: "models/gemini-2.5-flash-image"},
		{ID: "models/gemini-3-flash-preview"},
		{ID: "models/gemini-3.8-flash"},
		{ID: "models/gemini-4-carbon"},
		{ID: "models/gemini-4-hydrogen"},
		{ID: "models/gemini-4-neon"},
		{ID: "models/gemini-4-helium"},
		{ID: "models/gemini-helium"},
	}

	got := Default().FilterVendorModels("gemini", raw, refNow)
	var ids []string
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	want := []string{"gemini-helium", "gemini-4-neon", "gemini-4-hydrogen"}
	if !slices.Equal(ids, want) {
		t.Fatalf("expected newest 3 clean Gemini models %v, got %v", want, ids)
	}
}

func TestGeminiFallbackWhenKeyOnlySeesLatestAliasesAndGemma(t *testing.T) {
	refNow := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	raw := []contracts.LLMModelInfo{
		{ID: "models/gemini-2.5-flash-preview-tts"},
		{ID: "models/gemini-2.5-pro-preview-tts"},
		{ID: "models/gemma-4-26b-a4b-it"},
		{ID: "models/gemma-4-31b-it"},
		{ID: "models/gemini-flash-latest"},
		{ID: "models/gemini-flash-lite-latest"},
		{ID: "models/gemini-pro-latest"},
		{ID: "models/gemini-2.5-pro"},
		{ID: "models/gemini-2.5-flash"},
		{ID: "models/gemini-2.5-flash-lite"},
		{ID: "models/gemini-2.5-flash-image"},
		{ID: "models/gemini-3-flash-preview"},
	}

	got := Default().FilterVendorModels("gemini", raw, refNow)
	var ids []string
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	want := []string{"gemini-flash-latest", "gemini-flash-lite-latest", "gemini-pro-latest"}
	if !slices.Equal(ids, want) {
		t.Fatalf("expected clean Gemini <1yr top 3 %v, got %v", want, ids)
	}
}

func TestSingleVendorExcludesThirdPartyMarketplacePollutionAndCapsAtThree(t *testing.T) {
	refNow := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

	qwenRaw := []contracts.LLMModelInfo{
		{ID: "deepseek-v4.1-flash-1214"},
		{ID: "ZHIPU/GLM-5.4"},
		{ID: "kimi/kimi-k3.1-pro"},
		{ID: "qwen2.5-72b-instruct"},
		{ID: "qwen-plus"},
		{ID: "qwen-image-edit"},
		{ID: "qwen3.7-plus"},
		{ID: "qwen3.8-max"},
		{ID: "qwen3.8-flash"},
		{ID: "qwen4-max"},
		{ID: "qwen4-35b-a3b"},
	}
	got := Default().FilterVendorModels("qwen", qwenRaw, refNow)
	if len(got) != 3 {
		t.Fatalf("expected at most 3 Qwen models, got %d: %+v", len(got), got)
	}
	for _, m := range got {
		if !strings.HasPrefix(strings.ToLower(m.ID), "qwen") {
			t.Fatalf("expected only native Qwen models, got %q", m.ID)
		}
	}
	wantQwen := []string{"qwen4-35b-a3b", "qwen4-max", "qwen3.8-flash"}
	gotQwen := []string{got[0].ID, got[1].ID, got[2].ID}
	if !slices.Equal(gotQwen, wantQwen) {
		t.Fatalf("expected newest 3 native Qwen models %v, got %v", wantQwen, gotQwen)
	}
}

func TestFilterAgentCatalogDedupsGatewaysDropsOldAndCapsThreePerVendor(t *testing.T) {
	refNow := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

	rawCat := agent.Catalog{
		Model:  "opencode/big-pickle",
		Effort: "high",
		Models: []agent.Model{
			{Tool: agent.OpenCode, ID: "opencode/big-pickle", Name: "opencode/big-pickle", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "opencode/flint-40b-free", Name: "opencode/flint-40b-free", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "opencode/iceman-free", Name: "opencode/iceman-free", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "google-vertex/gemini-2.5-flash-tts", Name: "gemini-2.5-flash-tts", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "google-vertex/gemini-embedding-001", Name: "gemini-embedding-001", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "google-vertex/gemini-3-flash-preview", Name: "gemini-3-flash-preview", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/openai/gpt-4o", Name: "gpt-4o", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/openai/o3-mini", Name: "o3-mini", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "google-vertex-anthropic/claude-haiku-4-5@20251001", Name: "claude-haiku-4-5", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-workers-ai/@cf/zai-org/glm-4.7-flash", Name: "glm-4.7-flash", Provider: "OpenCode"},

			// Duplicate Anthropic routes across 3 gateways + 4 distinct 5.x models -> must dedup and keep newest 3
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/anthropic/claude-fable-5.2", Name: "cloudflare-ai-gateway/anthropic/claude-fable-5.2", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "google-vertex/claude-fable-5-2@default", Name: "google-vertex/claude-fable-5-2@default", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "google-vertex-anthropic/claude-fable-5-2@default", Name: "google-vertex-anthropic/claude-fable-5-2@default", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/anthropic/claude-haiku-5.5", Name: "cloudflare-ai-gateway/anthropic/claude-haiku-5.5", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/anthropic/claude-sonnet-5.5", Name: "cloudflare-ai-gateway/anthropic/claude-sonnet-5.5", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/anthropic/claude-opus-5.5", Name: "cloudflare-ai-gateway/anthropic/claude-opus-5.5", Provider: "OpenCode"},

			// Duplicate DeepSeek routes (direct official vs gateway vs free) -> keep direct official route
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/deepseek/deepseek-v4-pro", Name: "cloudflare-ai-gateway/deepseek/deepseek-v4-pro", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "deepseek/deepseek-v4-pro", Name: "deepseek/deepseek-v4-pro", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "deepseek/deepseek-flash", Name: "deepseek/deepseek-flash", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "opencode/deepseek-v4.1-flash-free", Name: "opencode/deepseek-v4.1-flash-free", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/deepseek-ai/deepseek-v4.1-flash-1017", Name: "cloudflare-ai-gateway/deepseek-ai/deepseek-v4.1-flash-1017", Provider: "OpenCode"},

			// 5 OpenAI <1yr models -> must keep only newest 3
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/openai/gpt-5.4", Name: "gpt-5.4", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/openai/gpt-5.6-sol", Name: "gpt-5.6-sol", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/openai/gpt-6-luna", Name: "gpt-6-luna", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/openai/gpt-6.1-sol", Name: "gpt-6.1-sol", Provider: "OpenCode"},
			{Tool: agent.OpenCode, ID: "cloudflare-ai-gateway/openai/gpt-6.1-terra", Name: "gpt-6.1-terra", Provider: "OpenCode"},
		},
	}

	filtered, droppedKeys := Default().FilterAgentCatalog(agent.OpenCode, rawCat, refNow)
	if len(droppedKeys) == 0 {
		t.Fatalf("expected dropped model keys to be reported for EnableModels sync")
	}

	byProvider := map[string][]agent.Model{}
	for _, m := range filtered.Models {
		byProvider[m.Provider] = append(byProvider[m.Provider], m)
		if strings.Contains(m.ID, "big-pickle") || strings.Contains(m.ID, "tts") || strings.Contains(m.ID, "gpt-4o") || strings.Contains(m.ID, "glm-4.7") {
			t.Fatalf("unexpected legacy/noise model survived: %+v", m)
		}
	}

	for prov, list := range byProvider {
		if len(list) > MaxModelsPerVendor {
			t.Fatalf("vendor %q exceeded %d models: %+v", prov, MaxModelsPerVendor, list)
		}
	}

	if len(byProvider["Anthropic"]) != 3 {
		t.Fatalf("expected exactly 3 deduplicated Anthropic models, got %+v", byProvider["Anthropic"])
	}
	if len(byProvider["OpenAI"]) != 3 {
		t.Fatalf("expected exactly 3 newest OpenAI models, got %+v", byProvider["OpenAI"])
	}
	if len(byProvider["DeepSeek"]) != 3 {
		t.Fatalf("expected 3 deduplicated DeepSeek models, got %+v", byProvider["DeepSeek"])
	}
	hasDirectV4Pro := false
	for _, m := range byProvider["DeepSeek"] {
		if m.ID == "deepseek/deepseek-v4-pro" {
			hasDirectV4Pro = true
		}
	}
	if !hasDirectV4Pro {
		t.Fatalf("expected direct route deepseek/deepseek-v4-pro to win deduplication, got %+v", byProvider["DeepSeek"])
	}
	if filtered.Model == "" || filtered.Model == "opencode/big-pickle" {
		t.Fatalf("expected catalog default model updated away from dropped big-pickle, got %q", filtered.Model)
	}
}

func TestFilterAntigravityCatalogDropsOrchestratorsAndCapsGoogleAtThree(t *testing.T) {
	refNow := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	rawCat := agent.Catalog{
		Model: "gemini-4-neon",
		Models: []agent.Model{
			{Tool: agent.Antigravity, ID: "gemini-4-neon", Name: "Gemini Neon", Provider: "Google"},
			{Tool: agent.Antigravity, ID: "gemini-4-carbon", Name: "Gemini Carbon", Provider: "Google"},
			{Tool: agent.Antigravity, ID: "gemini-helium", Name: "Gemini Helium", Provider: "Google"},
			{Tool: agent.Antigravity, ID: "gemini-4-hydrogen", Name: "Gemini Hydrogen", Provider: "Google"},
			{Tool: agent.Antigravity, ID: "gemini-pro-orchestrator-neon", Name: "Orchestrator (Neon)", Provider: "Google"},
			{Tool: agent.Antigravity, ID: "gemini-pro-orchestrator", Name: "Orchestrator (Carbon)", Provider: "Google"},
			{Tool: agent.Antigravity, ID: "claude-opus-5-5", Name: "Claude Opus 5.5", Provider: "Google"},
			{Tool: agent.Antigravity, ID: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5", Provider: "Google"},
		},
	}

	filtered, _ := Default().FilterAgentCatalog(agent.Antigravity, rawCat, refNow)
	if len(filtered.Models) != 5 {
		t.Fatalf("expected 5 models (3 Google + 2 Anthropic), got %d: %+v", len(filtered.Models), filtered.Models)
	}
	var googleIDs, anthropicIDs []string
	for _, m := range filtered.Models {
		switch m.Provider {
		case "Google Gemini":
			googleIDs = append(googleIDs, m.ID)
		case "Anthropic":
			anthropicIDs = append(anthropicIDs, m.ID)
		default:
			t.Fatalf("unexpected provider %q on %+v", m.Provider, m)
		}
	}
	if !slices.Equal(googleIDs, []string{"gemini-helium", "gemini-4-neon", "gemini-4-hydrogen"}) {
		t.Fatalf("expected newest 3 Google models, got %v", googleIDs)
	}
	if !slices.Equal(anthropicIDs, []string{"claude-sonnet-5-5", "claude-opus-5-5"}) {
		t.Fatalf("expected 2 Anthropic models ordered newest first, got %v", anthropicIDs)
	}
}

func TestCustomGatewayPrivateModelsFallbackCapsAtThree(t *testing.T) {
	refNow := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	raw := []contracts.LLMModelInfo{
		{ID: "my-company-embed-v1"},
		{ID: "my-company-llm-2024-05-01"},
		{ID: "my-company-chat-v1", CreatedAt: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).Unix()},
		{ID: "my-company-chat-v2", CreatedAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC).Unix()},
		{ID: "my-company-chat-v3", CreatedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).Unix()},
		{ID: "my-company-chat-v4", CreatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Unix()},
	}
	got := Default().FilterVendorModels("custom", raw, refNow)
	var ids []string
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	want := []string{"my-company-chat-v4", "my-company-chat-v3", "my-company-chat-v2"}
	if !slices.Equal(ids, want) {
		t.Fatalf("expected newest 3 private custom models %v, got %v", want, ids)
	}
}

func TestBuiltinPresetsWithinOneYearAndMaxThreePerVendor(t *testing.T) {
	refNow := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	for _, preset := range contracts.BuiltinProviderPresets() {
		if preset.ID == "custom" {
			continue
		}
		if len(preset.Models) == 0 || len(preset.Models) > MaxModelsPerVendor {
			t.Fatalf("preset %s must have 1..%d models, got %d (%v)", preset.ID, MaxModelsPerVendor, len(preset.Models), preset.Models)
		}
		if !slices.Contains(preset.Models, preset.DefaultModel) {
			t.Fatalf("preset %s DefaultModel %q must be in Models %v", preset.ID, preset.DefaultModel, preset.Models)
		}
		got := Default().FilterModelIDs(preset.ID, preset.Models, refNow)
		if len(got) != len(preset.Models) {
			t.Fatalf("preset %s models failed 1-year & max-3 filter: in=%v out=%v", preset.ID, preset.Models, got)
		}
	}
}

func TestOfficialVendorDropsSlashRoutesAndCommunityFinetunes(t *testing.T) {
	refNow := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	got := Default().FilterModelIDs("deepseek", []string{
		"TEE/deepseek-v4.1-flash-1214-uncensored",
		"deepseek-v4.1-flash-1214-abliterated",
		"deepseek-chat",
		"deepseek-flash",
		"deepseek-v4-pro",
	}, refNow)
	want := []string{"deepseek-flash", "deepseek-v4-pro"}
	if !slices.Equal(got, want) {
		t.Fatalf("expected community fine-tunes and slash routes dropped, want %v got %v", want, got)
	}
}
