package app_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lwclangd/internal/app"
	"lwclangd/internal/cache"
	"lwclangd/internal/sysroot"
	"lwclangd/internal/testkit"
)

func runApp(t *testing.T, args app.Args) (int, error, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	args.Stdout = &out
	args.Stderr = &errOut
	code, err := app.Run(context.Background(), args)
	return code, err, out.String(), errOut.String()
}

func writeCacheConfig(t *testing.T, dir, cacheRoot string) string {
	t.Helper()
	path := filepath.Join(dir, ".lwclangd.toml")
	body := fmt.Sprintf("[index]\ncache_dir = %q\n", filepath.ToSlash(cacheRoot))
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func makeWorkspaceCache(t *testing.T, root, key, workspaceRoot string, lastUsed time.Time, dbSize int, inUse bool) string {
	t.Helper()
	dir := filepath.Join(root, "workspaces", key)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := cache.Meta{
		LayoutVersion: cache.LayoutVersion,
		WorkspaceRoot: workspaceRoot,
		CreatedAt:     lastUsed,
		LastUsedAt:    lastUsed,
		ToolVersion:   app.Version,
	}
	if err := cache.WriteMeta(dir, meta); err != nil {
		t.Fatal(err)
	}
	if dbSize > 0 {
		if err := os.WriteFile(filepath.Join(dir, "index.db"), bytes.Repeat([]byte{0}, dbSize), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if inUse {
		owner := filepath.Join(dir, fmt.Sprintf("owner.%d", os.Getpid()))
		if err := os.WriteFile(owner, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCacheLayoutSharedSysrootMetaAndCleanup(t *testing.T) {
	root := filepath.Join(t.TempDir(), "cache-root")
	dirA := makeWorkspace(t)
	dirB := makeWorkspace(t)
	writeCacheConfig(t, dirA, root)
	writeCacheConfig(t, dirB, root)

	for _, dir := range []string{dirA, dirB} {
		code, err, _, errOut := runApp(t, app.Args{
			Subcommand: app.SubcommandIndex,
			CWD:        dir,
		})
		if err != nil || code != 0 {
			t.Fatalf("index %s: code=%d err=%v stderr=%s", dir, code, err, errOut)
		}
	}

	wsEntries, err := os.ReadDir(filepath.Join(root, "workspaces"))
	if err != nil || len(wsEntries) != 2 {
		t.Fatalf("workspaces entries = %v (err=%v), want 2", wsEntries, err)
	}
	sysEntries, err := os.ReadDir(filepath.Join(root, "shared", "sysroot"))
	if err != nil {
		t.Fatalf("read shared sysroot: %v", err)
	}
	dirs := 0
	for _, e := range sysEntries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			dirs++
		}
	}
	if dirs != 1 {
		t.Fatalf("shared/sysroot has %d materialized dirs, want 1: %v", dirs, sysEntries)
	}

	wsDirA := workspaceCacheDir(t, root, dirA)
	metaA, ok := cache.ReadMeta(wsDirA)
	if !ok {
		t.Fatalf("meta.json missing in %s", wsDirA)
	}
	absA, err := filepath.Abs(dirA)
	if err != nil {
		t.Fatal(err)
	}
	if metaA.LayoutVersion != cache.LayoutVersion || metaA.WorkspaceRoot != absA || metaA.ToolVersion != app.Version {
		t.Fatalf("meta = %+v", metaA)
	}
	if metaA.CreatedAt.IsZero() || metaA.LastUsedAt.IsZero() {
		t.Fatalf("meta timestamps missing: %+v", metaA)
	}

	time.Sleep(5 * time.Millisecond)
	code, err, _, errOut := runApp(t, app.Args{
		Subcommand: app.SubcommandIndex,
		CWD:        dirA,
	})
	if err != nil || code != 0 {
		t.Fatalf("second index: code=%d err=%v stderr=%s", code, err, errOut)
	}
	metaA2, ok := cache.ReadMeta(wsDirA)
	if !ok {
		t.Fatalf("meta.json missing after second run")
	}
	if !metaA2.LastUsedAt.After(metaA.LastUsedAt) {
		t.Fatalf("last_used_at not updated: before=%v after=%v", metaA.LastUsedAt, metaA2.LastUsedAt)
	}
	if !metaA2.CreatedAt.Equal(metaA.CreatedAt) {
		t.Fatalf("created_at changed: before=%v after=%v", metaA.CreatedAt, metaA2.CreatedAt)
	}

	entries, err := os.ReadDir(wsDirA)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "owner.") {
			t.Errorf("owner file left after close: %s", e.Name())
		}
		if e.Name() == "index.db-wal" || e.Name() == "index.db-shm" {
			t.Errorf("sqlite sidecar left after close: %s", e.Name())
		}
	}
}

func TestCacheCommandList(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	wsKey := strings.Repeat("a", 64)
	wsRoot := filepath.Join(t.TempDir(), "proj")
	makeWorkspaceCache(t, root, wsKey, wsRoot, now.Add(-48*time.Hour), 2048, false)

	legacy := filepath.Join(root, strings.Repeat("b", 64))
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "index.db"), []byte("legacy"), 0o644); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(root, "workspaces", strings.Repeat("c", 64))
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "junk"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sysDir := filepath.Join(root, "shared", "sysroot", "linux-x86_64-old")
	if err := os.MkdirAll(sysDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cfgDir := t.TempDir()
	cfgPath := writeCacheConfig(t, cfgDir, root)
	code, err, out, errOut := runApp(t, app.Args{
		Subcommand:  app.SubcommandCache,
		CacheAction: "list",
		ConfigPath:  cfgPath,
		CWD:         cfgDir,
	})
	if err != nil || code != 0 {
		t.Fatalf("cache list: code=%d err=%v stderr=%s", code, err, errOut)
	}
	for _, want := range []string{
		"CACHE ROOT  " + root,
		"KIND", "KEY/NAME", "WORKSPACE", "SIZE", "LAST USED", "IN USE",
		"workspace", wsKey, wsRoot, "2 days ago", "no",
		"legacy", "(old layout)",
		"orphan", "sysroot", "(shared)", "linux-x86_64-old",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("cache list output missing %q:\n%s", want, out)
		}
	}

	// In-use workspace and orphan directories report yes.
	owner := fmt.Sprintf("owner.%d", os.Getpid())
	if err := os.WriteFile(filepath.Join(root, "workspaces", wsKey, owner), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, owner), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	code, err, out, errOut = runApp(t, app.Args{
		Subcommand:  app.SubcommandCache,
		CacheAction: "list",
		ConfigPath:  cfgPath,
		CWD:         cfgDir,
	})
	if err != nil || code != 0 {
		t.Fatalf("cache list in-use: code=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, "yes") {
		t.Errorf("cache list missing in-use yes:\n%s", out)
	}

	// Without a config file the user cache root from XDG_CACHE_HOME is used.
	xdg := testkit.IsolateCache(t)
	emptyCWD := t.TempDir()
	code, err, out, errOut = runApp(t, app.Args{
		Subcommand:  app.SubcommandCache,
		CacheAction: "list",
		CWD:         emptyCWD,
	})
	if err != nil || code != 0 {
		t.Fatalf("cache list default: code=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, "CACHE ROOT  "+filepath.Join(xdg, "lwclangd")) {
		t.Errorf("cache list default root:\n%s", out)
	}
}

func TestCacheCommandPruneDryRunLegacyOrphanSysroot(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	wsKey := strings.Repeat("a", 64)
	wsDir := makeWorkspaceCache(t, root, wsKey, "/ws/fresh", now, 2048, false)

	legacy := filepath.Join(root, strings.Repeat("b", 64))
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "index.db"), []byte("legacy"), 0o644); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(root, "workspaces", strings.Repeat("c", 64))
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cache.WriteMeta(orphan, cache.Meta{
		LayoutVersion: cache.LayoutVersion,
		WorkspaceRoot: "/ws/orphan",
		CreatedAt:     now,
		LastUsedAt:    now,
		ToolVersion:   app.Version,
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "index.db-wal"), []byte("wal"), 0o644); err != nil {
		t.Fatal(err)
	}
	version, err := sysroot.EmbeddedVersion(context.Background())
	if err != nil {
		t.Fatalf("EmbeddedVersion: %v", err)
	}
	keepSys := filepath.Join(root, "shared", "sysroot", sysroot.Profile+"-"+version)
	staleSys := filepath.Join(root, "shared", "sysroot", "linux-x86_64-stale")
	for _, dir := range []string{keepSys, staleSys} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfgDir := t.TempDir()
	cfgPath := writeCacheConfig(t, cfgDir, root)
	code, err, out, errOut := runApp(t, app.Args{
		Subcommand:  app.SubcommandCache,
		CacheAction: "prune",
		PruneDryRun: true,
		ConfigPath:  cfgPath,
		CWD:         cfgDir,
	})
	if err != nil || code != 0 {
		t.Fatalf("prune dry-run: code=%d err=%v stderr=%s", code, err, errOut)
	}
	for _, want := range []string{
		"removed  " + legacy + " (legacy,",
		"removed  " + orphan + " (orphan: stale wal without index.db,",
		"removed  " + staleSys + " (stale sysroot,",
		"would free ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prune dry-run output missing %q:\n%s", want, out)
		}
	}
	for _, path := range []string{legacy, orphan, staleSys, wsDir, keepSys} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("dry-run removed %s: %v", path, err)
		}
	}

	code, err, out, errOut = runApp(t, app.Args{
		Subcommand:  app.SubcommandCache,
		CacheAction: "prune",
		ConfigPath:  cfgPath,
		CWD:         cfgDir,
	})
	if err != nil || code != 0 {
		t.Fatalf("prune: code=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, "freed ") {
		t.Errorf("prune output missing freed:\n%s", out)
	}
	for _, path := range []string{legacy, orphan, staleSys} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("prune left %s: %v", path, err)
		}
	}
	for _, path := range []string{wsDir, keepSys} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("prune removed %s: %v", path, err)
		}
	}
}

func TestCacheCommandPruneOlderThanAndInUse(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	old := makeWorkspaceCache(t, root, strings.Repeat("a", 64), "/ws/old", now.Add(-40*24*time.Hour), 1024, false)
	recent := makeWorkspaceCache(t, root, strings.Repeat("b", 64), "/ws/recent", now.Add(-time.Hour), 1024, false)
	inUse := makeWorkspaceCache(t, root, strings.Repeat("c", 64), "/ws/inuse", now.Add(-50*24*time.Hour), 1024, true)

	cfgDir := t.TempDir()
	cfgPath := writeCacheConfig(t, cfgDir, root)
	code, err, out, errOut := runApp(t, app.Args{
		Subcommand:        app.SubcommandCache,
		CacheAction:       "prune",
		PruneOlderThan:    30 * 24 * time.Hour,
		PruneOlderThanSet: true,
		ConfigPath:        cfgPath,
		CWD:               cfgDir,
	})
	if err != nil || code != 0 {
		t.Fatalf("prune older-than: code=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, "removed  "+old+" (older than 30d,") {
		t.Errorf("output missing old removal:\n%s", out)
	}
	if !strings.Contains(out, "skipped  "+inUse+" (in use,") {
		t.Errorf("output missing in-use skip:\n%s", out)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("old workspace not removed: %v", err)
	}
	for _, path := range []string{recent, inUse} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("unexpected removal of %s: %v", path, err)
		}
	}
}

func TestCacheCommandPruneMaxSize(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	older := makeWorkspaceCache(t, root, strings.Repeat("a", 64), "/ws/older", now.Add(-2*time.Hour), 2048, false)
	newer := makeWorkspaceCache(t, root, strings.Repeat("b", 64), "/ws/newer", now.Add(-time.Hour), 2048, false)

	cfgDir := t.TempDir()
	cfgPath := writeCacheConfig(t, cfgDir, root)
	code, err, out, errOut := runApp(t, app.Args{
		Subcommand:        app.SubcommandCache,
		CacheAction:       "prune",
		PruneOlderThanSet: true,
		PruneMaxSize:      3 * 1024,
		PruneMaxSizeSet:   true,
		ConfigPath:        cfgPath,
		CWD:               cfgDir,
	})
	if err != nil || code != 0 {
		t.Fatalf("prune max-size: code=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, "removed  "+older+" (max size exceeded,") {
		t.Errorf("output missing max-size removal:\n%s", out)
	}
	if _, err := os.Stat(older); !os.IsNotExist(err) {
		t.Errorf("older workspace not removed: %v", err)
	}
	if _, err := os.Stat(newer); err != nil {
		t.Errorf("newer workspace removed: %v", err)
	}
}

func TestCacheCommandPruneAllAndConfigDefaults(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	wsA := makeWorkspaceCache(t, root, strings.Repeat("a", 64), "/ws/a", now.Add(-2*time.Hour), 1024, false)
	wsB := makeWorkspaceCache(t, root, strings.Repeat("b", 64), "/ws/b", now.Add(-time.Hour), 1024, false)
	inUse := makeWorkspaceCache(t, root, strings.Repeat("c", 64), "/ws/inuse", now, 1024, true)

	cfgDir := t.TempDir()
	cfgPath := writeCacheConfig(t, cfgDir, root)
	code, err, out, errOut := runApp(t, app.Args{
		Subcommand:  app.SubcommandCache,
		CacheAction: "prune",
		PruneAll:    true,
		ConfigPath:  cfgPath,
		CWD:         cfgDir,
	})
	if err != nil || code != 0 {
		t.Fatalf("prune --all: code=%d err=%v stderr=%s", code, err, errOut)
	}
	for _, path := range []string{wsA, wsB} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("--all left %s: %v", path, err)
		}
	}
	if _, err := os.Stat(inUse); err != nil {
		t.Errorf("--all removed in-use workspace: %v", err)
	}
	if !strings.Contains(out, "skipped  "+inUse+" (in use,") {
		t.Errorf("--all output missing in-use skip:\n%s", out)
	}

	// Without flags, prune uses [cache] max_age_days.
	root2 := t.TempDir()
	old := makeWorkspaceCache(t, root2, strings.Repeat("d", 64), "/ws/old", now.Add(-3*24*time.Hour), 1024, false)
	cfgDir2 := t.TempDir()
	cfgPath2 := filepath.Join(cfgDir2, ".lwclangd.toml")
	body := fmt.Sprintf("[index]\ncache_dir = %q\n\n[cache]\nmax_age_days = 1\nmax_size_mb = 0\n",
		filepath.ToSlash(root2))
	if err := os.WriteFile(cfgPath2, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	code, err, out, errOut = runApp(t, app.Args{
		Subcommand:  app.SubcommandCache,
		CacheAction: "prune",
		ConfigPath:  cfgPath2,
		CWD:         cfgDir2,
	})
	if err != nil || code != 0 {
		t.Fatalf("prune config defaults: code=%d err=%v stderr=%s", code, err, errOut)
	}
	if !strings.Contains(out, "removed  "+old+" (older than 1d,") {
		t.Errorf("config-default prune output:\n%s", out)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("config-default prune left old workspace: %v", err)
	}
}
