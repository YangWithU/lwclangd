package extract

import (
	"context"
	"testing"

	"lwclangd/internal/model"
)

func TestChooseLangDualGrammar(t *testing.T) {
	rt := testRuntime(t)
	e := New(rt)
	cases := []struct {
		name string
		src  string
		hint model.Lang
		want model.Lang
	}{
		{"c_only", "struct point { int x; }; int add(struct point a);\n", model.LangUnknown, model.LangC},
		{"tie_defaults_to_c", "int x; struct S { int y; };\n", model.LangUnknown, model.LangC},
		{"namespace_class", "namespace ns { class C { public: int m(); }; }\n", model.LangUnknown, model.LangCPP},
		{"class_only", "class C { public: int x; };\n", model.LangUnknown, model.LangCPP},
		{"template", "template<class T> struct Box { T v; };\n", model.LangUnknown, model.LangCPP},
		{"hint_c_respected", "class C { public: int x; };\n", model.LangC, model.LangC},
		{"hint_cpp_respected", "struct point { int x; };\n", model.LangCPP, model.LangCPP},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lang, tree, err := e.ChooseLang(context.Background(), []byte(tc.src), tc.hint)
			if err != nil {
				t.Fatalf("ChooseLang: %v", err)
			}
			if tree == nil {
				t.Fatal("ChooseLang returned nil tree on success")
			}
			defer tree.Release()
			if lang != tc.want {
				t.Fatalf("lang = %v, want %v", lang, tc.want)
			}
			if tree.Lang() != lang {
				t.Fatalf("tree lang = %v, want %v", tree.Lang(), lang)
			}
			facts, err := e.Extract(context.Background(), tree, Meta{File: 1, Path: "header.h", Lang: lang})
			if err != nil {
				t.Fatalf("Extract chosen tree: %v", err)
			}
			checkFactInvariants(t, facts, len(tc.src))
		})
	}
}

func TestChooseLangHeaderFixtures(t *testing.T) {
	rt := testRuntime(t)
	e := New(rt)
	dual := fixtureBytes(t, "headers/dual.h")
	lang, tree, err := e.ChooseLang(context.Background(), dual, model.LangUnknown)
	if err != nil {
		t.Fatalf("dual.h: %v", err)
	}
	if lang != model.LangCPP || tree == nil {
		t.Fatalf("dual.h chose %v tree=%v, want cpp", lang, tree != nil)
	}
	if tree != nil {
		facts, err := e.Extract(context.Background(), tree, Meta{File: 1, Path: "dual.h", Lang: lang})
		if err != nil {
			t.Fatalf("extract dual.h: %v", err)
		}
		if sym := requireSymbol(t, facts, "Handler"); sym.Kind != model.SymbolClass {
			t.Fatalf("Handler = %+v", sym)
		}
		tree.Release()
	}
	cOnly := fixtureBytes(t, "headers/c_only.h")
	lang, tree, err = e.ChooseLang(context.Background(), cOnly, model.LangUnknown)
	if err != nil {
		t.Fatalf("c_only.h: %v", err)
	}
	if lang != model.LangC || tree == nil {
		t.Fatalf("c_only.h chose %v tree=%v, want c", lang, tree != nil)
	}
	tree.Release()
}

func TestChooseLangNilRuntime(t *testing.T) {
	e := New(nil)
	lang, tree, err := e.ChooseLang(context.Background(), []byte("int x;"), model.LangUnknown)
	if err == nil {
		t.Fatal("expected error with nil runtime")
	}
	if tree != nil {
		t.Fatal("expected nil tree")
	}
	if lang != model.LangUnknown {
		t.Fatalf("lang = %v, want unknown", lang)
	}
}
