package indexer

import (
	"context"
	"errors"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

func TestFailureClassification(t *testing.T) {
	watch := newProgressWatch()
	ix, rt, _, _, _ := newTestIndexer(t, WithWorkers(1), WithProgress(watch.callback))

	failures := map[model.FileID]error{
		501: &parse.StopError{Reason: parse.StopTimeout},
		502: &parse.StopError{Reason: parse.StopMemoryBudget},
		503: &parse.StopError{Reason: parse.StopNodeLimit},
		504: &parse.StopError{Reason: parse.StopWorkLimit},
		505: parse.ErrTooLarge,
		506: errors.New("unexpected boom"),
	}
	rt.parseFn = func(_ context.Context, _ parse.Lang, src []byte) (*parse.Tree, error) {
		return nil, failures[model.FileID(len(src))]
	}
	// Use distinct source lengths to select the injected error per file.
	for id := range failures {
		content := make([]byte, int(id))
		req := model.IndexRequest{File: id, Path: "f.c", Content: content, Lang: model.LangC}
		if err := ix.Submit(context.Background(), req); err != nil {
			t.Fatalf("Submit(%d): %v", id, err)
		}
	}
	st := watch.wait(t, ix, func(s model.PipelineStatus) bool {
		return s.Failed == len(failures) && s.InFlight == 0 && s.Queued == 0
	})
	if st.Timeout != 1 {
		t.Errorf("Timeout = %d, want 1", st.Timeout)
	}
	if st.Budget != 3 {
		t.Errorf("Budget = %d, want 3", st.Budget)
	}
	if st.TooLarge != 1 {
		t.Errorf("TooLarge = %d, want 1", st.TooLarge)
	}
	if st.OtherFailed != 1 {
		t.Errorf("OtherFailed = %d, want 1", st.OtherFailed)
	}
	if st.Completed != 0 {
		t.Errorf("Completed = %d, want 0", st.Completed)
	}
}
