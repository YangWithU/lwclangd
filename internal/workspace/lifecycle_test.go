package workspace

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"lwclangd/internal/model"
)

func waitSubmit(t *testing.T, ch <-chan model.IndexRequest, timeout time.Duration) model.IndexRequest {
	t.Helper()
	select {
	case req := <-ch:
		return req
	case <-time.After(timeout):
		t.Fatal("timed out waiting for pipeline submit")
		return model.IndexRequest{}
	}
}

func TestRunInitialScanAndClose(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	env := newTestEnv(t, testConfig(root), false)
	ch := make(chan model.IndexRequest, 8)
	env.pipeline.onSubmit = func(req model.IndexRequest) { ch <- req }
	errCh := make(chan error, 1)
	go func() { errCh <- env.ws.Run(context.Background()) }()

	req := waitSubmit(t, ch, 2*time.Second)
	if req.Path != filepath.Join(root, "a.c") {
		t.Fatalf("initial submit path = %s", req.Path)
	}
	if err := env.ws.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run after Close = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after Close")
	}
	if err := env.ws.DidChange(context.Background(), filepath.Join(root, "a.c"), []byte("x"), 2); !errors.Is(err, ErrClosed) {
		t.Fatalf("DidChange after Close = %v", err)
	}
}

func TestRunContextCancel(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	env := newTestEnv(t, testConfig(root), false)
	ch := make(chan model.IndexRequest, 8)
	env.pipeline.onSubmit = func(req model.IndexRequest) { ch <- req }
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- env.ws.Run(ctx) }()
	waitSubmit(t, ch, 2*time.Second)
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run after cancel = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestRunProcessesWatcherEvents(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	store := newFakeStore()
	watcher := newFakeWatcher()
	pipeline := newFakePipeline()
	pipeline.store = store
	// Use the real clock here so the Run loop's debounce timer drives event
	// processing without a concurrent test-side Tick.
	ws := New(testConfig(root), store, pipeline, watcher, nil)
	t.Cleanup(func() { _ = ws.Close() })
	ch := make(chan model.IndexRequest, 8)
	pipeline.onSubmit = func(req model.IndexRequest) { ch <- req }
	errCh := make(chan error, 1)
	go func() { errCh <- ws.Run(context.Background()) }()
	waitSubmit(t, ch, 2*time.Second)

	b := writeFile(t, filepath.Join(root, "b.c"), "int b;\n")
	watcher.emit(Event{Path: b, Kind: EventCreate})
	req := waitSubmit(t, ch, 2*time.Second)
	if req.Path != b {
		t.Fatalf("event submit path = %s, want %s", req.Path, b)
	}
	if err := ws.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-errCh:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit")
	}
}

func TestConcurrentSnapshotAndOverlayUpdates(t *testing.T) {
	root := t.TempDir()
	a := writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	writeFile(t, filepath.Join(root, "b.c"), "int b;\n")
	env := newTestEnv(t, testConfig(root), true)
	ctx := context.Background()
	mustScan(t, env.ws)
	if err := env.ws.DidOpen(ctx, a, []byte("int a;\n"), 1); err != nil {
		t.Fatal(err)
	}
	idA := model.ComputeFileID(PathKey(a))

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			_ = env.ws.DidChange(ctx, a, []byte("int a;\n"), i+2)
			env.clock.Advance(5 * time.Millisecond)
			_ = env.ws.Tick(ctx)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			snap := env.ws.Snapshot()
			_, _ = snap.File(idA)
			_, _ = snap.Overlay(idA)
			_ = snap.SymbolsByName(model.NameSpaceOrdinary, "overlay_local")
			_ = snap.AllFileIDs()
			_, _ = snap.HeaderContext(idA)
			_ = snap.Generation()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			p := writeFile(t, filepath.Join(root, "tmp"+itoa(i)+".c"), "int t;\n")
			_ = env.ws.DidChangeWatchedFiles(ctx, []Event{{Path: p, Kind: EventCreate}})
			env.clock.Advance(10 * time.Millisecond)
			_ = env.ws.Tick(ctx)
		}
	}()
	wg.Wait()
	_ = env.ws.Close()
}
