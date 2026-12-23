package gotree_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/parsetest"
)

var updateGolden = flag.Bool("update", false, "update parse golden files")

type fixtureCase struct {
	lang        parse.Lang
	rel         string
	clean       bool
	wantErrors  bool
	description string
}

var fixtures = []fixtureCase{
	{lang: model.LangC, rel: "c/basic.c", clean: true, description: "basic C declarations, macros, calls, fields, scopes"},
	{lang: model.LangC, rel: "c/error.c", clean: false, wantErrors: true, description: "C syntax error recovery"},
	{lang: model.LangC, rel: "c/vendor.c", clean: false, wantErrors: true, description: "vendor macro recovery"},
	{lang: model.LangCPP, rel: "cpp/basic.cpp", clean: true, description: "basic C++ namespaces, classes, methods, templates"},
	{lang: model.LangCPP, rel: "cpp/error.cpp", clean: false, wantErrors: true, description: "C++ syntax error recovery"},
}

func fixturePath(rel string) string {
	return filepath.Join("testdata", "src", filepath.FromSlash(rel))
}

func readFixture(t *testing.T, rel string) []byte {
	t.Helper()
	src, err := os.ReadFile(fixturePath(rel))
	if err != nil {
		t.Fatalf("read fixture %s: %v", rel, err)
	}
	return src
}

func parseBytes(t *testing.T, rt parse.Runtime, lang parse.Lang, src []byte) *parse.Tree {
	t.Helper()
	tree, err := rt.Parse(context.Background(), lang, src)
	if err != nil {
		t.Fatalf("Parse(%v): %v", lang, err)
	}
	if tree == nil {
		t.Fatal("Parse returned nil tree")
	}
	return tree
}

func parseFixture(t *testing.T, rt parse.Runtime, tc fixtureCase) (*parse.Tree, []byte) {
	t.Helper()
	src := readFixture(t, tc.rel)
	tree := parseBytes(t, rt, tc.lang, src)
	return tree, src
}

func sourceSHA(src []byte) string {
	sum := sha256.Sum256(src)
	return hex.EncodeToString(sum[:])
}

func digestHex(t *testing.T, tree *parse.Tree) string {
	t.Helper()
	d, err := parsetest.DigestTree(tree)
	if err != nil {
		t.Fatalf("DigestTree: %v", err)
	}
	return hex.EncodeToString(d[:])
}

func assertSameTree(t *testing.T, got, want *parse.Tree, label string) {
	t.Helper()
	gotD, err := parsetest.DigestTree(got)
	if err != nil {
		t.Fatalf("%s: digest got: %v", label, err)
	}
	wantD, err := parsetest.DigestTree(want)
	if err != nil {
		t.Fatalf("%s: digest want: %v", label, err)
	}
	if gotD != wantD {
		t.Fatalf("%s: digest mismatch got=%x want=%x first difference: %s",
			label, gotD, wantD, parsetest.FirstDifference(got.Root(), want.Root()))
	}
	if diff := parsetest.FirstDifference(got.Root(), want.Root()); diff != "" {
		t.Fatalf("%s: structure mismatch: %s", label, diff)
	}
}

func requireClean(t *testing.T, tree *parse.Tree, label string) {
	t.Helper()
	if !parsetest.IsCleanTree(tree) {
		t.Fatalf("%s: tree is not clean", label)
	}
}

func writeFileAtomic(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".golden-*")
	if err != nil {
		t.Fatalf("create temp for %s: %v", path, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		t.Fatalf("write temp for %s: %v", path, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		t.Fatalf("close temp for %s: %v", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		t.Fatalf("rename golden %s: %v", path, err)
	}
}

type stagedGolden struct {
	path string
	data []byte
}

func compareOrStageGoldens(t *testing.T, staged []stagedGolden) {
	t.Helper()
	if *updateGolden {
		// Write only after every golden has been computed without error.
		for _, g := range staged {
			writeFileAtomic(t, g.path, g.data)
		}
		return
	}
	for _, g := range staged {
		want, err := os.ReadFile(g.path)
		if err != nil {
			t.Fatalf("read golden %s: %v (run with -update to create)", g.path, err)
		}
		if !bytes.Equal(want, g.data) {
			t.Fatalf("golden mismatch for %s:\n%s", g.path, goldenMismatch(want, g.data))
		}
	}
}

func goldenMismatch(want, got []byte) string {
	wantLines := strings.Split(string(want), "\n")
	gotLines := strings.Split(string(got), "\n")
	limit := len(wantLines)
	if len(gotLines) < limit {
		limit = len(gotLines)
	}
	for i := 0; i < limit; i++ {
		if wantLines[i] != gotLines[i] {
			return "first difference at line " + itoa(i+1) + ":\nwant: " + wantLines[i] + "\ngot:  " + gotLines[i] +
				"\nwant digest: " + goldenField(wantLines, "tree_digest") +
				"\ngot digest:  " + goldenField(gotLines, "tree_digest")
		}
	}
	if len(wantLines) != len(gotLines) {
		return "line count mismatch: want " + itoa(len(wantLines)) + " got " + itoa(len(gotLines))
	}
	return "content differs"
}

func goldenField(lines []string, key string) string {
	prefix := key + ": "
	for _, line := range lines {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	return ""
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func checkNoInternal(t *testing.T, err error, label string) {
	t.Helper()
	if errors.Is(err, parse.ErrInternal) {
		t.Fatalf("%s: unexpected ErrInternal: %v", label, err)
	}
}

func findNode(root parse.Node, kind string) parse.Node {
	var found parse.Node
	root.Walk(func(n parse.Node) bool {
		if !found.Valid() && n.Kind() == kind {
			found = n
		}
		return !found.Valid()
	})
	return found
}
