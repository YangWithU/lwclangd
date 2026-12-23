package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lwclangd/internal/config"
)

// TestImportOptionalMakefile asserts discovery, flag attachment, and caveat
// logging through the workspace/config boundary. The missing mandatory include
// produces a caveat; `-include` would be silently skipped per design 2.5.
func TestImportOptionalMakefile(t *testing.T) {
	dir := t.TempDir()
	mk := "CFLAGS = -Iinc -DFOO\ninclude missing.mk\n"
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(mk), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cfg, err := loadConfig(Args{CWD: dir, Stderr: &stderr})
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Makefile == nil {
		t.Fatalf("Makefile result not attached")
	}
	flags, ok := cfg.MakefileFlagsFor(filepath.Join(dir, "main.c"))
	if !ok {
		t.Fatalf("no Makefile scope for workspace file")
	}
	if len(flags.Defines) == 0 || flags.Defines[0].Value != "FOO" {
		t.Errorf("scope defines = %v", flags.Defines)
	}
	wantInc := filepath.Join(dir, "inc")
	if len(flags.Includes) == 0 || flags.Includes[0].Path != wantInc {
		t.Errorf("scope includes = %v, want [%s]", flags.Includes, wantInc)
	}
	// Makefile flags are scoped, not flattened into the workspace root.
	for _, d := range cfg.Roots[0].Defines {
		if d == "FOO" {
			t.Errorf("Makefile define leaked into root defines: %v", cfg.Roots[0].Defines)
		}
	}
	if !strings.Contains(stderr.String(), "include") {
		t.Errorf("expected include caveat on stderr, got %q", stderr.String())
	}
}

// TestMakefileDiscoveryOrder asserts GNU make's lookup order: GNUmakefile
// beats makefile beats Makefile.
func TestMakefileDiscoveryOrder(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Makefile", "CFLAGS = -DFROM_CAPITAL\n")
	var stderr bytes.Buffer
	cfg, _ := loadConfig(Args{CWD: dir, Stderr: &stderr})
	if got := firstMakefileDefine(t, cfg, filepath.Join(dir, "main.c")); got != "FROM_CAPITAL" {
		t.Errorf("capital Makefile not discovered: %q", got)
	}
	write("makefile", "CFLAGS = -DFROM_LOWER\n")
	cfg, _ = loadConfig(Args{CWD: dir, Stderr: &stderr})
	if got := firstMakefileDefine(t, cfg, filepath.Join(dir, "main.c")); got != "FROM_LOWER" {
		t.Errorf("lowercase makefile should win: %q", got)
	}
	write("GNUmakefile", "CFLAGS = -DFROM_GNU\n")
	cfg, _ = loadConfig(Args{CWD: dir, Stderr: &stderr})
	if got := firstMakefileDefine(t, cfg, filepath.Join(dir, "main.c")); got != "FROM_GNU" {
		t.Errorf("GNUmakefile should win: %q", got)
	}
}

func firstMakefileDefine(t *testing.T, cfg *config.Config, path string) string {
	t.Helper()
	flags, ok := cfg.MakefileFlagsFor(path)
	if !ok || len(flags.Defines) == 0 {
		return ""
	}
	return flags.Defines[0].Value
}

// TestMakefileIncludeConfined asserts the ReadFunc confines includes to the
// workspace root.
func TestMakefileIncludeConfined(t *testing.T) {
	dir := t.TempDir()
	mk := "include ../outside.mk\nCFLAGS = -DTOP\n"
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(mk), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cfg, err := loadConfig(Args{CWD: dir, Stderr: &stderr})
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Makefile == nil {
		t.Fatalf("Makefile result not attached")
	}
	found := false
	for _, c := range cfg.MakefileCaveats() {
		if strings.Contains(c.Detail, "escapes workspace root") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected escape caveat, got %v", cfg.MakefileCaveats())
	}
}

// TestMakefileTooLargeDegrades asserts ErrTooLarge only warns and startup
// proceeds.
func TestMakefileTooLargeDegrades(t *testing.T) {
	dir := t.TempDir()
	big := make([]byte, (1<<20)+1)
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cfg, err := loadConfig(Args{CWD: dir, Stderr: &stderr})
	if err != nil {
		t.Fatalf("oversized Makefile must degrade, got err %v", err)
	}
	if cfg.Makefile != nil {
		t.Errorf("oversized Makefile should not attach")
	}
	if !strings.Contains(stderr.String(), "exceeds") {
		t.Errorf("expected warning, got %q", stderr.String())
	}
}

// TestMakefileYieldsToCompileCommands asserts documented priority: with
// compile_commands.json present, Makefile flags still attach but the database
// wins at query time.
func TestMakefileYieldsToCompileCommands(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte("CFLAGS = -IFromMakefile -DMK\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cdb := `[{"directory": ".", "file": "src/main.c", "arguments": ["cc", "-IFromCC", "-DCC", "-c", "src/main.c"]}]`
	if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), []byte(cdb), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cfg, err := loadConfig(Args{CWD: dir, Stderr: &stderr})
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.CompileCommands == nil || cfg.Makefile == nil {
		t.Fatalf("both imports expected; cc=%v mk=%v", cfg.CompileCommands != nil, cfg.Makefile != nil)
	}
	flags, ok := cfg.CompileFlagsFor(filepath.Join(dir, "src", "main.c"))
	if !ok || len(flags.Includes) == 0 || filepath.Base(flags.Includes[0]) != "FromCC" {
		t.Errorf("compile_commands should win at query time: %+v", flags)
	}
	if mf, ok := cfg.MakefileFlagsFor(filepath.Join(dir, "src", "main.c")); !ok || len(mf.Defines) == 0 || mf.Defines[0].Value != "MK" {
		t.Errorf("Makefile scope should remain available per path: %+v, %v", mf, ok)
	}
}

// TestImportOptionalMakefileTree asserts the app boundary uses ParseTree so
// recursive subdirectory makefiles produce per-directory scopes.
func TestImportOptionalMakefileTree(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Makefile", "include common.mk\nall:\n\t$(MAKE) -C sub\n\t@echo \"$(MAKE) -C fake\"\n")
	write("common.mk", "export TOPDIR := $(CURDIR)\n")
	write(filepath.Join("sub", "Makefile"), "CFLAGS += -DSUB -I$(TOPDIR)/inc\n")
	var stderr bytes.Buffer
	cfg, err := loadConfig(Args{CWD: dir, Stderr: &stderr})
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Makefile == nil || len(cfg.Makefile.Scopes) != 2 {
		t.Fatalf("scopes = %+v, want root + sub", cfg.Makefile)
	}
	flags, ok := cfg.MakefileFlagsFor(filepath.Join(dir, "sub", "main.c"))
	if !ok {
		t.Fatalf("no scope for sub file")
	}
	if len(flags.Defines) == 0 || flags.Defines[0].Value != "SUB" {
		t.Errorf("sub defines = %v", flags.Defines)
	}
	wantInc := filepath.Join(dir, "inc")
	if len(flags.Includes) == 0 || flags.Includes[0].Path != wantInc {
		t.Errorf("sub includes = %v, want %s", flags.Includes, wantInc)
	}
	if rootFlags, ok := cfg.MakefileFlagsFor(filepath.Join(dir, "main.c")); ok && len(rootFlags.Defines) != 0 {
		t.Errorf("root scope leaked child flags: %v", rootFlags.Defines)
	}
}
