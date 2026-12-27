package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeReportFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func TestCompareReports(t *testing.T) {
	dir := t.TempDir()
	base := writeReportFile(t, dir, "base.json", `{
		"schema": 1,
		"summary": {
			"wall_ms": 1000,
			"symbols": 100,
			"zero": 0,
			"only_base": 5,
			"latency_ms": {"p50": 10, "p95": 20},
			"verdict": "stable"
		}
	}`)
	newer := writeReportFile(t, dir, "new.json", `{
		"schema": 1,
		"summary": {
			"wall_ms": 500,
			"symbols": 120,
			"zero": 3,
			"only_new": 7,
			"latency_ms": {"p50": 8, "p95": 25},
			"verdict": "stable"
		}
	}`)
	var out bytes.Buffer
	if err := compareReports(base, newer, &out); err != nil {
		t.Fatalf("compareReports: %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"wall_ms  1000.00 → 500.00 (-50.00%)",
		"symbols  100.00 → 120.00 (+20.00%)",
		"zero  0.00 → 3.00 (n/a)",
		"latency_ms.p50  10.00 → 8.00 (-20.00%)",
		"latency_ms.p95  20.00 → 25.00 (+25.00%)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("compare output missing %q\nfull output:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"only_base", "only_new", "verdict"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("compare output must not contain %q\n%s", unwanted, text)
		}
	}
	if !strings.Contains(text, "base → new (Δ%)") {
		t.Errorf("compare output missing header:\n%s", text)
	}
}

func TestCompareReportsMissingFile(t *testing.T) {
	var out bytes.Buffer
	if err := compareReports(filepath.Join(t.TempDir(), "missing.json"), "x.json", &out); err == nil {
		t.Error("compareReports missing file succeeded")
	}
}
