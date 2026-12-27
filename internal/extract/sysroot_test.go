package extract

import (
	"testing"

	"lwclangd/internal/model"
)

// TestTransparentMacroCycleTerminates covers GCC stdbool.h, which defines
// bool as _Bool and _Bool as bool in opposite preprocessor branches. Both
// definitions are collected by the one-phase extractor, so classification must
// not recurse forever on the cycle.
func TestTransparentMacroCycleTerminates(t *testing.T) {
	rt := testRuntime(t)
	src := "#define bool _Bool\n#define _Bool bool\nbool flag;\n"
	facts := extractSrc(t, rt, model.LangC, src)
	if len(facts.Macros) < 2 {
		t.Fatalf("expected both cyclic macros, got %+v", facts.Macros)
	}
}

// TestInjectedDefinesHaveNoSyntheticSymbols keeps injected -D/platform
// defines as macro facts (hover/expansion/guard evaluation) without emitting
// zero-width file symbols that would crowd out real declarations in
// completion.
func TestInjectedDefinesHaveNoSyntheticSymbols(t *testing.T) {
	rt := testRuntime(t)
	facts := extractSrc(t, rt, model.LangC, "int real_symbol;\n",
		WithDefines([]CondDefine{{Name: "__linux__", Body: "1"}}))
	foundMacro := false
	for _, m := range facts.Macros {
		if m.Name == "__linux__" {
			foundMacro = true
			if !m.Injected || m.Span != (model.Span{}) || m.BodySpan != (model.Span{}) || m.Guard != model.NoGuard {
				t.Fatalf("injected define fields = %+v, want Injected with zero spans and NoGuard", m)
			}
		}
	}
	if !foundMacro {
		t.Fatal("injected define missing from facts.Macros")
	}
	for _, s := range facts.Symbols {
		if s.Name == "__linux__" {
			t.Fatalf("injected define produced a synthetic symbol: %+v", s)
		}
	}
}
