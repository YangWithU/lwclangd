//go:build linux

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHelperProcess is the fake lwclangd process used by the integration
// tests. It is only active when the wrapper script sets LW_BENCH_HELPER=1.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("LW_BENCH_HELPER") != "1" {
		return
	}
	args := os.Args
	idx := -1
	for i, a := range args {
		if a == "--" {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(args) {
		fmt.Fprintln(os.Stderr, "fake lwclangd: missing arguments after --")
		os.Exit(2)
	}
	args = args[idx+1:]
	mode := os.Getenv("LW_BENCH_HELPER_MODE")
	switch args[0] {
	case "version":
		fmt.Fprintln(os.Stdout, "test-version")
		os.Exit(0)
	case "index":
		runFakeIndex(mode)
	case "serve":
		os.Exit(runFakeLSPServer())
	default:
		fmt.Fprintf(os.Stderr, "fake lwclangd: unknown args %v\n", args)
		os.Exit(2)
	}
}

func runFakeIndex(mode string) {
	switch mode {
	case "badjson":
		fmt.Fprintln(os.Stdout, "not-json")
		os.Exit(0)
	case "exit1":
		fmt.Fprintln(os.Stdout, `{"files":1}`)
		fmt.Fprintln(os.Stderr, "boom: fake index failure")
		os.Exit(1)
	}
	cacheHome := os.Getenv("XDG_CACHE_HOME")
	if cacheHome == "" {
		fmt.Fprintln(os.Stderr, "fake lwclangd: XDG_CACHE_HOME not set")
		os.Exit(3)
	}
	dbDir := filepath.Join(cacheHome, "lwclangd", "workspaces", "ws1")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "fake lwclangd: mkdir: %v\n", err)
		os.Exit(4)
	}
	if err := os.WriteFile(filepath.Join(dbDir, "index.db"), bytes.Repeat([]byte{'x'}, 4096), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "fake lwclangd: write index.db: %v\n", err)
		os.Exit(5)
	}
	fmt.Fprintln(os.Stdout, `{"files":10,"indexed_files":10,"symbols":42,"generation":7,"failed":0,"failed_timeout":0,"failed_budget":0,"failed_too_large":0,"failed_other":0,"includes_total":5,"includes_unresolved":1,"includes_unresolved_ratio":0.2,"scan_limit_hits":[],"makefile_caveats":{},"last_error":"","errors":0,"elapsed_ms":5,"peak_rss_kb":1024}`)
	os.Exit(0)
}

func runFakeLSPServer() int {
	reader := bufio.NewReader(os.Stdin)
	write := func(v any) {
		payload, err := json.Marshal(v)
		if err != nil {
			return
		}
		_, _ = os.Stdout.Write(frameBytes(payload))
	}
	location := map[string]any{
		"uri": "file:///x.c",
		"range": map[string]any{
			"start": map[string]any{"line": 0, "character": 0},
			"end":   map[string]any{"line": 0, "character": 1},
		},
	}
	for {
		body, err := readFrame(reader)
		if err != nil {
			return 0
		}
		var msg struct {
			ID     json.RawMessage `json:"id,omitempty"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(body, &msg); err != nil {
			continue
		}
		hasID := len(msg.ID) > 0 && string(bytes.TrimSpace(msg.ID)) != "null"
		switch msg.Method {
		case "initialize":
			if hasID {
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"capabilities": map[string]any{},
						"serverInfo":   map[string]any{"name": "fake", "version": "0"},
					},
				})
			}
		case "initialized":
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "lwclangd/indexSummary",
				"params": map[string]any{
					"files": 1, "indexed_files": 1, "symbols": 1, "generation": 1,
				},
			})
		case "textDocument/definition":
			if hasID {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": location})
			}
		case "textDocument/hover":
			if hasID {
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"contents": map[string]any{"kind": "plaintext", "value": "int foo"}},
				})
			}
		case "workspace/symbol":
			if hasID {
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": []any{map[string]any{
						"name": "foo", "kind": 12, "location": location,
					}},
				})
			}
		case "textDocument/references":
			if hasID {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": []any{location}})
			}
		case "shutdown":
			if hasID {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
			}
		case "exit":
			return 0
		default:
			if hasID {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
			}
		}
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func fakeLwclangd(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-lwclangd")
	content := "#!/bin/sh\n" +
		"export LW_BENCH_HELPER=1\n" +
		"exec " + shellQuote(exe) + " -test.run='^TestHelperProcess$' -- \"$@\"\n"
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatalf("write wrapper: %v", err)
	}
	return script
}

func writeCorpusFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readReportJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read report %s: %v", path, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse report %s: %v\n%s", path, err, data)
	}
	return doc
}

func summaryNumber(t *testing.T, doc map[string]any, key string) float64 {
	t.Helper()
	summary, ok := doc["summary"].(map[string]any)
	if !ok {
		t.Fatalf("report summary missing or not object: %v", doc["summary"])
	}
	v, ok := summary[key].(float64)
	if !ok {
		t.Fatalf("summary.%s = %v, want number", key, summary[key])
	}
	return v
}

func TestColdReportGood(t *testing.T) {
	t.Setenv("LW_BENCH_HELPER_MODE", "good")
	exe := fakeLwclangd(t)
	corpus := t.TempDir()
	writeCorpusFile(t, corpus, "a.c", "int foo(int a) { return a; }\n")
	writeCorpusFile(t, corpus, "a.h", "int foo(int a);\n")
	cache := filepath.Join(t.TempDir(), "cache") // must not exist yet
	out := filepath.Join(t.TempDir(), "report.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"cold",
		"--lwclangd", exe,
		"--corpus", corpus,
		"--cache-root", cache,
		"--out", out,
		"--repeat", "2",
		"--label", "unit",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("cold run exit=%d stderr=%s", code, stderr.String())
	}
	doc := readReportJSON(t, out)
	if doc["schema"].(float64) != 1 || doc["mode"] != "cold" || doc["label"] != "unit" {
		t.Errorf("report header = %v", doc)
	}
	if doc["lwclangd_version"] != "test-version" {
		t.Errorf("lwclangd_version = %v, want test-version", doc["lwclangd_version"])
	}
	corpusInfo := doc["corpus"].(map[string]any)
	if corpusInfo["files"].(float64) != 2 {
		t.Errorf("corpus.files = %v, want 2", corpusInfo["files"])
	}
	runs := doc["runs"].([]any)
	if len(runs) != 2 {
		t.Fatalf("runs len = %d, want 2", len(runs))
	}
	for i, raw := range runs {
		run := raw.(map[string]any)
		if run["symbols"].(float64) != 42 {
			t.Errorf("run %d symbols = %v, want 42", i+1, run["symbols"])
		}
		if run["index_db_bytes"].(float64) != 4096 {
			t.Errorf("run %d index_db_bytes = %v, want 4096", i+1, run["index_db_bytes"])
		}
		if run["wall_ms"].(float64) <= 0 {
			t.Errorf("run %d wall_ms = %v, want > 0", i+1, run["wall_ms"])
		}
		if run["run"].(float64) != float64(i+1) {
			t.Errorf("run %d sequence = %v", i+1, run["run"])
		}
	}
	if summaryNumber(t, doc, "wall_ms") <= 0 {
		t.Errorf("summary.wall_ms = %v, want > 0", summaryNumber(t, doc, "wall_ms"))
	}
	if summaryNumber(t, doc, "symbols") != 42 {
		t.Errorf("summary.symbols = %v, want 42", summaryNumber(t, doc, "symbols"))
	}
	if summaryNumber(t, doc, "index_db_bytes") != 4096 {
		t.Errorf("summary.index_db_bytes = %v, want 4096", summaryNumber(t, doc, "index_db_bytes"))
	}
	if summaryNumber(t, doc, "peak_rss_kb") <= 0 {
		t.Errorf("summary.peak_rss_kb = %v, want > 0", summaryNumber(t, doc, "peak_rss_kb"))
	}
}

func TestColdRejectsNonEmptyCacheRoot(t *testing.T) {
	t.Setenv("LW_BENCH_HELPER_MODE", "good")
	exe := fakeLwclangd(t)
	corpus := t.TempDir()
	cache := t.TempDir()
	if err := os.WriteFile(filepath.Join(cache, "leftover"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"cold", "--lwclangd", exe, "--corpus", corpus,
		"--cache-root", cache, "--out", filepath.Join(t.TempDir(), "r.json"),
	}, &stdout, &stderr)
	if code == 0 {
		t.Fatal("cold with non-empty cache root succeeded")
	}
	if !strings.Contains(stderr.String(), "empty") {
		t.Errorf("stderr = %q, want mention of empty cache root", stderr.String())
	}
}

func TestWarmRequiresWorkspaceCache(t *testing.T) {
	t.Setenv("LW_BENCH_HELPER_MODE", "good")
	exe := fakeLwclangd(t)
	corpus := t.TempDir()
	cache := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"warm", "--lwclangd", exe, "--corpus", corpus,
		"--cache-root", cache, "--out", filepath.Join(t.TempDir(), "r.json"),
	}, &stdout, &stderr)
	if code == 0 {
		t.Fatal("warm without workspaces directory succeeded")
	}
	if !strings.Contains(stderr.String(), "workspace") {
		t.Errorf("stderr = %q, want mention of workspace cache", stderr.String())
	}

	if err := os.MkdirAll(filepath.Join(cache, "lwclangd", "workspaces"), 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "warm.json")
	code = run([]string{
		"warm", "--lwclangd", exe, "--corpus", corpus,
		"--cache-root", cache, "--out", out,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("warm run exit=%d stderr=%s", code, stderr.String())
	}
	doc := readReportJSON(t, out)
	if doc["mode"] != "warm" {
		t.Errorf("mode = %v, want warm", doc["mode"])
	}
}

func TestColdErrors(t *testing.T) {
	corpus := t.TempDir()
	for _, tc := range []struct {
		mode string
		want string
	}{
		{"badjson", "JSON"},
		{"exit1", "boom"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("LW_BENCH_HELPER_MODE", tc.mode)
			exe := fakeLwclangd(t)
			cache := filepath.Join(t.TempDir(), "cache")
			var stdout, stderr bytes.Buffer
			code := run([]string{
				"cold", "--lwclangd", exe, "--corpus", corpus,
				"--cache-root", cache, "--out", filepath.Join(t.TempDir(), "r.json"),
			}, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("cold with helper mode %s succeeded", tc.mode)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}
}

func TestQueryEndToEnd(t *testing.T) {
	t.Setenv("LW_BENCH_HELPER_MODE", "good")
	exe := fakeLwclangd(t)
	corpus := t.TempDir()
	writeCorpusFile(t, corpus, "src/a.c", "int alpha(int a) { return a; }\n\nint beta(int b) {\n    return b;\n}\n")
	cache := t.TempDir()
	out := filepath.Join(t.TempDir(), "query.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"query",
		"--lwclangd", exe,
		"--corpus", corpus,
		"--cache-root", cache,
		"--out", out,
		"--requests", "10",
		"--timeout", "30s",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("query exit=%d stderr=%s", code, stderr.String())
	}
	doc := readReportJSON(t, out)
	if doc["mode"] != "query" {
		t.Errorf("mode = %v, want query", doc["mode"])
	}
	if summaryNumber(t, doc, "errors") != 0 {
		t.Errorf("summary.errors = %v, want 0", summaryNumber(t, doc, "errors"))
	}
	if summaryNumber(t, doc, "empty_results") != 0 {
		t.Errorf("summary.empty_results = %v, want 0", summaryNumber(t, doc, "empty_results"))
	}
	if summaryNumber(t, doc, "rss_before_kb") <= 0 || summaryNumber(t, doc, "rss_after_kb") <= 0 {
		t.Errorf("rss before/after = %v/%v, want > 0",
			summaryNumber(t, doc, "rss_before_kb"), summaryNumber(t, doc, "rss_after_kb"))
	}
	summary := doc["summary"].(map[string]any)
	lat, ok := summary["latency_ms"].(map[string]any)
	if !ok {
		t.Fatalf("summary.latency_ms missing: %v", summary)
	}
	for _, key := range []string{"p50", "p95", "max", "mean"} {
		if _, ok := lat[key].(float64); !ok {
			t.Errorf("latency_ms.%s = %v, want number", key, lat[key])
		}
	}
	runs := doc["runs"].([]any)
	run := runs[0].(map[string]any)
	latencies, ok := run["latencies_ms"].([]any)
	if !ok || len(latencies) != 10 {
		t.Fatalf("runs[0].latencies_ms = %v, want 10 entries", run["latencies_ms"])
	}
}

func TestSoakEndToEnd(t *testing.T) {
	t.Setenv("LW_BENCH_HELPER_MODE", "good")
	exe := fakeLwclangd(t)
	corpus := t.TempDir()
	writeCorpusFile(t, corpus, "src/a.c", "int alpha(int a) { return a; }\n\nint beta(int b) {\n    return b;\n}\n")
	cache := t.TempDir()
	out := filepath.Join(t.TempDir(), "soak.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"soak",
		"--lwclangd", exe,
		"--corpus", corpus,
		"--cache-root", cache,
		"--out", out,
		"--duration", "2s",
		"--interval", "500ms",
		"--qps", "5",
		"--timeout", "30s",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("soak exit=%d stderr=%s", code, stderr.String())
	}
	doc := readReportJSON(t, out)
	if doc["mode"] != "soak" {
		t.Errorf("mode = %v, want soak", doc["mode"])
	}
	summary := doc["summary"].(map[string]any)
	samples, ok := summary["samples"].([]any)
	if !ok || len(samples) < 2 {
		t.Fatalf("summary.samples = %v, want at least 2", summary["samples"])
	}
	for _, raw := range samples {
		s := raw.(map[string]any)
		for _, key := range []string{"t_s", "rss_kb", "hwm_kb"} {
			if _, ok := s[key].(float64); !ok {
				t.Errorf("sample missing numeric %q: %v", key, s)
			}
		}
	}
	if summaryNumber(t, doc, "baseline_rss_kb") <= 0 {
		t.Errorf("baseline_rss_kb = %v, want > 0", summaryNumber(t, doc, "baseline_rss_kb"))
	}
	if summaryNumber(t, doc, "last_rss_kb") <= 0 || summaryNumber(t, doc, "peak_rss_kb") <= 0 {
		t.Errorf("last/peak rss = %v/%v, want > 0",
			summaryNumber(t, doc, "last_rss_kb"), summaryNumber(t, doc, "peak_rss_kb"))
	}
	if summaryNumber(t, doc, "requests") <= 0 {
		t.Errorf("requests = %v, want > 0", summaryNumber(t, doc, "requests"))
	}
	if summaryNumber(t, doc, "errors") != 0 {
		t.Errorf("errors = %v, want 0", summaryNumber(t, doc, "errors"))
	}
	verdict, _ := summary["verdict"].(string)
	if verdict != "stable" && verdict != "growing" {
		t.Errorf("verdict = %q, want stable or growing", verdict)
	}
	if _, ok := summary["slope_kb_per_hour"].(float64); !ok {
		t.Errorf("slope_kb_per_hour = %v, want number", summary["slope_kb_per_hour"])
	}
	if _, ok := summary["latency_ms"].(map[string]any); !ok {
		t.Errorf("latency_ms = %v, want object", summary["latency_ms"])
	}
}
