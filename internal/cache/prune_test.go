package cache

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPruneLegacyAndUnrecognized(t *testing.T) {
	root := Root{Dir: t.TempDir()}
	legacyKey := strings.Repeat("0123456789abcdef", 4)
	legacy := filepath.Join(root.Dir, legacyKey)
	writeFile(t, filepath.Join(legacy, "index.db"), 128)
	unrecognized := filepath.Join(root.Dir, "misc")
	writeFile(t, filepath.Join(unrecognized, "file"), 5)

	res, err := Prune(root, PruneOptions{})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(res.Actions) != 1 {
		t.Fatalf("actions = %+v, want 1", res.Actions)
	}
	a := res.Actions[0]
	if a.Kind != KindLegacy || a.Name != legacyKey || a.Reason != "legacy" || a.Skipped {
		t.Errorf("legacy action = %+v", a)
	}
	if res.Freed != a.Size || a.Size == 0 {
		t.Errorf("Freed = %d, action size = %d", res.Freed, a.Size)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Errorf("legacy dir still exists: %v", err)
	}
	if _, err := os.Stat(unrecognized); err != nil {
		t.Errorf("unrecognized dir was removed: %v", err)
	}
}

func TestPruneOrphans(t *testing.T) {
	root := Root{Dir: t.TempDir()}
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	missing := root.WorkspaceDir("missing")
	if err := os.MkdirAll(missing, 0o755); err != nil {
		t.Fatal(err)
	}
	invalid := root.WorkspaceDir("invalid")
	if err := os.MkdirAll(invalid, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(invalid, "meta.json"), 1)
	wrongLayout := root.WorkspaceDir("layout")
	if err := WriteMeta(wrongLayout, Meta{LayoutVersion: 99}); err != nil {
		t.Fatal(err)
	}
	staleWAL := makeWorkspace(t, root, "wal", "/proj/wal", now, map[string]int{})
	if err := os.WriteFile(filepath.Join(staleWAL, "index.db-wal"), []byte("wal"), 0o644); err != nil {
		t.Fatal(err)
	}
	valid := makeWorkspace(t, root, "valid", "/proj/valid", now, map[string]int{"index.db": 10})

	res, err := Prune(root, PruneOptions{Now: now})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	wantReasons := map[string]string{
		"missing": "orphan: missing meta.json",
		"invalid": "orphan: invalid meta.json",
		"layout":  "orphan: layout_version 99",
		"wal":     "orphan: stale wal without index.db",
	}
	for name, reason := range wantReasons {
		a, ok := actionByName(res.Actions, name)
		if !ok {
			t.Errorf("missing action for %s", name)
			continue
		}
		if a.Kind != KindOrphan || a.Reason != reason || a.Skipped {
			t.Errorf("%s action = %+v, want orphan reason %q", name, a, reason)
		}
		if _, err := os.Stat(root.WorkspaceDir(name)); !os.IsNotExist(err) {
			t.Errorf("%s dir still exists: %v", name, err)
		}
	}
	if _, err := os.Stat(valid); err != nil {
		t.Errorf("valid workspace was removed: %v", err)
	}
	if len(res.Actions) != len(wantReasons) {
		t.Errorf("actions = %+v, want %d", res.Actions, len(wantReasons))
	}
}

func TestPruneOrphanInUseSkipped(t *testing.T) {
	root := Root{Dir: t.TempDir()}
	dir := root.WorkspaceDir("orphan")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ownerName(os.Getpid())), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Prune(root, PruneOptions{})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(res.Actions) != 1 {
		t.Fatalf("actions = %+v, want 1", res.Actions)
	}
	a := res.Actions[0]
	if !a.Skipped || a.Reason != "in use" || a.Kind != KindOrphan {
		t.Errorf("action = %+v, want skipped in use", a)
	}
	if res.Freed != 0 {
		t.Errorf("Freed = %d, want 0", res.Freed)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("in-use orphan dir removed: %v", err)
	}
}

func TestPruneSysroot(t *testing.T) {
	root := Root{Dir: t.TempDir()}
	now := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)

	oldTmp := filepath.Join(root.SysrootDir(), ".linux-x86_64-tmp-old")
	writeFile(t, filepath.Join(oldTmp, "x"), 10)
	if err := os.Chtimes(oldTmp, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	freshTmp := filepath.Join(root.SysrootDir(), ".linux-x86_64-tmp-fresh")
	writeFile(t, filepath.Join(freshTmp, "x"), 10)
	if err := os.Chtimes(freshTmp, now.Add(-10*time.Minute), now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(root.SysrootDir(), "linux-x86_64-old")
	writeFile(t, filepath.Join(stale, "VERSIONS"), 10)
	keep := filepath.Join(root.SysrootDir(), "linux-x86_64-keep")
	writeFile(t, filepath.Join(keep, "VERSIONS"), 10)

	res, err := Prune(root, PruneOptions{Now: now, KeepSysroot: "linux-x86_64-keep"})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	a, ok := actionByName(res.Actions, ".linux-x86_64-tmp-old")
	if !ok || a.Kind != KindOrphan || a.Reason != "orphan: stale staging temp" {
		t.Errorf("old staging action = %+v ok=%v", a, ok)
	}
	a, ok = actionByName(res.Actions, "linux-x86_64-old")
	if !ok || a.Kind != KindSysroot || a.Reason != "stale sysroot" {
		t.Errorf("stale sysroot action = %+v ok=%v", a, ok)
	}
	if _, err := os.Stat(oldTmp); !os.IsNotExist(err) {
		t.Errorf("old staging dir still exists: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale sysroot still exists: %v", err)
	}
	if _, err := os.Stat(freshTmp); err != nil {
		t.Errorf("fresh staging dir removed: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("current sysroot removed: %v", err)
	}

	// Empty KeepSysroot keeps every sysroot directory.
	keepAll := filepath.Join(root.SysrootDir(), "linux-x86_64-other")
	writeFile(t, filepath.Join(keepAll, "VERSIONS"), 10)
	res, err = Prune(root, PruneOptions{Now: now})
	if err != nil {
		t.Fatalf("Prune keep-all: %v", err)
	}
	if len(res.Actions) != 0 {
		t.Errorf("keep-all actions = %+v, want none", res.Actions)
	}
	if _, err := os.Stat(keepAll); err != nil {
		t.Errorf("sysroot removed with empty KeepSysroot: %v", err)
	}
}

func TestPruneOlderThan(t *testing.T) {
	root := Root{Dir: t.TempDir()}
	now := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	old := makeWorkspace(t, root, "old", "/proj/old", now.Add(-40*24*time.Hour), map[string]int{"index.db": 100})
	recent := makeWorkspace(t, root, "recent", "/proj/recent", now.Add(-5*24*time.Hour), map[string]int{"index.db": 100})
	oldSize := dirSize(old)

	res, err := Prune(root, PruneOptions{Now: now, OlderThan: 30 * 24 * time.Hour})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(res.Actions) != 1 {
		t.Fatalf("actions = %+v, want 1", res.Actions)
	}
	a := res.Actions[0]
	if a.Kind != KindWorkspace || a.Name != "old" || !strings.Contains(a.Reason, "older than") {
		t.Errorf("action = %+v", a)
	}
	if res.Freed != oldSize {
		t.Errorf("Freed = %d, want %d", res.Freed, oldSize)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("old workspace still exists: %v", err)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Errorf("recent workspace removed: %v", err)
	}
}

func TestPruneMaxSize(t *testing.T) {
	root := Root{Dir: t.TempDir()}
	now := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	d1 := makeWorkspace(t, root, "a-old", "/proj/a", now.Add(-3*time.Hour), map[string]int{"index.db": 300})
	d2 := makeWorkspace(t, root, "b-mid", "/proj/b", now.Add(-2*time.Hour), map[string]int{"index.db": 300})
	d3 := makeWorkspace(t, root, "c-new", "/proj/c", now.Add(-1*time.Hour), map[string]int{"index.db": 300})
	s1, s2, s3 := dirSize(d1), dirSize(d2), dirSize(d3)
	maxSize := s2 + s3

	res, err := Prune(root, PruneOptions{Now: now, MaxSize: maxSize})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(res.Actions) != 1 || res.Actions[0].Name != "a-old" {
		t.Fatalf("actions = %+v, want only a-old", res.Actions)
	}
	if res.Freed != s1 {
		t.Errorf("Freed = %d, want %d", res.Freed, s1)
	}
	if _, err := os.Stat(d1); !os.IsNotExist(err) {
		t.Errorf("a-old still exists: %v", err)
	}
	if _, err := os.Stat(d2); err != nil {
		t.Errorf("b-mid removed: %v", err)
	}
	if _, err := os.Stat(d3); err != nil {
		t.Errorf("c-new removed: %v", err)
	}
}

func TestPruneMaxSizeSkipsInUse(t *testing.T) {
	root := Root{Dir: t.TempDir()}
	now := time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)
	d1 := makeWorkspace(t, root, "a-inuse", "/proj/a", now.Add(-3*time.Hour), map[string]int{"index.db": 300})
	if err := os.WriteFile(filepath.Join(d1, ownerName(os.Getpid())), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d2 := makeWorkspace(t, root, "b-mid", "/proj/b", now.Add(-2*time.Hour), map[string]int{"index.db": 300})
	d3 := makeWorkspace(t, root, "c-new", "/proj/c", now.Add(-1*time.Hour), map[string]int{"index.db": 300})
	s2, s3 := dirSize(d2), dirSize(d3)

	res, err := Prune(root, PruneOptions{Now: now, MaxSize: s3})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	a, ok := actionByName(res.Actions, "a-inuse")
	if !ok || !a.Skipped || a.Reason != "in use" {
		t.Errorf("in-use action = %+v ok=%v", a, ok)
	}
	if _, err := os.Stat(d1); err != nil {
		t.Errorf("in-use workspace removed: %v", err)
	}
	if _, err := os.Stat(d2); !os.IsNotExist(err) {
		t.Errorf("b-mid still exists: %v", err)
	}
	if _, err := os.Stat(d3); !os.IsNotExist(err) {
		t.Errorf("c-new still exists: %v", err)
	}
	if res.Freed != s2+s3 {
		t.Errorf("Freed = %d, want %d", res.Freed, s2+s3)
	}
}

func TestPruneAllAndDryRun(t *testing.T) {
	root := Root{Dir: t.TempDir()}
	now := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	d1 := makeWorkspace(t, root, "inuse", "/proj/a", now, map[string]int{"index.db": 50})
	if err := os.WriteFile(filepath.Join(d1, ownerName(os.Getpid())), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d2 := makeWorkspace(t, root, "idle", "/proj/b", now, map[string]int{"index.db": 70})
	legacy := filepath.Join(root.Dir, strings.Repeat("f", 64))
	writeFile(t, filepath.Join(legacy, "index.db"), 20)

	res, err := Prune(root, PruneOptions{Now: now, All: true, DryRun: true})
	if err != nil {
		t.Fatalf("Prune dry-run: %v", err)
	}
	if _, err := os.Stat(d2); err != nil {
		t.Errorf("dry-run removed idle workspace: %v", err)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Errorf("dry-run removed legacy dir: %v", err)
	}
	var freed int64
	for _, a := range res.Actions {
		if a.Skipped {
			continue
		}
		freed += a.Size
	}
	if res.Freed != freed || res.Freed == 0 {
		t.Errorf("dry-run Freed = %d, want %d", res.Freed, freed)
	}
	a, ok := actionByName(res.Actions, "inuse")
	if !ok || !a.Skipped || a.Reason != "in use" {
		t.Errorf("in-use action = %+v ok=%v", a, ok)
	}

	res, err = Prune(root, PruneOptions{Now: now, All: true})
	if err != nil {
		t.Fatalf("Prune all: %v", err)
	}
	if _, err := os.Stat(d2); !os.IsNotExist(err) {
		t.Errorf("idle workspace still exists: %v", err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Errorf("legacy dir still exists: %v", err)
	}
	if _, err := os.Stat(d1); err != nil {
		t.Errorf("in-use workspace removed by --all: %v", err)
	}
	a, ok = actionByName(res.Actions, "inuse")
	if !ok || !a.Skipped || a.Reason != "in use" {
		t.Errorf("all in-use action = %+v ok=%v", a, ok)
	}
}

func TestPruneMissingRoot(t *testing.T) {
	root := Root{Dir: filepath.Join(t.TempDir(), "absent")}
	res, err := Prune(root, PruneOptions{})
	if err != nil {
		t.Fatalf("Prune missing root: %v", err)
	}
	if len(res.Actions) != 0 || res.Freed != 0 {
		t.Errorf("Prune missing root = %+v", res)
	}
}
