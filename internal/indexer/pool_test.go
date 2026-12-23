package indexer

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"lwclangd/internal/extract"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

type pathRecorder struct {
	mu    sync.Mutex
	paths []string
}

func (r *pathRecorder) add(p string) {
	r.mu.Lock()
	r.paths = append(r.paths, p)
	r.mu.Unlock()
}

func (r *pathRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.paths))
	copy(out, r.paths)
	return out
}

func waitEntries(t *testing.T, ch <-chan string, n int) []string {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	out := make([]string, 0, n)
	for len(out) < n {
		select {
		case v := <-ch:
			out = append(out, v)
		case <-timer.C:
			t.Fatalf("timeout waiting for %d entries, got %v", n, out)
		}
	}
	return out
}

func TestSubmitDedupeQueued(t *testing.T) {
	watch := newProgressWatch()
	ix, _, ex, st, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))
	enteredA := make(chan struct{})
	releaseA := make(chan struct{})
	var once sync.Once
	rec := &pathRecorder{}
	ex.extractFn = func(_ context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		if meta.Path == "a.c" {
			once.Do(func() { close(enteredA) })
			<-releaseA
		}
		rec.add(meta.Path)
		return factsFromMeta(meta), nil
	}
	ctx := context.Background()
	reqA := testReq(101, "a.c", "int a;")
	reqB := testReq(102, "b.c", "int b;")
	if err := ix.Submit(ctx, reqA); err != nil {
		t.Fatalf("Submit A: %v", err)
	}
	waitChan(t, enteredA, "A entered")
	if err := ix.Submit(ctx, reqB); err != nil {
		t.Fatalf("Submit B: %v", err)
	}
	if err := ix.Submit(ctx, reqB); err != nil {
		t.Fatalf("Submit B duplicate: %v", err)
	}
	stNow := ix.Status()
	if stNow.Queued != 1 || stNow.InFlight != 1 {
		t.Fatalf("status = %+v, want queued=1 inflight=1", stNow)
	}
	close(releaseA)
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 2 && s.Queued == 0 && s.InFlight == 0
	})
	if got := rec.snapshot(); len(got) != 2 {
		t.Fatalf("extracted = %v, want a.c and b.c once each", got)
	}
	if st.replaces() != 2 {
		t.Fatalf("replace calls = %d, want 2", st.replaces())
	}
}

func TestSubmitDedupeInFlight(t *testing.T) {
	watch := newProgressWatch()
	ix, _, ex, _, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))
	entered := make(chan struct{})
	release := make(chan struct{})
	rec := &pathRecorder{}
	ex.extractFn = func(_ context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		close(entered)
		<-release
		rec.add(meta.Path)
		return factsFromMeta(meta), nil
	}
	req := testReq(103, "a.c", "int a;")
	ctx := context.Background()
	if err := ix.Submit(ctx, req); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitChan(t, entered, "first task entered")
	if err := ix.Submit(ctx, req); err != nil {
		t.Fatalf("duplicate Submit: %v", err)
	}
	if st := ix.Status(); st.Queued != 0 {
		t.Fatalf("queued = %d, want 0 for in-flight duplicate", st.Queued)
	}
	close(release)
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 1 && s.Queued == 0 && s.InFlight == 0
	})
	if got := rec.snapshot(); len(got) != 1 {
		t.Fatalf("extracted = %v, want one task", got)
	}
}

func TestSubmitCrossFileParallel(t *testing.T) {
	watch := newProgressWatch()
	ix, _, ex, _, _ := newTestIndexer(t, WithWorkers(2), WithProgress(watch.callback))
	entered := make(chan string, 2)
	release := make(chan struct{})
	ex.extractFn = func(_ context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		entered <- meta.Path
		<-release
		return factsFromMeta(meta), nil
	}
	ctx := context.Background()
	if err := ix.Submit(ctx, testReq(104, "a.c", "int a;")); err != nil {
		t.Fatalf("Submit A: %v", err)
	}
	if err := ix.Submit(ctx, testReq(105, "b.c", "int b;")); err != nil {
		t.Fatalf("Submit B: %v", err)
	}
	got := waitEntries(t, entered, 2)
	if len(got) != 2 {
		t.Fatalf("entered = %v, want two files concurrently", got)
	}
	close(release)
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 2 && s.Queued == 0 && s.InFlight == 0
	})
}

func TestSubmitPerFileSerialization(t *testing.T) {
	watch := newProgressWatch()
	ix, _, ex, st, _ := newTestIndexer(t, WithWorkers(2), WithProgress(watch.callback))
	enteredA1 := make(chan struct{})
	releaseA1 := make(chan struct{})
	enteredA2 := make(chan struct{})
	releaseA2 := make(chan struct{})
	enteredC := make(chan struct{})
	releaseC := make(chan struct{})
	enteredD := make(chan struct{})

	var mu sync.Mutex
	activeA := 0
	maxActiveA := 0
	aCalls := 0
	ex.extractFn = func(_ context.Context, tree *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		switch meta.Path {
		case "a.c":
			mu.Lock()
			activeA++
			if activeA > maxActiveA {
				maxActiveA = activeA
			}
			aCalls++
			call := aCalls
			mu.Unlock()
			if call == 1 {
				close(enteredA1)
				<-releaseA1
			} else {
				close(enteredA2)
				<-releaseA2
			}
			mu.Lock()
			activeA--
			mu.Unlock()
			return factsFromMeta(meta), nil
		case "c.c":
			close(enteredC)
			<-releaseC
			return factsFromMeta(meta), nil
		case "d.c":
			close(enteredD)
			return factsFromMeta(meta), nil
		default:
			return factsFromMeta(meta), nil
		}
	}
	ctx := context.Background()
	reqA1 := testReq(201, "a.c", "v1")
	reqA2 := testReq(201, "a.c", "v2")
	reqC := testReq(202, "c.c", "c")
	reqD := testReq(203, "d.c", "d")
	if err := ix.Submit(ctx, reqA1); err != nil {
		t.Fatalf("Submit A1: %v", err)
	}
	waitChan(t, enteredA1, "A1 entered")
	if err := ix.Submit(ctx, reqC); err != nil {
		t.Fatalf("Submit C: %v", err)
	}
	waitChan(t, enteredC, "C entered")
	if err := ix.Submit(ctx, reqA2); err != nil {
		t.Fatalf("Submit A2: %v", err)
	}
	if err := ix.Submit(ctx, reqD); err != nil {
		t.Fatalf("Submit D: %v", err)
	}
	if stNow := ix.Status(); stNow.Queued != 2 || stNow.InFlight != 2 {
		t.Fatalf("status = %+v, want queued=2 inflight=2", stNow)
	}
	close(releaseC)
	waitChan(t, enteredD, "D entered")
	select {
	case <-enteredA2:
		t.Fatal("A2 started while A1 was in flight")
	default:
	}
	close(releaseA1)
	waitChan(t, enteredA2, "A2 entered")
	close(releaseA2)
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 4 && s.Queued == 0 && s.InFlight == 0
	})
	mu.Lock()
	gotMax := maxActiveA
	gotCalls := aCalls
	mu.Unlock()
	if gotMax != 1 {
		t.Fatalf("max concurrent tasks for a.c = %d, want 1", gotMax)
	}
	if gotCalls != 2 {
		t.Fatalf("a.c extract calls = %d, want 2", gotCalls)
	}
	if st.replaces() != 4 {
		t.Fatalf("replace calls = %d, want 4", st.replaces())
	}
}

func TestSubmitPriorityOrder(t *testing.T) {
	watch := newProgressWatch()
	ix, _, ex, _, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))
	enteredA := make(chan struct{})
	releaseA := make(chan struct{})
	rec := &pathRecorder{}
	ex.extractFn = func(_ context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		if meta.Path == "a.c" {
			close(enteredA)
			<-releaseA
		}
		rec.add(meta.Path)
		return factsFromMeta(meta), nil
	}
	ctx := context.Background()
	if err := ix.Submit(ctx, testReq(301, "a.c", "a")); err != nil {
		t.Fatalf("Submit A: %v", err)
	}
	waitChan(t, enteredA, "A entered")
	if err := ix.SubmitPriority(ctx, testReq(302, "b.c", "b"), PriorityLibrary); err != nil {
		t.Fatalf("Submit B: %v", err)
	}
	if err := ix.Submit(ctx, testReq(303, "c.c", "c")); err != nil {
		t.Fatalf("Submit C: %v", err)
	}
	if err := ix.SubmitPriority(ctx, testReq(304, "d.c", "d"), PriorityOpened); err != nil {
		t.Fatalf("Submit D: %v", err)
	}
	if err := ix.Submit(ctx, testReq(305, "e.c", "e")); err != nil {
		t.Fatalf("Submit E: %v", err)
	}
	if st := ix.Status(); st.Queued != 4 || st.InFlight != 1 {
		t.Fatalf("status = %+v, want queued=4 inflight=1", st)
	}
	close(releaseA)
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 5 && s.Queued == 0 && s.InFlight == 0
	})
	want := []string{"a.c", "d.c", "c.c", "e.c", "b.c"}
	got := rec.snapshot()
	if len(got) != len(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

func TestSubmitPriorityUpgradeDeduped(t *testing.T) {
	watch := newProgressWatch()
	ix, _, ex, _, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))
	enteredA := make(chan struct{})
	releaseA := make(chan struct{})
	rec := &pathRecorder{}
	ex.extractFn = func(_ context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		if meta.Path == "a.c" {
			close(enteredA)
			<-releaseA
		}
		rec.add(meta.Path)
		return factsFromMeta(meta), nil
	}
	ctx := context.Background()
	if err := ix.Submit(ctx, testReq(311, "a.c", "a")); err != nil {
		t.Fatalf("Submit A: %v", err)
	}
	waitChan(t, enteredA, "A entered")
	reqY := testReq(312, "y.c", "y")
	reqX := testReq(313, "x.c", "x")
	if err := ix.Submit(ctx, reqY); err != nil {
		t.Fatalf("Submit Y: %v", err)
	}
	if err := ix.Submit(ctx, reqX); err != nil {
		t.Fatalf("Submit X: %v", err)
	}
	if err := ix.SubmitPriority(ctx, reqX, PriorityOpened); err != nil {
		t.Fatalf("Submit X opened: %v", err)
	}
	if st := ix.Status(); st.Queued != 2 {
		t.Fatalf("queued = %d, want 2 after dedupe upgrade", st.Queued)
	}
	close(releaseA)
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 3 && s.Queued == 0 && s.InFlight == 0
	})
	want := []string{"a.c", "x.c", "y.c"}
	got := rec.snapshot()
	if len(got) != len(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

func TestSubmitCancelQueued(t *testing.T) {
	watch := newProgressWatch()
	ix, _, ex, _, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))
	var errMu sync.Mutex
	var handlerErrs []error
	ix.errHandler = func(_ model.IndexRequest, err error) {
		errMu.Lock()
		handlerErrs = append(handlerErrs, err)
		errMu.Unlock()
	}
	enteredA := make(chan struct{})
	releaseA := make(chan struct{})
	rec := &pathRecorder{}
	ex.extractFn = func(_ context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		if meta.Path == "a.c" {
			close(enteredA)
			<-releaseA
		}
		rec.add(meta.Path)
		return factsFromMeta(meta), nil
	}
	ctx := context.Background()
	if err := ix.Submit(ctx, testReq(401, "a.c", "a")); err != nil {
		t.Fatalf("Submit A: %v", err)
	}
	waitChan(t, enteredA, "A entered")
	ctxB, cancelB := context.WithCancel(context.Background())
	if err := ix.Submit(ctxB, testReq(402, "b.c", "b")); err != nil {
		t.Fatalf("Submit B: %v", err)
	}
	if st := ix.Status(); st.Queued != 1 {
		t.Fatalf("queued = %d, want 1", st.Queued)
	}
	cancelB()
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Queued == 0 && s.InFlight == 1
	})
	close(releaseA)
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 1 && s.Queued == 0 && s.InFlight == 0 && s.Failed == 0
	})
	got := rec.snapshot()
	if len(got) != 1 || got[0] != "a.c" {
		t.Fatalf("extracted = %v, want only a.c", got)
	}
	errMu.Lock()
	calls := len(handlerErrs)
	errMu.Unlock()
	if calls != 0 {
		t.Fatalf("error handler calls = %d, want 0 for queued cancel", calls)
	}
}

func TestSubmitCancelInFlight(t *testing.T) {
	watch := newProgressWatch()
	ix, _, ex, st, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))
	handlerErr := make(chan error, 1)
	ix.errHandler = func(_ model.IndexRequest, err error) {
		select {
		case handlerErr <- err:
		default:
		}
	}
	entered := make(chan struct{})
	ex.extractFn = func(ctx context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		close(entered)
		<-ctx.Done()
		// Ignore cancellation and return facts; IndexContent must still stop.
		return factsFromMeta(meta), nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := ix.Submit(ctx, testReq(403, "a.c", "a")); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitChan(t, entered, "task entered")
	cancel()
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Failed == 1 && s.InFlight == 0 && s.Completed == 0
	})
	select {
	case err := <-handlerErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("handler err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for error handler")
	}
	if st.replaces() != 0 {
		t.Fatalf("replace calls = %d, want 0 after cancel", st.replaces())
	}
}

func TestSubmitErrorHandler(t *testing.T) {
	watch := newProgressWatch()
	ix, _, ex, _, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))
	sentinel := errors.New("extract boom")
	got := make(chan error, 1)
	gotReq := make(chan model.IndexRequest, 1)
	ix.errHandler = func(req model.IndexRequest, err error) {
		gotReq <- req
		got <- err
	}
	ex.extractFn = func(context.Context, *parse.Tree, extract.Meta) (model.FileFacts, error) {
		return model.FileFacts{}, sentinel
	}
	req := testReq(404, "a.c", "a")
	if err := ix.Submit(context.Background(), req); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Failed == 1 && s.Completed == 0 && s.Queued == 0 && s.InFlight == 0
	})
	select {
	case err := <-got:
		if !errors.Is(err, sentinel) {
			t.Fatalf("handler err = %v, want %v", err, sentinel)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for error handler")
	}
	if reqGot := <-gotReq; reqGot.File != req.File {
		t.Fatalf("handler req file = %d, want %d", reqGot.File, req.File)
	}
}

func TestSubmitProgressAndStatus(t *testing.T) {
	watch := newProgressWatch()
	var ix *Indexer
	rt := &fakeRuntime{}
	ex := &fakeExtractor{}
	st := newFakeStore(nil)
	ix = newIndexer(rt, ex, st, WithWorkers(1), WithProgress(func(status model.PipelineStatus) {
		_ = ix.Status()
		watch.callback(status)
	}))
	t.Cleanup(ix.Shutdown)
	if st0 := ix.Status(); st0 != (model.PipelineStatus{}) {
		t.Fatalf("initial status = %+v, want zero", st0)
	}
	if err := ix.Submit(context.Background(), testReq(405, "a.c", "a")); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	final := watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 1 && s.Queued == 0 && s.InFlight == 0
	})
	if final.Completed != 1 {
		t.Fatalf("final = %+v", final)
	}
	statuses := watch.snapshot()
	var sawQueued, sawInFlight, sawCompleted bool
	for _, s := range statuses {
		if s.Queued == 1 && s.InFlight == 0 && s.Completed == 0 {
			sawQueued = true
		}
		if s.Queued == 0 && s.InFlight == 1 && s.Completed == 0 {
			sawInFlight = true
		}
		if s.Completed == 1 && s.InFlight == 0 {
			sawCompleted = true
		}
	}
	if !sawQueued || !sawInFlight || !sawCompleted {
		t.Fatalf("statuses = %+v, want queued, inflight and completed transitions", statuses)
	}
}

func TestShutdown(t *testing.T) {
	watch := newProgressWatch()
	ix, _, ex, st, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))
	enteredA := make(chan struct{})
	releaseA := make(chan struct{})
	rec := &pathRecorder{}
	ex.extractFn = func(_ context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		if meta.Path == "a.c" {
			close(enteredA)
			<-releaseA
		}
		rec.add(meta.Path)
		return factsFromMeta(meta), nil
	}
	ctx := context.Background()
	if err := ix.Submit(ctx, testReq(501, "a.c", "a")); err != nil {
		t.Fatalf("Submit A: %v", err)
	}
	waitChan(t, enteredA, "A entered")
	if err := ix.Submit(ctx, testReq(502, "b.c", "b")); err != nil {
		t.Fatalf("Submit B: %v", err)
	}
	if stNow := ix.Status(); stNow.Queued != 1 || stNow.InFlight != 1 {
		t.Fatalf("status = %+v, want queued=1 inflight=1", stNow)
	}
	shutdownDone := make(chan struct{})
	go func() {
		ix.Shutdown()
		close(shutdownDone)
	}()
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Queued == 0 && s.InFlight == 1
	})
	if err := ix.Submit(ctx, testReq(503, "c.c", "c")); !errors.Is(err, model.ErrClosed) {
		t.Fatalf("Submit after Shutdown err = %v, want ErrClosed", err)
	}
	close(releaseA)
	waitChan(t, shutdownDone, "Shutdown")
	ix.Shutdown()
	got := rec.snapshot()
	if len(got) != 1 || got[0] != "a.c" {
		t.Fatalf("extracted = %v, want only in-flight a.c", got)
	}
	final := ix.Status()
	if final.Completed != 1 || final.Queued != 0 || final.InFlight != 0 || final.Failed != 0 {
		t.Fatalf("final status = %+v", final)
	}
	if st.replaces() != 1 {
		t.Fatalf("replace calls = %d, want 1", st.replaces())
	}
}

func TestShutdownBeforeStart(t *testing.T) {
	ix, _, _, _, _ := newTestIndexer(t)
	ix.Shutdown()
	ix.Shutdown()
	if err := ix.Submit(context.Background(), testReq(504, "a.c", "a")); !errors.Is(err, model.ErrClosed) {
		t.Fatalf("Submit err = %v, want ErrClosed", err)
	}
}

func TestSubmitValidation(t *testing.T) {
	ix, _, _, _, _ := newTestIndexer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ix.Submit(ctx, testReq(505, "a.c", "a")); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Submit err = %v, want context.Canceled", err)
	}
	if err := ix.Submit(context.Background(), testReq(0, "a.c", "a")); !errors.Is(err, model.ErrInvalid) {
		t.Fatalf("zero id Submit err = %v, want ErrInvalid", err)
	}
	if st := ix.Status(); st != (model.PipelineStatus{}) {
		t.Fatalf("status = %+v, want zero", st)
	}
}

func TestSubmitConcurrentManyFiles(t *testing.T) {
	watch := newProgressWatch()
	ix, _, _, st, _ := newTestIndexer(t, WithWorkers(4), WithProgress(watch.callback))
	const n = 24
	var wg sync.WaitGroup
	errCh := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := testReq(model.FileID(600+i), fmt.Sprintf("f%d.c", i), fmt.Sprintf("int v%d;", i))
			if err := ix.Submit(context.Background(), req); err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("Submit: %v", err)
	}
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == n && s.Queued == 0 && s.InFlight == 0
	})
	if st.replaces() != n {
		t.Fatalf("replace calls = %d, want %d", st.replaces(), n)
	}
	for i := 0; i < n; i++ {
		if _, ok := st.facts(model.FileID(600 + i)); !ok {
			t.Fatalf("file %d not stored", 600+i)
		}
	}
}
