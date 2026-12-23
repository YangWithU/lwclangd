package gotree_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/parsetest"
)

func TestCloseIdempotentAndCallerTreeSurvives(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})
	src := []byte("int close_fn(int x) { return x; }\n")
	tree := parseBytes(t, rt, model.LangC, src)
	if err := rt.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if !tree.Root().Valid() {
		t.Fatal("Close released a caller-owned tree")
	}
	if _, err := rt.Parse(context.Background(), model.LangC, src); !errors.Is(err, parse.ErrClosed) {
		t.Fatalf("Parse after Close error = %v, want ErrClosed", err)
	}
	if _, err := rt.Reparse(context.Background(), model.LangC, src, tree, nil); !errors.Is(err, parse.ErrClosed) {
		t.Fatalf("Reparse after Close error = %v, want ErrClosed", err)
	}
	if issues := rt.ValidateQueryPatterns(); len(issues) == 0 {
		t.Fatal("ValidateQueryPatterns after Close returned no issue")
	}
	tree.Release()
}

func TestReleaseInvalidatesNodesAndDoubleReleaseIsSafe(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})
	src := []byte("int f(int x) { return x + 1; }\n")
	a := parseBytes(t, rt, model.LangC, src)
	root := a.Root()
	child := root.Child(0)
	if !root.Valid() || !child.Valid() {
		t.Fatal("fresh tree nodes must be valid")
	}
	a.Release()
	a.Release()
	if !a.Released() || root.Valid() || child.Valid() {
		t.Fatal("release must invalidate tree and all nodes")
	}
	if root.Kind() != "" || root.Span() != (parse.Span{}) || root.Text() != "" ||
		root.ChildCount() != 0 || root.Parent().Valid() || root.NextNamedSibling().Valid() {
		t.Fatal("released node returned non-zero values")
	}

	b := parseBytes(t, rt, model.LangC, []byte("int g(int x) { return x * 2; }\n"))
	bDigest, err := parsetest.DigestTree(b)
	if err != nil {
		t.Fatalf("digest b: %v", err)
	}
	// Releasing the old handle again must not disturb the later tree.
	a.Release()
	if !b.Root().Valid() {
		t.Fatal("second release of old tree damaged later tree")
	}
	gotDigest, err := parsetest.DigestTree(b)
	if err != nil {
		t.Fatalf("digest b after stale release: %v", err)
	}
	if gotDigest != bDigest {
		t.Fatal("later tree changed after stale release")
	}
	b.Release()
}

func TestReparseConsumesOldAndNoEditOwnership(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})
	src := []byte("int owned(int x) { return x; }\n")

	// No-edit same source returns old without releasing it.
	old := parseBytes(t, rt, model.LangC, src)
	oldRoot := old.Root()
	same, err := rt.Reparse(context.Background(), model.LangC, append([]byte(nil), src...), old, nil)
	if err != nil {
		t.Fatalf("no-edit same source: %v", err)
	}
	if same != old || old.Released() || !oldRoot.Valid() {
		t.Fatal("no-edit same-source Reparse must return the live old tree")
	}
	old.Release()
	old.Release()

	// No-edit different source consumes old and returns a fresh tree.
	old2 := parseBytes(t, rt, model.LangC, src)
	old2Root := old2.Root()
	nextSrc := append(append([]byte(nil), src...), []byte("int extra;\n")...)
	next, err := rt.Reparse(context.Background(), model.LangC, nextSrc, old2, nil)
	if err != nil {
		t.Fatalf("no-edit different source: %v", err)
	}
	if next == old2 || !old2.Released() || old2Root.Valid() {
		t.Fatal("different-source Reparse must consume old and return a new tree")
	}
	fresh := parseBytes(t, rt, model.LangC, nextSrc)
	requireSameStructure(t, next, fresh, "no_edit_different_source")
	next.Release()
	fresh.Release()

	// Successful edit consumes old and invalidates old nodes.
	old3 := parseBytes(t, rt, model.LangC, src)
	old3Root := old3.Root()
	edit, edited := parsetest.MakeByteEdit(src, len(src), len(src), "int added;\n")
	inc, err := rt.Reparse(context.Background(), model.LangC, edited, old3, []parse.Edit{edit})
	if err != nil {
		t.Fatalf("edit Reparse: %v", err)
	}
	if !old3.Released() || old3Root.Valid() {
		t.Fatal("edit Reparse must consume old and invalidate old nodes")
	}
	if !bytes.Equal(inc.Source(), edited) {
		t.Fatal("incremental tree source mismatch")
	}
	inc.Release()
}
