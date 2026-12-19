package store

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/EvilIrving/mediabrief/internal/contracts"
	"github.com/EvilIrving/mediabrief/internal/llm"
	"go.yaml.in/yaml/v3"
)

// LoadSettings reads settings.yaml and fills empty required fields with defaults.
// If settings.yaml does not exist yet, it returns contracts.DefaultSettings().
func (s *Store) LoadSettings() (contracts.Settings, error) {
	defaults := contracts.DefaultSettings()
	data, err := os.ReadFile(s.SettingsPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return defaults, nil
		}
		return defaults, fmt.Errorf("read settings: %w", err)
	}

	var cfg contracts.Settings
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return defaults, fmt.Errorf("parse settings.yaml: %w", err)
	}
	applySettingsDefaults(&cfg, defaults)
	return cfg, nil
}

// SaveSettings atomically persists settings.yaml with mode 0600 (since it may
// contain LLM or Cloud ASR API keys).
func (s *Store) SaveSettings(cfg contracts.Settings) error {
	applySettingsDefaults(&cfg, contracts.DefaultSettings())
	data, err := yaml.Marshal(&cfg)
	if err != nil {
		return fmt.Errorf("marshal settings.yaml: %w", err)
	}
	return WriteFileAtomic(s.SettingsPath(), data, 0o600)
}

func applySettingsDefaults(cfg *contracts.Settings, d contracts.Settings) {
	if strings.TrimSpace(cfg.Theme) == "" {
		cfg.Theme = d.Theme
	}
	if strings.TrimSpace(cfg.UILanguage) == "" {
		cfg.UILanguage = d.UILanguage
	}
	if strings.TrimSpace(cfg.OutputLanguage) == "" {
		cfg.OutputLanguage = d.OutputLanguage
	}
	if strings.TrimSpace(cfg.SummaryMode) == "" {
		cfg.SummaryMode = d.SummaryMode
	}
	if strings.TrimSpace(cfg.AgentBackend) == "" {
		cfg.AgentBackend = d.AgentBackend
	}
	llm.NormalizeSettings(cfg)
	if strings.TrimSpace(cfg.ASREngine) == "" {
		cfg.ASREngine = d.ASREngine
	}
	if strings.TrimSpace(cfg.ASRModel) == "" {
		cfg.ASRModel = d.ASRModel
	}
	if strings.TrimSpace(cfg.ModelMirror) == "" {
		cfg.ModelMirror = d.ModelMirror
	}
	if strings.TrimSpace(cfg.CloudASRModel) == "" {
		cfg.CloudASRModel = d.CloudASRModel
	}
	if strings.TrimSpace(cfg.SearchProvider) == "" {
		cfg.SearchProvider = d.SearchProvider
	}
	if strings.TrimSpace(cfg.SearchBaseURL) == "" && strings.EqualFold(strings.TrimSpace(cfg.SearchProvider), "anysearch") {
		cfg.SearchBaseURL = d.SearchBaseURL
	}
	cfg.SyncActiveProfiles()
}
