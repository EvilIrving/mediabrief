package mediamcp

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"

	"github.com/EvilIrving/mediabrief/internal/store"
)

//go:embed SKILL.md
var embeddedSkillMarkdown []byte

func SkillMarkdown() []byte {
	out := make([]byte, len(embeddedSkillMarkdown))
	copy(out, embeddedSkillMarkdown)
	return out
}

func EnsureSkillDir(rootDir string) (string, error) {
	if rootDir == "" {
		return "", fmt.Errorf("skill root directory is empty")
	}
	skillDir := filepath.Join(rootDir, "mediabrief")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return "", fmt.Errorf("create skill dir: %w", err)
	}
	skillFile := filepath.Join(skillDir, "SKILL.md")
	if err := store.WriteFileAtomic(skillFile, embeddedSkillMarkdown, 0o644); err != nil {
		return "", fmt.Errorf("write SKILL.md: %w", err)
	}
	return skillDir, nil
}
