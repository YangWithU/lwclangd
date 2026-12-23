package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if len(cfg.Roots[0].Defines) == 0 || cfg.Roots[0].Defines[0] != "FOO" {
		t.Errorf("root defines = %v", cfg.Roots[0].Defines)
	}
	wantInc := filepath.Join(dir, "inc")
	if len(cfg.Roots[0].Includes) == 0 || cfg.Roots[0].Includes[0] != wantInc {
		t.Errorf("root includes = %v, want [%s]", cfg.Roots[0].Includes, wantInc)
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
	if cfg.Makefile == nil || len(cfg.Roots[0].Defines) == 0 || cfg.Roots[0].Defines[0] != "FROM_CAPITAL" {
		t.Errorf("capital Makefile not discovered: %v", cfg.Roots[0].Defines)
	}
	write("makefile", "CFLAGS = -DFROM_LOWER\n")
	cfg, _ = loadConfig(Args{CWD: dir, Stderr: &stderr})
	if cfg.Roots[0].Defines[0] != "FROM_LOWER" {
		t.Errorf("lowercase makefile should win: %v", cfg.Roots[0].Defines)
	}
	write("GNUmakefile", "CFLAGS = -DFROM_GNU\n")
	cfg, _ = loadConfig(Args{CWD: dir, Stderr: &stderr})
	if cfg.Roots[0].Defines[0] != "FROM_GNU" {
		t.Errorf("GNUmakefile should win: %v", cfg.Roots[0].Defines)
	}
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
}
