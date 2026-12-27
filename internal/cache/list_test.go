package cache

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestListMissingRoot(t *testing.T) {
	root := Root{Dir: filepath.Join(t.TempDir(), "absent")}
	entries, err := List(root, time.Now())
	if err != nil {
		t.Fatalf("List missing root: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("List missing root = %v, want empty", entries)
	}
}

func TestListClassifiesAndSorts(t *testing.T) {
	root := Root{Dir: t.TempDir()}
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	old := now.Add(-48 * time.Hour)

	makeWorkspace(t, root, "bbbb", "/proj/b", old, map[string]int{"index.db": 120})
	wsA := makeWorkspace(t, root, "aaaa", "/proj/a", now, map[string]int{"index.db": 60})
	if err := os.WriteFile(filepath.Join(wsA, ownerName(os.Getpid())), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	orphanMissing := root.WorkspaceDir("cccc")
	if err := os.MkdirAll(orphanMissing, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(orphanMissing, "junk"), 10)

	legacyKey := strings.Repeat("a", 64)
	legacyPath := filepath.Join(root.Dir, legacyKey)
	writeFile(t, filepath.Join(legacyPath, "index.db"), 30)

	sysPath := filepath.Join(root.SysrootDir(), "linux-x86_64-v1")
	writeFile(t, filepath.Join(sysPath, "VERSIONS"), 20)

	if err := os.MkdirAll(filepath.Join(root.Dir, "misc"), 0o755); err != nil {
		t.Fatal(err)
	}

	entries, err := List(root, now)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("List returned %d entries, want 5: %+v", len(entries), entries)
	}
	wantOrder := []struct {
		kind Kind
		name string
	}{
		{KindWorkspace, "aaaa"},
		{KindWorkspace, "bbbb"},
		{KindLegacy, legacyKey},
		{KindOrphan, "cccc"},
		{KindSysroot, "linux-x86_64-v1"},
	}
	for i, want := range wantOrder {
		if entries[i].Kind != want.kind || entries[i].Name != want.name {
			t.Errorf("entry %d = (%s, %s), want (%s, %s)", i, entries[i].Kind, entries[i].Name, want.kind, want.name)
		}
	}
	byName := map[string]Entry{}
	for _, e := range entries {
		byName[e.Name] = e
		if e.Size != dirSize(e.Path) {
			t.Errorf("%s size = %d, want %d", e.Name, e.Size, dirSize(e.Path))
		}
	}
	if e := byName["aaaa"]; e.WorkspaceRoot != "/proj/a" || !e.LastUsedAt.Equal(now) || !e.InUse {
		t.Errorf("workspace aaaa = %+v", e)
	}
	if e := byName["bbbb"]; e.WorkspaceRoot != "/proj/b" || !e.LastUsedAt.Equal(old) || e.InUse {
		t.Errorf("workspace bbbb = %+v", e)
	}
	if e := byName[legacyKey]; e.Reason != "legacy" {
		t.Errorf("legacy reason = %q, want legacy", e.Reason)
	}
	if e := byName["cccc"]; e.Reason != "orphan: missing meta.json" {
		t.Errorf("orphan reason = %q", e.Reason)
	}
	if e := byName["linux-x86_64-v1"]; e.Kind != KindSysroot {
		t.Errorf("sysroot entry = %+v", e)
	}
}
