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
)

const mainSource = `#include "api.h"
int main(void) {
    my_int local = compute(42);
    return local;
}
my_int compute(my_int value) {
    return value + 1;
}
`

const headerSource = `#ifndef API_H
#define API_H
typedef int my_int;
my_int compute(my_int value);
#endif
`

func makeWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("include/api.h", headerSource)
	write("src/main.c", mainSource)
	return dir
}

func startClient(t *testing.T, dir, configPath string) *testClient {
	t.Helper()
	c := startServe(t, dir, configPath)
	resp := c.response(c.request("initialize", map[string]any{"capabilities": map[string]any{}}), 10*time.Second)
	if resp["error"] != nil {
		t.Fatalf("initialize failed: %v", resp)
	}
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("initialize result = %v", resp)
	}
	if info, ok := result["serverInfo"].(map[string]any); !ok || info["name"] != "lwclangd" {
		t.Fatalf("serverInfo = %v", result["serverInfo"])
	}
	caps, _ := result["capabilities"].(map[string]any)
	if caps["definitionProvider"] != true || caps["positionEncoding"] != "utf-16" {
		t.Fatalf("capabilities = %v", caps)
	}
	c.notify("initialized", map[string]any{})
	c.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri": c.mainURI(), "languageId": "c", "version": 1, "text": mainSource,
		},
	})
	c.waitHeaderReady(10 * time.Second)
	return c
}

func positionIn(t *testing.T, src, needle string) map[string]any {
	t.Helper()
	lines := strings.Split(src, "\n")
	for li, line := range lines {
		if col := strings.Index(line, needle); col >= 0 {
			return map[string]any{"line": li, "character": col}
		}
	}
	t.Fatalf("needle %q not found in source", needle)
	return nil
}

func resultSlice(t *testing.T, resp map[string]any) []any {
	t.Helper()
	if resp["error"] != nil {
		t.Fatalf("unexpected JSON-RPC error: %v", resp)
	}
	out, ok := resp["result"].([]any)
	if !ok {
		t.Fatalf("result is not a slice: %v", resp)
	}
	return out
}

func TestEndToEndStdio(t *testing.T) {
	dir := makeWorkspace(t)
	c := startClient(t, dir, "")
	c.waitReady(10 * time.Second)

	callPos := func(method, needle string) map[string]any {
		return c.response(c.request(method, map[string]any{
			"textDocument": map[string]any{"uri": c.mainURI()},
			"position":     positionIn(t, mainSource, needle),
		}), 10*time.Second)
	}

	// Definition of compute() at the call site points at the definition in main.c.
	def := resultSlice(t, callPos("textDocument/definition", "compute(42)"))
	if len(def) == 0 {
		t.Fatalf("definition returned no locations")
	}
	loc := def[0].(map[string]any)
	if loc["uri"] != c.mainURI() {
		t.Fatalf("definition uri = %v, want %s", loc["uri"], c.mainURI())
	}
	rng := loc["range"].(map[string]any)
	if start := rng["start"].(map[string]any); start["line"] != float64(5) {
		t.Fatalf("definition start = %v, want line 5", start)
	}

	// Declaration/implementation of compute() and hover on the local variable.
	impl := resultSlice(t, callPos("textDocument/implementation", "compute(42)"))
	if len(impl) == 0 {
		t.Fatalf("implementation returned no locations")
	}
	decl := resultSlice(t, callPos("textDocument/declaration", "compute(42)"))
	if len(decl) == 0 {
		t.Fatalf("declaration returned no locations")
	}
	hover := c.response(c.request("textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": c.mainURI()},
		"position":     positionIn(t, mainSource, "local = compute"),
	}), 10*time.Second)
	contents, ok := hover["result"].(map[string]any)["contents"].(map[string]any)
	if !ok || contents["kind"] != "markdown" || !strings.Contains(fmt.Sprint(contents["value"]), "my_int") {
		t.Fatalf("hover = %v", hover)
	}

	symbols := resultSlice(t, c.response(c.request("textDocument/documentSymbol", map[string]any{
		"textDocument": map[string]any{"uri": c.mainURI()},
	}), 10*time.Second))
	if len(symbols) < 2 {
		t.Fatalf("document symbols = %v", symbols)
	}
	wsSymbols := resultSlice(t, c.response(c.request("workspace/symbol", map[string]any{"query": "compute"}), 10*time.Second))
	if len(wsSymbols) == 0 {
		t.Fatalf("workspace symbols = %v", wsSymbols)
	}

	// DidChange updates the overlay immediately.
	changed := strings.Replace(mainSource, "int main(void)", "int renamed(void)", 1)
	c.notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": c.mainURI(), "version": 2},
		"contentChanges": []any{map[string]any{"text": changed}},
	})
	deadline := time.Now().Add(10 * time.Second)
	for {
		syms := resultSlice(t, c.response(c.request("textDocument/documentSymbol", map[string]any{
			"textDocument": map[string]any{"uri": c.mainURI()},
		}), 10*time.Second))
		found := false
		for _, s := range syms {
			if s.(map[string]any)["name"] == "renamed" {
				found = true
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("didChange overlay not reflected in symbols: %v", syms)
		}
	}

	// Cancellation of an in-flight request returns -32800.
	reqID := c.request("textDocument/documentSymbol", map[string]any{
		"textDocument": map[string]any{"uri": c.headerURI()},
	})
	c.notify("$/cancelRequest", map[string]any{"id": reqID})
	cancelResp := c.response(reqID, 10*time.Second)
	if e, ok := cancelResp["error"].(map[string]any); !ok || e["code"] != float64(-32800) {
		t.Fatalf("cancel response = %v, want -32800", cancelResp)
	}

	shutdownID := c.request("shutdown", nil)
	if resp := c.response(shutdownID, 10*time.Second); resp["error"] != nil {
		t.Fatalf("shutdown = %v", resp)
	}
	c.notify("exit", nil)
	_ = c.in.Close()
	select {
	case code := <-c.done:
		if code != 0 {
			t.Fatalf("shutdown+exit code = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not exit")
	}
	if strings.Contains(c.stderr.String(), "Content-Length") {
		t.Fatalf("logs leaked to stdout? stderr: %s", c.stderr.String())
	}
}

func TestExitWithoutShutdownAndEOF(t *testing.T) {
	for _, tc := range []struct {
		name string
		eof  bool
	}{
		{"exit without shutdown", false},
		{"EOF", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := makeWorkspace(t)
			c := startServe(t, dir, "")
			_ = c.response(c.request("initialize", map[string]any{"capabilities": map[string]any{}}), 10*time.Second)
			if !tc.eof {
				c.notify("exit", nil)
			}
			_ = c.in.Close()
			select {
			case code := <-c.done:
				if code != 1 {
					t.Fatalf("exit code = %d, want 1", code)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("server did not exit")
			}
		})
	}
}

func TestConfigLoading(t *testing.T) {
	dir := makeWorkspace(t)
	// Bad config is a startup error.
	bad := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(bad, []byte("[[root]]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	code, err := app.Run(context.Background(), app.Args{
		Subcommand: app.SubcommandIndex, ConfigPath: bad,
		Stdout: &bytes.Buffer{}, Stderr: &stderr, CWD: dir,
	})
	if err == nil || code == 0 {
		t.Fatalf("bad config: code=%d err=%v", code, err)
	}
	if !strings.Contains(stderr.String(), "config") {
		t.Fatalf("stderr = %q", stderr.String())
	}

	// Explicit config with cache_dir and assume_undefined.
	cache := filepath.Join(dir, "mycache")
	cfg := fmt.Sprintf("assume_undefined = true\n[index]\ncache_dir = %q\n", cache)
	cfgPath := filepath.Join(dir, ".lwclangd.toml")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err = app.Run(context.Background(), app.Args{
		Subcommand: app.SubcommandIndex, ConfigPath: cfgPath,
		Stdout: &out, Stderr: &stderr, CWD: dir,
	})
	if err != nil || code != 0 {
		t.Fatalf("index with explicit config: code=%d err=%v stderr=%s", code, err, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(cache, "index.db")); err != nil {
		t.Fatalf("expected index.db in %s: %v", cache, err)
	}
	if !strings.Contains(out.String(), "files=") || !strings.Contains(out.String(), "generation=") {
		t.Fatalf("index output = %q", out.String())
	}

	// Default config in a clean directory uses user cache dir + workspace hash.
	clean := t.TempDir()
	writeWorkspaceFiles(t, clean)
	xdg := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", xdg)
	var out2 bytes.Buffer
	code, err = app.Run(context.Background(), app.Args{
		Subcommand: app.SubcommandIndex, Stdout: &out2, Stderr: &stderr, CWD: clean,
	})
	if err != nil || code != 0 {
		t.Fatalf("index with default config: code=%d err=%v stderr=%s", code, err, stderr.String())
	}
	if !strings.Contains(out2.String(), "files=2") {
		t.Fatalf("default index output = %q", out2.String())
	}
	entries, err := os.ReadDir(filepath.Join(xdg, "lwclangd"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one hashed cache dir under %s: %v %v", xdg, entries, err)
	}
	if _, err := os.Stat(filepath.Join(xdg, "lwclangd", entries[0].Name(), "index.db")); err != nil {
		t.Fatalf("index.db missing in hashed cache dir: %v", err)
	}
}

func writeWorkspaceFiles(t *testing.T, dir string) {
	t.Helper()
	write := func(name, content string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("include/api.h", headerSource)
	write("src/main.c", mainSource)
}

func TestOptionalCompileCommands(t *testing.T) {
	dir := makeWorkspace(t)
	cdb := `[{"directory": ".", "file": "src/main.c", "arguments": ["cc", "-Iinclude", "-DFEATURE=1", "-std=c11", "-c", "src/main.c"]}]`
	if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), []byte(cdb), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code, err := app.Run(context.Background(), app.Args{
		Subcommand: app.SubcommandIndex, Stdout: &out, Stderr: &stderr, CWD: dir,
	})
	if err != nil || code != 0 {
		t.Fatalf("index with CDB: code=%d err=%v stderr=%s", code, err, stderr.String())
	}

	// Invalid CDB only warns, never fails startup.
	if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	out.Reset()
	code, err = app.Run(context.Background(), app.Args{
		Subcommand: app.SubcommandIndex, Stdout: &out, Stderr: &stderr, CWD: dir,
	})
	if err != nil || code != 0 {
		t.Fatalf("index with invalid CDB: code=%d err=%v", code, err)
	}
	if !strings.Contains(stderr.String(), "compile_commands.json") {
		t.Fatalf("expected CDB warning on stderr, got %q", stderr.String())
	}
}

func TestCLICommandCodes(t *testing.T) {
	var out, stderr bytes.Buffer
	code, err := app.Run(context.Background(), app.Args{
		Subcommand: app.SubcommandVersion, Stdout: &out, Stderr: &stderr,
	})
	if err != nil || code != 0 || out.String() != "lwclangd 0.1.0\n" {
		t.Fatalf("version: code=%d err=%v out=%q", code, err, out.String())
	}
	code, err = app.Run(context.Background(), app.Args{
		Subcommand: app.SubcommandServe, Stderr: &stderr,
	})
	if err == nil || code == 0 {
		t.Fatalf("serve without --stdio: code=%d err=%v", code, err)
	}
	code, err = app.Run(context.Background(), app.Args{
		Subcommand: app.Subcommand("bogus"), Stderr: &stderr,
	})
	if err == nil || code == 0 {
		t.Fatalf("unknown subcommand: code=%d err=%v", code, err)
	}
}
