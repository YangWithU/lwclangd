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

	"go.lsp.dev/uri"

	"lwclangd/internal/app"
	"lwclangd/internal/cache"
	"lwclangd/internal/lsp"
	"lwclangd/internal/testkit"
	"lwclangd/internal/workspace"
)

// sameURI reports whether two file-URI spellings denote the same file. The
// server re-serializes location URIs and go.lsp.dev/uri percent-encodes the
// drive colon and may case-fold the drive letter, so byte equality across a
// client/server round trip is not guaranteed.
func sameURI(a, b string) bool {
	ua, errA := uri.Parse(a)
	ub, errB := uri.Parse(b)
	if errA != nil || errB != nil {
		return a == b
	}
	pa, errA := lsp.URIToPath(ua)
	pb, errB := lsp.URIToPath(ub)
	if errA != nil || errB != nil {
		return string(ua) == string(ub)
	}
	return pa == pb
}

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
	// Compare URIs by the file they denote, not byte-for-byte: the server
	// re-serializes the location URI and go.lsp.dev/uri percent-encodes the
	// drive colon and may case-fold the drive letter ("file:///c%3A/..."),
	// while the harness built "file:///C:/...". Same file, different wire
	// spelling.
	if sameURI(loc["uri"].(string), c.mainURI()) {
		// match
	} else {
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
	if value := fmt.Sprint(contents["value"]); strings.Contains(value, "**Kind:**") || strings.Contains(value, "- kind:") {
		t.Fatalf("default hover is not concise: %v", value)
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

	// Cancellation of an in-flight request returns -32800. The cancel
	// notification races the query itself: on a fast machine the query may
	// complete before the cancel is processed, and LSP allows the server to
	// answer a cancelled-but-finished request with its normal result. Accept
	// either the cancellation error or the completed result; refuse anything
	// else (timeout, internal error).
	reqID := c.request("textDocument/documentSymbol", map[string]any{
		"textDocument": map[string]any{"uri": c.headerURI()},
	})
	c.notify("$/cancelRequest", map[string]any{"id": reqID})
	cancelResp := c.response(reqID, 10*time.Second)
	if e, ok := cancelResp["error"].(map[string]any); ok && e["code"] == float64(-32800) {
		// cancelled before completion: fine
	} else if _, ok := cancelResp["result"].([]any); ok {
		// completed before the cancel arrived: also fine
	} else {
		t.Fatalf("cancel response = %v, want -32800 or a completed result", cancelResp)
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

// TestStatusE2E asserts the lwclangd/status custom method returns a
// JSON-friendly result with the expected field types after initialize.
func TestHoverDebugConfigE2E(t *testing.T) {
	dir := makeWorkspace(t)
	cfgPath := filepath.Join(dir, ".lwclangd.toml")
	if err := os.WriteFile(cfgPath, []byte("[hover]\ndebug = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := startClient(t, dir, cfgPath)
	c.waitReady(10 * time.Second)
	hover := c.response(c.request("textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": c.mainURI()},
		"position":     positionIn(t, mainSource, "local = compute"),
	}), 10*time.Second)
	contents, ok := hover["result"].(map[string]any)["contents"].(map[string]any)
	if !ok {
		t.Fatalf("hover = %v", hover)
	}
	value := fmt.Sprint(contents["value"])
	for _, want := range []string{"- kind:", "**Kind:**", "**Evidence:**"} {
		if !strings.Contains(value, want) {
			t.Fatalf("debug hover missing %q: %v", want, value)
		}
	}
}

func TestStatusE2E(t *testing.T) {
	dir := makeWorkspace(t)
	c := startClient(t, dir, "")
	resp := c.response(c.request("lwclangd/status", nil), 10*time.Second)
	if resp["error"] != nil {
		t.Fatalf("status error: %v", resp)
	}
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("status result = %v", resp)
	}
	for _, field := range []string{"ready", "indexing", "indexedFiles", "totalFiles", "generation"} {
		if _, ok := res[field]; !ok {
			t.Fatalf("status result missing field %q: %v", field, res)
		}
	}
	if _, ok := res["ready"].(bool); !ok {
		t.Fatalf("ready is not a bool: %v", res["ready"])
	}
	if _, ok := res["indexing"].(bool); !ok {
		t.Fatalf("indexing is not a bool: %v", res["indexing"])
	}
	if _, ok := res["indexedFiles"].(float64); !ok {
		t.Fatalf("indexedFiles is not a number: %v", res["indexedFiles"])
	}
	if _, ok := res["totalFiles"].(float64); !ok {
		t.Fatalf("totalFiles is not a number: %v", res["totalFiles"])
	}
	if _, ok := res["generation"].(float64); !ok {
		t.Fatalf("generation is not a number: %v", res["generation"])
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
	if _, err := os.Stat(filepath.Join(workspaceCacheDir(t, cache, dir), "index.db")); err != nil {
		t.Fatalf("expected index.db in workspace cache under %s: %v", cache, err)
	}
	if !strings.Contains(out.String(), "files=") || !strings.Contains(out.String(), "generation=") {
		t.Fatalf("index output = %q", out.String())
	}

	// Default config in a clean directory uses user cache dir + workspace hash.
	clean := t.TempDir()
	writeWorkspaceFiles(t, clean)
	xdg := testkit.IsolateCache(t)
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
	root := filepath.Join(xdg, "lwclangd")
	entries, err := os.ReadDir(filepath.Join(root, "workspaces"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one workspace cache dir under %s: %v %v", root, entries, err)
	}
	if _, err := os.Stat(filepath.Join(workspaceCacheDir(t, root, clean), "index.db")); err != nil {
		t.Fatalf("index.db missing in workspace cache dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "shared", "sysroot")); err != nil {
		t.Fatalf("shared sysroot missing under cache root: %v", err)
	}
}

func workspaceCacheDir(t *testing.T, root, workspaceDir string) string {
	t.Helper()
	abs, err := filepath.Abs(workspaceDir)
	if err != nil {
		t.Fatalf("abs %s: %v", workspaceDir, err)
	}
	return filepath.Join(root, "workspaces", cache.WorkspaceKey(workspace.PathKey(abs)))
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
	testkit.IsolateCache(t)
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

// makeLargeWorkspace generates a synthetic workspace with many small C files
// so the initial scan is still running when initialize returns, making the
// $/progress begin/report/end sequence deterministic on the wire.
func makeLargeWorkspace(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		content := fmt.Sprintf("int func_%d(int a) {\n    return a + %d;\n}\n", i, i)
		if err := os.WriteFile(filepath.Join(src, fmt.Sprintf("f%04d.c", i)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestProgressNotificationsE2E asserts the $/progress workDoneProgress
// contract: zero or one begin with title "Indexing workspace" per token and
// every begun token ends exactly once (no orphan tokens at shutdown). The
// begin assertion is skipped when the workspace indexed too fast to start a
// token before the client could observe it.
func TestProgressNotificationsE2E(t *testing.T) {
	dir := makeLargeWorkspace(t, 200)
	c := startServe(t, dir, "")
	resp := c.response(c.request("initialize", map[string]any{"capabilities": map[string]any{}}), 10*time.Second)
	if resp["error"] != nil {
		t.Fatalf("initialize failed: %v", resp)
	}
	// Give the scan a chance to run and emit progress while the client stays
	// idle, then shut down. Poll the status query for readiness with a
	// deadline instead of sleeping.
	deadline := time.Now().Add(90 * time.Second)
	for {
		st := c.response(c.request("lwclangd/status", nil), 10*time.Second)
		if res, ok := st["result"].(map[string]any); ok && res["ready"] == true {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("indexing never became ready")
		}
	}
	c.notify("initialized", map[string]any{})
	shutdownID := c.request("shutdown", nil)
	if r := c.response(shutdownID, 10*time.Second); r["error"] != nil {
		t.Fatalf("shutdown = %v", r)
	}
	c.notify("exit", nil)
	_ = c.in.Close()
	select {
	case code := <-c.done:
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not exit")
	}

	// Count begins and ends per token.
	begins := map[string]int{}
	ends := map[string]int{}
	beginTitle := ""
	for _, p := range c.progressNotifications() {
		token := fmt.Sprint(p["token"])
		val, ok := p["value"].(map[string]any)
		if !ok {
			t.Fatalf("progress params value missing: %v", p)
		}
		switch val["kind"] {
		case "begin":
			begins[token]++
			beginTitle, _ = val["title"].(string)
		case "end":
			ends[token]++
		}
	}
	if len(begins) > 1 {
		t.Fatalf("more than one progress token begun: %v", begins)
	}
	for token, n := range begins {
		if n != 1 {
			t.Fatalf("token %q begun %d times, want exactly 1", token, n)
		}
		if ends[token] != 1 {
			t.Fatalf("token %q has begins=%d ends=%d, want exactly one end", token, n, ends[token])
		}
	}
	for token := range ends {
		if begins[token] == 0 {
			t.Fatalf("orphan end for token %q (no begin)", token)
		}
	}
	if len(begins) == 1 && beginTitle != "Indexing workspace" {
		t.Fatalf("begin title = %q, want Indexing workspace", beginTitle)
	}
	if len(begins) == 0 {
		t.Log("no progress begun; workspace indexed before scan state was observed")
	}
}

func TestCLICommandCodes(t *testing.T) {

	var out, stderr bytes.Buffer
	code, err := app.Run(context.Background(), app.Args{
		Subcommand: app.SubcommandVersion, Stdout: &out, Stderr: &stderr,
	})
	if err != nil || code != 0 || out.String() != "lwclangd 0.3.0\n" {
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

// TestCompletionAndSignatureHelpE2E exercises the full adapter path: the
// overlay text drives C2/C3 context recognition, include completion goes
// through the workspace provider, and signatureHelp resolves the callee from
// the snapshot.
func TestCompletionAndSignatureHelpE2E(t *testing.T) {
	dir := makeWorkspace(t)
	c := startClient(t, dir, "")

	// C2 identifier completion inside main: local is visible after its
	// declaration, and compute/my_int come from the file and include closure.
	comp := c.response(c.request("textDocument/completion", map[string]any{
		"textDocument": map[string]any{"uri": c.mainURI()},
		"position":     map[string]any{"line": 3, "character": 4},
	}), 10*time.Second)
	list, ok := comp["result"].(map[string]any)
	if !ok {
		t.Fatalf("completion result = %v", comp)
	}
	items, _ := list["items"].([]any)
	labels := make(map[string]bool)
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			if label, ok := m["label"].(string); ok {
				labels[label] = true
			}
		}
	}
	for _, want := range []string{"local", "compute", "my_int"} {
		if !labels[want] {
			t.Errorf("completion missing %q: %v", want, labels)
		}
	}

	// C3 include completion for the existing #include line.
	inc := c.response(c.request("textDocument/completion", map[string]any{
		"textDocument": map[string]any{"uri": c.mainURI()},
		"position":     map[string]any{"line": 0, "character": 12},
	}), 10*time.Second)
	incList, ok := inc["result"].(map[string]any)
	if !ok {
		t.Fatalf("include completion result = %v", inc)
	}
	incItems, _ := incList["items"].([]any)
	foundHeader := false
	for _, item := range incItems {
		if m, ok := item.(map[string]any); ok && m["label"] == "api.h" {
			foundHeader = true
		}
	}
	if !foundHeader {
		t.Fatalf("include completion missing api.h: %v", incItems)
	}

	// C5 signatureHelp at compute(|42).
	pos := positionIn(t, mainSource, "compute(42)")
	pos["character"] = pos["character"].(int) + len("compute(")
	sig := c.response(c.request("textDocument/signatureHelp", map[string]any{
		"textDocument": map[string]any{"uri": c.mainURI()},
		"position":     pos,
	}), 10*time.Second)
	sigResult, ok := sig["result"].(map[string]any)
	if !ok {
		t.Fatalf("signatureHelp result = %v", sig)
	}
	sigs, _ := sigResult["signatures"].([]any)
	if len(sigs) == 0 {
		t.Fatalf("signatureHelp returned no signatures: %v", sigResult)
	}
	first, _ := sigs[0].(map[string]any)
	if label, _ := first["label"].(string); !strings.Contains(label, "compute") {
		t.Fatalf("signature label = %q", label)
	}

	// didChange updates the overlay immediately: an #include typed in the new
	// text completes from the new content even while facts are still stale.
	changed := "#include \"ap\nint main(void) { return 0; }\n"
	c.notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": c.mainURI(), "version": 2},
		"contentChanges": []any{map[string]any{"text": changed}},
	})
	changedInc := c.response(c.request("textDocument/completion", map[string]any{
		"textDocument": map[string]any{"uri": c.mainURI()},
		"position":     map[string]any{"line": 0, "character": 12},
	}), 10*time.Second)
	changedList, ok := changedInc["result"].(map[string]any)
	if !ok {
		t.Fatalf("changed completion result = %v", changedInc)
	}
	changedItems, _ := changedList["items"].([]any)
	foundChanged := false
	for _, item := range changedItems {
		if m, ok := item.(map[string]any); ok && m["label"] == "api.h" {
			foundChanged = true
		}
	}
	if !foundChanged {
		t.Fatalf("completion after didChange missing api.h: %v", changedItems)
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
}
