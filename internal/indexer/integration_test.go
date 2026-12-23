package indexer

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"lwclangd/internal/extract"
	"lwclangd/internal/index"
	"lwclangd/internal/index/sqlite"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
)

type integrationEnv struct {
	ix    *Indexer
	store *sqlite.Store
	rt    *gotree.Adapter
	watch *progressWatch
	dir   string
}

func newIntegrationEnv(t *testing.T) *integrationEnv {
	t.Helper()
	dir := t.TempDir()
	rt := gotree.New(parse.Config{})
	t.Cleanup(func() { _ = rt.Close() })
	ex := extract.New(rt)
	store, err := sqlite.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	watch := newProgressWatch()
	ix := New(rt, ex, store, WithWorkers(2), WithProgress(watch.callback))
	t.Cleanup(ix.Shutdown)
	return &integrationEnv{ix: ix, store: store, rt: rt, watch: watch, dir: dir}
}

func (e *integrationEnv) writeFile(t *testing.T, rel, content string) (string, model.FileID) {
	t.Helper()
	path := filepath.Join(e.dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path, model.ComputeFileID(path)
}

func TestIntegrationIndexContentAndSubmit(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := context.Background()
	flags := sha256.Sum256([]byte("flags-v1"))

	pathA, idA := env.writeFile(t, filepath.Join("src", "a.c"), "int add(int a, int b) { return a + b; }\n")
	reqA := model.IndexRequest{File: idA, Path: pathA, Content: []byte("int add(int a, int b) { return a + b; }\n"), Lang: model.LangC, FlagsHash: flags}
	if err := env.ix.IndexContent(ctx, reqA); err != nil {
		t.Fatalf("IndexContent A: %v", err)
	}
	factsA, err := env.store.FileFacts(ctx, idA)
	if err != nil {
		t.Fatalf("FileFacts A: %v", err)
	}
	if factsA.Path != pathA || factsA.Lang != model.LangC || factsA.File != idA {
		t.Fatalf("facts A metadata = %+v", factsA)
	}
	if factsA.ContentHash != sha256.Sum256(reqA.Content) || factsA.FlagsHash != flags {
		t.Fatalf("facts A hashes = %+v", factsA)
	}
	gen1, err := env.store.Generation(ctx)
	if err != nil {
		t.Fatalf("Generation: %v", err)
	}
	if gen1 != 1 {
		t.Fatalf("generation = %d, want 1", gen1)
	}

	if err := env.ix.IndexContent(ctx, reqA); err != nil {
		t.Fatalf("repeat IndexContent A: %v", err)
	}
	gen2, err := env.store.Generation(ctx)
	if err != nil {
		t.Fatalf("Generation after repeat: %v", err)
	}
	if gen2 != gen1 {
		t.Fatalf("generation = %d, want %d after unchanged skip", gen2, gen1)
	}

	reqAFlags := reqA
	reqAFlags.FlagsHash = sha256.Sum256([]byte("flags-v2"))
	if err := env.ix.IndexContent(ctx, reqAFlags); err != nil {
		t.Fatalf("flags-change IndexContent A: %v", err)
	}
	gen3, err := env.store.Generation(ctx)
	if err != nil {
		t.Fatalf("Generation after flags: %v", err)
	}
	if gen3 != gen1+1 {
		t.Fatalf("generation = %d, want %d after flags change", gen3, gen1+1)
	}

	contentB := "int mul(int a, int b) { return a * b; }\n"
	contentC := "int sub(int a, int b) { return a - b; }\n"
	pathB, idB := env.writeFile(t, filepath.Join("src", "b.c"), contentB)
	pathC, idC := env.writeFile(t, filepath.Join("src", "c.c"), contentC)
	reqB := model.IndexRequest{File: idB, Path: pathB, Content: []byte(contentB), Lang: model.LangC, FlagsHash: flags}
	reqC := model.IndexRequest{File: idC, Path: pathC, Content: []byte(contentC), Lang: model.LangC, FlagsHash: flags}
	if err := env.ix.Submit(ctx, reqB); err != nil {
		t.Fatalf("Submit B: %v", err)
	}
	if err := env.ix.Submit(ctx, reqC); err != nil {
		t.Fatalf("Submit C: %v", err)
	}
	env.watch.wait(t, env.ix, func(s model.PipelineStatus) bool {
		return s.Completed == 2 && s.Queued == 0 && s.InFlight == 0 && s.Failed == 0
	})
	all, err := env.store.AllFiles(ctx)
	if err != nil {
		t.Fatalf("AllFiles: %v", err)
	}
	gotIDs := make([]int64, 0, len(all))
	for _, id := range all {
		gotIDs = append(gotIDs, int64(id))
	}
	sort.Slice(gotIDs, func(i, j int) bool { return gotIDs[i] < gotIDs[j] })
	wantIDs := []int64{int64(idA), int64(idB), int64(idC)}
	sort.Slice(wantIDs, func(i, j int) bool { return wantIDs[i] < wantIDs[j] })
	if len(gotIDs) != len(wantIDs) {
		t.Fatalf("AllFiles = %v, want %v", gotIDs, wantIDs)
	}
	for i := range wantIDs {
		if gotIDs[i] != wantIDs[i] {
			t.Fatalf("AllFiles = %v, want %v", gotIDs, wantIDs)
		}
	}
	factsB, err := env.store.FileFacts(ctx, idB)
	if err != nil {
		t.Fatalf("FileFacts B: %v", err)
	}
	if factsB.Path != pathB || factsB.ContentHash != sha256.Sum256([]byte(contentB)) {
		t.Fatalf("facts B = %+v", factsB)
	}
	status, err := env.store.Status(ctx)
	if err != nil {
		t.Fatalf("store Status: %v", err)
	}
	if status.IndexedFiles != 3 {
		t.Fatalf("indexed files = %d, want 3", status.IndexedFiles)
	}

	genBefore, err := env.store.Generation(ctx)
	if err != nil {
		t.Fatalf("Generation before duplicate: %v", err)
	}
	if err := env.ix.Submit(ctx, reqB); err != nil {
		t.Fatalf("Submit duplicate B: %v", err)
	}
	env.watch.wait(t, env.ix, func(s model.PipelineStatus) bool {
		return s.Completed == 3 && s.Queued == 0 && s.InFlight == 0
	})
	genAfter, err := env.store.Generation(ctx)
	if err != nil {
		t.Fatalf("Generation after duplicate: %v", err)
	}
	if genAfter != genBefore {
		t.Fatalf("generation = %d, want %d after duplicate submit", genAfter, genBefore)
	}

	if err := env.ix.DeleteFile(ctx, idB); err != nil {
		t.Fatalf("DeleteFile B: %v", err)
	}
	if _, err := env.store.FileFacts(ctx, idB); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("FileFacts B after delete err = %v, want ErrNotFound", err)
	}
	if err := env.ix.DeleteFile(ctx, idB); err != nil {
		t.Fatalf("second DeleteFile B: %v", err)
	}
}
