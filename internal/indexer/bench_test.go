package indexer

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"testing"

	"lwclangd/internal/extract"
	"lwclangd/internal/index/sqlite"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
)

// BenchmarkIndexBuild indexes a small synthetic workspace with the real
// parser, extractor and SQLite store. Run explicitly, not as a unit test.
func BenchmarkIndexBuild(b *testing.B) {
	const files = 16
	rt := gotree.New(parse.Config{})
	defer func() { _ = rt.Close() }()
	ex := extract.New(rt)
	dir := b.TempDir()
	store, err := sqlite.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		b.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	ix := New(rt, ex, store, WithWorkers(1))
	defer ix.Shutdown()
	ctx := context.Background()
	flags := sha256.Sum256([]byte("bench-flags"))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for j := 0; j < files; j++ {
			content := fmt.Sprintf("int f_%d_%d(int x) { return x + %d; }\n", i, j, j)
			path := filepath.Join(dir, fmt.Sprintf("bench_%d_%d.c", i, j))
			req := model.IndexRequest{
				File:      model.ComputeFileID(path),
				Path:      path,
				Content:   []byte(content),
				Lang:      model.LangC,
				FlagsHash: flags,
			}
			if err := ix.IndexContent(ctx, req); err != nil {
				b.Fatalf("IndexContent: %v", err)
			}
		}
	}
}
