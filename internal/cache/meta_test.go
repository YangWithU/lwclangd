package cache

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadWriteMeta(t *testing.T) {
	dir := t.TempDir()
	if _, ok := ReadMeta(dir); ok {
		t.Fatal("ReadMeta on missing file reported ok")
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadMeta(dir); ok {
		t.Fatal("ReadMeta on invalid JSON reported ok")
	}

	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	m := Meta{
		LayoutVersion: LayoutVersion,
		WorkspaceRoot: "/proj/a",
		CreatedAt:     now,
		LastUsedAt:    now.Add(time.Hour),
		ToolVersion:   "0.3.0",
	}
	if err := WriteMeta(dir, m); err != nil {
		t.Fatalf("WriteMeta: %v", err)
	}
	got, ok := ReadMeta(dir)
	if !ok {
		t.Fatal("ReadMeta failed after WriteMeta")
	}
	if got != m {
		t.Errorf("ReadMeta = %+v, want %+v", got, m)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "meta.json.tmp-") {
			t.Errorf("leftover temp file %q", e.Name())
		}
	}
}

func TestTouchNewClearsStaleContent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ws")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.db"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	m, err := Touch(dir, "/proj", "0.4.0", now)
	if err != nil {
		t.Fatalf("Touch: %v", err)
	}
	if m.LayoutVersion != LayoutVersion || m.WorkspaceRoot != "/proj" || m.ToolVersion != "0.4.0" {
		t.Errorf("Touch meta = %+v", m)
	}
	if !m.CreatedAt.Equal(now) || !m.LastUsedAt.Equal(now) {
		t.Errorf("Touch times = created %v lastUsed %v, want %v", m.CreatedAt, m.LastUsedAt, now)
	}
	if _, err := os.Stat(filepath.Join(dir, "index.db")); !os.IsNotExist(err) {
		t.Errorf("Touch did not clear stale index.db: %v", err)
	}
	got, ok := ReadMeta(dir)
	if !ok || got != m {
		t.Errorf("stored meta = %+v ok=%v, want %+v", got, ok, m)
	}
}

func TestTouchUpdatesExisting(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ws")
	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := Touch(dir, "/old", "0.3.0", t1); err != nil {
		t.Fatalf("Touch initial: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.db"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	live := ownerName(os.Getpid())
	if err := os.WriteFile(filepath.Join(dir, live), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dead := ownerName(deadPID(t))
	if err := os.WriteFile(filepath.Join(dir, dead), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t2 := t1.Add(48 * time.Hour)
	m, err := Touch(dir, "/new", "0.4.0", t2)
	if err != nil {
		t.Fatalf("Touch update: %v", err)
	}
	if !m.CreatedAt.Equal(t1) {
		t.Errorf("CreatedAt = %v, want preserved %v", m.CreatedAt, t1)
	}
	if !m.LastUsedAt.Equal(t2) || m.WorkspaceRoot != "/new" || m.ToolVersion != "0.4.0" {
		t.Errorf("updated meta = %+v", m)
	}
	if _, err := os.Stat(filepath.Join(dir, "index.db")); err != nil {
		t.Errorf("Touch removed index.db of valid workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, dead)); !os.IsNotExist(err) {
		t.Errorf("dead owner file was not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, live)); err != nil {
		t.Errorf("live owner file was removed: %v", err)
	}
}

func TestTouchReplacesMismatchedLayout(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ws")
	if err := WriteMeta(dir, Meta{LayoutVersion: 2, WorkspaceRoot: "/old"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.db"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	m, err := Touch(dir, "/proj", "0.4.0", now)
	if err != nil {
		t.Fatalf("Touch: %v", err)
	}
	if m.LayoutVersion != LayoutVersion || !m.CreatedAt.Equal(now) || !m.LastUsedAt.Equal(now) {
		t.Errorf("rebuilt meta = %+v", m)
	}
	if _, err := os.Stat(filepath.Join(dir, "index.db")); !os.IsNotExist(err) {
		t.Errorf("mismatched layout did not clear index.db: %v", err)
	}
}
