package app_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"lwclangd/internal/app"
	"lwclangd/internal/testkit"
)

func TestIndexJSONSummary(t *testing.T) {
	dir := makeWorkspace(t)
	testkit.IsolateCache(t)

	code, err, out, errOut := runApp(t, app.Args{
		Subcommand: app.SubcommandIndex,
		CWD:        dir,
		JSONOutput: true,
	})
	if err != nil || code != 0 {
		t.Fatalf("index --json: code=%d err=%v stderr=%s", code, err, errOut)
	}
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("stdout = %q, want a single JSON line", out)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &raw); err != nil {
		t.Fatalf("stdout is not JSON: %v (out=%q)", err, out)
	}
	required := []string{
		"files", "indexed_files", "symbols", "generation",
		"failed", "failed_timeout", "failed_budget", "failed_too_large", "failed_other",
		"includes_total", "includes_unresolved", "includes_unresolved_ratio",
		"scan_limit_hits", "makefile_caveats", "last_error", "errors", "elapsed_ms",
	}
	for _, key := range required {
		if _, ok := raw[key]; !ok {
			t.Errorf("summary missing %q: %v", key, raw)
		}
	}
	if total, _ := raw["includes_total"].(float64); total <= 0 {
		t.Errorf("includes_total = %v, want > 0", raw["includes_total"])
	}
	if _, ok := raw["scan_limit_hits"].([]any); !ok {
		t.Errorf("scan_limit_hits = %T, want array", raw["scan_limit_hits"])
	}
	if _, ok := raw["makefile_caveats"].(map[string]any); !ok {
		t.Errorf("makefile_caveats = %T, want object", raw["makefile_caveats"])
	}
	if runtime.GOOS == "linux" {
		if v, ok := raw["peak_rss_kb"].(float64); !ok || v <= 0 {
			t.Errorf("peak_rss_kb = %v, want > 0 on linux", raw["peak_rss_kb"])
		}
	}
}

func TestIndexLegacyOutput(t *testing.T) {
	dir := makeWorkspace(t)
	testkit.IsolateCache(t)

	code, err, out, errOut := runApp(t, app.Args{
		Subcommand: app.SubcommandIndex,
		CWD:        dir,
	})
	if err != nil || code != 0 {
		t.Fatalf("index: code=%d err=%v stderr=%s", code, err, errOut)
	}
	re := regexp.MustCompile(`^files=\d+ symbols=\d+ generation=\d+\n$`)
	if !re.MatchString(out) {
		t.Fatalf("stdout = %q, want legacy files=/symbols=/generation= line", out)
	}
}

func TestIndexProfiles(t *testing.T) {
	dir := makeWorkspace(t)
	testkit.IsolateCache(t)
	profDir := t.TempDir()
	cpuPath := filepath.Join(profDir, "cpu.pprof")
	memPath := filepath.Join(profDir, "mem.pprof")

	code, err, out, errOut := runApp(t, app.Args{
		Subcommand: app.SubcommandIndex,
		CWD:        dir,
		JSONOutput: true,
		CPUProfile: cpuPath,
		MemProfile: memPath,
	})
	if err != nil || code != 0 {
		t.Fatalf("index with profiles: code=%d err=%v stdout=%s stderr=%s", code, err, out, errOut)
	}
	for _, p := range []string{cpuPath, memPath} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("profile %s missing: %v", p, err)
		}
		if info.Size() == 0 {
			t.Fatalf("profile %s is empty", p)
		}
	}

	// A profile that cannot be created fails the command.
	badCPU := filepath.Join(t.TempDir(), "missing", "cpu.pprof")
	code, err, _, _ = runApp(t, app.Args{
		Subcommand: app.SubcommandIndex,
		CWD:        dir,
		CPUProfile: badCPU,
	})
	if err == nil || code != 1 {
		t.Fatalf("bad cpu profile path: code=%d err=%v, want 1/error", code, err)
	}
}

func TestServeIndexSummaryNotification(t *testing.T) {
	dir := makeWorkspace(t)
	c := startServe(t, dir, "")
	initID := c.request("initialize", map[string]any{"capabilities": map[string]any{}})

	limit := time.Now().Add(30 * time.Second)
	var summary map[string]any
	gotResponse := false
	for summary == nil || !gotResponse {
		remaining := time.Until(limit)
		if remaining <= 0 {
			t.Fatal("timed out waiting for lwclangd/indexSummary")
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
		if fmt.Sprint(msg["id"]) == fmt.Sprint(initID) {
			if msg["error"] != nil {
				t.Fatalf("initialize failed: %v", msg)
			}
			gotResponse = true
		}
	}

	for _, key := range []string{"files", "indexed_files", "symbols", "generation", "failed", "includes_total", "includes_unresolved", "includes_unresolved_ratio", "scan_limit_hits", "makefile_caveats", "last_error", "errors"} {
		if _, ok := summary[key]; !ok {
			t.Errorf("indexSummary missing %q: %v", key, summary)
		}
	}
	for _, key := range []string{"elapsed_ms", "peak_rss_kb"} {
		if _, ok := summary[key]; ok {
			t.Errorf("indexSummary must omit %q: %v", key, summary)
		}
	}
	if !strings.Contains(c.stderr.String(), "indexing summary") {
		t.Errorf("stderr = %q, want indexing summary log", c.stderr.String())
	}
}
