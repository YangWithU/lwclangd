package extract

import (
	"bytes"
	"testing"

	"lwclangd/internal/model"
)

func injectedMacro(t *testing.T, facts model.FileFacts, name string) model.Macro {
	t.Helper()
	for _, m := range facts.Macros {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("macro %q not found; have %v", name, facts.Macros)
	return model.Macro{}
}

func TestWithDefinesConditionEval(t *testing.T) {
	rt := testRuntime(t)
	cases := []struct {
		name    string
		defines []CondDefine
		src     string
		want    model.GuardState
		assumed bool
	}{
		{
			name:    "value_compare_true",
			defines: []CondDefine{{Name: "HSE_VALUE", Body: "8000000"}},
			src:     "#if HSE_VALUE == 8000000\nint on;\n#else\nint off;\n#endif\n",
			want:    model.GuardActive,
		},
		{
			name:    "value_compare_false",
			defines: []CondDefine{{Name: "HSE_VALUE", Body: "25000000"}},
			src:     "#if HSE_VALUE == 8000000\nint on;\n#else\nint off;\n#endif\n",
			want:    model.GuardInactive,
		},
		{
			name:    "bare_define_defined",
			defines: []CondDefine{{Name: "USE_HAL"}},
			src:     "#ifdef USE_HAL\nint on;\n#else\nint off;\n#endif\n",
			want:    model.GuardActive,
		},
		{
			name:    "defined_expr_known_names",
			defines: []CondDefine{{Name: "FEATURE", Body: "1"}, {Name: "OTHER_FEATURE", Body: "1"}},
			src:     "#if defined(FEATURE) && !defined(OTHER_FEATURE)\nint on;\n#else\nint off;\n#endif\n",
			want:    model.GuardInactive,
		},
		{
			name:    "bare_define_used_as_value_is_unknown",
			defines: []CondDefine{{Name: "EMPTY"}},
			src:     "#if EMPTY == 0\nint on;\n#else\nint off;\n#endif\n",
			want:    model.GuardUnknown,
		},
		{
			name:    "parsed_bare_define_value_one",
			defines: ParseCmdDefines([]string{"-DONE"}),
			src:     "#if ONE == 1\nint on;\n#else\nint off;\n#endif\n",
			want:    model.GuardActive,
		},
		{
			name:    "complex_value",
			defines: []CondDefine{{Name: "MASK", Body: "((1 << 4) | 3)"}},
			src:     "#if MASK == 19\nint on;\n#else\nint off;\n#endif\n",
			want:    model.GuardActive,
		},
		{
			name:    "in_file_undef_overrides",
			defines: []CondDefine{{Name: "FEAT", Body: "1"}},
			src:     "#undef FEAT\n#ifdef FEAT\nint on;\n#else\nint off;\n#endif\n",
			want:    model.GuardInactive,
		},
		{
			name:    "in_file_define_overrides",
			defines: []CondDefine{{Name: "FEAT", Body: "1"}},
			src:     "#define FEAT 2\n#if FEAT == 2\nint on;\n#else\nint off;\n#endif\n",
			want:    model.GuardActive,
		},
		{
			name:    "undef_in_inactive_branch_keeps_injected",
			defines: []CondDefine{{Name: "FEAT", Body: "1"}},
			src:     "#if 0\n#undef FEAT\n#endif\n#ifdef FEAT\nint on;\n#endif\n",
			want:    model.GuardActive,
		},
		{
			name:    "unrelated_define_untouched",
			defines: nil,
			src:     "#ifdef OTHER\nint on;\n#else\nint off;\n#endif\n",
			want:    model.GuardUnknown,
		},
		{
			name:    "unanswerable_stays_unknown_without_assume",
			defines: nil,
			src:     "#if OTHER == 1\nint on;\n#endif\n",
			want:    model.GuardUnknown,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var opts []Option
			if len(tc.defines) > 0 {
				opts = append(opts, WithDefines(tc.defines))
			}
			facts := extractSrc(t, rt, model.LangC, tc.src, opts...)
			// Pick the first non-endif guard with a condition text; endif
			// pseudo-guards and bare "#if 0" openers are not the target.
			var g model.Guard
			found := false
			for _, gr := range facts.Guards {
				if gr.Kind == model.GuardEndif || gr.CondText == "" || gr.CondText == "0" {
					continue
				}
				g = gr
				found = true
				break
			}
			if !found {
				t.Fatalf("no conditional guard found in %+v", facts.Guards)
			}
			if g.State != tc.want {
				t.Fatalf("guard state = %v, want %v (cond=%q)", g.State, tc.want, g.CondText)
			}
			if g.Assumed != tc.assumed {
				t.Fatalf("assumed = %v, want %v", g.Assumed, tc.assumed)
			}
		})
	}
}

func TestWithDefinesClassification(t *testing.T) {
	rt := testRuntime(t)
	src := []byte("__IO uint32_t reg;\n__WEAK void fn(void);\n")
	facts := extractSrc(t, rt, model.LangC, string(src), WithDefines([]CondDefine{
		{Name: "__IO", Body: "volatile"},
		{Name: "__WEAK", Body: "__attribute__((weak))"},
	}))
	m := injectedMacro(t, facts, "__IO")
	if m.Class != model.MacroQualifier {
		t.Fatalf("__IO class = %v, want qualifier", m.Class)
	}
	m = injectedMacro(t, facts, "__WEAK")
	if m.Class != model.MacroAttribute {
		t.Fatalf("__WEAK class = %v, want attribute", m.Class)
	}
	// Blank repair path: injected qualifier/attribute defs enable blanking of
	// their use sites in the source (same contract as in-file defines).
	dirs := scanDirectives(src)
	defs := mergeInjectedDefs(parseMacroDefs(dirs, src), parseCondDefines([]CondDefine{
		{Name: "__IO", Body: "volatile"},
		{Name: "__WEAK", Body: "__attribute__((weak))"},
	}))
	classifyMacros(defs, nil)
	blanked, toks, ok := buildBlankedCopy(src, dirs, defs)
	if !ok || len(toks) == 0 {
		t.Fatal("expected blankable macro tokens from injected defines")
	}
	ioOff := bytes.Index(src, []byte("__IO uint32_t reg;"))
	if ioOff < 0 {
		t.Fatal("missing __IO use site")
	}
	if string(blanked[ioOff:ioOff+4]) != "    " {
		t.Fatalf("__IO use site not blanked: %q", blanked[ioOff:ioOff+4])
	}
	if !containsString(toks[0].mods, "volatile") {
		t.Fatalf("blank token mods = %v, want volatile", toks[0].mods)
	}
}

func TestInjectedMacroFields(t *testing.T) {
	rt := testRuntime(t)
	src := "#ifdef __linux__\n#define LOCAL 1\n#endif\n"
	facts := extractSrc(t, rt, model.LangC, src, WithDefines([]CondDefine{
		{Name: "__linux__", Body: "1"},
	}))
	injected := injectedMacro(t, facts, "__linux__")
	if !injected.Injected {
		t.Fatalf("injected macro Injected = false: %+v", injected)
	}
	if injected.Span != (model.Span{}) || injected.BodySpan != (model.Span{}) {
		t.Fatalf("injected macro spans = %+v body=%+v, want zero", injected.Span, injected.BodySpan)
	}
	if injected.Guard != model.NoGuard {
		t.Fatalf("injected macro guard = %d, want NoGuard", injected.Guard)
	}
	local := injectedMacro(t, facts, "LOCAL")
	if local.Injected {
		t.Fatalf("in-file macro Injected = true: %+v", local)
	}
	if local.Span.Len() == 0 || local.BodySpan.Len() == 0 {
		t.Fatalf("in-file macro spans = %+v body=%+v, want non-empty", local.Span, local.BodySpan)
	}
	if local.Guard == model.NoGuard {
		t.Fatalf("in-file macro guard = NoGuard, want enclosing guard")
	}
}

func TestWithDefinesFileDefinitionWins(t *testing.T) {
	rt := testRuntime(t)
	// In-file #define overrides injected define of the same name: no opaque
	// downgrade, in-file body is used for classification.
	src := "#define __IO int\n__IO x;\n"
	facts := extractSrc(t, rt, model.LangC, src, WithDefines([]CondDefine{
		{Name: "__IO", Body: "volatile"},
	}))
	m := injectedMacro(t, facts, "__IO")
	if m.Body != "int" {
		t.Fatalf("__IO body = %q, want in-file %q", m.Body, "int")
	}
	if m.Class != model.MacroTypeName && m.Class != model.MacroValue {
		t.Fatalf("__IO class = %v, want type-name/value from in-file body", m.Class)
	}
}

func TestWithDefinesNegativeCases(t *testing.T) {
	rt := testRuntime(t)
	// Object-like injected define invoked with arguments must not evaluate:
	// without parameter metadata the expansion "(x + 1)(1)" is not a constant
	// expression, so the guard stays unknown rather than crashing.
	facts := extractSrc(t, rt, model.LangC,
		"#if F(1)\nint on;\n#else\nint off;\n#endif\n",
		WithDefines([]CondDefine{{Name: "F", Body: "(x + 1)"}}))
	if facts.Guards[0].State != model.GuardUnknown {
		t.Fatalf("object-like define called with args must stay unknown: %+v", facts.Guards[0])
	}
	// Invalid entries are ignored, no crash.
	facts = extractSrc(t, rt, model.LangC,
		"#ifdef BAD_NAME\nint on;\n#endif\n",
		WithDefines([]CondDefine{
			{Name: "", Body: "1"},
			{Name: "bad-name", Body: "1"},
			{Name: "BAD_NAME", Body: "1\n2"},
		}))
	if facts.Guards[0].State != model.GuardUnknown {
		t.Fatalf("invalid defines should be ignored: %+v", facts.Guards[0])
	}
}

func TestParseCmdDefines(t *testing.T) {
	cases := []struct {
		in   []string
		want []CondDefine
	}{
		{[]string{"-DHSE_VALUE=8000000"}, []CondDefine{{Name: "HSE_VALUE", Body: "8000000"}}},
		{[]string{"-DUSE_HAL"}, []CondDefine{{Name: "USE_HAL", Body: "1"}}},
		{[]string{"NAME=VAL"}, []CondDefine{{Name: "NAME", Body: "VAL"}}},
		{[]string{"BARE"}, []CondDefine{{Name: "BARE", Body: "1"}}},
		{[]string{"-DX=1"}, []CondDefine{{Name: "X", Body: "1"}}},
		{[]string{"FN(a,b)=((a)+(b))"}, nil}, // function-like -D is out of scope (needs param parsing)
		{[]string{"  -D PAD = 1 "}, nil},
		{[]string{"9BAD=1"}, nil},
		{[]string{"-DML=((1<<4)|3)"}, []CondDefine{{Name: "ML", Body: "((1<<4)|3)"}}},
	}
	for _, tc := range cases {
		got := ParseCmdDefines(tc.in)
		if len(got) != len(tc.want) {
			t.Fatalf("ParseCmdDefines(%v) = %v, want %v", tc.in, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("ParseCmdDefines(%v)[%d] = %v, want %v", tc.in, i, got[i], tc.want[i])
			}
		}
	}
}
