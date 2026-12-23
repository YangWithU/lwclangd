package analysis

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"lwclangd/internal/model"
)

func splitCursor(src string) (string, int) {
	idx := strings.IndexByte(src, '|')
	if idx < 0 {
		return src, len(src)
	}
	return src[:idx] + src[idx+1:], idx
}

func TestCompletionContextClassification(t *testing.T) {
	cases := []struct {
		name   string
		src    string
		want   CompletionContextKind
		prefix string
		arrow  bool
		colon  bool
		angled bool
	}{
		{"C1 dot no prefix", "pkt.|", CompletionContextMember, "", false, false, false},
		{"C1 dot with space", "pkt. |", CompletionContextMember, "", false, false, false},
		{"C1 arrow no char", "pkt->|", CompletionContextMember, "", true, false, false},
		{"C1 arrow token middle", "pkt->ab|cd", CompletionContextMember, "ab", true, false, false},
		{"C1 dot token middle", "pkt.ab|cd", CompletionContextMember, "ab", false, false, false},
		{"C1 chained", "pkt->hdr.|", CompletionContextMember, "", false, false, false},
		{"C1 namespace", "ns::|", CompletionContextMember, "", false, true, false},
		{"C1 in string is C6", "\"pkt.|", CompletionContextUnavailable, "", false, false, false},
		{"C1 macro receiver", "#define REG ((T *)0x40011000)\nREG->|", CompletionContextMember, "", true, false, false},
		{"C2 prefix", "usr_|", CompletionContextIdentifier, "usr_", false, false, false},
		{"C2 no prefix", "|", CompletionContextIdentifier, "", false, false, false},
		{"C2 token middle", "usr|_x", CompletionContextIdentifier, "usr", false, false, false},
		{"C3 quoted", "#include \"stm32|", CompletionContextInclude, "stm32", false, false, false},
		{"C3 angled", "#include <stm32|", CompletionContextInclude, "stm32", false, false, true},
		{"C3 quoted after closed is C6", "#include \"stm32.h\"|", CompletionContextUnavailable, "", false, false, false},
		{"C3 in code string is C6", "const char *s = \"x.|", CompletionContextUnavailable, "", false, false, false},
		{"C4 define name", "#define USE_HAL_|", CompletionContextPreprocessor, "USE_HAL_", false, false, false},
		{"C4 undef name", "#undef FOO|", CompletionContextPreprocessor, "FOO", false, false, false},
		{"C4 if expression", "#if defined(|)", CompletionContextPreprocessor, "", false, false, false},
		{"C4 include macro", "#include FOO|", CompletionContextPreprocessor, "FOO", false, false, false},
		{"C6 define body", "#define X (A | B)", CompletionContextUnavailable, "", false, false, false},
		{"C6 line comment", "/* x */ // comment |", CompletionContextUnavailable, "", false, false, false},
		{"C6 block comment", "/* x |", CompletionContextUnavailable, "", false, false, false},
		{"C6 char literal", "'a|", CompletionContextUnavailable, "", false, false, false},
		{"C5 empty args", "uart_send(|", CompletionContextCall, "", false, false, false},
		{"C5 after comma", "f(a, |)", CompletionContextCall, "", false, false, false},
		{"C5 nested", "f(g(|", CompletionContextCall, "", false, false, false},
		{"C5 control paren is C2", "for (|", CompletionContextIdentifier, "", false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, offset := splitCursor(tc.src)
			got := classifyCompletionContext([]byte(src), offset)
			if got.Kind != tc.want {
				t.Fatalf("kind = %s, want %s", got.Kind, tc.want)
			}
			if got.Prefix != tc.prefix {
				t.Errorf("prefix = %q, want %q", got.Prefix, tc.prefix)
			}
			if got.Arrow != tc.arrow {
				t.Errorf("arrow = %v, want %v", got.Arrow, tc.arrow)
			}
			if got.ColonColon != tc.colon {
				t.Errorf("coloncolon = %v, want %v", got.ColonColon, tc.colon)
			}
			if got.IncludeAngle != tc.angled {
				t.Errorf("angled = %v, want %v", got.IncludeAngle, tc.angled)
			}
		})
	}
}

func TestCompletionMemberEnumeration(t *testing.T) {
	const file = model.FileID(1)
	base := symAt(1, file, "Base", model.SymbolStruct, model.NameSpaceTag, 0, model.Type{})
	base.Span = model.Span{Start: 0, End: 40}
	byField := symAt(2, file, "base_field", model.SymbolField, model.NameSpaceMember, 5, builtin("int", 0))
	byField.ScopePath = "Base"
	anon := symAt(3, file, "Anon", model.SymbolStruct, model.NameSpaceTag, 50, model.Type{})
	anon.Span = model.Span{Start: 50, End: 90}
	anonField := symAt(4, file, "anon_field", model.SymbolField, model.NameSpaceMember, 55, builtin("int", 0))
	anonField.ScopePath = "Anon"

	rec := symAt(5, file, "Rec", model.SymbolStruct, model.NameSpaceTag, 100, model.Type{})
	rec.Span = model.Span{Start: 100, End: 180}
	direct := symAt(6, file, "own_field", model.SymbolField, model.NameSpaceMember, 110, builtin("int", 0))
	direct.ScopePath = "Rec"
	anonMember := symAt(7, file, "embedded", model.SymbolField, model.NameSpaceMember, 120, named("Anon", anon.ID, 0))
	anonMember.ScopePath = "Rec"
	anonMember.Flags |= model.FlagAnonymous

	ff := fileFacts(file, "/w/a.c", base, byField, anon, anonField, rec, direct, anonMember)
	f := newTestFacts().addFile(ff)
	f.addBases(file, rec.ID, base.ID)
	resolver := newTestResolver(t, f, file)
	members := resolver.enumerateMembers(rec, 300)
	names := make(map[string]bool)
	for _, m := range members {
		names[m.Name] = true
	}
	for _, want := range []string{"own_field", "embedded", "base_field", "anon_field"} {
		if !names[want] {
			t.Errorf("enumerateMembers missing %q: %v", want, names)
		}
	}
}

func TestCompletionMemberFromReceiver(t *testing.T) {
	const file = model.FileID(1)
	rec := symAt(1, file, "USART_TypeDef", model.SymbolStruct, model.NameSpaceTag, 0, model.Type{})
	rec.Span = model.Span{Start: 0, End: 20}
	fields := []struct {
		id   model.SymbolID
		name string
		at   uint32
	}{
		{2, "SR", 2}, {3, "DR", 4}, {4, "BRR", 6}, {5, "CR1", 8},
	}
	syms := []model.Symbol{rec}
	for _, fd := range fields {
		s := symAt(fd.id, file, fd.name, model.SymbolField, model.NameSpaceMember, fd.at, builtin("uint32_t", 0))
		s.ScopePath = "USART_TypeDef"
		syms = append(syms, s)
	}
	usart := symAt(10, file, "USART1", model.SymbolVariable, model.NameSpaceOrdinary, 0, ptr(named("USART_TypeDef", rec.ID, 0), 0))
	ff := fileFacts(file, "/w/a.c", append(syms, usart)...)
	f := newTestFacts().addFile(ff).addContent(file, "USART1->")
	e := New(f, nil)
	list := e.Completion(context.Background(), Query{File: file, Offset: 9})
	labels := completionLabels(list.Items)
	for _, want := range []string{"SR", "DR", "BRR", "CR1"} {
		if !labels[want] {
			t.Errorf("missing member %q: %v", want, labels)
		}
	}
	if len(list.Items) != 4 {
		t.Errorf("items = %v, want 4", labels)
	}
}

func TestCompletionUnknownReceiverIsEmpty(t *testing.T) {
	const file = model.FileID(1)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c")).addContent(file, "missing->")
	e := New(f, nil)
	list := e.Completion(context.Background(), Query{File: file, Offset: 10})
	if len(list.Items) != 0 {
		t.Fatalf("unknown receiver produced items: %v", completionLabels(list.Items))
	}
}

func TestCompletionVisibleSymbols(t *testing.T) {
	const file = model.FileID(1)
	const (
		fileScope model.ScopeID = 1
		fnScope   model.ScopeID = 2
		block     model.ScopeID = 3
	)
	global := symAt(1, file, "usr_fifo_put", model.SymbolFunction, model.NameSpaceOrdinary, 0, funcType(builtin("void", 0)))
	global.Scope = fileScope
	usart := symAt(2, file, "USART1", model.SymbolStruct, model.NameSpaceTag, 0, model.Type{})
	fn := symAt(3, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 0, funcType(builtin("void", 0)))
	fn.Scope = fileScope
	fn.Span = model.Span{Start: 0, End: 20}
	local := symAt(4, file, "usr_tmp", model.SymbolVariable, model.NameSpaceOrdinary, 0, builtin("int", 0))
	local.Scope = block
	local.Flags = model.FlagLocal | model.FlagDefinition
	local.Span = model.Span{Start: 1, End: 2}
	ff := fileFacts(file, "/w/a.c", global, usart, fn, local)
	ff.Scopes = []model.Scope{
		{ID: fileScope, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 100}},
		{ID: fnScope, Parent: fileScope, Kind: model.ScopeFunction, Name: "f", Span: model.Span{Start: 0, End: 50}},
		{ID: block, Parent: fnScope, Kind: model.ScopeBlock, Span: model.Span{Start: 0, End: 40}},
	}
	f := newTestFacts().addFile(ff).addContent(file, "usr")
	e := New(f, nil)
	list := e.Completion(context.Background(), Query{File: file, Offset: 3})
	labels := completionLabels(list.Items)
	for _, want := range []string{"usr_fifo_put", "USART1", "usr_tmp"} {
		if !labels[want] {
			t.Errorf("missing symbol %q: %v", want, labels)
		}
	}
}

func TestCompletionMacroContext(t *testing.T) {
	const file = model.FileID(1)
	src := "#define USE_HAL_"
	ff := fileFacts(file, "/w/a.c")
	ff.Macros = []model.Macro{{File: file, Name: "USE_HAL_DRIVER", Span: model.Span{Start: 0, End: 10}, Class: model.MacroConstant}}
	f := newTestFacts().addFile(ff).addContent(file, src)
	e := New(f, nil)
	list := e.Completion(context.Background(), Query{File: file, Offset: uint32(len(src))})
	labels := completionLabels(list.Items)
	if !labels["USE_HAL_DRIVER"] {
		t.Fatalf("missing macro completion: %v", labels)
	}
}

func TestCompletionUnavailableContextsAreEmpty(t *testing.T) {
	const file = model.FileID(1)
	srcs := []string{"/* x", "\"hello", "#define X (A"}
	for _, src := range srcs {
		f := newTestFacts().addFile(fileFacts(file, "/w/a.c")).addContent(file, src)
		e := New(f, nil)
		list := e.Completion(context.Background(), Query{File: file, Offset: uint32(len(src))})
		if len(list.Items) != 0 {
			t.Errorf("source %q produced items: %v", src, completionLabels(list.Items))
		}
	}
}

func TestCompletionLimit(t *testing.T) {
	const file = model.FileID(1)
	var syms []model.Symbol
	for i := 0; i < maxCompletionItems+5; i++ {
		s := symAt(model.SymbolID(i+1), file, fmt.Sprintf("sym_%03d", i), model.SymbolVariable, model.NameSpaceOrdinary, 0, builtin("int", 0))
		syms = append(syms, s)
	}
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", syms...)).addContent(file, "sym")
	e := New(f, nil)
	list := e.Completion(context.Background(), Query{File: file, Offset: 3})
	if len(list.Items) != maxCompletionItems {
		t.Fatalf("items = %d, want %d", len(list.Items), maxCompletionItems)
	}
	if !list.IsIncomplete {
		t.Fatal("truncated list must set IsIncomplete")
	}
}

func TestCompletionIncludePath(t *testing.T) {
	const file = model.FileID(1)
	src := "#include \"stm32"
	var gotSpelling string
	var gotAngled bool
	f := newTestFacts().addFile(fileFacts(file, "/w/src/a.c")).addContent(file, src)
	f.includeFn = func(_ context.Context, _ model.FileID, spelling string, angled bool) []IncludeCompletion {
		gotSpelling, gotAngled = spelling, angled
		return []IncludeCompletion{
			{Label: "stm32f1xx.h", Path: "/w/inc/stm32f1xx.h"},
			{Label: "stm32f1xx_hal.h", Path: "/w/inc/stm32f1xx_hal.h"},
			{Label: "stm32f1xx.h", Path: "/w/other/stm32f1xx.h"},
		}
	}
	e := New(f, nil)
	list := e.Completion(context.Background(), Query{File: file, Offset: uint32(len(src))})
	if gotSpelling != "stm32" || gotAngled {
		t.Fatalf("provider request = %q angled=%v", gotSpelling, gotAngled)
	}
	if len(list.Items) != 3 {
		t.Fatalf("items = %d, want 3 (ambiguous paths kept)", len(list.Items))
	}
	for _, item := range list.Items {
		if !item.IsFile {
			t.Errorf("item %q is not a file", item.Label)
		}
	}
}

func completionLabels(items []CompletionItem) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, it := range items {
		out[it.Label] = true
	}
	return out
}
