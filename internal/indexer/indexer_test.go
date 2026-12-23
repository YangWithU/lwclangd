package indexer

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"lwclangd/internal/extract"
	"lwclangd/internal/index"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

func TestIndexContentStageOrder(t *testing.T) {
	ix, rt, ex, st, events := newTestIndexer(t)
	resolver := &fakeResolver{fn: func(_ context.Context, facts *model.FileFacts) error {
		events.add("resolve")
		facts.Caveats = append(facts.Caveats, model.CaveatGuardUnknown)
		return nil
	}}
	ix.resolver = resolver

	req := testReq(11, "/ws/a.c", "int a;\n")
	req.FlagsHash = sha256.Sum256([]byte("flags-1"))
	if err := ix.IndexContent(context.Background(), req); err != nil {
		t.Fatalf("IndexContent: %v", err)
	}

	got := events.snapshot()
	want := []string{"parse", "extract", "resolve", "store"}
	if len(got) != len(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events = %v, want %v", got, want)
		}
	}
	if rt.calls() != 1 {
		t.Fatalf("parse calls = %d, want 1", rt.calls())
	}
	if rt.releases() != 1 {
		t.Fatalf("tree releases = %d, want 1", rt.releases())
	}
	extractCalls, _ := ex.calls()
	if extractCalls != 1 {
		t.Fatalf("extract calls = %d, want 1", extractCalls)
	}
	if resolver.callCount() != 1 {
		t.Fatalf("resolver calls = %d, want 1", resolver.callCount())
	}
	facts, ok := st.facts(11)
	if !ok {
		t.Fatal("facts not stored")
	}
	if facts.Path != req.Path || facts.Lang != model.LangC {
		t.Fatalf("stored facts = %+v", facts)
	}
	if facts.ContentHash != sha256.Sum256(req.Content) {
		t.Fatal("stored content hash mismatch")
	}
	if facts.FlagsHash != req.FlagsHash {
		t.Fatal("stored flags hash mismatch")
	}
	if len(facts.Caveats) != 1 || facts.Caveats[0] != model.CaveatGuardUnknown {
		t.Fatalf("stored caveats = %v, want resolver caveat", facts.Caveats)
	}
}

func TestIndexContentSkipUnchangedAndFlagsChange(t *testing.T) {
	ix, rt, ex, st, _ := newTestIndexer(t)
	req := testReq(12, "/ws/a.c", "int a;\n")
	req.FlagsHash = sha256.Sum256([]byte("flags-1"))
	ctx := context.Background()

	if err := ix.IndexContent(ctx, req); err != nil {
		t.Fatalf("first IndexContent: %v", err)
	}
	if err := ix.IndexContent(ctx, req); err != nil {
		t.Fatalf("second IndexContent: %v", err)
	}
	if rt.calls() != 1 {
		t.Fatalf("parse calls = %d, want 1 after unchanged skip", rt.calls())
	}
	extractCalls, _ := ex.calls()
	if extractCalls != 1 {
		t.Fatalf("extract calls = %d, want 1 after unchanged skip", extractCalls)
	}
	if st.replaces() != 1 {
		t.Fatalf("replace calls = %d, want 1 after unchanged skip", st.replaces())
	}

	reqFlags := req
	reqFlags.FlagsHash = sha256.Sum256([]byte("flags-2"))
	if err := ix.IndexContent(ctx, reqFlags); err != nil {
		t.Fatalf("flags-change IndexContent: %v", err)
	}
	if rt.calls() != 2 {
		t.Fatalf("parse calls = %d, want 2 after flags change", rt.calls())
	}
	extractCalls, _ = ex.calls()
	if extractCalls != 2 {
		t.Fatalf("extract calls = %d, want 2 after flags change", extractCalls)
	}
	if st.replaces() != 2 {
		t.Fatalf("replace calls = %d, want 2 after flags change", st.replaces())
	}
	facts, _ := st.facts(12)
	if facts.FlagsHash != reqFlags.FlagsHash {
		t.Fatal("stored flags hash not updated")
	}

	reqForce := reqFlags
	reqForce.Force = true
	if err := ix.IndexContent(ctx, reqForce); err != nil {
		t.Fatalf("force IndexContent: %v", err)
	}
	if st.replaces() != 3 {
		t.Fatalf("replace calls = %d, want 3 after force", st.replaces())
	}
}

func TestIndexContentSkipUnchangedChecksVersionHashes(t *testing.T) {
	events := &eventLog{}
	rt := &fakeRuntime{events: events}
	st := newFakeStore(events)
	ex1 := &fakeExtractor{events: events}
	ex1.setVersions("extract-v1", "grammar-v1", "query-v1")
	ix1 := newIndexer(rt, ex1, st)
	t.Cleanup(ix1.Shutdown)
	req := testReq(13, "/ws/a.c", "int a;\n")
	ctx := context.Background()
	if err := ix1.IndexContent(ctx, req); err != nil {
		t.Fatalf("v1 IndexContent: %v", err)
	}
	if err := ix1.IndexContent(ctx, req); err != nil {
		t.Fatalf("v1 repeat IndexContent: %v", err)
	}
	if st.replaces() != 1 {
		t.Fatalf("replace calls = %d, want 1", st.replaces())
	}

	ex2 := &fakeExtractor{events: events}
	ex2.setVersions("extract-v2", "grammar-v1", "query-v1")
	ix2 := newIndexer(rt, ex2, st)
	t.Cleanup(ix2.Shutdown)
	if err := ix2.IndexContent(ctx, req); err != nil {
		t.Fatalf("v2 IndexContent: %v", err)
	}
	if st.replaces() != 2 {
		t.Fatalf("replace calls = %d, want 2 after version change", st.replaces())
	}
	facts, _ := st.facts(13)
	if facts.ExtractVersion != "extract-v2" {
		t.Fatalf("extract version = %q, want extract-v2", facts.ExtractVersion)
	}
}

func TestIndexContentSkipUnchangedChecksLang(t *testing.T) {
	ix, _, _, st, _ := newTestIndexer(t)
	req := testReq(14, "/ws/a.c", "int a;\n")
	ctx := context.Background()
	if err := ix.IndexContent(ctx, req); err != nil {
		t.Fatalf("first IndexContent: %v", err)
	}
	reqCPP := req
	reqCPP.Lang = model.LangCPP
	if err := ix.IndexContent(ctx, reqCPP); err != nil {
		t.Fatalf("lang-change IndexContent: %v", err)
	}
	if st.replaces() != 2 {
		t.Fatalf("replace calls = %d, want 2 after lang change", st.replaces())
	}
	facts, _ := st.facts(14)
	if facts.Lang != model.LangCPP {
		t.Fatalf("lang = %v, want cpp", facts.Lang)
	}
}

func TestIndexContentChooseLang(t *testing.T) {
	ix, _, ex, st, _ := newTestIndexer(t)
	chosenOps := &fakeTreeOps{}
	ex.chooseFn = func(_ context.Context, src []byte, _ model.Lang) (model.Lang, *parse.Tree, error) {
		return model.LangCPP, parse.NewTree(chosenOps, nil, src, model.LangCPP), nil
	}
	req := testReq(15, "/ws/a.h", "struct A { int x; };\n")
	req.Lang = model.LangUnknown
	if err := ix.IndexContent(context.Background(), req); err != nil {
		t.Fatalf("IndexContent: %v", err)
	}
	_, chooseCalls := ex.calls()
	if chooseCalls != 1 {
		t.Fatalf("choose calls = %d, want 1", chooseCalls)
	}
	facts, ok := st.facts(15)
	if !ok {
		t.Fatal("facts not stored")
	}
	if facts.Lang != model.LangCPP {
		t.Fatalf("facts lang = %v, want cpp", facts.Lang)
	}
	if chosenOps.releases.Load() != 1 {
		t.Fatalf("chosen tree releases = %d, want 1", chosenOps.releases.Load())
	}
}

func TestIndexContentChooseLangFallbackParse(t *testing.T) {
	ix, rt, ex, st, _ := newTestIndexer(t)
	ex.chooseFn = func(_ context.Context, _ []byte, _ model.Lang) (model.Lang, *parse.Tree, error) {
		return model.LangC, nil, nil
	}
	req := testReq(16, "/ws/a.h", "int a;\n")
	req.Lang = model.LangUnknown
	if err := ix.IndexContent(context.Background(), req); err != nil {
		t.Fatalf("IndexContent: %v", err)
	}
	if rt.calls() != 1 {
		t.Fatalf("parse calls = %d, want 1 fallback", rt.calls())
	}
	facts, ok := st.facts(16)
	if !ok || facts.Lang != model.LangC {
		t.Fatalf("facts = %+v, ok=%v", facts, ok)
	}
}

func TestIndexContentChooseLangError(t *testing.T) {
	ix, rt, ex, st, _ := newTestIndexer(t)
	sentinel := errors.New("choose failed")
	ex.chooseFn = func(_ context.Context, _ []byte, _ model.Lang) (model.Lang, *parse.Tree, error) {
		return model.LangUnknown, nil, sentinel
	}
	req := testReq(17, "/ws/a.h", "int a;\n")
	req.Lang = model.LangUnknown
	err := ix.IndexContent(context.Background(), req)
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
	if rt.calls() != 0 || st.replaces() != 0 {
		t.Fatalf("parse=%d replace=%d, want 0/0", rt.calls(), st.replaces())
	}
}

func TestIndexContentPartialParseStopped(t *testing.T) {
	ix, rt, ex, st, _ := newTestIndexer(t)
	ops := &fakeTreeOps{}
	rt.parseFn = func(_ context.Context, lang model.Lang, src []byte) (*parse.Tree, error) {
		return parse.NewTree(ops, nil, src, lang), &parse.StopError{Reason: parse.StopTimeout, Partial: true}
	}
	ex.extractFn = func(_ context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		facts := factsFromMeta(meta)
		facts.Symbols = []model.Symbol{{Name: "partial"}}
		return facts, nil
	}
	req := testReq(18, "/ws/a.c", "int a;\n")
	if err := ix.IndexContent(context.Background(), req); err != nil {
		t.Fatalf("IndexContent: %v", err)
	}
	facts, ok := st.facts(18)
	if !ok {
		t.Fatal("partial facts not stored")
	}
	if !facts.ParseStopped {
		t.Fatal("ParseStopped = false, want true")
	}
	if len(facts.Caveats) != 1 || facts.Caveats[0] != model.CaveatParseStopped {
		t.Fatalf("caveats = %v, want CaveatParseStopped", facts.Caveats)
	}
	if len(facts.Symbols) != 1 || facts.Symbols[0].Name != "partial" {
		t.Fatalf("partial symbols = %+v", facts.Symbols)
	}
	if ops.releases.Load() != 1 {
		t.Fatalf("tree releases = %d, want 1", ops.releases.Load())
	}
}

func TestIndexContentPartialParseStoppedDedupesCaveat(t *testing.T) {
	ix, rt, ex, st, _ := newTestIndexer(t)
	ops := &fakeTreeOps{}
	rt.parseFn = func(_ context.Context, lang model.Lang, src []byte) (*parse.Tree, error) {
		return parse.NewTree(ops, nil, src, lang), &parse.StopError{Reason: parse.StopTimeout, Partial: true}
	}
	ex.extractFn = func(_ context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
		facts := factsFromMeta(meta)
		facts.Caveats = []model.Caveat{model.CaveatParseStopped}
		return facts, nil
	}
	if err := ix.IndexContent(context.Background(), testReq(19, "/ws/a.c", "int a;\n")); err != nil {
		t.Fatalf("IndexContent: %v", err)
	}
	facts, _ := st.facts(19)
	if len(facts.Caveats) != 1 {
		t.Fatalf("caveats = %v, want one", facts.Caveats)
	}
}

func TestIndexContentStoppedWithoutPartialTree(t *testing.T) {
	ix, rt, ex, st, _ := newTestIndexer(t)
	rt.parseFn = func(context.Context, model.Lang, []byte) (*parse.Tree, error) {
		return nil, &parse.StopError{Reason: parse.StopTimeout, Partial: false}
	}
	err := ix.IndexContent(context.Background(), testReq(20, "/ws/a.c", "int a;\n"))
	if !errors.Is(err, parse.ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped", err)
	}
	extractCalls, _ := ex.calls()
	if extractCalls != 0 {
		t.Fatalf("extract calls = %d, want 0", extractCalls)
	}
	if st.replaces() != 0 {
		t.Fatalf("replace calls = %d, want 0", st.replaces())
	}
}

func TestIndexContentTreeStoppedFlag(t *testing.T) {
	ix, rt, _, st, _ := newTestIndexer(t)
	ops := &fakeTreeOps{}
	ops.stopped.Store(true)
	rt.parseFn = func(_ context.Context, lang model.Lang, src []byte) (*parse.Tree, error) {
		return parse.NewTree(ops, nil, src, lang), nil
	}
	if err := ix.IndexContent(context.Background(), testReq(21, "/ws/a.c", "int a;\n")); err != nil {
		t.Fatalf("IndexContent: %v", err)
	}
	facts, _ := st.facts(21)
	if !facts.ParseStopped || len(facts.Caveats) != 1 || facts.Caveats[0] != model.CaveatParseStopped {
		t.Fatalf("facts stopped=%v caveats=%v", facts.ParseStopped, facts.Caveats)
	}
}

func TestIndexContentErrorPropagation(t *testing.T) {
	ctx := context.Background()
	t.Run("parse", func(t *testing.T) {
		ix, rt, ex, st, _ := newTestIndexer(t)
		ops := &fakeTreeOps{}
		sentinel := errors.New("parse boom")
		rt.parseFn = func(_ context.Context, lang model.Lang, src []byte) (*parse.Tree, error) {
			return parse.NewTree(ops, nil, src, lang), sentinel
		}
		err := ix.IndexContent(ctx, testReq(30, "/ws/a.c", "x"))
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want %v", err, sentinel)
		}
		extractCalls, _ := ex.calls()
		if extractCalls != 0 || st.replaces() != 0 {
			t.Fatalf("extract=%d replace=%d, want 0/0", extractCalls, st.replaces())
		}
		if ops.releases.Load() != 1 {
			t.Fatalf("tree releases = %d, want 1", ops.releases.Load())
		}
	})
	t.Run("parse too large", func(t *testing.T) {
		ix, rt, _, _, _ := newTestIndexer(t)
		rt.parseFn = func(context.Context, model.Lang, []byte) (*parse.Tree, error) {
			return nil, parse.ErrTooLarge
		}
		err := ix.IndexContent(ctx, testReq(31, "/ws/a.c", "x"))
		if !errors.Is(err, parse.ErrTooLarge) {
			t.Fatalf("err = %v, want ErrTooLarge", err)
		}
	})
	t.Run("extract", func(t *testing.T) {
		ix, _, ex, st, _ := newTestIndexer(t)
		ops := &fakeTreeOps{}
		ix.rt.(*fakeRuntime).parseFn = func(_ context.Context, lang model.Lang, src []byte) (*parse.Tree, error) {
			return parse.NewTree(ops, nil, src, lang), nil
		}
		sentinel := errors.New("extract boom")
		ex.extractFn = func(context.Context, *parse.Tree, extract.Meta) (model.FileFacts, error) {
			return model.FileFacts{}, sentinel
		}
		err := ix.IndexContent(ctx, testReq(32, "/ws/a.c", "x"))
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want %v", err, sentinel)
		}
		if st.replaces() != 0 {
			t.Fatalf("replace calls = %d, want 0", st.replaces())
		}
		if ops.releases.Load() != 1 {
			t.Fatalf("tree releases = %d, want 1", ops.releases.Load())
		}
	})
	t.Run("resolver", func(t *testing.T) {
		ix, _, _, st, _ := newTestIndexer(t)
		sentinel := errors.New("resolve boom")
		ix.resolver = &fakeResolver{fn: func(context.Context, *model.FileFacts) error { return sentinel }}
		err := ix.IndexContent(ctx, testReq(33, "/ws/a.c", "x"))
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want %v", err, sentinel)
		}
		if st.replaces() != 0 {
			t.Fatalf("replace calls = %d, want 0", st.replaces())
		}
	})
	t.Run("store", func(t *testing.T) {
		ix, _, _, st, _ := newTestIndexer(t)
		sentinel := errors.New("store boom")
		st.replaceErr = sentinel
		err := ix.IndexContent(ctx, testReq(34, "/ws/a.c", "x"))
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want %v", err, sentinel)
		}
	})
	t.Run("load existing", func(t *testing.T) {
		ix, rt, _, st, _ := newTestIndexer(t)
		sentinel := errors.New("load boom")
		st.fileFactsFn = func(context.Context, model.FileID) (model.FileFacts, error) {
			return model.FileFacts{}, sentinel
		}
		err := ix.IndexContent(ctx, testReq(35, "/ws/a.c", "x"))
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want %v", err, sentinel)
		}
		if rt.calls() != 0 || st.replaces() != 0 {
			t.Fatalf("parse=%d replace=%d, want 0/0", rt.calls(), st.replaces())
		}
	})
	t.Run("load not found continues", func(t *testing.T) {
		ix, _, _, st, _ := newTestIndexer(t)
		st.fileFactsFn = func(context.Context, model.FileID) (model.FileFacts, error) {
			return model.FileFacts{}, index.ErrNotFound
		}
		if err := ix.IndexContent(ctx, testReq(36, "/ws/a.c", "x")); err != nil {
			t.Fatalf("IndexContent: %v", err)
		}
		if st.replaces() != 1 {
			t.Fatalf("replace calls = %d, want 1", st.replaces())
		}
	})
}

func TestIndexContentCancelBeforeAndDuring(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		ix, rt, _, st, _ := newTestIndexer(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := ix.IndexContent(ctx, testReq(40, "/ws/a.c", "x"))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if rt.calls() != 0 || st.replaces() != 0 {
			t.Fatalf("parse=%d replace=%d, want 0/0", rt.calls(), st.replaces())
		}
	})
	t.Run("during parse", func(t *testing.T) {
		ix, rt, ex, st, _ := newTestIndexer(t)
		ctx, cancel := context.WithCancel(context.Background())
		ops := &fakeTreeOps{}
		rt.parseFn = func(_ context.Context, lang model.Lang, src []byte) (*parse.Tree, error) {
			cancel()
			return parse.NewTree(ops, nil, src, lang), nil
		}
		err := ix.IndexContent(ctx, testReq(41, "/ws/a.c", "x"))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		extractCalls, _ := ex.calls()
		if extractCalls != 0 || st.replaces() != 0 {
			t.Fatalf("extract=%d replace=%d, want 0/0", extractCalls, st.replaces())
		}
		if ops.releases.Load() != 1 {
			t.Fatalf("tree releases = %d, want 1", ops.releases.Load())
		}
	})
	t.Run("during extract", func(t *testing.T) {
		ix, _, ex, st, _ := newTestIndexer(t)
		ctx, cancel := context.WithCancel(context.Background())
		ex.extractFn = func(_ context.Context, _ *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
			cancel()
			return factsFromMeta(meta), nil
		}
		err := ix.IndexContent(ctx, testReq(42, "/ws/a.c", "x"))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if st.replaces() != 0 {
			t.Fatalf("replace calls = %d, want 0", st.replaces())
		}
	})
	t.Run("during resolve", func(t *testing.T) {
		ix, _, _, st, _ := newTestIndexer(t)
		ctx, cancel := context.WithCancel(context.Background())
		ix.resolver = &fakeResolver{fn: func(context.Context, *model.FileFacts) error {
			cancel()
			return nil
		}}
		err := ix.IndexContent(ctx, testReq(43, "/ws/a.c", "x"))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if st.replaces() != 0 {
			t.Fatalf("replace calls = %d, want 0", st.replaces())
		}
	})
}

func TestIndexContentInvalidFile(t *testing.T) {
	ix, _, _, _, _ := newTestIndexer(t)
	err := ix.IndexContent(context.Background(), testReq(0, "/ws/a.c", "x"))
	if !errors.Is(err, model.ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
}

func TestFactsFor(t *testing.T) {
	ix, _, ex, st, events := newTestIndexer(t)
	resolver := &fakeResolver{}
	ix.resolver = resolver
	req := testReq(50, "/ws/a.c", "int a;\n")
	req.FlagsHash = sha256.Sum256([]byte("flags-1"))
	facts, err := ix.FactsFor(context.Background(), req)
	if err != nil {
		t.Fatalf("FactsFor: %v", err)
	}
	if facts.File != req.File || facts.Path != req.Path || facts.Lang != model.LangC {
		t.Fatalf("facts metadata = %+v", facts)
	}
	if facts.ContentHash != sha256.Sum256(req.Content) || facts.FlagsHash != req.FlagsHash {
		t.Fatalf("facts hashes = %+v", facts)
	}
	if st.replaces() != 0 {
		t.Fatalf("replace calls = %d, want 0", st.replaces())
	}
	if resolver.callCount() != 0 {
		t.Fatalf("resolver calls = %d, want 0", resolver.callCount())
	}
	if got := events.snapshot(); len(got) != 2 {
		t.Fatalf("events = %v, want parse+extract", got)
	}
	extractCalls, _ := ex.calls()
	if extractCalls != 1 {
		t.Fatalf("extract calls = %d, want 1", extractCalls)
	}

	// FactsFor must parse again even if identical facts are stored.
	if err := ix.IndexContent(context.Background(), req); err != nil {
		t.Fatalf("IndexContent: %v", err)
	}
	if _, err := ix.FactsFor(context.Background(), req); err != nil {
		t.Fatalf("second FactsFor: %v", err)
	}
	extractCalls, _ = ex.calls()
	if extractCalls != 3 {
		t.Fatalf("extract calls = %d, want 3", extractCalls)
	}
}

func TestFactsForPartialAndChooseLang(t *testing.T) {
	ix, _, ex, _, _ := newTestIndexer(t)
	ops := &fakeTreeOps{}
	ex.chooseFn = func(_ context.Context, src []byte, _ model.Lang) (model.Lang, *parse.Tree, error) {
		return model.LangCPP, parse.NewTree(ops, nil, src, model.LangCPP), &parse.StopError{Reason: parse.StopTimeout, Partial: true}
	}
	req := testReq(51, "/ws/a.h", "struct A {};\n")
	req.Lang = model.LangUnknown
	facts, err := ix.FactsFor(context.Background(), req)
	if err != nil {
		t.Fatalf("FactsFor: %v", err)
	}
	if facts.Lang != model.LangCPP {
		t.Fatalf("lang = %v, want cpp", facts.Lang)
	}
	if !facts.ParseStopped || len(facts.Caveats) != 1 || facts.Caveats[0] != model.CaveatParseStopped {
		t.Fatalf("stopped=%v caveats=%v", facts.ParseStopped, facts.Caveats)
	}
	if ops.releases.Load() != 1 {
		t.Fatalf("tree releases = %d, want 1", ops.releases.Load())
	}
}

func TestFactsForErrorAndCancel(t *testing.T) {
	ix, _, ex, _, _ := newTestIndexer(t)
	sentinel := errors.New("extract boom")
	ex.extractFn = func(context.Context, *parse.Tree, extract.Meta) (model.FileFacts, error) {
		return model.FileFacts{}, sentinel
	}
	if _, err := ix.FactsFor(context.Background(), testReq(52, "/ws/a.c", "x")); !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ix.FactsFor(ctx, testReq(53, "/ws/a.c", "x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if _, err := ix.FactsFor(context.Background(), testReq(0, "/ws/a.c", "x")); !errors.Is(err, model.ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
}

func TestDeleteFileDelegates(t *testing.T) {
	ix, _, _, st, _ := newTestIndexer(t)
	ctx := context.Background()
	if err := ix.IndexContent(ctx, testReq(60, "/ws/a.c", "x")); err != nil {
		t.Fatalf("IndexContent: %v", err)
	}
	if err := ix.DeleteFile(ctx, 60); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if _, ok := st.facts(60); ok {
		t.Fatal("file still present after DeleteFile")
	}
	sentinel := errors.New("delete boom")
	st.deleteErr = sentinel
	if err := ix.DeleteFile(ctx, 60); !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
}

func TestIndexContentFileStoredHook(t *testing.T) {
	events := &eventLog{}
	rt := &fakeRuntime{events: events}
	ex := &fakeExtractor{events: events}
	st := newFakeStore(events)
	type call struct {
		path    string
		created bool
		stored  bool
	}
	var calls []call
	ix := newIndexer(rt, ex, st, WithFileStoredHook(func(_ context.Context, path string, created bool) {
		events.add("hook")
		_, stored := st.facts(21)
		calls = append(calls, call{path: path, created: created, stored: stored})
	}))
	t.Cleanup(ix.Shutdown)
	ctx := context.Background()

	req := testReq(21, "/ws/a.c", "int a;\n")
	if err := ix.IndexContent(ctx, req); err != nil {
		t.Fatalf("first IndexContent: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("hook calls = %d, want 1", len(calls))
	}
	if calls[0].path != req.Path || !calls[0].created || !calls[0].stored {
		t.Fatalf("first hook call = %+v, want path=%q created=true stored=true", calls[0], req.Path)
	}
	got := events.snapshot()
	want := []string{"parse", "extract", "store", "hook"}
	if len(got) != len(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events = %v, want %v", got, want)
		}
	}

	// Unchanged content skips both the store write and the hook.
	if err := ix.IndexContent(ctx, req); err != nil {
		t.Fatalf("unchanged IndexContent: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("hook calls after unchanged = %d, want 1", len(calls))
	}

	// A changed existing file calls the hook with created=false.
	req2 := testReq(21, "/ws/a.c", "int b;\n")
	if err := ix.IndexContent(ctx, req2); err != nil {
		t.Fatalf("changed IndexContent: %v", err)
	}
	if len(calls) != 2 || calls[1].created || !calls[1].stored {
		t.Fatalf("changed hook call = %+v, want created=false stored=true", calls)
	}

	// Forced reindex of an existing file also reports created=false.
	req3 := req2
	req3.Force = true
	if err := ix.IndexContent(ctx, req3); err != nil {
		t.Fatalf("force IndexContent: %v", err)
	}
	if len(calls) != 3 || calls[2].created || !calls[2].stored {
		t.Fatalf("force hook call = %+v, want created=false stored=true", calls)
	}
}

func TestIndexContentFileStoredHookSkippedOnStoreError(t *testing.T) {
	events := &eventLog{}
	rt := &fakeRuntime{events: events}
	ex := &fakeExtractor{events: events}
	st := newFakeStore(events)
	calls := 0
	ix := newIndexer(rt, ex, st, WithFileStoredHook(func(context.Context, string, bool) { calls++ }))
	t.Cleanup(ix.Shutdown)
	sentinel := errors.New("store boom")
	st.replaceErr = sentinel
	err := ix.IndexContent(context.Background(), testReq(22, "/ws/a.c", "int a;\n"))
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
	if calls != 0 {
		t.Fatalf("hook calls = %d, want 0", calls)
	}
}

func TestFileStoredHookRunsBeforeTaskCompletes(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	var once bool
	ix, _, _, _, _ := newTestIndexer(t, WithFileStoredHook(func(context.Context, string, bool) {
		if !once {
			once = true
			close(started)
		}
		<-release
	}))
	if err := ix.Submit(context.Background(), testReq(23, "/ws/a.c", "int a;\n")); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("hook did not run")
	}
	if st := ix.Status(); st.InFlight == 0 {
		t.Fatalf("status reported idle while hook was still running: %+v", st)
	}
	close(release)
	released = true
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := ix.Status()
		if st.Queued == 0 && st.InFlight == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pipeline did not become idle: %+v", st)
		}
		time.Sleep(time.Millisecond)
	}
}
