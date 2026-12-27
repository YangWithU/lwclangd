package cache

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const metaFileName = "meta.json"

// Meta is the content of a workspace cache meta.json file.
type Meta struct {
	LayoutVersion int       `json:"layout_version"`
	WorkspaceRoot string    `json:"workspace_root"`
	CreatedAt     time.Time `json:"created_at"`
	LastUsedAt    time.Time `json:"last_used_at"`
	ToolVersion   string    `json:"tool_version"`
}

// ReadMeta reads dir/meta.json. A missing or malformed file reports ok=false.
func ReadMeta(dir string) (Meta, bool) {
	data, err := os.ReadFile(filepath.Join(dir, metaFileName))
	if err != nil {
		return Meta{}, false
	}
	var m Meta
	if err := json.Unmarshal(data, &m); err != nil {
		return Meta{}, false
	}
	return m, true
}

// WriteMeta atomically writes dir/meta.json via a same-directory temporary
// file and rename.
func WriteMeta(dir string, m Meta) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("cache: create meta dir: %w", err)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("cache: encode meta: %w", err)
	}
	data = append(data, '\n')
	tmp := filepath.Join(dir, fmt.Sprintf("%s.tmp-%d", metaFileName, os.Getpid()))
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("cache: write meta temp: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, metaFileName)); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("cache: replace meta: %w", err)
	}
	return nil
}

// Touch prepares dir for use by a workspace: it cleans dead owner files and
// either updates the existing layout-1 meta.json (preserving created_at) or
// clears the directory and writes a fresh meta.json.
func Touch(dir, workspaceRoot, toolVersion string, now time.Time) (Meta, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Meta{}, fmt.Errorf("cache: create workspace dir: %w", err)
	}
	if err := cleanupDeadOwners(dir); err != nil {
		return Meta{}, err
	}
	now = now.UTC()
	if m, ok := ReadMeta(dir); ok && m.LayoutVersion == LayoutVersion {
		m.WorkspaceRoot = workspaceRoot
		m.LastUsedAt = now
		m.ToolVersion = toolVersion
		if err := WriteMeta(dir, m); err != nil {
			return Meta{}, err
		}
		return m, nil
	}
	if err := clearDir(dir); err != nil {
		return Meta{}, err
	}
	m := Meta{
		LayoutVersion: LayoutVersion,
		WorkspaceRoot: workspaceRoot,
		CreatedAt:     now,
		LastUsedAt:    now,
		ToolVersion:   toolVersion,
	}
	if err := WriteMeta(dir, m); err != nil {
		return Meta{}, err
	}
	return m, nil
}

func clearDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("cache: read dir %s: %w", dir, err)
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return fmt.Errorf("cache: clear %s: %w", filepath.Join(dir, entry.Name()), err)
		}
	}
	return nil
}
