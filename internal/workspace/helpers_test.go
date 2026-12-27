package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"lwclangd/internal/config"
	"lwclangd/internal/model"
)

func testConfig(root string) *config.Config {
	return &config.Config{
		Index: config.IndexConfig{Exclude: config.DefaultExclude()},
		Roots: []model.Root{{
			Name:     config.DefaultRootName,
			Path:     root,
			Kind:     model.RootWorkspace,
			Priority: config.DefaultWorkspacePriority,
		}},
		Workspace: config.WorkspaceConfig{
			HeaderLanguage: config.HeaderLanguageAuto,
			Encoding:       config.EncodingAuto,
			MemoryLimitMB:  config.DefaultMemoryLimitMB,
		},
		ConfigDir: root,
	}
}

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func writeBytes(t *testing.T, path string, content []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

type testEnv struct {
	ws       *Workspace
	store    *fakeStore
	pipeline *fakePipeline
	facts    *fakeFactsPipeline
	watcher  *fakeWatcher
	clock    *fakeClock
	root     string
}

func newTestEnv(t *testing.T, cfg *config.Config, facts bool) *testEnv {
	return newTestEnvWithOptions(t, cfg, facts)
}

func newTestEnvWithOptions(t *testing.T, cfg *config.Config, facts bool, opts ...Option) *testEnv {
	t.Helper()
	store := newFakeStore()
	watcher := newFakeWatcher()
	clock := newFakeClock()
	var pipeline *fakePipeline
	var ws *Workspace
	var factsP *fakeFactsPipeline
	if facts {
		factsP = newFakeFactsPipeline()
		pipeline = factsP.fakePipeline
		ws = New(cfg, store, factsP, watcher, clock, opts...)
	} else {
		pipeline = newFakePipeline()
		ws = New(cfg, store, pipeline, watcher, clock, opts...)
	}
	pipeline.store = store
	t.Cleanup(func() {
		_ = ws.Close()
		_ = store.Close()
	})
	return &testEnv{ws: ws, store: store, pipeline: pipeline, facts: factsP, watcher: watcher, clock: clock}
}

func mustScan(t *testing.T, ws *Workspace) {
	t.Helper()
	if err := ws.Scan(context.Background()); err != nil {
		t.Fatalf("Scan: %v", err)
	}
}

func mustResolve(t *testing.T, ws *Workspace, facts *model.FileFacts) {
	t.Helper()
	if err := ws.ResolveIncludes(context.Background(), facts); err != nil {
		t.Fatalf("ResolveIncludes: %v", err)
	}
}
