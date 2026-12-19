package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/EvilIrving/mediabrief/internal/contracts"
)

// Store manages local persistence under ~/.mediabrief/ (or a custom BaseDir).
type Store struct {
	mu      sync.RWMutex
	baseDir string
}

// DefaultBaseDir returns ~/.mediabrief using os.UserHomeDir.
func DefaultBaseDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".mediabrief"), nil
}

// New initializes a Store rooted at baseDir (defaults to ~/.mediabrief when empty).
func New(baseDir string) (*Store, error) {
	if strings.TrimSpace(baseDir) == "" {
		var err error
		baseDir, err = DefaultBaseDir()
		if err != nil {
			return nil, err
		}
	}
	baseDir = filepath.Clean(baseDir)

	s := &Store{baseDir: baseDir}
	for _, dir := range []string{s.baseDir, s.SessionsDir(), s.ArtifactsRoot()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create store dir %s: %w", dir, err)
		}
	}
	return s, nil
}

// BaseDir returns the root directory of this store.
func (s *Store) BaseDir() string {
	return s.baseDir
}

// SettingsPath returns the full path to settings.yaml.
func (s *Store) SettingsPath() string {
	return filepath.Join(s.baseDir, "settings.yaml")
}

// SessionsDir returns the directory containing per-session JSON files.
func (s *Store) SessionsDir() string {
	return filepath.Join(s.baseDir, "sessions")
}

// ArtifactsRoot returns the parent directory containing per-artifact folders.
func (s *Store) ArtifactsRoot() string {
	return filepath.Join(s.baseDir, "artifacts")
}

// ArtifactDir returns ~/.mediabrief/artifacts/<id> for a given artifact/session ID.
func (s *Store) ArtifactDir(id string) string {
	return filepath.Join(s.ArtifactsRoot(), filepath.Base(strings.TrimSpace(id)))
}

// EnsureArtifactDir validates id and creates its artifact directory.
func (s *Store) EnsureArtifactDir(id string) (string, error) {
	if err := validateID(id); err != nil {
		return "", err
	}
	dir := filepath.Join(s.ArtifactsRoot(), id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create artifact dir %s: %w", dir, err)
	}
	return dir, nil
}

func (s *Store) sessionPath(id string) (string, error) {
	if err := validateID(id); err != nil {
		return "", err
	}
	return filepath.Join(s.SessionsDir(), id+".json"), nil
}

// SaveSession atomically writes a session JSON file.
func (s *Store) SaveSession(sess *contracts.Session) error {
	if sess == nil {
		return fmt.Errorf("session is nil")
	}
	path, err := s.sessionPath(sess.ID)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = now
	}
	if sess.UpdatedAt.IsZero() {
		sess.UpdatedAt = now
	}

	data, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal session %s: %w", sess.ID, err)
	}
	data = append(data, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	return WriteFileAtomic(path, data, 0o600)
}

// LoadSession reads a session by ID.
func (s *Store) LoadSession(id string) (*contracts.Session, error) {
	path, err := s.sessionPath(id)
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	data, err := os.ReadFile(path)
	s.mu.RUnlock()
	if err != nil {
		return nil, err
	}

	var sess contracts.Session
	if err := json.Unmarshal(data, &sess); err != nil {
		return nil, fmt.Errorf("parse session %s: %w", id, err)
	}
	return &sess, nil
}

// ListSessions returns all persisted sessions ordered by UpdatedAt descending.
func (s *Store) ListSessions() ([]*contracts.Session, error) {
	s.mu.RLock()
	entries, err := os.ReadDir(s.SessionsDir())
	s.mu.RUnlock()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("list sessions dir: %w", err)
	}

	sessions := make([]*contracts.Session, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		sess, err := s.LoadSession(id)
		if err != nil {
			continue
		}
		sessions = append(sessions, sess)
	}

	sort.Slice(sessions, func(i, j int) bool {
		if !sessions[i].UpdatedAt.Equal(sessions[j].UpdatedAt) {
			return sessions[i].UpdatedAt.After(sessions[j].UpdatedAt)
		}
		if !sessions[i].CreatedAt.Equal(sessions[j].CreatedAt) {
			return sessions[i].CreatedAt.After(sessions[j].CreatedAt)
		}
		return sessions[i].ID < sessions[j].ID
	})
	return sessions, nil
}

// DeleteSession removes the persisted session JSON file. Missing sessions are ignored.
func (s *Store) DeleteSession(id string) error {
	path, err := s.sessionPath(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// SearchSessions filters sessions case-insensitively by title, URL, local file,
// platform, channel, or summary/transcript text.
func (s *Store) SearchSessions(query string) ([]*contracts.Session, error) {
	all, err := s.ListSessions()
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return all, nil
	}

	matched := make([]*contracts.Session, 0, len(all))
	for _, sess := range all {
		if sessionMatches(sess, q) {
			matched = append(matched, sess)
		}
	}
	return matched, nil
}

func sessionMatches(sess *contracts.Session, q string) bool {
	if sess == nil {
		return false
	}
	candidates := []string{
		sess.Title,
		sess.SourceURL,
		sess.LocalFile,
		sess.Platform,
	}
	if sess.Summary != nil {
		candidates = append(candidates, sess.Summary.SummaryMarkdown)
	}
	if sess.Bundle != nil {
		candidates = append(candidates, sess.Bundle.Meta.Title, sess.Bundle.Meta.Channel, sess.Bundle.RawText)
	}
	for _, text := range candidates {
		if text != "" && strings.Contains(strings.ToLower(text), q) {
			return true
		}
	}
	return false
}
