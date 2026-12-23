package analysis

import (
	"context"
	"testing"

	"lwclangd/internal/model"
)

func TestScanArgumentContext(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		active   int
		callLike bool
	}{
		{"empty args", "f(|)", 0, true},
		{"after comma", "f(a, |)", 1, true},
		{"after two commas", "f(a, b, |)", 2, true},
		{"nested call", "f(g(a, |), b)", 1, true},
		{"nested call outer", "f(g(a, b), |)", 1, true},
		{"subscript comma", "f(a[1, 2], |)", 1, true},
		{"brace comma", "f((int[]){1, 2}, |)", 1, true},
		{"incomplete call", "f(a, |", 1, true},
		{"control paren", "if (|)", 0, false},
		{"grouping paren", "int x = (a + |);", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, offset := splitCursor(tc.src)
			ac, ok := scanArgumentContext([]byte(src), offset)
			if !ok {
				t.Fatalf("no argument context for %q", tc.src)
			}
			if ac.active != tc.active {
				t.Errorf("active = %d, want %d", ac.active, tc.active)
			}
			if ac.callLike != tc.callLike {
				t.Errorf("callLike = %v, want %v", ac.callLike, tc.callLike)
			}
		})
	}
}

func TestSignatureHelpSingleSignature(t *testing.T) {
	const file = model.FileID(1)
	src := "uart_send(buf, "
	fn := symAt(1, file, "uart_send", model.SymbolFunction, model.NameSpaceOrdinary, 0,
		funcType(builtin("void", 0), ptr(builtin("int", 0), 0), builtin("int", 0)))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", fn)).addContent(file, src)
	e := New(f, nil)
	sh, err := e.SignatureHelp(context.Background(), Query{File: file, Offset: uint32(len(src))})
	if err != nil {
		t.Fatal(err)
	}
	if len(sh.Signatures) != 1 {
		t.Fatalf("signatures = %d, want 1", len(sh.Signatures))
	}
	if sh.ActiveParameter != 1 {
		t.Errorf("active parameter = %d, want 1", sh.ActiveParameter)
	}
	if got := sh.Signatures[0].Label; got != "void uart_send(int *, int)" {
		t.Errorf("label = %q", got)
	}
	if len(sh.Signatures[0].Parameters) != 2 {
		t.Errorf("parameters = %d, want 2", len(sh.Signatures[0].Parameters))
	}
}

func TestSignatureHelpOverloadArityPrefilter(t *testing.T) {
	const file = model.FileID(1)
	src := "foo(1, "
	one := symAt(1, file, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 0, funcType(builtin("int", 0), builtin("int", 0)))
	two := symAt(2, file, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 5, funcType(builtin("int", 0), builtin("int", 0), builtin("int", 0)))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", one, two)).addContent(file, src)
	e := New(f, nil)
	sh, err := e.SignatureHelp(context.Background(), Query{File: file, Offset: uint32(len(src))})
	if err != nil {
		t.Fatal(err)
	}
	if len(sh.Signatures) != 1 {
		t.Fatalf("signatures = %d, want only the two-argument overload", len(sh.Signatures))
	}
	if sh.Signatures[0].Label != "int foo(int, int)" {
		t.Errorf("label = %q", sh.Signatures[0].Label)
	}
}

func TestSignatureHelpListsOverloadsWithoutRanking(t *testing.T) {
	const file = model.FileID(1)
	src := "foo(1, "
	a := symAt(1, file, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 0, funcType(builtin("int", 0), builtin("int", 0), builtin("int", 0)))
	b := symAt(2, file, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 5, funcType(builtin("int", 0), builtin("double", 0), builtin("double", 0)))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", a, b)).addContent(file, src)
	e := New(f, nil)
	sh, err := e.SignatureHelp(context.Background(), Query{File: file, Offset: uint32(len(src))})
	if err != nil {
		t.Fatal(err)
	}
	if len(sh.Signatures) != 2 {
		t.Fatalf("signatures = %d, want both overloads", len(sh.Signatures))
	}
}

func TestSignatureHelpVariadicClamp(t *testing.T) {
	const file = model.FileID(1)
	src := "log(fmt, a, b, "
	ft := funcType(builtin("void", 0), ptr(builtin("char", 0), 0))
	ft.Variadic = true
	fn := symAt(1, file, "log", model.SymbolFunction, model.NameSpaceOrdinary, 0, ft)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", fn)).addContent(file, src)
	e := New(f, nil)
	sh, err := e.SignatureHelp(context.Background(), Query{File: file, Offset: uint32(len(src))})
	if err != nil {
		t.Fatal(err)
	}
	if len(sh.Signatures) != 1 {
		t.Fatalf("signatures = %d, want 1", len(sh.Signatures))
	}
	if sh.ActiveParameter != 1 {
		t.Errorf("active parameter = %d, want clamped to the variadic parameter", sh.ActiveParameter)
	}
}

func TestSignatureHelpFunctionPointer(t *testing.T) {
	const file = model.FileID(1)
	src := "fp(1, "
	fp := symAt(1, file, "fp", model.SymbolVariable, model.NameSpaceOrdinary, 0,
		ptr(funcType(builtin("int", 0), builtin("int", 0), builtin("int", 0)), 0))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", fp)).addContent(file, src)
	e := New(f, nil)
	sh, err := e.SignatureHelp(context.Background(), Query{File: file, Offset: uint32(len(src))})
	if err != nil {
		t.Fatal(err)
	}
	if len(sh.Signatures) != 1 {
		t.Fatalf("signatures = %d, want 1", len(sh.Signatures))
	}
	if sh.Signatures[0].Label != "int fp(int, int)" {
		t.Errorf("label = %q", sh.Signatures[0].Label)
	}
}

func TestSignatureHelpUnknownAndMacro(t *testing.T) {
	const file = model.FileID(1)
	for _, tc := range []struct {
		name  string
		src   string
		macro bool
	}{
		{"unknown callee", "missing(1, ", false},
		{"macro callee", "MACRO(1, ", true},
		{"no call", "int x = ", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ff := fileFacts(file, "/w/a.c")
			if tc.macro {
				ff.Macros = []model.Macro{{File: file, Name: "MACRO", Span: model.Span{Start: 0, End: 5}, Class: model.MacroFunction}}
			}
			f := newTestFacts().addFile(ff).addContent(file, tc.src)
			e := New(f, nil)
			sh, err := e.SignatureHelp(context.Background(), Query{File: file, Offset: uint32(len(tc.src))})
			if err != nil {
				t.Fatal(err)
			}
			if len(sh.Signatures) != 0 {
				t.Fatalf("signatures = %d, want none", len(sh.Signatures))
			}
		})
	}
}

func TestSignatureHelpCancel(t *testing.T) {
	const file = model.FileID(1)
	src := "f("
	fn := symAt(1, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 0, funcType(builtin("void", 0)))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", fn)).addContent(file, src)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := New(f, nil).SignatureHelp(ctx, Query{File: file, Offset: uint32(len(src))}); err == nil {
		t.Fatal("cancelled signatureHelp must return an error")
	}
}
