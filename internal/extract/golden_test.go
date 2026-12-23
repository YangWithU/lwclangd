package extract

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
)

var updateGolden = flag.Bool("update", false, "update extract golden files")

type goldenCase struct {
	name string
	rel  string
	lang model.Lang
}

var goldenCases = []goldenCase{
	{name: "c_basic", rel: "c/basic.c", lang: model.LangC},
	{name: "c_declarators", rel: "c/declarators.c", lang: model.LangC},
	{name: "c_guards", rel: "c/guards.c", lang: model.LangC},
	{name: "c_includes", rel: "c/includes.c", lang: model.LangC},
	{name: "c_vendor", rel: "c/vendor.c", lang: model.LangC},
	{name: "cpp_basic", rel: "cpp/basic.cpp", lang: model.LangCPP},
	{name: "cpp_classes", rel: "cpp/classes.cpp", lang: model.LangCPP},
}

func fixtureBytes(t *testing.T, rel string) []byte {
	t.Helper()
	p := filepath.Join("testdata", "fixtures", filepath.FromSlash(rel))
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read fixture %s: %v", rel, err)
	}
	return data
}

func TestGoldenFacts(t *testing.T) {
	rt := gotree.New(parse.Config{})
	defer rt.Close()
	ext := New(rt)
	for _, tc := range goldenCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			src := fixtureBytes(t, tc.rel)
			tree, err := rt.Parse(context.Background(), tc.lang, src)
			if err != nil {
				t.Fatalf("parse %s: %v", tc.rel, err)
			}
			defer tree.Release()
			meta := Meta{
				File:        model.ComputeFileID(tc.rel),
				Path:        tc.rel,
				Lang:        tc.lang,
				ContentHash: sha256.Sum256(src),
			}
			facts, err := ext.Extract(context.Background(), tree, meta)
			if err != nil {
				t.Fatalf("extract %s: %v", tc.rel, err)
			}
			got, err := json.MarshalIndent(facts, "", "  ")
			if err != nil {
				t.Fatalf("marshal facts: %v", err)
			}
			got = append(got, '\n')
			goldenPath := filepath.Join("testdata", "golden", tc.name+".json")
			if *updateGolden {
				if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
					t.Fatalf("mkdir golden: %v", err)
				}
				if err := os.WriteFile(goldenPath, got, 0o644); err != nil {
					t.Fatalf("write golden: %v", err)
				}
				return
			}
			want, err := os.ReadFile(goldenPath)
			if err != nil {
				t.Fatalf("read golden %s (run with -update): %v", goldenPath, err)
			}
			if string(got) != string(want) {
				t.Fatalf("golden mismatch for %s; run go test ./internal/extract -run TestGoldenFacts -update", tc.name)
			}
		})
	}
}
