package analysis

import (
	"strings"
	"testing"

	"lwclangd/internal/model"
)

func virtualFixture(t *testing.T) (*testFacts, model.FileID, model.Symbol, model.Symbol, model.Symbol) {
	t.Helper()
	const file = model.FileID(1)
	base := symAt(1, file, "Base", model.SymbolStruct, model.NameSpaceOrdinary, 100, model.Type{})
	base.Span = model.Span{Start: 100, End: 200}
	baseRead := symAt(2, file, "read", model.SymbolFunction, model.NameSpaceOrdinary, 120, funcType(builtin("int", 0)))
	baseRead.QualifiedName = "Base::read"
	baseRead.ScopePath = "Base"
	baseRead.Flags = model.FlagDefinition | model.FlagVirtual
	basePure := symAt(3, file, "pure", model.SymbolFunction, model.NameSpaceOrdinary, 140, funcType(builtin("void", 0)))
	basePure.QualifiedName = "Base::pure"
	basePure.ScopePath = "Base"
	basePure.Flags = model.FlagDefinition | model.FlagVirtual | model.FlagPureVirtual
	derived := symAt(4, file, "Derived", model.SymbolClass, model.NameSpaceOrdinary, 300, model.Type{})
	derived.Span = model.Span{Start: 300, End: 400}
	derivedRead := symAt(5, file, "read", model.SymbolFunction, model.NameSpaceOrdinary, 320, funcType(builtin("int", 0)))
	derivedRead.QualifiedName = "Derived::read"
	derivedRead.ScopePath = "Derived"
	derivedRead.Flags = model.FlagDefinition | model.FlagVirtual
	derivedPure := symAt(6, file, "pure", model.SymbolFunction, model.NameSpaceOrdinary, 340, funcType(builtin("void", 0)))
	derivedPure.QualifiedName = "Derived::pure"
	derivedPure.ScopePath = "Derived"
	derivedPure.Flags = model.FlagDefinition | model.FlagVirtual
	hide := symAt(7, file, "hide", model.SymbolFunction, model.NameSpaceOrdinary, 360, funcType(builtin("int", 0)))
	hide.QualifiedName = "Derived::hide"
	hide.ScopePath = "Derived"
	derived2 := symAt(8, file, "Derived2", model.SymbolClass, model.NameSpaceOrdinary, 500, model.Type{})
	derived2.Span = model.Span{Start: 500, End: 600}
	derived2Read := symAt(9, file, "read", model.SymbolFunction, model.NameSpaceOrdinary, 520, funcType(builtin("int", 0)))
	derived2Read.QualifiedName = "Derived2::read"
	derived2Read.ScopePath = "Derived2"
	derived2Read.Flags = model.FlagDefinition | model.FlagVirtual

	ff := fileFacts(file, "/w/a.cpp",
		base, baseRead, basePure, derived, derivedRead, derivedPure, hide, derived2, derived2Read)
	ff.Lang = model.LangCPP
	f := newTestFacts().addFile(ff)
	f.addBases(file, derived.ID, base.ID)
	f.addBases(file, derived2.ID, base.ID)
	return f, file, base, derived, hide
}

func TestHoverVirtualDispatchSection(t *testing.T) {
	f, file, base, derived, hide := virtualFixture(t)
	e := newEngine(f)
	// Default hover stays concise: no virtual/inheritance/evidence sections.
	h, err := e.Hover(ctxBG(), Query{File: file, Offset: 120})
	if err != nil {
		t.Fatalf("hover base concise: %v", err)
	}
	for _, forbidden := range []string{"- virtual:", "- inherits:", "- kind:", "- declared in:"} {
		if strings.Contains(h.Markdown, forbidden) {
			t.Fatalf("concise hover contains %q:\n%s", forbidden, h.Markdown)
		}
	}
	// Hovering the base virtual reports the derived overrides.
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 120, Debug: true})
	if err != nil {
		t.Fatalf("hover base: %v", err)
	}
	md := h.Markdown
	if !strings.Contains(md, "- virtual: 静态绑定到 Base::read；运行时可能分派到 2 个 override") {
		t.Fatalf("base hover missing virtual line:\n%s", md)
	}
	for _, want := range []string{"  - Derived::read (/w/a.cpp)", "  - Derived2::read (/w/a.cpp)"} {
		if !strings.Contains(md, want) {
			t.Fatalf("base hover missing %q:\n%s", want, md)
		}
	}
	// Hovering an override resolves upward to the static base binding.
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 320, Debug: true})
	if err != nil {
		t.Fatalf("hover derived: %v", err)
	}
	if !strings.Contains(h.Markdown, "- virtual: 静态绑定到 Base::read；运行时可能分派到 2 个 override") {
		t.Fatalf("derived hover missing virtual line:\n%s", h.Markdown)
	}
	// Pure virtual base is marked (pure).
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 340, Debug: true})
	if err != nil {
		t.Fatalf("hover pure: %v", err)
	}
	if !strings.Contains(h.Markdown, "- virtual: 静态绑定到 Base::pure (pure)；运行时可能分派到 1 个 override") {
		t.Fatalf("pure hover missing pure marking:\n%s", h.Markdown)
	}
	// Non-virtual methods do not get the section.
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 360, Debug: true})
	if err != nil {
		t.Fatalf("hover hide: %v", err)
	}
	if strings.Contains(h.Markdown, "- virtual:") {
		t.Fatalf("non-virtual hover has virtual section:\n%s", h.Markdown)
	}
	// Record hover reports single inheritance.
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 300, Debug: true})
	if err != nil {
		t.Fatalf("hover derived record: %v", err)
	}
	if !strings.Contains(h.Markdown, "- inherits: Base (/w/a.cpp)") {
		t.Fatalf("record hover missing inherits line:\n%s", h.Markdown)
	}
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 100, Debug: true})
	if err != nil {
		t.Fatalf("hover base record: %v", err)
	}
	if strings.Contains(h.Markdown, "- inherits:") {
		t.Fatalf("base record hover has inherits line:\n%s", h.Markdown)
	}
	_ = base
	_ = derived
	_ = hide
}

func TestImplementationTreatsFlagPureVirtualAsPure(t *testing.T) {
	f, file, _, _, _ := virtualFixture(t)
	e := newEngine(f)
	ans := e.Implementation(ctxBG(), Query{File: file, Offset: 140})
	if len(ans.Locations) != 0 {
		t.Fatalf("pure virtual implementation = %+v, want empty", ans.Locations)
	}
}
