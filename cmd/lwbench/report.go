package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const reportSchema = 1

// report is the top-level JSON document written by every lwbench mode.
type report struct {
	Schema          int            `json:"schema"`
	Mode            string         `json:"mode"`
	Label           string         `json:"label"`
	StartedAt       string         `json:"started_at"`
	LwclangdVersion string         `json:"lwclangd_version"`
	Commit          string         `json:"commit"`
	GoVersion       string         `json:"go_version"`
	OS              string         `json:"os"`
	Arch            string         `json:"arch"`
	Corpus          corpusInfo     `json:"corpus"`
	Env             envInfo        `json:"env"`
	Runs            any            `json:"runs"`
	Summary         map[string]any `json:"summary"`
}

type corpusInfo struct {
	Path     string `json:"path"`
	Files    int    `json:"files"`
	Manifest any    `json:"manifest"`
}

type envInfo struct {
	GOMAXPROCS int    `json:"gomaxprocs"`
	CPUs       string `json:"cpus"`
}

// defaultOutPath returns bench-results/<mode>-<UTC timestamp>.json.
func defaultOutPath(mode string, now time.Time) string {
	name := fmt.Sprintf("%s-%s.json", mode, now.UTC().Format("20060102T150405Z"))
	return filepath.Join("bench-results", name)
}

// buildReport fills the common report fields shared by all modes.
func buildReport(opts options, mode string, started time.Time, runs any, summary map[string]any) (report, error) {
	corpusPath := opts.corpus
	if abs, err := filepath.Abs(corpusPath); err == nil {
		corpusPath = abs
	}
	var manifest any
	if opts.corpusManifest != "" {
		data, err := os.ReadFile(opts.corpusManifest)
		if err != nil {
			return report{}, fmt.Errorf("read corpus manifest: %w", err)
		}
		trimmed := bytes.TrimSpace(data)
		if !json.Valid(trimmed) {
			return report{}, fmt.Errorf("corpus manifest %s is not valid JSON", opts.corpusManifest)
		}
		manifest = json.RawMessage(trimmed)
	}
	if summary == nil {
		summary = map[string]any{}
	}
	return report{
		Schema:          reportSchema,
		Mode:            mode,
		Label:           opts.label,
		StartedAt:       started.UTC().Format(time.RFC3339),
		LwclangdVersion: detectVersion(opts.lwclangd),
		Commit:          detectCommit(corpusPath),
		GoVersion:       runtime.Version(),
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		Corpus: corpusInfo{
			Path:     corpusPath,
			Files:    countCorpusFiles(corpusPath),
			Manifest: manifest,
		},
		Env: envInfo{
			GOMAXPROCS: opts.gomaxprocs,
			CPUs:       opts.cpus,
		},
		Runs:    runs,
		Summary: summary,
	}, nil
}

// writeReport creates the parent directory if needed and writes the report as
// indented JSON.
func writeReport(path string, rep report) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create report directory: %w", err)
		}
	}
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write report %s: %w", path, err)
	}
	return nil
}

// detectVersion runs `<lwclangd> version` and returns its trimmed stdout, or
// the empty string when the binary cannot be executed.
func detectVersion(lwclangd string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, lwclangd, "version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// detectCommit returns the short HEAD commit of the repository containing
// corpus, or the empty string when git cannot resolve it.
func detectCommit(corpus string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", corpus, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// countCorpusFiles counts .c and .h files under corpus, skipping .git.
func countCorpusFiles(corpus string) int {
	count := 0
	_ = filepath.WalkDir(corpus, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		ext := filepath.Ext(path)
		if ext == ".c" || ext == ".h" {
			count++
		}
		return nil
	})
	return count
}

// compareReports reads two report JSON files and prints a table of the common
// numeric metrics found in their summary objects. Nested numeric maps (for
// example latency_ms.p50) are flattened with dot-separated keys. A zero base
// value prints "n/a" instead of dividing by zero.
func compareReports(basePath, newPath string, out io.Writer) error {
	baseSummary, err := readReportSummary(basePath)
	if err != nil {
		return err
	}
	newSummary, err := readReportSummary(newPath)
	if err != nil {
		return err
	}
	base := flattenSummary(baseSummary)
	newValues := flattenSummary(newSummary)
	keys := make([]string, 0, len(base))
	for key := range base {
		if _, ok := newValues[key]; ok {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	_, _ = fmt.Fprintln(out, "metric  base → new (Δ%)")
	for _, key := range keys {
		b := base[key]
		n := newValues[key]
		delta := "n/a"
		if b != 0 {
			delta = fmt.Sprintf("%+.2f%%", (n-b)/b*100)
		}
		_, _ = fmt.Fprintf(out, "%s  %.2f → %.2f (%s)\n", key, b, n, delta)
	}
	return nil
}

func readReportSummary(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read report %s: %w", path, err)
	}
	var doc struct {
		Summary map[string]any `json:"summary"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("parse report %s: %w", path, err)
	}
	if doc.Summary == nil {
		return map[string]any{}, nil
	}
	return doc.Summary, nil
}

// flattenSummary turns numeric summary entries into a flat map; nested maps
// use dotted keys.
func flattenSummary(summary map[string]any) map[string]float64 {
	out := make(map[string]float64)
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for key, raw := range m {
			name := key
			if prefix != "" {
				name = prefix + "." + key
			}
			if nested, ok := raw.(map[string]any); ok {
				walk(name, nested)
				continue
			}
			if f, ok := toFloat64(raw); ok {
				out[name] = f
			}
		}
	}
	walk("", summary)
	return out
}
