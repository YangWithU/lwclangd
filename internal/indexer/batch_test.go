package indexer

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"lwclangd/internal/extract"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

func waitStatus(t *testing.T, ix *Indexer, what string, cond func(model.PipelineStatus) bool) model.PipelineStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := ix.Status()
		if cond(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s; last status = %+v", what, st)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestBatchTriggersAtMaxFiles(t *testing.T) {
	watch := newProgressWatch()
	ix, _, _, st, _ := newTestIndexer(t, WithWorkers(4), WithProgress(watch.callback))
	const n = batchMaxFiles
	for i := 0; i < n; i++ {
		req := testReq(model.FileID(1000+i), fmt.Sprintf("f%d.c", i), fmt.Sprintf("int v%d;", i))
		if err := ix.Submit(context.Background(), req); err != nil {
			t.Fatalf("Submit(%d): %v", i, err)
		}
	}
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == n && s.Queued == 0 && s.InFlight == 0 && s.PendingWrites == 0
	})
	sizes := st.batchSizes()
	if st.replaceFilesCount() != 1 || len(sizes) != 1 || sizes[0] != n {
		t.Fatalf("ReplaceFiles calls=%d sizes=%v, want 1 call of %d", st.replaceFilesCount(), sizes, n)
	}
	if st.replaceFileCount() != 0 {
		t.Fatalf("ReplaceFile calls = %d, want 0", st.replaceFileCount())
	}
	for i := 0; i < n; i++ {
		if _, ok := st.facts(model.FileID(1000 + i)); !ok {
			t.Fatalf("file %d not stored", 1000+i)
		}
	}
}

func TestBatchTriggersAtMaxWait(t *testing.T) {
	watch := newProgressWatch()
	ix, _, _, st, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))
	start := time.Now()
	if err := ix.Submit(context.Background(), testReq(1101, "a.c", "int a;")); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 1 && s.PendingWrites == 0 && s.InFlight == 0
	})
	elapsed := time.Since(start)
	if elapsed < batchMaxWait/2 {
		t.Fatalf("single-file batch flushed after %v, want about %v", elapsed, batchMaxWait)
	}
	sizes := st.batchSizes()
	if st.replaceFilesCount() != 1 || len(sizes) != 1 || sizes[0] != 1 {
		t.Fatalf("ReplaceFiles calls=%d sizes=%v, want 1 call of 1", st.replaceFilesCount(), sizes)
	}
	if st.replaceFileCount() != 0 {
		t.Fatalf("ReplaceFile calls = %d, want 0", st.replaceFileCount())
	}
	if _, ok := st.facts(1101); !ok {
		t.Fatal("file not stored")
	}
}

func TestBatchFailureFallsBackPerFile(t *testing.T) {
	watch := newProgressWatch()
	var mu sync.Mutex
	var batchCalls [][]StoredFile
	var oldCalls []StoredFile
	var handlerReqs []model.IndexRequest
	var handlerErrs []error
	ix, _, _, st, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback),
		WithBatchStoredHook(func(_ context.Context, files []StoredFile) {
			cp := append([]StoredFile(nil), files...)
			mu.Lock()
			batchCalls = append(batchCalls, cp)
			mu.Unlock()
		}),
		WithFileStoredHook(func(_ context.Context, path string, created bool) {
			mu.Lock()
			oldCalls = append(oldCalls, StoredFile{Path: path, Created: created})
			mu.Unlock()
		}),
		WithErrorHandler(func(req model.IndexRequest, err error) {
			mu.Lock()
			handlerReqs = append(handlerReqs, req)
			handlerErrs = append(handlerErrs, err)
			mu.Unlock()
		}),
	)
	batchErr := errors.New("batch boom")
	fileErr := errors.New("file boom")
	st.replaceFilesErr = batchErr
	st.replaceFileFail = map[model.FileID]error{1202: fileErr}

	reqs := []model.IndexRequest{
		testReq(1201, "f1.c", "int a;"),
		testReq(1202, "f2.c", "int b;"),
		testReq(1203, "f3.c", "int c;"),
	}
	for _, req := range reqs {
		if err := ix.Submit(context.Background(), req); err != nil {
			t.Fatalf("Submit(%d): %v", req.File, err)
		}
	}
	final := watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 2 && s.Failed == 1 && s.Queued == 0 && s.InFlight == 0 && s.PendingWrites == 0
	})
	if final.OtherFailed != 1 || final.Timeout != 0 || final.Budget != 0 || final.TooLarge != 0 {
		t.Fatalf("failure classification = %+v", final)
	}
	if st.replaceFilesCount() != 1 {
		t.Fatalf("ReplaceFiles calls = %d, want 1", st.replaceFilesCount())
	}
	if st.replaceFileCount() != len(reqs) {
		t.Fatalf("ReplaceFile calls = %d, want %d", st.replaceFileCount(), len(reqs))
	}
	wantStored := []StoredFile{
		{Path: "f1.c", Created: true},
		{Path: "f3.c", Created: true},
	}
	mu.Lock()
	defer mu.Unlock()
	if len(batchCalls) != 1 || len(batchCalls[0]) != len(wantStored) {
		t.Fatalf("batch hook calls = %+v, want one call with %v", batchCalls, wantStored)
	}
	for i := range wantStored {
		if batchCalls[0][i] != wantStored[i] {
			t.Fatalf("batch hook files = %+v, want %v", batchCalls[0], wantStored)
		}
	}
	if len(oldCalls) != len(wantStored) {
		t.Fatalf("file hook calls = %+v, want %v", oldCalls, wantStored)
	}
	for i := range wantStored {
		if oldCalls[i] != wantStored[i] {
			t.Fatalf("file hook calls = %+v, want %v", oldCalls, wantStored)
		}
	}
	if len(handlerErrs) != 1 || !errors.Is(handlerErrs[0], fileErr) || handlerReqs[0].File != 1202 {
		t.Fatalf("error handler = reqs %v errs %v, want file 1202 %v", handlerReqs, handlerErrs, fileErr)
	}
	if _, ok := st.facts(1201); !ok {
		t.Fatal("file 1201 not stored")
	}
	if _, ok := st.facts(1202); ok {
		t.Fatal("file 1202 stored despite failure")
	}
	if _, ok := st.facts(1203); !ok {
		t.Fatal("file 1203 not stored")
	}
}

func TestPendingWritesStatus(t *testing.T) {
	watch := newProgressWatch()
	ix, _, _, st, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))
	entered := make(chan struct{})
	release := make(chan struct{})
	st.replaceFilesHook = func(context.Context, []model.FileFacts) {
		close(entered)
		<-release
	}
	if err := ix.Submit(context.Background(), testReq(1301, "a.c", "int a;")); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for batch write")
	}
	during := ix.Status()
	if during.PendingWrites <= 0 || during.InFlight <= 0 {
		t.Fatalf("status during write = %+v, want pending writes and in-flight > 0", during)
	}
	sawPending := false
	for _, s := range watch.snapshot() {
		if s.PendingWrites > 0 {
			sawPending = true
			break
		}
	}
	if !sawPending {
		t.Fatalf("progress notifications never reported PendingWrites > 0: %+v", watch.snapshot())
	}
	close(release)
	final := watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 1 && s.PendingWrites == 0 && s.InFlight == 0 && s.Queued == 0
	})
	if final.Failed != 0 {
		t.Fatalf("final status = %+v", final)
	}
}

func TestShutdownFlushesPendingWrites(t *testing.T) {
	var mu sync.Mutex
	var hookFiles []StoredFile
	ix, _, _, st, _ := newTestIndexer(t, WithWorkers(1),
		WithBatchStoredHook(func(_ context.Context, files []StoredFile) {
			mu.Lock()
			hookFiles = append(hookFiles, files...)
			mu.Unlock()
		}),
	)
	reqs := []model.IndexRequest{
		testReq(1401, "a.c", "int a;"),
		testReq(1402, "b.c", "int b;"),
		testReq(1403, "c.c", "int c;"),
	}
	for _, req := range reqs {
		if err := ix.Submit(context.Background(), req); err != nil {
			t.Fatalf("Submit(%d): %v", req.File, err)
		}
	}
	waitStatus(t, ix, "all tasks enqueued for writing", func(s model.PipelineStatus) bool {
		return s.PendingWrites == len(reqs) || s.Completed == len(reqs)
	})
	ix.Shutdown()
	final := ix.Status()
	if final.Completed != len(reqs) || final.Failed != 0 || final.PendingWrites != 0 || final.InFlight != 0 || final.Queued != 0 {
		t.Fatalf("final status after Shutdown = %+v", final)
	}
	for _, req := range reqs {
		if _, ok := st.facts(req.File); !ok {
			t.Fatalf("file %d not stored after Shutdown", req.File)
		}
	}
	mu.Lock()
	got := append([]StoredFile(nil), hookFiles...)
	mu.Unlock()
	if len(got) != len(reqs) {
		t.Fatalf("batch hook files = %+v, want %d files", got, len(reqs))
	}
	seen := make(map[string]bool, len(got))
	for _, f := range got {
		if !f.Created {
			t.Fatalf("hook file = %+v, want Created=true", f)
		}
		seen[f.Path] = true
	}
	for _, req := range reqs {
		if !seen[req.Path] {
			t.Fatalf("batch hook missing %s: %+v", req.Path, got)
		}
	}
}

func TestShutdownWaitsForBlockedBatchHook(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	ix, _, _, st, _ := newTestIndexer(t, WithWorkers(1),
		WithBatchStoredHook(func(context.Context, []StoredFile) {
			close(entered)
			<-release
		}),
	)
	if err := ix.Submit(context.Background(), testReq(1451, "a.c", "int a;")); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for batch hook")
	}
	done := make(chan struct{})
	go func() {
		ix.Shutdown()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("Shutdown returned while batch hook was still running")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	waitChan(t, done, "Shutdown after batch hook")
	if _, ok := st.facts(1451); !ok {
		t.Fatal("file not stored after Shutdown")
	}
	if st := ix.Status(); st.Completed != 1 || st.PendingWrites != 0 || st.InFlight != 0 {
		t.Fatalf("status after Shutdown = %+v", st)
	}
}

func TestCanceledRequestStillFlushesParsedResult(t *testing.T) {
	ix, _, _, st, _ := newTestIndexer(t, WithWorkers(1))
	writeCtxErr := make(chan error, 1)
	st.replaceFilesHook = func(ctx context.Context, _ []model.FileFacts) {
		writeCtxErr <- ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := ix.Submit(ctx, testReq(1501, "a.c", "int a;")); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitStatus(t, ix, "task parsed and queued for write", func(s model.PipelineStatus) bool {
		return s.PendingWrites == 1 || s.Completed == 1
	})
	cancel()
	ix.Shutdown()
	if err := <-writeCtxErr; err != nil {
		t.Fatalf("write context err = %v, want nil (independent of request ctx)", err)
	}
	final := ix.Status()
	if final.Completed != 1 || final.Failed != 0 || final.PendingWrites != 0 {
		t.Fatalf("final status = %+v", final)
	}
	if _, ok := st.facts(1501); !ok {
		t.Fatal("parsed result lost after request cancel")
	}
}

func TestBatchStoredHookSemantics(t *testing.T) {
	watch := newProgressWatch()
	var mu sync.Mutex
	var batches [][]StoredFile
	var oldCalls []StoredFile
	ix, _, _, _, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback),
		WithBatchStoredHook(func(_ context.Context, files []StoredFile) {
			cp := append([]StoredFile(nil), files...)
			mu.Lock()
			batches = append(batches, cp)
			mu.Unlock()
		}),
		WithFileStoredHook(func(_ context.Context, path string, created bool) {
			mu.Lock()
			oldCalls = append(oldCalls, StoredFile{Path: path, Created: created})
			mu.Unlock()
		}),
	)
	if err := ix.Submit(context.Background(), testReq(1601, "a.c", "int a;")); err != nil {
		t.Fatalf("Submit A: %v", err)
	}
	if err := ix.Submit(context.Background(), testReq(1602, "b.c", "int b;")); err != nil {
		t.Fatalf("Submit B: %v", err)
	}
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 2 && s.PendingWrites == 0 && s.InFlight == 0
	})
	wantFirst := []StoredFile{{Path: "a.c", Created: true}, {Path: "b.c", Created: true}}
	mu.Lock()
	if len(batches) != 1 {
		mu.Unlock()
		t.Fatalf("batch hook calls = %+v, want 1", batches)
	}
	gotFirst := batches[0]
	mu.Unlock()
	if len(gotFirst) != len(wantFirst) || gotFirst[0] != wantFirst[0] || gotFirst[1] != wantFirst[1] {
		t.Fatalf("batch hook = %+v, want %v", gotFirst, wantFirst)
	}
	mu.Lock()
	if len(oldCalls) != 2 || oldCalls[0] != wantFirst[0] || oldCalls[1] != wantFirst[1] {
		mu.Unlock()
		t.Fatalf("file hook = %+v, want %v", oldCalls, wantFirst)
	}
	mu.Unlock()

	// Synchronous IndexContent calls the batch hook with a single element and
	// reports created=false for an existing file.
	if err := ix.IndexContent(context.Background(), testReq(1601, "a.c", "int changed;")); err != nil {
		t.Fatalf("IndexContent existing: %v", err)
	}
	mu.Lock()
	if len(batches) != 2 || len(batches[1]) != 1 || batches[1][0] != (StoredFile{Path: "a.c", Created: false}) {
		mu.Unlock()
		t.Fatalf("batch hook after IndexContent = %+v", batches)
	}
	if len(oldCalls) != 3 || oldCalls[2] != (StoredFile{Path: "a.c", Created: false}) {
		mu.Unlock()
		t.Fatalf("file hook after IndexContent = %+v", oldCalls)
	}
	mu.Unlock()

	// A new file through IndexContent reports created=true.
	if err := ix.IndexContent(context.Background(), testReq(1603, "c.c", "int c;")); err != nil {
		t.Fatalf("IndexContent new: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(batches) != 3 || len(batches[2]) != 1 || batches[2][0] != (StoredFile{Path: "c.c", Created: true}) {
		t.Fatalf("batch hook after new IndexContent = %+v", batches)
	}
	if len(oldCalls) != 4 || oldCalls[3] != (StoredFile{Path: "c.c", Created: true}) {
		t.Fatalf("file hook after new IndexContent = %+v", oldCalls)
	}
}

func TestRequestFieldsPropagate(t *testing.T) {
	watch := newProgressWatch()
	ix, _, ex, st, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))
	var mu sync.Mutex
	var metas []extract.Meta
	ex.extractFn = func(_ context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		mu.Lock()
		metas = append(metas, meta)
		mu.Unlock()
		return factsFromMeta(meta), nil
	}
	supplied := sha256.Sum256([]byte("supplied-content-hash"))
	req := testReq(1701, "a.c", "int a;\n")
	req.ContentHash = supplied
	req.Size = 1234
	req.MtimeNS = 987654321
	if err := ix.IndexContent(context.Background(), req); err != nil {
		t.Fatalf("IndexContent: %v", err)
	}
	facts, ok := st.facts(1701)
	if !ok {
		t.Fatal("file 1701 not stored")
	}
	if facts.ContentHash != supplied {
		t.Fatalf("ContentHash = %x, want supplied %x", facts.ContentHash, supplied)
	}
	if facts.ContentHash == sha256.Sum256(req.Content) {
		t.Fatal("ContentHash was recomputed instead of using req.ContentHash")
	}
	if facts.Size != req.Size || facts.MtimeNS != req.MtimeNS {
		t.Fatalf("Size/MtimeNS = %d/%d, want %d/%d", facts.Size, facts.MtimeNS, req.Size, req.MtimeNS)
	}

	req2 := testReq(1702, "b.c", "int b;\n")
	req2.ContentHash = supplied
	req2.Size = 77
	req2.MtimeNS = 88
	if err := ix.Submit(context.Background(), req2); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Completed == 1 && s.PendingWrites == 0 && s.InFlight == 0
	})
	facts2, ok := st.facts(1702)
	if !ok {
		t.Fatal("file 1702 not stored")
	}
	if facts2.ContentHash != supplied || facts2.Size != 77 || facts2.MtimeNS != 88 {
		t.Fatalf("batch facts = %+v, want supplied hash and size/mtime", facts2)
	}
	mu.Lock()
	if len(metas) != 2 {
		mu.Unlock()
		t.Fatalf("extract metas = %d, want 2", len(metas))
	}
	for i, meta := range metas {
		if meta.ContentHash != supplied {
			mu.Unlock()
			t.Fatalf("meta[%d].ContentHash = %x, want %x", i, meta.ContentHash, supplied)
		}
	}
	mu.Unlock()

	factsFor, err := ix.FactsFor(context.Background(), req2)
	if err != nil {
		t.Fatalf("FactsFor: %v", err)
	}
	if factsFor.ContentHash != supplied || factsFor.Size != 77 || factsFor.MtimeNS != 88 {
		t.Fatalf("FactsFor = %+v, want supplied hash and size/mtime", factsFor)
	}
}
