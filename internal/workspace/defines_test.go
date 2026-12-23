package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"lwclangd/internal/model"
)

// TestDefinesFlowToIndexRequests verifies that .toml root defines and
// compile_commands -D flags reach the index pipeline as per-file
// IndexRequest.Defines (the extraction injection channel).
func TestDefinesFlowToIndexRequests(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.c")
	if err := os.WriteFile(src, []byte("int x;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(dir)
	// Root defines in .toml form (no -D prefix, validated NAME or NAME=BODY).
	cfg.Roots[0].Defines = []string{"HSE_VALUE=8000000", "USE_HAL"}
	env := newTestEnv(t, cfg, false)
	if err := env.ws.UpdateConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if err := env.ws.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(env.pipeline.submits) == 0 {
		t.Fatal("no submissions")
	}
	for _, req := range env.pipeline.submits {
		if req.Path != src {
			continue
		}
		foundHSE, foundHAL := false, false
		for _, d := range req.Defines {
			switch d {
			case "HSE_VALUE=8000000":
				foundHSE = true
			case "USE_HAL":
				foundHAL = true
			}
		}
		if !foundHSE || !foundHAL {
			t.Fatalf("request defines = %v, want HSE_VALUE=8000000 and USE_HAL", req.Defines)
		}
		return
	}
	t.Fatalf("no submit for %s", src)
}

// TestDefinesFlowToOverlayFacts verifies that effective defines reach the
// overlay FactsFor request (opened-file extraction injection).
func TestDefinesFlowToOverlayFacts(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.c")
	if err := os.WriteFile(src, []byte("int x;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(dir)
	cfg.Roots[0].Defines = []string{"TOOLCHAIN_GCC"}
	env := newTestEnv(t, cfg, true)
	var reqs []model.IndexRequest
	env.facts.factsFn = func(req model.IndexRequest) (model.FileFacts, error) {
		reqs = append(reqs, req)
		return defaultOverlayFacts(req), nil
	}
	if err := env.ws.UpdateConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if err := env.ws.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if err := env.ws.DidOpen(ctx, src, []byte("int y;\n"), 1); err != nil {
		t.Fatalf("DidOpen: %v", err)
	}
	if len(reqs) == 0 {
		t.Fatal("no FactsFor requests")
	}
	found := false
	for _, d := range reqs[len(reqs)-1].Defines {
		if d == "TOOLCHAIN_GCC" {
			found = true
		}
	}
	if !found {
		t.Fatalf("overlay request defines = %v, want TOOLCHAIN_GCC", reqs[len(reqs)-1].Defines)
	}
}
