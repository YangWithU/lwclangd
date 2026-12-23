package gotree_test

import (
	"bytes"
	"context"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/parsetest"
)

func requireSameDigest(t *testing.T, inc, fresh *parse.Tree, label string) {
	t.Helper()
	incDigest, err := parsetest.DigestTree(inc)
	if err != nil {
		t.Fatalf("%s: digest incremental: %v", label, err)
	}
	freshDigest, err := parsetest.DigestTree(fresh)
	if err != nil {
		t.Fatalf("%s: digest fresh: %v", label, err)
	}
	if incDigest != freshDigest {
		t.Fatalf("%s: digest mismatch inc=%x fresh=%x: %s", label, incDigest, freshDigest,
			parsetest.FirstDifference(inc.Root(), fresh.Root()))
	}
	if diff := parsetest.FirstDifference(inc.Root(), fresh.Root()); diff != "" {
		t.Fatalf("%s: structure mismatch: %s", label, diff)
	}
}

func TestIncrementalClampStart(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})
	cases := []struct {
		name string
		lang parse.Lang
		src  string
		sub  string
		repl string
	}{
		{
			name: "c_shorter_number", lang: model.LangC,
			src: "int value = 12345;\nint other = 2;\n", sub: "12345", repl: "1",
		},
		{
			name: "c_shorter_identifier", lang: model.LangC,
			src: "int alpha = 1;\nint beta = 2;\n", sub: "alpha", repl: "a",
		},
		{
			name: "c_longer_identifier", lang: model.LangC,
			src: "int x = 1;\nint y = 2;\n", sub: "int x =", repl: "int long_name =",
		},
		{
			name: "cpp_shorter_suffix", lang: model.LangCPP,
			src: "unsigned long value = 12345UL;\nint other = 2;\n", sub: "12345UL", repl: "1UL",
		},
		{
			name: "cpp_shorter_string", lang: model.LangCPP,
			src: "const char *name = \"hello world\";\nint n = 1;\n", sub: "\"hello world\"", repl: "\"a\"",
		},
		{
			name: "cpp_keyword_length_change", lang: model.LangCPP,
			src: "int value = 1;\nlong other = 2;\n", sub: "int value", repl: "long value",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			p := subIndex(t, src, tc.sub)
			edit, next := parsetest.MakeByteEdit(src, p, p+len(tc.sub), tc.repl)
			old := parseBytes(t, rt, tc.lang, src)
			oldRoot := old.Root()
			inc, err := rt.Reparse(context.Background(), tc.lang, next, old, []parse.Edit{edit})
			if err != nil {
				t.Fatalf("Reparse: %v", err)
			}
			if !old.Released() || oldRoot.Valid() {
				t.Fatal("old tree/nodes must be invalid after Reparse")
			}
			fresh := parseBytes(t, rt, tc.lang, next)
			defer fresh.Release()
			defer inc.Release()
			requireSameStructure(t, inc, fresh, tc.name)
		})
	}
}

func TestIncrementalSuffixReuse(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})
	for _, lang := range []parse.Lang{model.LangC, model.LangCPP} {
		lang := lang
		t.Run(langName(lang), func(t *testing.T) {
			src := sessionSource(lang, 400)
			lines := lineRanges(src)
			idx := 0
			if lang == model.LangCPP {
				idx = 1
			}
			start, end := lines[idx][0], lines[idx][1]
			if start > len(src)/10 {
				t.Fatalf("edit is not near the head: start=%d len=%d", start, len(src))
			}
			replacement := "int suffix_reuse_header(int x) { return x * 9999 + 1; }\n"
			edit, next := parsetest.MakeByteEdit(src, start, end, replacement)
			if len(next) <= len(src) {
				t.Fatalf("suffix reuse edit must change length: old=%d new=%d", len(src), len(next))
			}
			old := parseBytes(t, rt, lang, src)
			oldRoot := old.Root()
			inc, err := rt.Reparse(context.Background(), lang, next, old, []parse.Edit{edit})
			if err != nil {
				t.Fatalf("Reparse: %v", err)
			}
			if !old.Released() || oldRoot.Valid() {
				t.Fatal("old tree/nodes must be invalid after Reparse")
			}
			if !bytes.Equal(inc.Source(), next) {
				t.Fatal("incremental source mismatch")
			}
			fresh := parseBytes(t, rt, lang, next)
			defer fresh.Release()
			defer inc.Release()
			requireSameStructure(t, inc, fresh, "suffix_reuse_"+langName(lang))
		})
	}
}

func TestIncrementalFreshFallback(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})

	t.Run("error_edit_matches_fresh_error_tree", func(t *testing.T) {
		src := []byte("int keep(int x) { return x + 1; }\n")
		edit, next := parsetest.MakeByteEdit(src, len(src)-2, len(src)-1, "")
		old := parseBytes(t, rt, model.LangC, src)
		oldRoot := old.Root()
		inc, err := rt.Reparse(context.Background(), model.LangC, next, old, []parse.Edit{edit})
		if err != nil {
			t.Fatalf("Reparse: %v", err)
		}
		if !old.Released() || oldRoot.Valid() {
			t.Fatal("old tree/nodes must be invalid after fallback Reparse")
		}
		fresh := parseBytes(t, rt, model.LangC, next)
		defer fresh.Release()
		defer inc.Release()
		if parsetest.IsCleanTree(fresh) {
			t.Fatal("error edit fixture unexpectedly parsed clean")
		}
		if parsetest.IsCleanTree(inc) {
			t.Fatal("incremental result of error edit must not claim to be clean")
		}
		requireSameDigest(t, inc, fresh, "error_edit")
	})

	t.Run("repair_edit_matches_fresh_clean_tree", func(t *testing.T) {
		src := []byte("int repair(int x) { return x + 1;\n")
		old := parseBytes(t, rt, model.LangC, src)
		if parsetest.IsCleanTree(old) {
			t.Fatal("repair fixture should start error-bearing")
		}
		oldRoot := old.Root()
		edit, next := parsetest.MakeByteEdit(src, len(src), len(src), "}\n")
		inc, err := rt.Reparse(context.Background(), model.LangC, next, old, []parse.Edit{edit})
		if err != nil {
			t.Fatalf("Reparse: %v", err)
		}
		if !old.Released() || oldRoot.Valid() {
			t.Fatal("old tree/nodes must be invalid after repair Reparse")
		}
		fresh := parseBytes(t, rt, model.LangC, next)
		defer fresh.Release()
		defer inc.Release()
		requireSameStructure(t, inc, fresh, "repair_edit")
	})
}
