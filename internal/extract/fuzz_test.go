package extract

import (
	"context"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
)

func FuzzExtract(f *testing.F) {
	seeds := []struct {
		src  string
		lang uint8
	}{
		{"", 0},
		{"int x;\n", 0},
		{"#include <stdio.h>\n#define X 1\nint f(int a){return a+X;}\n", 0},
		{"#ifndef G\n#define G\n#ifdef X\nint a;\n#else\nint b;\n#endif\n#endif\n", 0},
		{"#if UNKNOWN || 1\nint a;\n#endif\n#if 0\n#define D 1\n#endif\n", 0},
		{"#define __IO volatile\n__IO uint32_t CCR;\n", 0},
		{"#define F(a, ...) do { a; } while (0)\n#define G(a,b) a##b\n", 0},
		{"#define NONNULL(m) __attribute__((__nonnull__(m)))\nint f(int *p) NONNULL(1);\n", 0},
		{"typedef struct { int x, *y; char n[4]; } T;\ntypedef enum { A, B } E;\n", 0},
		{"namespace ns { class C { public: int m(); }; }\n", 1},
		{"template<class T> struct Box { T v; };\nusing P = int*;\n", 1},
		{"struct S { union { int a; int b; } u; int (*cb)(void); };\n", 0},
		{"#if 0\nvoid f() {\n#endif\nint x;\n", 0},
		{"/* unterminated\n#if X\nint x;\n", 0},
		{"#include \"a\\b.h\"\n#include <c.h>\n#include MACRO\n", 0},
		{"\xff\xfe\x00int x;\n", 0},
	}
	for _, s := range seeds {
		f.Add([]byte(s.src), s.lang)
	}
	rt := gotree.New(parse.Config{})
	defer rt.Close()
	e := New(rt)
	f.Fuzz(func(t *testing.T, src []byte, langSel uint8) {
		lang := model.LangC
		if langSel%2 == 1 {
			lang = model.LangCPP
		}
		tree, err := rt.Parse(context.Background(), lang, src)
		if tree == nil {
			return
		}
		defer tree.Release()
		_ = err
		facts, ferr := e.Extract(context.Background(), tree, Meta{
			File: model.FileID(1),
			Path: "fuzz.c",
			Lang: lang,
		})
		if ferr != nil {
			t.Fatalf("Extract returned error for %d bytes: %v", len(src), ferr)
		}
		checkFactInvariants(t, facts, len(src))
		if facts.ParseErrors < 0 || facts.ParseErrors > 1<<20 {
			t.Fatalf("unreasonable parse error count: %d", facts.ParseErrors)
		}
		for _, s := range facts.Symbols {
			if s.Span.Start > s.Span.End || int(s.Span.End) > len(src) {
				t.Fatalf("symbol span out of bounds: %+v len=%d", s.Span, len(src))
			}
			if s.NameSpan.Start > s.NameSpan.End || int(s.NameSpan.End) > len(src) {
				t.Fatalf("name span out of bounds: %+v len=%d", s.NameSpan, len(src))
			}
		}
	})
}
