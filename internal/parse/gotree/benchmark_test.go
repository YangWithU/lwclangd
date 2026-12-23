package gotree_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
	"lwclangd/internal/parse/parsetest"
)

func readFixtureTB(tb testing.TB, rel string) []byte {
	tb.Helper()
	src, err := os.ReadFile(filepath.Join("testdata", "src", filepath.FromSlash(rel)))
	if err != nil {
		tb.Fatalf("read fixture %s: %v", rel, err)
	}
	return src
}

func requireCompleteParse(tb testing.TB, rt parse.Runtime, lang parse.Lang, src []byte) *parse.Tree {
	tb.Helper()
	tree, err := rt.Parse(context.Background(), lang, src)
	if err != nil {
		tb.Fatalf("preflight Parse: %v", err)
	}
	if tree == nil {
		tb.Fatal("preflight Parse returned nil tree")
	}
	if !parsetest.IsCleanTree(tree) {
		tb.Fatal("preflight parse is not clean")
	}
	span := tree.Root().Span()
	if span.Start != 0 || uint64(span.End) != uint64(len(src)) {
		tb.Fatalf("preflight root span = %v, want 0..%d", span, len(src))
	}
	if stopped, reason := tree.Stopped(); stopped {
		tb.Fatalf("preflight parse stopped early: %v", reason)
	}
	return tree
}

func benchmarkParse(b *testing.B, lang parse.Lang, rel string) {
	b.Helper()
	src := readFixtureTB(b, rel)
	rt := gotree.New(parse.Config{})
	defer rt.Close()
	pre := requireCompleteParse(b, rt, lang, src)
	pre.Release()

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tree, err := rt.Parse(context.Background(), lang, src)
		if err != nil {
			b.Fatal(err)
		}
		if tree == nil || !tree.Root().Valid() {
			b.Fatal("parse returned an invalid tree")
		}
		tree.Release()
	}
}

func BenchmarkParseC(b *testing.B) {
	benchmarkParse(b, model.LangC, "c/basic.c")
}

func BenchmarkParseCPP(b *testing.B) {
	benchmarkParse(b, model.LangCPP, "cpp/basic.cpp")
}

func BenchmarkReparseSingleByte(b *testing.B) {
	src := readFixtureTB(b, "c/basic.c")
	rt := gotree.New(parse.Config{})
	defer rt.Close()

	pos := len(src) / 2
	edit, next := parsetest.MakeByteEdit(src, pos, pos, " ")

	// Preflight parity: incremental and fresh results must match before any
	// timing happens.
	preOld := requireCompleteParse(b, rt, model.LangC, src)
	preInc, err := rt.Reparse(context.Background(), model.LangC, next, preOld, []parse.Edit{edit})
	if err != nil {
		b.Fatalf("preflight Reparse: %v", err)
	}
	preFresh := requireCompleteParse(b, rt, model.LangC, next)
	if d1, e1 := parsetest.DigestTree(preInc); e1 != nil {
		b.Fatalf("preflight digest incremental: %v", e1)
	} else if d2, e2 := parsetest.DigestTree(preFresh); e2 != nil {
		b.Fatalf("preflight digest fresh: %v", e2)
	} else if d1 != d2 {
		b.Fatalf("preflight parity mismatch: %s", parsetest.FirstDifference(preInc.Root(), preFresh.Root()))
	}
	preInc.Release()
	preFresh.Release()

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		old, err := rt.Parse(context.Background(), model.LangC, src)
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		inc, err := rt.Reparse(context.Background(), model.LangC, next, old, []parse.Edit{edit})
		if err != nil {
			b.Fatal(err)
		}
		inc.Release()
	}
}

func BenchmarkQueryC(b *testing.B) {
	src := readFixtureTB(b, "c/basic.c")
	rt := gotree.New(parse.Config{})
	defer rt.Close()
	tree := requireCompleteParse(b, rt, model.LangC, src)
	defer tree.Release()

	preCount := 0
	if err := rt.Query(context.Background(), model.LangC, tree, parse.QueryAll, func(parse.Match) bool {
		preCount++
		return true
	}); err != nil {
		b.Fatalf("preflight Query: %v", err)
	}
	if preCount == 0 {
		b.Fatal("preflight Query matched nothing")
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		count := 0
		if err := rt.Query(context.Background(), model.LangC, tree, parse.QueryAll, func(parse.Match) bool {
			count++
			return true
		}); err != nil {
			b.Fatal(err)
		}
		if count != preCount {
			b.Fatalf("Query match count changed: got %d want %d", count, preCount)
		}
	}
}

func BenchmarkTagsC(b *testing.B) {
	src := readFixtureTB(b, "c/basic.c")
	rt := gotree.New(parse.Config{})
	defer rt.Close()
	tree := requireCompleteParse(b, rt, model.LangC, src)
	defer tree.Release()

	preTags, err := rt.Tags(context.Background(), model.LangC, tree)
	if err != nil {
		b.Fatalf("preflight Tags: %v", err)
	}
	if len(preTags) == 0 {
		b.Fatal("preflight Tags returned nothing")
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tags, err := rt.Tags(context.Background(), model.LangC, tree)
		if err != nil {
			b.Fatal(err)
		}
		if len(tags) != len(preTags) {
			b.Fatalf("Tags count changed: got %d want %d", len(tags), len(preTags))
		}
	}
}
