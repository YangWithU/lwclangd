package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lwclangd/internal/model"
)

func TestFSWatcherSmoke(t *testing.T) {
	dir := t.TempDir()
	fw, err := NewFSWatcher()
	if err != nil {
		t.Skipf("fsnotify unavailable: %v", err)
	}
	t.Cleanup(func() { _ = fw.Close() })
	if err := fw.Add(dir); err != nil {
		t.Fatalf("Add: %v", err)
	}
	path := filepath.Join(dir, "smoke.c")
	if err := os.WriteFile(path, []byte("int smoke;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-fw.Events():
			if !ok {
				t.Fatal("events channel closed")
			}
			if filepath.Clean(ev.Path) == filepath.Clean(path) {
				return
			}
		case err := <-fw.Errors():
			t.Fatalf("watcher error: %v", err)
		case <-deadline:
			t.Fatal("timed out waiting for fsnotify event")
		}
	}
}

func TestWorkspaceRealFSNotifySmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real fsnotify smoke in short mode")
	}
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	fw, err := NewFSWatcher()
	if err != nil {
		t.Skipf("fsnotify unavailable: %v", err)
	}
	store := newFakeStore()
	pipeline := newFakePipeline()
	pipeline.store = store
	ws := New(testConfig(root), store, pipeline, fw, nil)
	ch := make(chan model.IndexRequest, 16)
	pipeline.onSubmit = func(req model.IndexRequest) { ch <- req }

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- ws.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = ws.Close()
	})

	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for initial scan submit")
	}
	b := filepath.Join(root, "b.c")
	writeFile(t, b, "int b;\n")
	deadline := time.After(5 * time.Second)
	for {
		select {
		case req := <-ch:
			if req.Path == b {
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for watcher-driven submit")
		}
	}
}
