package store

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

func TestSettingsPersistenceAndPermissions(t *testing.T) {
	base := t.TempDir()
	st, err := New(base)
	if err != nil {
		t.Fatalf("New store failed: %v", err)
	}

	// Missing settings.yaml returns defaults.
	cfg, err := st.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings on empty store failed: %v", err)
	}
	if cfg.Theme != "dark" || cfg.OutputLanguage != "zh" || cfg.SummaryMode != "standard" || cfg.LLMProvider != "deepseek" || cfg.LLMModel != "deepseek-flash" || cfg.SearchProvider != "anysearch" || cfg.SearchBaseURL != "https://api.anysearch.com" {
		t.Fatalf("unexpected default settings: %+v", cfg)
	}

	cfg.AgioLastModel = "claude:claude-sonnet-4-6"
	cfg.AgioDisabledAgents = []string{"kiro"}
	cfg.LLMProvider = "anthropic"
	cfg.LLMProtocol = "anthropic"
	cfg.LLMBaseURL = ""
	cfg.LLMAPIKey = "sk-ant-test-secret-123"
	cfg.LLMModel = "claude-sonnet-4-6"
	cfg.OutputLanguage = "en"
	cfg.CookieBrowser = "chrome"
	cfg.SearchProvider = "tavily"
	cfg.SearchBaseURL = "https://api.tavily.com"
	cfg.SearchAPIKey = "tvly-test-secret-456"

	if err := st.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings failed: %v", err)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(st.SettingsPath())
		if err != nil {
			t.Fatalf("stat settings.yaml: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected settings.yaml mode 0600, got %o", perm)
		}
	}

	loaded, err := st.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings after save failed: %v", err)
	}
	if loaded.LLMAPIKey != "sk-ant-test-secret-123" ||
		loaded.AgioLastModel != "claude:claude-sonnet-4-6" ||
		len(loaded.AgioDisabledAgents) != 1 || loaded.AgioDisabledAgents[0] != "kiro" ||
		loaded.LLMProvider != "anthropic" ||
		loaded.LLMProtocol != "anthropic" ||
		loaded.LLMBaseURL != "https://api.anthropic.com" ||
		loaded.LLMModel != "claude-sonnet-4-6" ||
		loaded.CookieBrowser != "chrome" ||
		loaded.SearchProvider != "tavily" ||
		loaded.SearchBaseURL != "https://api.tavily.com" ||
		loaded.SearchAPIKey != "tvly-test-secret-456" {
		t.Fatalf("settings round-trip mismatch: %+v", loaded)
	}

	// Partial YAML file merges defaults and infers LLMProvider cleanly.
	if err := os.WriteFile(st.SettingsPath(), []byte("output_language: ja\nllm_protocol: anthropic\n"), 0o600); err != nil {
		t.Fatalf("write partial yaml: %v", err)
	}
	partial, err := st.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings partial failed: %v", err)
	}
	if partial.OutputLanguage != "ja" ||
		partial.Theme != "dark" ||
		partial.LLMProvider != "anthropic" ||
		partial.LLMBaseURL != "https://api.anthropic.com" ||
		partial.LLMModel != "claude-sonnet-5-5" ||
		partial.SearchProvider != "anysearch" ||
		partial.SearchBaseURL != "https://api.anysearch.com" {
		t.Fatalf("partial settings default merge failed: %+v", partial)
	}

	// Partial YAML with DeepSeek BaseURL infers LLMProvider, Protocol, and DefaultModel.
	if err := os.WriteFile(st.SettingsPath(), []byte("llm_base_url: https://api.deepseek.com/v1\n"), 0o600); err != nil {
		t.Fatalf("write deepseek partial yaml: %v", err)
	}
	inferred, err := st.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings deepseek partial failed: %v", err)
	}
	if inferred.LLMProvider != "deepseek" || inferred.LLMProtocol != "openai-chat" || inferred.LLMModel != "deepseek-flash" {
		t.Fatalf("expected deepseek provider inference, got: %+v", inferred)
	}
}

func TestSessionCRUDOrderingSearchAndConcurrency(t *testing.T) {
	base := t.TempDir()
	st, err := New(base)
	if err != nil {
		t.Fatalf("New store failed: %v", err)
	}

	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	s1 := &contracts.Session{
		ID:        "sess-1",
		Title:     "Go Concurrency Deep Dive",
		SourceURL: "https://youtube.com/watch?v=abc111",
		Platform:  "youtube",
		Status:    contracts.StatusReady,
		Summary: &contracts.SummaryResult{
			SummaryMarkdown: "## TL;DR\nChannels and goroutines explained clearly.",
		},
		CreatedAt: t0,
		UpdatedAt: t0.Add(1 * time.Minute),
	}
	s2 := &contracts.Session{
		ID:        "sess-2",
		Title:     "Bilibili Rust Async Talk",
		SourceURL: "https://www.bilibili.com/video/BV1xx",
		Platform:  "bilibili",
		Status:    contracts.StatusReady,
		Summary: &contracts.SummaryResult{
			SummaryMarkdown: "## TL;DR\nTokio runtime internals and pinning.",
		},
		CreatedAt: t0,
		UpdatedAt: t0.Add(5 * time.Minute),
	}
	s3 := &contracts.Session{
		ID:        "sess-3",
		Title:     "Local Podcast Notes",
		LocalFile: "/tmp/episode42.mp3",
		Platform:  "local",
		Status:    contracts.StatusIdle,
		CreatedAt: t0,
		UpdatedAt: t0.Add(3 * time.Minute),
	}

	for _, s := range []*contracts.Session{s1, s2, s3} {
		if err := st.SaveSession(s); err != nil {
			t.Fatalf("SaveSession %s failed: %v", s.ID, err)
		}
	}

	// ListSessions must be ordered by UpdatedAt desc: sess-2, sess-3, sess-1.
	list, err := st.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions failed: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3 sessions, got %d", len(list))
	}
	if list[0].ID != "sess-2" || list[1].ID != "sess-3" || list[2].ID != "sess-1" {
		t.Fatalf("wrong order: %s, %s, %s", list[0].ID, list[1].ID, list[2].ID)
	}

	// Search by summary content (case-insensitive).
	hits, err := st.SearchSessions("TOKIO")
	if err != nil {
		t.Fatalf("SearchSessions failed: %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "sess-2" {
		t.Fatalf("expected sess-2 for TOKIO, got %+v", hits)
	}

	// Search by URL.
	hits, err = st.SearchSessions("abc111")
	if err != nil {
		t.Fatalf("SearchSessions URL failed: %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "sess-1" {
		t.Fatalf("expected sess-1 for abc111, got %+v", hits)
	}

	// Empty search returns all ordered.
	hits, err = st.SearchSessions("   ")
	if err != nil || len(hits) != 3 {
		t.Fatalf("expected 3 sessions for empty query, got %d (err=%v)", len(hits), err)
	}

	// Delete session and verify idempotency.
	if err := st.DeleteSession("sess-3"); err != nil {
		t.Fatalf("DeleteSession failed: %v", err)
	}
	if err := st.DeleteSession("sess-3"); err != nil {
		t.Fatalf("DeleteSession second time should be idempotent, got: %v", err)
	}
	if _, err := st.LoadSession("sess-3"); !os.IsNotExist(err) {
		t.Fatalf("expected ErrNotExist after delete, got %v", err)
	}

	// Path traversal protection.
	for _, badID := range []string{"", "..", "../escape", "a/b", `a\b`} {
		if err := st.SaveSession(&contracts.Session{ID: badID}); err == nil {
			t.Fatalf("expected error for invalid session ID %q", badID)
		}
		if _, err := st.EnsureArtifactDir(badID); err == nil {
			t.Fatalf("expected error for invalid artifact ID %q", badID)
		}
	}

	// EnsureArtifactDir creates expected path.
	artDir, err := st.EnsureArtifactDir("sess-1")
	if err != nil {
		t.Fatalf("EnsureArtifactDir failed: %v", err)
	}
	if artDir != filepath.Join(base, "artifacts", "sess-1") {
		t.Fatalf("unexpected artifact dir: %s", artDir)
	}
	if info, err := os.Stat(artDir); err != nil || !info.IsDir() {
		t.Fatalf("artifact dir not created: %v", err)
	}

	// Concurrent saves & reads under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := fmt.Sprintf("conc-%d", idx)
			_ = st.SaveSession(&contracts.Session{
				ID:        id,
				Title:     "Concurrent " + id,
				UpdatedAt: time.Now().UTC(),
			})
			_, _ = st.ListSessions()
		}(i)
	}
	wg.Wait()
}

func TestSettingsPerProviderProfileIsolation(t *testing.T) {
	st, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New store: %v", err)
	}
	// Legacy flat settings.yaml with only gemini configured must seed only LLMProviders["gemini"].
	raw := []byte("llm_provider: gemini\nllm_protocol: gemini\nllm_base_url: https://generativelanguage.googleapis.com/v1beta\nllm_api_key: gemini-secret-key\nllm_model: gemini-4-hydrogen\n")
	if err := os.WriteFile(st.SettingsPath(), raw, 0o600); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	loaded, err := st.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if loaded.LLMProviders["gemini"].APIKey != "gemini-secret-key" {
		t.Fatalf("expected gemini profile key seeded, got %+v", loaded.LLMProviders)
	}
	if loaded.LLMProviders["deepseek"].APIKey != "" || loaded.LLMProviders["openai"].APIKey != "" {
		t.Fatalf("unconfigured providers must have empty API keys, got %+v", loaded.LLMProviders)
	}
}

func TestDomesticPresetsAndCustomOpenAIBaseURLNormalization(t *testing.T) {
	for _, pid := range []string{"deepseek", "qwen", "doubao", "zhipu", "kimi", "minimax", "openai", "anthropic", "gemini", "xai", "mistral", "custom"} {
		cfg := contracts.DefaultSettings()
		cfg.LLMProvider = pid
		cfg.LLMProtocol = ""
		cfg.LLMBaseURL = ""
		cfg.LLMModel = ""
		contracts.NormalizeLLMSettings(&cfg)
		if cfg.LLMProvider != pid {
			t.Fatalf("expected preset %q preserved, got %q", pid, cfg.LLMProvider)
		}
	}

	customProxyOpenAI := contracts.DefaultSettings()
	customProxyOpenAI.LLMProvider = "openai"
	customProxyOpenAI.LLMProtocol = "openai"
	customProxyOpenAI.LLMBaseURL = "https://gateway.example.com/v1"
	customProxyOpenAI.LLMModel = "gpt-4.1"
	contracts.NormalizeLLMSettings(&customProxyOpenAI)
	if customProxyOpenAI.LLMProtocol != "openai-chat" {
		t.Fatalf("expected third-party base URL under openai preset to stay openai-chat, got %q", customProxyOpenAI.LLMProtocol)
	}

	officialOpenAI := contracts.DefaultSettings()
	officialOpenAI.LLMProvider = "openai"
	officialOpenAI.LLMProtocol = "openai"
	officialOpenAI.LLMBaseURL = "https://api.openai.com/v1"
	contracts.NormalizeLLMSettings(&officialOpenAI)
	if officialOpenAI.LLMProtocol != "openai-responses" {
		t.Fatalf("expected official api.openai.com to upgrade to openai-responses, got %q", officialOpenAI.LLMProtocol)
	}
}
