package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lwclangd/internal/model"
)

func tickAfter(t *testing.T, env *testEnv, d time.Duration) {
	t.Helper()
	env.clock.Advance(d)
	if err := env.ws.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
}

func TestWatcherPerDirectoryWatchAndFileEvents(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	a := writeFile(t, filepath.Join(sub, "a.c"), "int a;\n")
	env := newTestEnv(t, testConfig(root), false)
	mustScan(t, env.ws)

	dirs := env.watcher.dirsSnapshot()
	want := map[string]bool{filepath.Clean(root): true, filepath.Clean(sub): true}
	for _, d := range dirs {
		if want[d] {
			delete(want, d)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing watched dirs %v (got %v)", want, dirs)
	}
	env.pipeline.resetCounts()

	// Create a new file and emit duplicate events.
	b := writeFile(t, filepath.Join(sub, "b.c"), "int b;\n")
	env.watcher.emit(Event{Path: b, Kind: EventCreate})
	env.watcher.emit(Event{Path: b, Kind: EventWrite})
	tickAfter(t, env, 50*time.Millisecond)
	if env.pipeline.submitCount() != 1 {
		t.Fatalf("new file submits = %d, want 1 (coalesced)", env.pipeline.submitCount())
	}
	if st := env.ws.Status(); st.Updates.Added != 1 || st.Updates.Changed != 0 {
		t.Fatalf("updates = %+v", st.Updates)
	}

	// Modify the file: one re-submit.
	writeFile(t, b, "int b2;\n")
	env.watcher.emit(Event{Path: b, Kind: EventWrite})
	tickAfter(t, env, 50*time.Millisecond)
	if env.pipeline.submitCount() != 2 {
		t.Fatalf("modify submits = %d, want 2", env.pipeline.submitCount())
	}
	if st := env.ws.Status(); st.Updates.Changed != 1 {
		t.Fatalf("Changed = %d, want 1", st.Updates.Changed)
	}

	// Create+delete cancel produces no calls.
	c := filepath.Join(sub, "c.c")
	writeFile(t, c, "int c;\n")
	env.watcher.emit(Event{Path: c, Kind: EventCreate})
	if err := os.Remove(c); err != nil {
		t.Fatal(err)
	}
	env.watcher.emit(Event{Path: c, Kind: EventRemove})
	tickAfter(t, env, 50*time.Millisecond)
	if env.pipeline.submitCount() != 2 || env.pipeline.deleteCount() != 0 {
		t.Fatalf("create+delete cancel produced calls: submits=%d deletes=%d", env.pipeline.submitCount(), env.pipeline.deleteCount())
	}

	// Delete an existing file.
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	env.watcher.emit(Event{Path: a, Kind: EventRemove})
	tickAfter(t, env, 50*time.Millisecond)
	if got := env.pipeline.deletedIDs(); len(got) != 1 || got[0] != model.ComputeFileID(PathKey(a)) {
		t.Fatalf("delete calls = %v", got)
	}
	if _, ok := env.ws.Snapshot().FileByPath(a); ok {
		t.Fatal("deleted file still in snapshot")
	}

	// Rename old -> new is a delete + add.
	d := writeFile(t, filepath.Join(sub, "d.c"), "int d;\n")
	env.watcher.emit(Event{Path: d, Kind: EventCreate})
	tickAfter(t, env, 50*time.Millisecond)
	e := filepath.Join(sub, "e.c")
	if err := os.Rename(d, e); err != nil {
		t.Fatal(err)
	}
	env.watcher.emit(Event{Path: d, Kind: EventRename})
	env.watcher.emit(Event{Path: e, Kind: EventCreate})
	tickAfter(t, env, 50*time.Millisecond)
	snap := env.ws.Snapshot()
	if _, ok := snap.FileByPath(d); ok {
		t.Fatal("renamed source still present")
	}
	if _, ok := snap.FileByPath(e); !ok {
		t.Fatal("renamed target missing")
	}
}

func TestWatcherDirectoryCreateAndDelete(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	env := newTestEnv(t, testConfig(root), false)
	mustScan(t, env.ws)
	env.pipeline.resetCounts()

	dir := filepath.Join(root, "newdir")
	f := writeFile(t, filepath.Join(dir, "n.c"), "int n;\n")
	env.watcher.emit(Event{Path: dir, Kind: EventCreate})
	tickAfter(t, env, 50*time.Millisecond)
	if env.pipeline.submitCount() != 1 {
		t.Fatalf("directory create submits = %d, want 1", env.pipeline.submitCount())
	}
	if _, ok := env.ws.Snapshot().FileByPath(f); !ok {
		t.Fatal("file in new directory missing")
	}
	found := false
	for _, d := range env.watcher.dirsSnapshot() {
		if d == filepath.Clean(dir) {
			found = true
		}
	}
	if !found {
		t.Fatalf("new directory not watched: %v", env.watcher.dirsSnapshot())
	}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	env.watcher.emit(Event{Path: dir, Kind: EventRemove})
	tickAfter(t, env, 50*time.Millisecond)
	if _, ok := env.ws.Snapshot().FileByPath(f); ok {
		t.Fatal("file in deleted directory still present")
	}
	for _, d := range env.watcher.dirsSnapshot() {
		if d == filepath.Clean(dir) {
			t.Fatalf("deleted directory still watched: %v", env.watcher.dirsSnapshot())
		}
	}
}

func TestWatcherStormReconcilesWithoutReload(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 5; i++ {
		writeFile(t, filepath.Join(root, "old", "f"+string(rune('a'+i))+".c"), "int x;\n")
	}
	env := newTestEnv(t, testConfig(root), false)
	mustScan(t, env.ws)
	if env.pipeline.submitCount() != 5 {
		t.Fatalf("initial submits = %d", env.pipeline.submitCount())
	}
	env.pipeline.resetCounts()

	for i := 0; i < 120; i++ {
		p := writeFile(t, filepath.Join(root, "storm", "f"+itoa(i)+".c"), "int s;\n")
		env.watcher.emit(Event{Path: p, Kind: EventCreate})
	}
	tickAfter(t, env, 50*time.Millisecond)
	if env.pipeline.submitCount() != 120 {
		t.Fatalf("storm submits = %d, want 120 (existing files must not reload)", env.pipeline.submitCount())
	}
	if st := env.ws.Status(); st.Updates.Added != 120 {
		t.Fatalf("storm Added = %d, want 120", st.Updates.Added)
	}

	// Events arriving during reconcile are not lost and arm another pass.
	env.pipeline.resetCounts()
	trigger := writeFile(t, filepath.Join(root, "storm", "trigger.c"), "int t;\n")
	extra := filepath.Join(root, "storm", "late.c")
	armed := false
	env.pipeline.onSubmit = func(_ model.IndexRequest) {
		if armed {
			return
		}
		armed = true
		writeFile(t, extra, "int late;\n")
		env.watcher.emit(Event{Path: extra, Kind: EventCreate})
	}
	// Trigger a reconcile via overflow; the submit hook creates and reports a
	// file that the running reconcile cannot have discovered yet.
	env.watcher.emitError(errors.New("overflow"))
	tickAfter(t, env, 10*time.Millisecond)
	if !armed {
		t.Fatal("reconcile hook did not run")
	}
	if _, ok := env.ws.Snapshot().FileByPath(trigger); !ok {
		t.Fatal("trigger file missing after reconcile")
	}
	env.pipeline.onSubmit = nil
	tickAfter(t, env, 50*time.Millisecond)
	if _, ok := env.ws.Snapshot().FileByPath(extra); !ok {
		t.Fatalf("event during reconcile was lost: %v", extra)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(buf[pos:])
}

func TestWatcherOverflowRescan(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	env := newTestEnv(t, testConfig(root), false)
	mustScan(t, env.ws)
	env.pipeline.resetCounts()

	b := writeFile(t, filepath.Join(root, "b.c"), "int b;\n")
	env.watcher.emitError(errors.New("overflow"))
	tickAfter(t, env, 10*time.Millisecond)
	if env.pipeline.submitCount() != 1 {
		t.Fatalf("overflow rescan submits = %d, want 1", env.pipeline.submitCount())
	}
	if _, ok := env.ws.Snapshot().FileByPath(b); !ok {
		t.Fatal("new file missing after overflow rescan")
	}
	if st := env.ws.Status(); st.Errors != 1 {
		t.Fatalf("Errors = %d, want 1", st.Errors)
	}
	if env.ws.LastError() == nil {
		t.Fatal("LastError nil after overflow")
	}
}

func TestStatusReadiness(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	env := newTestEnv(t, testConfig(root), false)
	if env.ws.Status().Ready {
		t.Fatal("Ready before initial scan")
	}
	mustScan(t, env.ws)
	if !env.ws.Status().Ready {
		t.Fatal("not Ready after initial scan")
	}
	env.pipeline.mu.Lock()
	env.pipeline.status.Queued = 1
	env.pipeline.mu.Unlock()
	if env.ws.Status().Ready {
		t.Fatal("Ready while pipeline queued")
	}
	env.pipeline.mu.Lock()
	env.pipeline.status.Queued = 0
	env.pipeline.status.Completed = 1
	env.pipeline.mu.Unlock()
	if !env.ws.Status().Ready {
		t.Fatal("not Ready after pipeline drained")
	}
}

func TestNoWatcherLifecycle(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	ws := New(testConfig(root), newFakeStore(), newFakePipeline(), nil, newFakeClock())
	ctx := context.Background()
	if err := ws.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ws.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ws.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ws.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ws.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := ws.Scan(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("Scan after Close = %v, want ErrClosed", err)
	}
	if err := ws.DidOpen(ctx, filepath.Join(root, "a.c"), []byte("x"), 1); !errors.Is(err, ErrClosed) {
		t.Fatalf("DidOpen after Close = %v, want ErrClosed", err)
	}
}
