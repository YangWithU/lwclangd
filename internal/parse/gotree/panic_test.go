package gotree

import (
	"context"
	"errors"
	"sync"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/parsetest"
)

// A zero sync.Pool returns nil; checkoutParser's type assertion then panics.
// The adapter must recover and return ErrInternal instead of crashing.
func TestParsePanicRecoveredAsInternal(t *testing.T) {
	a := New(parse.Config{})
	defer a.Close()
	ls, err := a.stateFor(model.LangC)
	if err != nil {
		t.Fatalf("stateFor: %v", err)
	}
	ls.pool = sync.Pool{}
	tree, err := a.Parse(context.Background(), model.LangC, []byte("int x;\n"))
	if !errors.Is(err, parse.ErrInternal) {
		t.Fatalf("Parse panic error = %v, want ErrInternal", err)
	}
	if tree != nil {
		tree.Release()
		t.Fatal("panic path returned a tree")
	}
}

func TestReparsePanicRecoveredAsInternal(t *testing.T) {
	a := New(parse.Config{})
	defer a.Close()
	src := []byte("int x;\n")
	old, err := a.Parse(context.Background(), model.LangC, src)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	oldRoot := old.Root()
	ls, err := a.stateFor(model.LangC)
	if err != nil {
		t.Fatalf("stateFor: %v", err)
	}
	ls.pool = sync.Pool{}
	edit, next := parsetest.MakeByteEdit(src, len(src), len(src), "int y;\n")
	out, err := a.Reparse(context.Background(), model.LangC, next, old, []parse.Edit{edit})
	if !errors.Is(err, parse.ErrInternal) {
		t.Fatalf("Reparse panic error = %v, want ErrInternal", err)
	}
	if out != nil {
		out.Release()
		t.Fatal("panic path returned a tree")
	}
	if !old.Released() || oldRoot.Valid() {
		t.Fatal("old tree/nodes must be invalid after panic path")
	}
}
