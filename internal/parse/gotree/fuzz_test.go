package gotree_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

const fuzzMaxSourceBytes = 64 << 10

// FuzzParse replays the committed seed corpus in normal `go test` runs and
// mutates only under an explicit -fuzz run. Any ErrInternal is a failure.
func FuzzParse(f *testing.F) {
	seeds := []struct {
		lang byte
		src  string
	}{
		{0, ""},
		{0, "int x;"},
		{0, "int x = ;"},
		{0, "/* unterminated"},
		{0, "#if 0\n{{{{\n#endif\nint ok;"},
		{0, "\x00\x00\x00"},
		{0, "typedef struct { int a; } S; struct S v;"},
		{0, "int f(void) { return 1; }\x80\xff"},
		{0, "#define M(a,b) a##b\n#define N(a) M(a,\n"},
		{0, "int f(void) { return 1; }\n"},
		{1, ""},
		{1, "namespace n { class C {"},
		{1, "auto s = R\"raw(unterminated"},
		{1, "template <typename T> T f(T x) { return x <; }"},
		{1, "int f() { return 1; }\xfe\xff"},
		{1, "namespace demo { class Box { public: int get() const; }; }\n"},
	}
	for _, seed := range seeds {
		f.Add(seed.lang, []byte(seed.src))
	}
	f.Fuzz(func(t *testing.T, langSel byte, src []byte) {
		if len(src) > fuzzMaxSourceBytes {
			t.Skip("input exceeds fuzz budget")
		}
		lang := model.LangC
		if langSel%2 == 1 {
			lang = model.LangCPP
		}
		rt := newTestRuntime(t, parse.Config{
			MaxSourceBytes: fuzzMaxSourceBytes,
			Timeout:        250 * time.Millisecond,
		})
		tree, err := rt.Parse(context.Background(), lang, src)
		if errors.Is(err, parse.ErrInternal) {
			t.Fatalf("Parse returned ErrInternal: %v", err)
		}
		if err != nil {
			if !errors.Is(err, parse.ErrStopped) && !errors.Is(err, parse.ErrTooLarge) {
				t.Fatalf("Parse unexpected error: %v", err)
			}
			if tree == nil {
				return
			}
		} else if tree == nil {
			t.Fatal("Parse returned nil tree without error")
		}
		defer tree.Release()

		root := tree.Root()
		if !root.Valid() {
			t.Fatal("Parse returned tree with invalid root")
		}
		stopped, reason := tree.Stopped()
		if stopped != errors.Is(err, parse.ErrStopped) {
			t.Fatalf("stopped=%v reason=%v inconsistent with err=%v", stopped, reason, err)
		}
		root.Walk(func(n parse.Node) bool {
			span := n.Span()
			if span.End < span.Start || uint64(span.End) > uint64(len(src)) {
				t.Fatalf("node span out of bounds: %v (len=%d)", span, len(src))
			}
			return true
		})
	})
}
