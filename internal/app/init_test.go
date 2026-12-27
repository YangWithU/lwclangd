package app_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lwclangd/internal/app"
	"lwclangd/internal/config"
)

func runInitCommand(t *testing.T, dir string, opts ...func(*app.Args)) (int, error, string, string) {
	t.Helper()
	args := app.Args{
		Subcommand: app.SubcommandInit,
		CWD:        dir,
	}
	for _, opt := range opts {
		opt(&args)
	}
	var out, errOut bytes.Buffer
	args.Stdout = &out
	args.Stderr = &errOut
	code, err := app.Run(context.Background(), args)
	return code, err, out.String(), errOut.String()
}

func TestInitWritesStarterAndDetectsProject(t *testing.T) {
	dir := t.TempDir()
	writeSource(t, dir, "src/a.c", "int a(void) { return 1; }\n")
	if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, err, out, errOut := runInitCommand(t, dir)
	if err != nil || code != 0 {
		t.Fatalf("init: code=%d err=%v stderr=%q", code, err, errOut)
	}
	if !strings.Contains(out, "wrote ") {
		t.Fatalf("init stdout = %q", out)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".lwclangd.toml"))
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	for _, want := range []string{
		"lwclangd project configuration",
		"source/header files: 1",
		"compile_commands.json: found",
		"# jobs = 0",
		"# library_max_files = 50000",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("generated config missing %q:\n%s", want, content)
		}
	}
	if _, err := config.Parse(data, dir); err != nil {
		t.Fatalf("generated config does not parse: %v", err)
	}

	code, err, _, errOut = runInitCommand(t, dir)
	if code == 0 || err == nil {
		t.Fatalf("second init without --force succeeded: code=%d err=%v", code, err)
	}
	if !strings.Contains(errOut, "already exists") {
		t.Fatalf("second init stderr = %q", errOut)
	}
	code, err, _, errOut = runInitCommand(t, dir, func(a *app.Args) { a.InitForce = true })
	if err != nil || code != 0 {
		t.Fatalf("init --force: code=%d err=%v stderr=%q", code, err, errOut)
	}
}

func TestInitPrintDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	writeSource(t, dir, "main.c", "int main(void) { return 0; }\n")
	code, err, out, errOut := runInitCommand(t, dir, func(a *app.Args) { a.InitPrint = true })
	if err != nil || code != 0 {
		t.Fatalf("init --print: code=%d err=%v stderr=%q", code, err, errOut)
	}
	if !strings.Contains(out, "lwclangd project configuration") {
		t.Fatalf("init --print stdout = %q", out)
	}
	if _, err := os.Stat(filepath.Join(dir, ".lwclangd.toml")); !os.IsNotExist(err) {
		t.Fatalf("init --print wrote a config file: %v", err)
	}
}

func TestInitPinsWorkspaceWhenConfigIsOutside(t *testing.T) {
	workspace := t.TempDir()
	writeSource(t, workspace, "src/a.c", "int a(void) { return 1; }\n")
	configDir := filepath.Join(t.TempDir(), "configs")
	target := filepath.Join(configDir, "lwclangd.toml")
	code, err, _, errOut := runInitCommand(t, workspace, func(a *app.Args) {
		a.ConfigPath = target
	})
	if err != nil || code != 0 {
		t.Fatalf("init outside workspace: code=%d err=%v stderr=%q", code, err, errOut)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[[root]]") {
		t.Fatalf("generated config did not pin the workspace root:\n%s", data)
	}
	cfg, err := config.Parse(data, configDir)
	if err != nil {
		t.Fatalf("generated config does not parse: %v", err)
	}
	if len(cfg.Roots) == 0 || cfg.Roots[0].Path != workspace {
		t.Fatalf("pinned root = %+v, want %s", cfg.Roots, workspace)
	}
}
