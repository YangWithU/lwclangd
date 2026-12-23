package workspace

import (
	"context"
	"path/filepath"
	"testing"

	"lwclangd/internal/analysis"
)

func TestIncludeCompletionSearchOrder(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	main := writeFile(t, filepath.Join(root, "src", "main.c"), "int main;\n")
	writeFile(t, filepath.Join(root, "src", "local.h"), "int local;\n")
	writeFile(t, filepath.Join(root, "src", "x.h"), "int local_x;\n")
	writeFile(t, filepath.Join(inc, "x.h"), "int root_x;\n")
	writeFile(t, filepath.Join(inc, "root.h"), "int root;\n")
	writeFile(t, filepath.Join(inc, "drivers", "dma.h"), "int dma;\n")
	writeFile(t, filepath.Join(root, "include", "above.h"), "int above;\n")
	writeFile(t, filepath.Join(root, "deep", "a", "tail.h"), "int tail;\n")
	writeFile(t, filepath.Join(root, "deep", "a", "not_a_header.txt"), "text\n")

	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{inc}
	env := newTestEnv(t, cfg, false)
	mustScan(t, env.ws)
	fileID, ok := env.ws.FileID(main)
	if !ok {
		t.Fatal("main not indexed")
	}
	snap := env.ws.Snapshot()

	find := func(ctx context.Context, spelling string, angled bool) []analysis.IncludeCompletion {
		return snap.CompleteInclude(ctx, fileID, spelling, angled)
	}
	labels := func(in []analysis.IncludeCompletion) map[string][]string {
		out := make(map[string][]string)
		for _, c := range in {
			out[c.Label] = append(out[c.Label], c.Path)
		}
		return out
	}

	got := find(context.Background(), "loc", false)
	if ls := labels(got); len(ls["local.h"]) != 1 {
		t.Fatalf("quoted local = %+v", got)
	}
	if got := find(context.Background(), "loc", true); len(got) != 0 {
		t.Fatalf("angled must not search current dir: %+v", got)
	}
	if got := find(context.Background(), "root", false); len(got) == 0 {
		t.Fatal("include root header not found")
	}
	dup := find(context.Background(), "x", false)
	if len(labels(dup)["x.h"]) != 2 {
		t.Fatalf("ambiguous x.h = %+v, want current dir and include root", dup)
	}
	sub := find(context.Background(), "drivers/", false)
	if ls := labels(sub); len(ls["drivers/dma.h"]) != 1 {
		t.Fatalf("subdirectory completion = %+v", sub)
	}
	above := find(context.Background(), "above", false)
	if ls := labels(above); len(ls["above.h"]) != 1 {
		t.Fatalf("above include completion = %+v", above)
	}
	tail := find(context.Background(), "tail", false)
	if ls := labels(tail); len(ls["tail.h"]) != 1 {
		t.Fatalf("tail completion = %+v", tail)
	}
	if ls := labels(find(context.Background(), "a/tail", false)); len(ls["a/tail.h"]) != 1 {
		t.Fatalf("scoped tail completion = %+v", find(context.Background(), "a/tail", false))
	}
	if len(find(context.Background(), "not_a_header", false)) != 0 {
		t.Fatal("non-header file listed")
	}

	// The directory listing cache is populated and reused.
	env.ws.cacheMu.Lock()
	cached := len(env.ws.incCache)
	env.ws.cacheMu.Unlock()
	if cached == 0 {
		t.Fatal("include directory cache was not populated")
	}
	// A canceled context returns no candidates.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := find(ctx, "loc", false); len(got) != 0 {
		t.Fatalf("cancelled completion returned %+v", got)
	}
}
