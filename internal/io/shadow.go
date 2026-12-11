package io

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// ShadowFS stages all file modifications in memory/shadow space before explicit commit.
type ShadowFS struct {
	workspaceRoot string
	mu            sync.RWMutex
	staged        map[string][]byte // relative clean path -> staged content
	deleted       map[string]bool
	backups       map[string][]byte // pre-commit backups for rollback
}

func NewShadowFS(workspaceRoot string) (*ShadowFS, error) {
	abs, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, err
	}
	return &ShadowFS{
		workspaceRoot: abs,
		staged:        make(map[string][]byte),
		deleted:       make(map[string]bool),
		backups:       make(map[string][]byte),
	}, nil
}

func (s *ShadowFS) resolveRel(rel string) (string, string, error) {
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", "", fmt.Errorf("path %q escapes workspace", rel)
	}
	abs := filepath.Join(s.workspaceRoot, clean)
	if !strings.HasPrefix(abs, s.workspaceRoot) {
		return "", "", fmt.Errorf("path %q escapes workspace", rel)
	}
	return clean, abs, nil
}

// ReadRange reads lines [startLine, endLine] (1-indexed, inclusive) from shadow or workspace.
func (s *ShadowFS) ReadRange(rel string, startLine, endLine int) (string, error) {
	clean, abs, err := s.resolveRel(rel)
	if err != nil {
		return "", err
	}
	s.mu.RLock()
	if s.deleted[clean] {
		s.mu.RUnlock()
		return "", os.ErrNotExist
	}
	data, ok := s.staged[clean]
	s.mu.RUnlock()

	if !ok {
		data, err = os.ReadFile(abs)
		if err != nil {
			return "", err
		}
	}
	lines := strings.Split(string(data), "\n")
	if startLine <= 0 {
		startLine = 1
	}
	if endLine <= 0 || endLine > len(lines) {
		endLine = len(lines)
	}
	if startLine > len(lines) {
		return "", nil
	}
	return strings.Join(lines[startLine-1:endLine], "\n"), nil
}

// ProposeWrite stages content into the shadow filesystem without touching the workspace.
func (s *ShadowFS) ProposeWrite(rel string, content []byte) error {
	clean, _, err := s.resolveRel(rel)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.deleted, clean)
	cp := make([]byte, len(content))
	copy(cp, content)
	s.staged[clean] = cp
	return nil
}

// ProposeEdit replaces oldText with newText in the shadow filesystem.
func (s *ShadowFS) ProposeEdit(rel, oldText, newText string) error {
	clean, abs, err := s.resolveRel(rel)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	data, ok := s.staged[clean]
	if !ok {
		data, err = os.ReadFile(abs)
		if err != nil {
			return err
		}
	}
	src := string(data)
	if !strings.Contains(src, oldText) {
		return fmt.Errorf("target text not found in %s", clean)
	}
	updated := strings.Replace(src, oldText, newText, 1)
	s.staged[clean] = []byte(updated)
	return nil
}

// DiffSummary lists staged files and their byte deltas.
type DiffEntry struct {
	Path      string
	OrigBytes int
	NewBytes  int
}

func (s *ShadowFS) Diff() ([]DiffEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	keys := make([]string, 0, len(s.staged))
	for k := range s.staged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]DiffEntry, 0, len(keys))
	for _, k := range keys {
		abs := filepath.Join(s.workspaceRoot, k)
		orig, err := os.ReadFile(abs)
		origLen := 0
		if err == nil {
			origLen = len(orig)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		out = append(out, DiffEntry{
			Path:      k,
			OrigBytes: origLen,
			NewBytes:  len(s.staged[k]),
		})
	}
	return out, nil
}

// Commit writes staged shadow files to the workspace and records backups for rollback.
func (s *ShadowFS) Commit() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	committed := make([]string, 0, len(s.staged))
	for rel, content := range s.staged {
		abs := filepath.Join(s.workspaceRoot, rel)
		if orig, err := os.ReadFile(abs); err == nil {
			s.backups[rel] = orig
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return committed, err
		}
		if err := os.WriteFile(abs, content, 0o644); err != nil {
			return committed, err
		}
		committed = append(committed, rel)
	}
	s.staged = make(map[string][]byte)
	return committed, nil
}

// Rollback restores files from pre-commit backups.
func (s *ShadowFS) Rollback() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for rel, orig := range s.backups {
		abs := filepath.Join(s.workspaceRoot, rel)
		if err := os.WriteFile(abs, orig, 0o644); err != nil {
			return err
		}
	}
	s.backups = make(map[string][]byte)
	return nil
}

// Discard drops all uncommitted shadow changes.
func (s *ShadowFS) Discard() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staged = make(map[string][]byte)
	s.deleted = make(map[string]bool)
}

// SearchMatch represents a structured grep hit across workspace and shadow files.
type SearchMatch struct {
	Path string
	Line int
	Text string
}

// SearchPattern searches workspace and staged shadow files for a substring/pattern.
func (s *ShadowFS) SearchPattern(pattern, subdir string, maxMatches int) ([]SearchMatch, error) {
	if pattern == "" {
		return nil, errors.New("empty search pattern")
	}
	if maxMatches <= 0 {
		maxMatches = 50
	}
	_, startAbs, err := s.resolveRel(subdir)
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	stagedCopy := make(map[string][]byte, len(s.staged))
	for k, v := range s.staged {
		stagedCopy[k] = v
	}
	deletedCopy := make(map[string]bool, len(s.deleted))
	for k, v := range s.deleted {
		deletedCopy[k] = v
	}
	s.mu.RUnlock()

	var matches []SearchMatch
	seen := make(map[string]bool)

	scanBytes := func(rel string, data []byte) {
		scanner := bufio.NewScanner(strings.NewReader(string(data)))
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			if strings.Contains(line, pattern) {
				matches = append(matches, SearchMatch{
					Path: filepath.ToSlash(rel),
					Line: lineNo,
					Text: strings.TrimSpace(line),
				})
				if len(matches) >= maxMatches {
					return
				}
			}
		}
	}

	_ = filepath.WalkDir(startAbs, func(p string, d fs.DirEntry, err error) error {
		if err != nil || len(matches) >= maxMatches {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if strings.HasSuffix(name, ".exe") || strings.HasSuffix(name, ".db") || strings.HasSuffix(name, ".db-wal") || strings.HasSuffix(name, ".db-shm") {
			return nil
		}
		rel, _ := filepath.Rel(s.workspaceRoot, p)
		cleanRel := filepath.Clean(rel)
		seen[cleanRel] = true
		if deletedCopy[cleanRel] {
			return nil
		}
		if data, ok := stagedCopy[cleanRel]; ok {
			scanBytes(cleanRel, data)
			return nil
		}
		if data, err := os.ReadFile(p); err == nil {
			scanBytes(cleanRel, data)
		}
		return nil
	})

	for rel, data := range stagedCopy {
		if len(matches) >= maxMatches {
			break
		}
		if !seen[rel] && !deletedCopy[rel] {
			scanBytes(rel, data)
		}
	}
	return matches, nil
}

// SnapshotToTemp materializes the workspace + staged ShadowFS overlay into a temp directory
// so verification commands (e.g. `go test ./...`) can run against uncommitted edits safely.
func (s *ShadowFS) SnapshotToTemp() (string, error) {
	tmpDir, err := os.MkdirTemp("", "harness-shadow-verify-*")
	if err != nil {
		return "", err
	}

	s.mu.RLock()
	stagedCopy := make(map[string][]byte, len(s.staged))
	for k, v := range s.staged {
		stagedCopy[k] = v
	}
	deletedCopy := make(map[string]bool, len(s.deleted))
	for k, v := range s.deleted {
		deletedCopy[k] = v
	}
	s.mu.RUnlock()

	err = filepath.WalkDir(s.workspaceRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(name, ".exe") || strings.HasSuffix(name, ".exe~") || strings.HasSuffix(name, ".db") || strings.HasSuffix(name, ".db-wal") || strings.HasSuffix(name, ".db-shm") {
			return nil
		}
		rel, _ := filepath.Rel(s.workspaceRoot, p)
		cleanRel := filepath.Clean(rel)
		if deletedCopy[cleanRel] {
			return nil
		}
		dst := filepath.Join(tmpDir, cleanRel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if data, ok := stagedCopy[cleanRel]; ok {
			return os.WriteFile(dst, data, 0o644)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", err
	}

	for rel, data := range stagedCopy {
		dst := filepath.Join(tmpDir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			_ = os.RemoveAll(tmpDir)
			return "", err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			_ = os.RemoveAll(tmpDir)
			return "", err
		}
	}
	return tmpDir, nil
}
