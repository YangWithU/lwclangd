package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lwclangd/internal/config"
	"lwclangd/internal/model"
	"lwclangd/internal/workspace"
)

const sysrootTestSource = `#include <linux/if_ether.h>
#include <linux/wireless.h>
#include <linux/errqueue.h>
#include <sys/epoll.h>
#include <arpa/inet.h>

#ifdef __linux__
int linux_branch = 1;
#else
int not_linux_branch = 0;
#endif

#if defined(__GLIBC__) && defined(__GLIBC_MINOR__) && defined(__x86_64__) && defined(__LP64__)
int target_branch = 1;
#else
int wrong_target_branch = 0;
#endif

#if USER_DEFINE == 7
int config_define_branch = 1;
#endif

#define __GLIBC__ 9
#if __GLIBC__ == 9
int source_override_branch = 1;
#endif

#undef __linux__
#ifndef __linux__
int undef_branch = 1;
#endif
`

func writeAppFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestApplyBundledSysrootAddsImplicitRootAndDefines(t *testing.T) {
	cache := t.TempDir()
	shared := filepath.Join(cache, "shared")
	cfg := config.Default()
	cfg.Roots[0].Path = t.TempDir()
	var stderr bytes.Buffer
	got, keepName := applyBundledSysroot(context.Background(), cfg, shared, &stderr)

	if stderr.Len() != 0 {
		t.Fatalf("unexpected warning: %s", stderr.String())
	}
	if len(cfg.Roots) != 1 {
		t.Fatalf("applyBundledSysroot mutated original config: %v", cfg.Roots)
	}
	if len(got.Roots) != 2 {
		t.Fatalf("roots = %d, want workspace + sysroot", len(got.Roots))
	}
	root := got.Roots[1]
	if root.Name != config.DefaultSysrootRootName {
		t.Fatalf("sysroot root name = %q", root.Name)
	}
	if root.Kind != model.RootLibrary || !root.HeadersOnly || root.Priority != config.DefaultLibraryPriority {
		t.Fatalf("sysroot root = %+v", root)
	}
	if !strings.HasPrefix(root.Path, filepath.Join(shared, "sysroot")) {
		t.Fatalf("sysroot root path = %q, want under %s", root.Path, filepath.Join(shared, "sysroot"))
	}
	if keepName != filepath.Base(root.Path) {
		t.Fatalf("keep sysroot name = %q, want %q", keepName, filepath.Base(root.Path))
	}
	gccDir := filepath.Join(root.Path, "gcc-include")
	incDir := filepath.Join(root.Path, "include")
	if len(root.Includes) != 2 || root.Includes[0] != gccDir || root.Includes[1] != incDir {
		t.Fatalf("root includes = %v, want [%s %s]", root.Includes, gccDir, incDir)
	}
	if len(got.ImplicitIncludes) != 2 || got.ImplicitIncludes[0] != gccDir || got.ImplicitIncludes[1] != incDir {
		t.Fatalf("implicit includes = %v, want [%s %s]", got.ImplicitIncludes, gccDir, incDir)
	}
	if len(got.LazyRoots) != 1 || workspace.PathKey(got.LazyRoots[0]) != workspace.PathKey(root.Path) {
		t.Fatalf("lazy roots = %v, want [%s]", got.LazyRoots, root.Path)
	}
	for _, name := range []string{"__linux__=1", "__GLIBC__=2", "__x86_64__=1", "__LP64__=1"} {
		found := false
		for _, d := range got.PlatformDefines {
			if d == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("platform defines missing %s", name)
		}
	}
}

func TestApplyBundledSysrootFailureIsWarningOnly(t *testing.T) {
	cache := t.TempDir()
	shared := filepath.Join(cache, "shared")
	// Occupy <shared>/sysroot with a regular file so Materialize fails.
	writeAppFile(t, filepath.Join(shared, "sysroot"), "not a directory")
	cfg := config.Default()
	cfg.Roots[0].Path = t.TempDir()
	var stderr bytes.Buffer
	got, keepName := applyBundledSysroot(context.Background(), cfg, shared, &stderr)

	if got != cfg {
		t.Fatal("failed sysroot materialization must return the config unchanged")
	}
	if keepName != "" {
		t.Fatalf("keep sysroot name = %q on failure, want empty", keepName)
	}
	if len(got.Roots) != 1 || len(got.PlatformDefines) != 0 || len(got.ImplicitIncludes) != 0 {
		t.Fatalf("failed sysroot materialization attached state: roots=%v defs=%v inc=%v",
			got.Roots, got.PlatformDefines, got.ImplicitIncludes)
	}
	if !strings.Contains(stderr.String(), "bundled sysroot unavailable") {
		t.Fatalf("expected sysroot warning, got %q", stderr.String())
	}
}

func newSysrootTestEnv(t *testing.T, dir, cacheDir, configText string) (*indexEnv, *bytes.Buffer) {
	t.Helper()
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var cfgPath string
	if configText != "" {
		cfgPath = filepath.Join(dir, ".lwclangd.toml")
		writeAppFile(t, cfgPath, configText)
	}
	var stderr bytes.Buffer
	env, err := newIndexEnv(context.Background(), Args{
		ConfigPath: cfgPath,
		CWD:        dir,
		Stderr:     &stderr,
		Stdout:     &bytes.Buffer{},
	})
	if err != nil {
		t.Fatalf("newIndexEnv: %v", err)
	}
	t.Cleanup(env.close)
	return env, &stderr
}

func waitPipelineIdle(t *testing.T, env *indexEnv) {
	t.Helper()
	deadline := time.Now().Add(120 * time.Second)
	for {
		st := env.ws.Status()
		if st.Pipeline.Queued == 0 && st.Pipeline.InFlight == 0 && st.Pipeline.PendingWrites == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pipeline did not become idle: %+v", st.Pipeline)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitFileFacts(t *testing.T, env *indexEnv, path string) model.FileFacts {
	t.Helper()
	id := model.ComputeFileID(workspace.PathKey(path))
	deadline := time.Now().Add(120 * time.Second)
	for {
		facts, err := env.store.FileFacts(context.Background(), id)
		if err == nil && facts.Path != "" {
			return facts
		}
		if time.Now().After(deadline) {
			t.Fatalf("facts for %s never indexed: %v", path, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func findIncludeEdge(t *testing.T, facts model.FileFacts, raw string) model.IncludeEdge {
	t.Helper()
	for _, edge := range facts.Includes {
		if strings.Contains(edge.Raw, raw) || edge.RawNorm == strings.ToLower(raw) {
			return edge
		}
	}
	t.Fatalf("include edge %q not found in %s: %+v", raw, facts.Path, facts.Includes)
	return model.IncludeEdge{}
}

func resolvedPath(t *testing.T, env *indexEnv, edge model.IncludeEdge) string {
	t.Helper()
	if edge.Resolved == 0 {
		t.Fatalf("include %q unresolved (%s)", edge.Raw, edge.Resolution)
	}
	facts, err := env.store.FileFacts(context.Background(), edge.Resolved)
	if err != nil {
		t.Fatalf("facts for resolved include %q: %v", edge.Raw, err)
	}
	return facts.Path
}

func guardStateFor(t *testing.T, facts model.FileFacts, name string) model.GuardState {
	t.Helper()
	for _, sym := range facts.Symbols {
		if sym.Name != name {
			continue
		}
		if int(sym.Guard) >= len(facts.Guards) {
			t.Fatalf("symbol %s has invalid guard %d", name, sym.Guard)
		}
		return facts.Guards[sym.Guard].State
	}
	t.Fatalf("symbol %s not found in %s", name, facts.Path)
	return model.GuardUnknown
}

func TestBundledSysrootIntegration(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	srcPath := filepath.Join(dir, "src", "main.c")
	writeAppFile(t, srcPath, sysrootTestSource)
	configText := fmt.Sprintf("[[root]]\nname = \"workspace\"\npath = \".\"\ndefines = [\"USER_DEFINE=7\"]\n\n[index]\ncache_dir = %q\n", filepath.ToSlash(cache))
	env, stderr := newSysrootTestEnv(t, dir, cache, configText)
	if stderr.Len() != 0 {
		t.Fatalf("unexpected startup warning: %s", stderr.String())
	}
	configBefore, err := os.ReadFile(filepath.Join(dir, ".lwclangd.toml"))
	if err != nil {
		t.Fatal(err)
	}

	var sysrootRoot string
	for _, r := range env.cfg.Roots {
		if r.Kind == model.RootLibrary && r.HeadersOnly && r.Name == config.DefaultSysrootRootName {
			sysrootRoot = r.Path
		}
	}
	if sysrootRoot == "" {
		t.Fatalf("implicit sysroot root missing: %+v", env.cfg.Roots)
	}

	if err := env.ws.Scan(context.Background()); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	waitPipelineIdle(t, env)
	mainFacts := waitFileFacts(t, env, srcPath)

	wantHeaders := map[string]string{
		"linux/if_ether.h": "include/linux/if_ether.h",
		"linux/wireless.h": "include/linux/wireless.h",
		"linux/errqueue.h": "include/linux/errqueue.h",
		"sys/epoll.h":      "include/sys/epoll.h",
		"arpa/inet.h":      "include/arpa/inet.h",
	}
	for raw, rel := range wantHeaders {
		edge := findIncludeEdge(t, mainFacts, raw)
		got := resolvedPath(t, env, edge)
		want := filepath.Join(sysrootRoot, filepath.FromSlash(rel))
		if got != want {
			t.Errorf("include <%s> resolved to %s, want bundled %s", raw, got, want)
		}
	}

	// Nested system includes resolve inside the sysroot and are lazily indexed.
	etherFacts := waitFileFacts(t, env, filepath.Join(sysrootRoot, "include", "linux", "if_ether.h"))
	typesEdge := findIncludeEdge(t, etherFacts, "linux/types.h")
	if got, want := resolvedPath(t, env, typesEdge), filepath.Join(sysrootRoot, "include", "linux", "types.h"); got != want {
		t.Errorf("nested <linux/types.h> resolved to %s, want %s", got, want)
	}
	waitFileFacts(t, env, filepath.Join(sysrootRoot, "include", "linux", "types.h"))

	// Lazy roots must not eagerly index the whole sysroot.
	unused := filepath.Join(sysrootRoot, "include", "linux", "atm.h")
	if _, err := env.store.FileFacts(context.Background(), model.ComputeFileID(workspace.PathKey(unused))); err == nil {
		t.Errorf("unincluded sysroot header was eagerly indexed: %s", unused)
	}

	wantActive := []string{
		"linux_branch",
		"target_branch",
		"config_define_branch",
		"source_override_branch",
		"undef_branch",
	}
	for _, name := range wantActive {
		if got := guardStateFor(t, mainFacts, name); got != model.GuardActive {
			t.Errorf("%s guard = %s, want active", name, got)
		}
	}
	for _, name := range []string{"not_linux_branch", "wrong_target_branch"} {
		if got := guardStateFor(t, mainFacts, name); got != model.GuardInactive {
			t.Errorf("%s guard = %s, want inactive", name, got)
		}
	}

	configAfter, err := os.ReadFile(filepath.Join(dir, ".lwclangd.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(configBefore, configAfter) {
		t.Fatal("startup must not rewrite the user's .lwclangd.toml")
	}
}

func TestWorkspaceWorksWhenSysrootUnavailable(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	writeAppFile(t, filepath.Join(cache, "shared", "sysroot"), "blocked")
	srcPath := filepath.Join(dir, "main.c")
	writeAppFile(t, srcPath, "int plain_symbol = 1;\n")
	configText := fmt.Sprintf("[index]\ncache_dir = %q\n", filepath.ToSlash(cache))
	env, stderr := newSysrootTestEnv(t, dir, cache, configText)
	if !strings.Contains(stderr.String(), "bundled sysroot unavailable") {
		t.Fatalf("expected sysroot warning, got %q", stderr.String())
	}
	if err := env.ws.Scan(context.Background()); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	waitPipelineIdle(t, env)
	facts := waitFileFacts(t, env, srcPath)
	found := false
	for _, sym := range facts.Symbols {
		if sym.Name == "plain_symbol" {
			found = true
		}
	}
	if !found {
		t.Fatalf("plain_symbol not indexed: %+v", facts.Symbols)
	}
}

func TestBundledSysrootIncludeNext(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	srcPath := filepath.Join(dir, "src", "main.c")
	writeAppFile(t, srcPath, "#include <stdint.h>\n#include <limits.h>\nint main(void) { return 0; }\n")
	configText := fmt.Sprintf("[index]\ncache_dir = %q\n", filepath.ToSlash(cache))
	env, stderr := newSysrootTestEnv(t, dir, cache, configText)
	if stderr.Len() != 0 {
		t.Fatalf("unexpected startup warning: %s", stderr.String())
	}
	var sysrootRoot string
	for _, r := range env.cfg.Roots {
		if r.Kind == model.RootLibrary && r.HeadersOnly && r.Name == config.DefaultSysrootRootName {
			sysrootRoot = r.Path
		}
	}
	if sysrootRoot == "" {
		t.Fatalf("implicit sysroot root missing: %+v", env.cfg.Roots)
	}
	if err := env.ws.Scan(context.Background()); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	waitPipelineIdle(t, env)

	gccDir := filepath.Join(sysrootRoot, "gcc-include")
	incDir := filepath.Join(sysrootRoot, "include")
	mainFacts := waitFileFacts(t, env, srcPath)

	// Normal includes still resolve to the first matching search directory:
	// the GCC wrapper in gcc-include, not the glibc header.
	for raw, wrapper := range map[string]string{
		"stdint.h": filepath.Join(gccDir, "stdint.h"),
		"limits.h": filepath.Join(gccDir, "limits.h"),
	} {
		edge := findIncludeEdge(t, mainFacts, raw)
		if edge.IsNext {
			t.Fatalf("main include <%s> unexpectedly marked include_next", raw)
		}
		if got := resolvedPath(t, env, edge); got != wrapper {
			t.Errorf("main include <%s> resolved to %s, want wrapper %s", raw, got, wrapper)
		}
	}

	// gcc-include/stdint.h has #include_next <stdint.h>; it must skip its own
	// directory and resolve to glibc's include/stdint.h.
	stdintFacts := waitFileFacts(t, env, filepath.Join(gccDir, "stdint.h"))
	stdintNext := findIncludeEdge(t, stdintFacts, "stdint.h")
	if !stdintNext.IsNext {
		t.Fatalf("gcc-include/stdint.h edge is not include_next: %+v", stdintNext)
	}
	if got, want := resolvedPath(t, env, stdintNext), filepath.Join(incDir, "stdint.h"); got != want {
		t.Errorf("gcc-include/stdint.h include_next resolved to %s, want %s", got, want)
	}

	// The glibc header's own nested includes resolve normally.
	glibcStdint := waitFileFacts(t, env, filepath.Join(incDir, "stdint.h"))
	bitsEdge := findIncludeEdge(t, glibcStdint, "bits/types.h")
	if got, want := resolvedPath(t, env, bitsEdge), filepath.Join(incDir, "bits", "types.h"); got != want {
		t.Errorf("include/stdint.h <bits/types.h> resolved to %s, want %s", got, want)
	}
	waitFileFacts(t, env, filepath.Join(incDir, "bits", "types.h"))

	// Transitive chain: gcc-include/limits.h -> "syslimits.h" (normal quoted)
	// -> include_next <limits.h> -> glibc include/limits.h.
	limitsFacts := waitFileFacts(t, env, filepath.Join(gccDir, "limits.h"))
	sysEdge := findIncludeEdge(t, limitsFacts, "syslimits.h")
	if got, want := resolvedPath(t, env, sysEdge), filepath.Join(gccDir, "syslimits.h"); got != want {
		t.Errorf("gcc-include/limits.h \"syslimits.h\" resolved to %s, want %s", got, want)
	}
	sysFacts := waitFileFacts(t, env, filepath.Join(gccDir, "syslimits.h"))
	sysNext := findIncludeEdge(t, sysFacts, "limits.h")
	if !sysNext.IsNext {
		t.Fatalf("gcc-include/syslimits.h edge is not include_next: %+v", sysNext)
	}
	if got, want := resolvedPath(t, env, sysNext), filepath.Join(incDir, "limits.h"); got != want {
		t.Errorf("syslimits.h include_next resolved to %s, want %s", got, want)
	}

	// glibc include/limits.h is the last search directory. Its guarded
	// #include_next <limits.h> has no remaining directory and must stay
	// unresolved instead of resolving back to itself.
	glibcLimits := waitFileFacts(t, env, filepath.Join(incDir, "limits.h"))
	glibcNext := findIncludeEdge(t, glibcLimits, "limits.h")
	if !glibcNext.IsNext {
		t.Fatalf("include/limits.h edge is not include_next: %+v", glibcNext)
	}
	if glibcNext.Resolved != 0 || glibcNext.Resolution != model.ResolutionUnresolved {
		t.Errorf("include/limits.h include_next resolved=%d (%s), want unresolved", glibcNext.Resolved, glibcNext.Resolution)
	}
}
