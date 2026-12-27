package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveRootPriority(t *testing.T) {
	base := t.TempDir()
	explicit := filepath.Join(base, "sub", "..", "explicit")
	wantExplicit := filepath.Join(base, "explicit")

	env := rootEnv{
		getenv: func(k string) string {
			switch k {
			case "XDG_CACHE_HOME":
				return filepath.Join(base, "xdg")
			case "LOCALAPPDATA":
				return filepath.Join(base, "local")
			case "USERPROFILE":
				return filepath.Join(base, "profile")
			case "HOME":
				return filepath.Join(base, "home")
			}
			return ""
		},
		args0: "lwclangd",
		goos:  "linux",
	}

	got, err := resolveRoot(explicit, env)
	if err != nil {
		t.Fatalf("resolveRoot explicit: %v", err)
	}
	if got.Dir != wantExplicit {
		t.Errorf("explicit root = %q, want %q", got.Dir, wantExplicit)
	}

	got, err = resolveRoot("", env)
	if err != nil {
		t.Fatalf("resolveRoot xdg: %v", err)
	}
	wantXDG := filepath.Join(base, "xdg", "lwclangd")
	if got.Dir != wantXDG {
		t.Errorf("xdg root = %q, want %q", got.Dir, wantXDG)
	}

	noXDG := env
	noXDG.getenv = func(k string) string {
		if k == "XDG_CACHE_HOME" {
			return ""
		}
		return env.getenv(k)
	}
	got, err = resolveRoot("", noXDG)
	if err != nil {
		t.Fatalf("resolveRoot unix default: %v", err)
	}
	if want := filepath.Join(base, "home", ".cache", "lwclangd"); got.Dir != want {
		t.Errorf("unix default root = %q, want %q", got.Dir, want)
	}

	winEnv := noXDG
	winEnv.goos = "windows"
	got, err = resolveRoot("", winEnv)
	if err != nil {
		t.Fatalf("resolveRoot windows localappdata: %v", err)
	}
	if want := filepath.Join(base, "local", "lwclangd"); got.Dir != want {
		t.Errorf("windows localappdata root = %q, want %q", got.Dir, want)
	}

	winNoLocal := winEnv
	winNoLocal.getenv = func(k string) string {
		if k == "LOCALAPPDATA" {
			return ""
		}
		return winEnv.getenv(k)
	}
	got, err = resolveRoot("", winNoLocal)
	if err != nil {
		t.Fatalf("resolveRoot windows userprofile: %v", err)
	}
	if want := filepath.Join(base, "profile", "AppData", "Local", "lwclangd"); got.Dir != want {
		t.Errorf("windows userprofile root = %q, want %q", got.Dir, want)
	}
}

func TestResolveRootTestGuard(t *testing.T) {
	empty := func(string) string { return "" }
	for _, args0 := range []string{"/tmp/cache.test", `C:\tmp\cache.test.exe`} {
		_, err := resolveRoot("", rootEnv{getenv: empty, args0: args0, goos: "linux"})
		if err == nil {
			t.Fatalf("resolveRoot(%q) succeeded, want guard error", args0)
		}
		if !strings.Contains(err.Error(), "cache_dir") || !strings.Contains(err.Error(), "XDG_CACHE_HOME") {
			t.Errorf("guard error %q does not mention cache_dir and XDG_CACHE_HOME", err)
		}
	}
	if _, err := resolveRoot("", rootEnv{getenv: empty, args0: "/usr/bin/lwclangd", goos: "linux", userHome: func() (string, error) { return "/home/u", nil }}); err != nil {
		t.Errorf("non-test binary resolveRoot failed: %v", err)
	}
}

func TestResolveRootGuardReal(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "")
	if _, err := ResolveRoot(""); err == nil {
		t.Fatal("ResolveRoot in test binary without isolation succeeded")
	}
	dir := t.TempDir()
	got, err := ResolveRoot(dir)
	if err != nil {
		t.Fatalf("ResolveRoot explicit temp: %v", err)
	}
	if got.Dir != dir {
		t.Errorf("ResolveRoot explicit = %q, want %q", got.Dir, dir)
	}
	xdg := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", xdg)
	got, err = ResolveRoot("")
	if err != nil {
		t.Fatalf("ResolveRoot with XDG: %v", err)
	}
	if want := filepath.Join(xdg, "lwclangd"); got.Dir != want {
		t.Errorf("ResolveRoot XDG = %q, want %q", got.Dir, want)
	}
}

func TestRootDirsAndWorkspaceKey(t *testing.T) {
	r := Root{Dir: "/cache"}
	if got, want := r.WorkspacesDir(), filepath.Join("/cache", "workspaces"); got != want {
		t.Errorf("WorkspacesDir = %q, want %q", got, want)
	}
	if got, want := r.SharedDir(), filepath.Join("/cache", "shared"); got != want {
		t.Errorf("SharedDir = %q, want %q", got, want)
	}
	if got, want := r.SysrootDir(), filepath.Join("/cache", "shared", "sysroot"); got != want {
		t.Errorf("SysrootDir = %q, want %q", got, want)
	}
	if got, want := r.WorkspaceDir("abc"), filepath.Join("/cache", "workspaces", "abc"); got != want {
		t.Errorf("WorkspaceDir = %q, want %q", got, want)
	}

	sum := sha256.Sum256([]byte("C:/Proj"))
	want := hex.EncodeToString(sum[:])
	first := WorkspaceKey("C:/Proj")
	if first != want {
		t.Errorf("WorkspaceKey = %q, want %q", first, want)
	}
	if second := WorkspaceKey("C:/Proj"); second != first {
		t.Errorf("WorkspaceKey not stable: %q vs %q", second, first)
	}
	if len(first) != 64 || !isLegacyKey(first) {
		t.Errorf("WorkspaceKey %q is not 64 lowercase hex chars", first)
	}
}
