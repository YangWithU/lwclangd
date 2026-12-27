package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"lwclangd/internal/config"
	"lwclangd/internal/index/sqlite"
	"lwclangd/internal/indexer"
	"lwclangd/internal/model"
	"lwclangd/internal/workspace"
)

// writeConvergenceFixture writes a small tree where sorted scan order stores
// includers before their headers, so deferred include convergence has real
// work to do. jobs = 1 keeps the order deterministic.
func writeConvergenceFixture(t *testing.T, dir, cacheDir string) {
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

func TestRunIndexConvergesIncludesToM1Baseline(t *testing.T) {
	ctx := context.Background()

	// M1 baseline: scan with deferred convergence off so the immediate batch
	// hook resolves include edges.
	dirM1 := t.TempDir()
	writeConvergenceFixture(t, dirM1, filepath.Join(dirM1, ".lwcache"))
	var stderr bytes.Buffer
	env, err := newIndexEnv(ctx, Args{CWD: dirM1, Stderr: &stderr})
	if err != nil {
		t.Fatalf("newIndexEnv: %v (stderr=%s)", err, stderr.String())
	}
	t.Cleanup(env.close)
	if err := env.ws.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	waitIncludeIndexIdle(t, env.ws)
	baseline, err := env.store.Status(ctx)
	if err != nil {
		t.Fatalf("store.Status: %v", err)
	}
	if baseline.IncludesTotal < 2 {
		t.Fatalf("fixture IncludesTotal = %d, want at least 2", baseline.IncludesTotal)
	}
	if baseline.IncludesUnresolved != 0 {
		t.Fatalf("M1 baseline IncludesUnresolved = %d, want 0", baseline.IncludesUnresolved)
	}

	// runIndex goes through the deferred convergence loop.
	dirIndex := t.TempDir()
	writeConvergenceFixture(t, dirIndex, filepath.Join(dirIndex, ".lwcache"))
	var stdout bytes.Buffer
	code, err := Run(ctx, Args{
		Subcommand: SubcommandIndex,
		CWD:        dirIndex,
		JSONOutput: true,
		Stdout:     &stdout,
		Stderr:     &bytes.Buffer{},
	})
	if err != nil || code != 0 {
		t.Fatalf("index: code=%d err=%v", code, err)
	}
	var got map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &got); err != nil {
		t.Fatalf("decode index summary: %v (out=%q)", err, stdout.String())
	}
	if unresolved, _ := got["includes_unresolved"].(float64); int64(unresolved) != baseline.IncludesUnresolved {
		t.Fatalf("index includes_unresolved = %v, want %d", got["includes_unresolved"], baseline.IncludesUnresolved)
	}
	if total, _ := got["includes_total"].(float64); int64(total) != baseline.IncludesTotal {
		t.Fatalf("index includes_total = %v, want %d", got["includes_total"], baseline.IncludesTotal)
	}
	if indexed, _ := got["indexed_files"].(float64); int(indexed) != baseline.IndexedFiles {
		t.Fatalf("index indexed_files = %v, want %d", got["indexed_files"], baseline.IndexedFiles)
	}
	if symbols, _ := got["symbols"].(float64); int64(symbols) != baseline.Symbols {
		t.Fatalf("index symbols = %v, want %d", got["symbols"], baseline.Symbols)
	}
}

type stubWorkspacePipeline struct{}

func (stubWorkspacePipeline) Submit(context.Context, model.IndexRequest) error       { return nil }
func (stubWorkspacePipeline) IndexContent(context.Context, model.IndexRequest) error { return nil }
func (stubWorkspacePipeline) DeleteFile(context.Context, model.FileID) error         { return nil }
func (stubWorkspacePipeline) Status() model.PipelineStatus                           { return model.PipelineStatus{} }

func TestStoredBatchConsumesIncludeWaitingWhileDeferred(t *testing.T) {
	root := t.TempDir()
	paths := make([]string, 0, 5)
	for _, name := range []string{"a.c", "b.c", "c.c", "d.c", "e.c"} {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte("int x;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := config.Default()
	cfg.ConfigDir = root
	cfg.Roots[0].Path = root
	ws := workspace.New(cfg, store, stubWorkspacePipeline{}, nil, systemClock{})
	t.Cleanup(func() { _ = ws.Close() })

	ctx := context.Background()
	ws.SetDeferIncludeConvergence(true)
	if err := ws.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	resolver := &resolverAdapter{}
	resolver.set(ws)
	files := make([]indexer.StoredFile, 0, len(paths))
	for _, p := range paths {
		files = append(files, indexer.StoredFile{Path: p, Created: true})
	}
	resolver.StoredBatch(ctx, files)
	for _, p := range paths {
		if ws.TakeIncludeWaiting(p) {
			t.Fatalf("TakeIncludeWaiting(%s) = true after StoredBatch, waiting mark leaked", p)
		}
	}
	if !ws.Status().PendingIncludeConvergence {
		t.Fatal("StoredBatch in deferred mode did not mark include convergence pending")
	}
}
