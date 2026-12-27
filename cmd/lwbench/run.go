package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// stderrSummary trims child stderr and keeps only its tail so error messages
// stay readable.
func stderrSummary(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "stderr: (empty)"
	}
	const max = 2000
	if len(s) > max {
		s = "..." + s[len(s)-max:]
	}
	return "stderr: " + s
}

// resolveCorpus verifies that opts.corpus exists and returns its absolute path.
func resolveCorpus(corpus string) (string, error) {
	abs, err := filepath.Abs(corpus)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("corpus %s: %w", corpus, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("corpus %s is not a directory", corpus)
	}
	return abs, nil
}

// runIndex implements the cold and warm modes.
func runIndex(ctx context.Context, opts options, stdout, stderr io.Writer) error {
	if err := checkPlatform(); err != nil {
		return err
	}
	corpus, err := resolveCorpus(opts.corpus)
	if err != nil {
		return err
	}
	cacheRoot := opts.cacheRoot
	if cacheRoot == "" {
		dir, err := os.MkdirTemp("", "lwbench-cache-*")
		if err != nil {
			return fmt.Errorf("create temporary cache root: %w", err)
		}
		defer os.RemoveAll(dir)
		cacheRoot = dir
	} else {
		cacheRoot, err = filepath.Abs(cacheRoot)
		if err != nil {
			return err
		}
	}
	workspacesDir := filepath.Join(cacheRoot, "lwclangd", "workspaces")
	switch opts.cmd {
	case "cold":
		if err := ensureColdCacheRoot(cacheRoot); err != nil {
			return err
		}
	case "warm":
		info, err := os.Stat(workspacesDir)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("warm requires an existing cache workspace directory: %s", workspacesDir)
		}
	}
	started := time.Now()
	runs := make([]map[string]any, 0, opts.repeat)
	for i := 0; i < opts.repeat; i++ {
		if opts.cmd == "cold" {
			if err := clearDirContents(cacheRoot); err != nil {
				return fmt.Errorf("clear cache root: %w", err)
			}
		}
		run, err := measureIndexRun(ctx, opts, corpus, cacheRoot, i+1)
		if err != nil {
			return fmt.Errorf("run %d: %w", i+1, err)
		}
		runs = append(runs, run)
		_, _ = fmt.Fprintf(stderr, "lwbench: %s run %d/%d wall_ms=%v peak_rss_kb=%v index_db_bytes=%v\n",
			opts.cmd, i+1, opts.repeat, run["wall_ms"], run["peak_rss_kb"], run["index_db_bytes"])
	}
	summary := summarizeRuns(runs)
	rep, err := buildReport(opts, opts.cmd, started, runs, summary)
	if err != nil {
		return err
	}
	if err := writeReport(opts.out, rep); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "report=%s\n", opts.out)
	return nil
}

// ensureColdCacheRoot accepts a missing path or an existing empty directory.
func ensureColdCacheRoot(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return os.MkdirAll(dir, 0o755)
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("cache root %s is not a directory", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("cold requires an empty cache root: %s is not empty", dir)
	}
	return nil
}

// clearDirContents removes every entry inside dir while keeping dir itself.
func clearDirContents(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// measureIndexRun runs one `lwclangd index --json` invocation and collects the
// measured fields merged with the JSON summary printed by the child.
func measureIndexRun(ctx context.Context, opts options, corpus, cacheRoot string, seq int) (map[string]any, error) {
	name, args, err := wrapCommand(opts.lwclangd, []string{"index", "--json"}, opts.cpus)
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.Dir = corpus
	cmd.Env = childEnv(cacheRoot, opts.gomaxprocs, nil)
	var stdoutBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	stderrBuf := newLimitedBuffer(64 << 10)
	cmd.Stderr = stderrBuf

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", opts.lwclangd, err)
	}
	pid := cmd.Process.Pid
	stopPoll := make(chan struct{})
	polled := make(chan int64, 1)
	go func() {
		var maxHWM int64
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		sample := func() {
			st, err := readProcStatus(pid)
			if err != nil {
				return
			}
			if st.HWMKB > maxHWM {
				maxHWM = st.HWMKB
			}
		}
		sample()
		for {
			select {
			case <-stopPoll:
				sample()
				polled <- maxHWM
				return
			case <-ticker.C:
				sample()
			}
		}
	}()
	waitErr := cmd.Wait()
	wallMS := time.Since(start).Milliseconds()
	close(stopPoll)
	polledHWM := <-polled

	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("timed out after %s: %s", opts.timeout, stderrSummary(stderrBuf.String()))
	}
	if waitErr != nil {
		return nil, fmt.Errorf("lwclangd index failed: %v: %s", waitErr, stderrSummary(stderrBuf.String()))
	}

	var cpuMS int64
	if cmd.ProcessState != nil {
		cpuMS = (cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()).Milliseconds()
	}

	rawOut := bytes.TrimSpace(stdoutBuf.Bytes())
	if len(rawOut) == 0 {
		return nil, fmt.Errorf("lwclangd index --json printed no output: %s", stderrSummary(stderrBuf.String()))
	}
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(rawOut))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil || obj == nil {
		if err == nil {
			err = errors.New("not a JSON object")
		}
		return nil, fmt.Errorf("lwclangd index --json output is not a JSON object: %v: %s", err, stderrSummary(stderrBuf.String()))
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("lwclangd index --json output has trailing data: %s", stderrSummary(stderrBuf.String()))
	}

	peak := polledHWM
	if v, ok := toFloat64(obj["peak_rss_kb"]); ok && int64(v) > peak {
		peak = int64(v)
	}
	dbBytes, err := indexDBBytes(cacheRoot)
	if err != nil {
		return nil, err
	}

	run := make(map[string]any, len(obj)+5)
	for k, v := range obj {
		run[k] = v
	}
	run["run"] = seq
	run["wall_ms"] = wallMS
	run["cpu_ms"] = cpuMS
	run["peak_rss_kb"] = peak
	run["index_db_bytes"] = dbBytes
	return run, nil
}

// indexDBBytes sums the sizes of <cacheRoot>/lwclangd/workspaces/*/index.db.
func indexDBBytes(cacheRoot string) (int64, error) {
	matches, err := filepath.Glob(filepath.Join(cacheRoot, "lwclangd", "workspaces", "*", "index.db"))
	if err != nil {
		return 0, err
	}
	var total int64
	for _, path := range matches {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		total += info.Size()
	}
	return total, nil
}
