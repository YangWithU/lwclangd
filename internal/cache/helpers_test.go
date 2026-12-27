package cache

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func makeWorkspace(t *testing.T, root Root, name, workspaceRoot string, lastUsed time.Time, files map[string]int) string {
	t.Helper()
	dir := root.WorkspaceDir(name)
	m := Meta{
		LayoutVersion: LayoutVersion,
		WorkspaceRoot: workspaceRoot,
		CreatedAt:     lastUsed,
		LastUsedAt:    lastUsed,
		ToolVersion:   "test",
	}
	if err := WriteMeta(dir, m); err != nil {
		t.Fatalf("WriteMeta(%s): %v", name, err)
	}
	for f, size := range files {
		path := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, bytes.Repeat([]byte("x"), size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func writeFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func actionByName(actions []Action, name string) (Action, bool) {
	for _, a := range actions {
		if a.Name == name {
			return a, true
		}
	}
	return Action{}, false
}
