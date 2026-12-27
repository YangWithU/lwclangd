package main

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"
	"time"
)

func TestParseArgsDefaults(t *testing.T) {
	var stderr bytes.Buffer
	opts, err := parseArgs([]string{"cold", "--corpus", "/tmp/corpus"}, &stderr)
	if err != nil {
		t.Fatalf("parseArgs cold: %v", err)
	}
	if opts.cmd != "cold" {
		t.Errorf("cmd = %q, want cold", opts.cmd)
	}
	if opts.lwclangd != "lwclangd" {
		t.Errorf("lwclangd = %q, want lwclangd", opts.lwclangd)
	}
	if opts.timeout != 30*time.Minute {
		t.Errorf("timeout = %v, want 30m", opts.timeout)
	}
	if opts.repeat != 1 {
		t.Errorf("repeat = %d, want 1", opts.repeat)
	}
	if opts.gomaxprocs != 0 {
		t.Errorf("gomaxprocs = %d, want 0 (unset)", opts.gomaxprocs)
	}
	if !strings.HasPrefix(opts.out, "bench-results/cold-") || !strings.HasSuffix(opts.out, ".json") {
		t.Errorf("default out = %q, want bench-results/cold-<UTC>.json", opts.out)
	}

	query, err := parseArgs([]string{"query", "--corpus", "/tmp/c", "--cache-root", "/tmp/cache"}, &stderr)
	if err != nil {
		t.Fatalf("parseArgs query: %v", err)
	}
	if query.requests != 100 {
		t.Errorf("query requests = %d, want 100", query.requests)
	}
	if !strings.HasPrefix(query.out, "bench-results/query-") {
		t.Errorf("query default out = %q", query.out)
	}

	soak, err := parseArgs([]string{"soak", "--corpus", "/tmp/c", "--cache-root", "/tmp/cache"}, &stderr)
	if err != nil {
		t.Fatalf("parseArgs soak: %v", err)
	}
	if soak.duration != time.Hour || soak.interval != 15*time.Second || soak.qps != 5 {
		t.Errorf("soak defaults = duration %v interval %v qps %v", soak.duration, soak.interval, soak.qps)
	}
	if !strings.HasPrefix(soak.out, "bench-results/soak-") {
		t.Errorf("soak default out = %q", soak.out)
	}
}

func TestParseArgsCPUs(t *testing.T) {
	var stderr bytes.Buffer
	opts, err := parseArgs([]string{"cold", "--corpus", "/tmp/c", "--cpus", "0-3"}, &stderr)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if opts.gomaxprocs != 4 {
		t.Errorf("gomaxprocs from --cpus 0-3 = %d, want 4", opts.gomaxprocs)
	}
	if opts.cpus != "0-3" {
		t.Errorf("cpus = %q, want 0-3", opts.cpus)
	}

	opts, err = parseArgs([]string{"cold", "--corpus", "/tmp/c", "--cpus", "0-3", "--gomaxprocs", "2"}, &stderr)
	if err != nil {
		t.Fatalf("parseArgs explicit gomaxprocs: %v", err)
	}
	if opts.gomaxprocs != 2 {
		t.Errorf("explicit gomaxprocs = %d, want 2", opts.gomaxprocs)
	}

	if _, err := parseArgs([]string{"cold", "--corpus", "/tmp/c", "--cpus", "3-1"}, &stderr); err == nil {
		t.Error("invalid --cpus accepted")
	}
	if _, err := parseArgs([]string{"cold", "--corpus", "/tmp/c", "--gomaxprocs", "0"}, &stderr); err == nil {
		t.Error("zero --gomaxprocs accepted")
	}
}

func TestParseArgsErrors(t *testing.T) {
	var stderr bytes.Buffer
	bad := [][]string{
		{},
		{"bogus"},
		{"cold"},
		{"warm", "--corpus", "/tmp/c"},
		{"query", "--corpus", "/tmp/c"},
		{"cold", "--corpus", "/tmp/c", "--repeat", "0"},
		{"cold", "--corpus", "/tmp/c", "--timeout", "0s"},
		{"query", "--corpus", "/tmp/c", "--cache-root", "/tmp/cache", "--requests", "0"},
		{"soak", "--corpus", "/tmp/c", "--cache-root", "/tmp/cache", "--qps", "0"},
		{"soak", "--corpus", "/tmp/c", "--cache-root", "/tmp/cache", "--interval", "0s"},
		{"cold", "--corpus", "/tmp/c", "--unknown"},
		{"cold", "--corpus", "/tmp/c", "extra"},
		{"compare"},
		{"compare", "one.json"},
	}
	for _, argv := range bad {
		if _, err := parseArgs(argv, &stderr); err == nil {
			t.Errorf("parseArgs(%v) succeeded, want error", argv)
		}
	}

	if _, err := parseArgs([]string{"cold", "--help"}, &stderr); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("--help error = %v, want flag.ErrHelp", err)
	}
}

func TestParseArgsCompare(t *testing.T) {
	var stderr bytes.Buffer
	opts, err := parseArgs([]string{"compare", "base.json", "new.json"}, &stderr)
	if err != nil {
		t.Fatalf("parseArgs compare: %v", err)
	}
	if opts.cmd != "compare" || opts.compareBase != "base.json" || opts.compareNew != "new.json" {
		t.Errorf("compare opts = %+v", opts)
	}
}

func TestParseArgsOverrides(t *testing.T) {
	var stderr bytes.Buffer
	opts, err := parseArgs([]string{
		"soak",
		"--lwclangd", "/bin/true",
		"--corpus", "/tmp/c",
		"--cache-root", "/tmp/cache",
		"--corpus-manifest", "/tmp/manifest.json",
		"--cpus", "2,4-5",
		"--label", "nightly",
		"--out", "/tmp/out.json",
		"--timeout", "5m",
		"--duration", "2h",
		"--interval", "30s",
		"--qps", "2.5",
		"--heap-profile", "/tmp/heap.pprof",
	}, &stderr)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if opts.lwclangd != "/bin/true" || opts.label != "nightly" || opts.out != "/tmp/out.json" {
		t.Errorf("overrides not applied: %+v", opts)
	}
	if opts.gomaxprocs != 3 {
		t.Errorf("gomaxprocs = %d, want 3", opts.gomaxprocs)
	}
	if opts.timeout != 5*time.Minute || opts.duration != 2*time.Hour || opts.interval != 30*time.Second || opts.qps != 2.5 {
		t.Errorf("mode flags not applied: %+v", opts)
	}
	if opts.heapProfile != "/tmp/heap.pprof" || opts.corpusManifest != "/tmp/manifest.json" {
		t.Errorf("file flags not applied: %+v", opts)
	}
}
