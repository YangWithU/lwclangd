package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lwclangd/internal/app"
	"lwclangd/internal/testkit"
)

func writeServeConvergenceFixture(t *testing.T, dir, cacheDir string) {
	t.Helper()
	write := func(rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/a_main.c", "#include \"b_util.h\"\nint main(void) { return util(); }\n")
	write("src/b_util.h", "#include \"c_deep.h\"\nint util(void);\n")
	write("src/c_deep.h", "int deep_fn(void);\n")
	cfg := "[index]\njobs = 1\ncache_dir = \"" + filepath.ToSlash(cacheDir) + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, ".lwclangd.toml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestServeIndexSummaryAfterIncludeConvergence(t *testing.T) {
	testkit.IsolateCache(t)
	dirIndex := t.TempDir()
	writeServeConvergenceFixture(t, dirIndex, filepath.Join(dirIndex, ".lwcache"))
	code, err, out, errOut := runApp(t, app.Args{
		Subcommand: app.SubcommandIndex,
		CWD:        dirIndex,
		JSONOutput: true,
	})
	if err != nil || code != 0 {
		t.Fatalf("index: code=%d err=%v stderr=%s", code, err, errOut)
	}
	var indexSummary map[string]any
	if err := json.Unmarshal([]byte(out), &indexSummary); err != nil {
		t.Fatalf("decode index summary: %v (out=%q)", err, out)
	}
	if unresolved, _ := indexSummary["includes_unresolved"].(float64); unresolved != 0 {
		t.Fatalf("index includes_unresolved = %v, want 0", indexSummary["includes_unresolved"])
	}

	dirServe := t.TempDir()
	writeServeConvergenceFixture(t, dirServe, filepath.Join(dirServe, ".lwcache"))
	c := startServe(t, dirServe, "")
	initID := c.request("initialize", map[string]any{"capabilities": map[string]any{}})
	limit := time.Now().Add(120 * time.Second)
	var summary map[string]any
	gotResponse := false
	for summary == nil || !gotResponse {
		remaining := time.Until(limit)
		if remaining <= 0 {
			t.Fatal("timed out waiting for lwclangd/indexSummary after convergence")
		}
		msg := c.nextFrame(remaining)
		if method, _ := msg["method"].(string); method == "lwclangd/indexSummary" {
			params, ok := msg["params"].(map[string]any)
			if !ok {
				t.Fatalf("indexSummary params = %v, want object", msg["params"])
			}
			summary = params
			continue
		}
		if fmtID(msg["id"]) == fmtID(initID) {
			if msg["error"] != nil {
				t.Fatalf("initialize failed: %v", msg)
			}
			gotResponse = true
		}
	}
	if unresolved, _ := summary["includes_unresolved"].(float64); unresolved != 0 {
		t.Fatalf("serve indexSummary includes_unresolved = %v, want 0 (summary before convergence?)", summary["includes_unresolved"])
	}
	for _, key := range []string{"includes_total", "indexed_files", "symbols"} {
		want, _ := indexSummary[key].(float64)
		got, _ := summary[key].(float64)
		if got != want {
			t.Fatalf("serve indexSummary %s = %v, want %v (index run)", key, got, want)
		}
	}
	if total, _ := summary["includes_total"].(float64); total < 2 {
		t.Fatalf("serve indexSummary includes_total = %v, want at least 2", summary["includes_total"])
	}
}

func fmtID(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
