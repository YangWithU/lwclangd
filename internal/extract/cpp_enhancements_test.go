package extract

import (
	"strings"
	"testing"

	"lwclangd/internal/model"
)

func TestVirtualFlagsAndSingleBase(t *testing.T) {
	rt := testRuntime(t)
	src := `struct Base {
  virtual int read() const;
  virtual void pure() = 0;
};
struct Derived : public Base {
  int read() const override;
};
struct Multi : public Base, public Other {};
struct VirtualBase : virtual public Base {};
struct Plain : public Base {
  int hide() const;
};
`
	facts := extractSrc(t, rt, model.LangCPP, src)
	byQual := make(map[string]model.Symbol)
	for _, s := range facts.Symbols {
		byQual[s.QualifiedName] = s
	}
	baseRead := byQual["Base::read"]
	if !baseRead.Flags.Has(model.FlagVirtual) || baseRead.Flags.Has(model.FlagPureVirtual) {
		t.Fatalf("Base::read flags = %v, want virtual non-pure", baseRead.Flags)
	}
	basePure := byQual["Base::pure"]
	if !basePure.Flags.Has(model.FlagVirtual) || !basePure.Flags.Has(model.FlagPureVirtual) {
		t.Fatalf("Base::pure flags = %v, want virtual pure", basePure.Flags)
	}
	derivedRead := byQual["Derived::read"]
	if !derivedRead.Flags.Has(model.FlagVirtual) {
		t.Fatalf("Derived::read flags = %v, want virtual", derivedRead.Flags)
	}
	if byQual["Derived"].Target != byQual["Base"].ID {
		t.Fatalf("Derived base target = %d, want %d", byQual["Derived"].Target, byQual["Base"].ID)
	}
	if byQual["Multi"].Target != 0 {
		t.Fatalf("multi-inheritance target = %d, want 0", byQual["Multi"].Target)
	}
	if byQual["VirtualBase"].Target != 0 {
		t.Fatalf("virtual-inheritance target = %d, want 0", byQual["VirtualBase"].Target)
	}
	if byQual["Plain::hide"].Flags.Has(model.FlagVirtual) {
		t.Fatalf("non-virtual Plain::hide has virtual flag: %v", byQual["Plain::hide"].Flags)
	}
}

func TestTemplateFlagAndInstantiationOccurrence(t *testing.T) {
	rt := testRuntime(t)
	src := `struct Other {};
template<class T>
struct Box {
  T item;
};
Box<int> gbox;
Box<Other> other;
`
	facts := extractSrc(t, rt, model.LangCPP, src)
	var box model.Symbol
	for _, s := range facts.Symbols {
		if s.Kind == model.SymbolStruct && s.Name == "Box" {
			box = s
		}
	}
	if box.ID == 0 {
		t.Fatal("Box symbol not found")
	}
	if !box.Flags.Has(model.FlagTemplate) {
		t.Fatalf("Box flags = %v, want template flag", box.Flags)
	}
	foundBoxInt := false
	foundOther := false
	for _, occ := range facts.Occurrences {
		if occ.Kind != model.OccurrenceType {
			continue
		}
		switch occ.Name {
		case "Box<int>":
			foundBoxInt = true
		case "Other":
			foundOther = true
		}
	}
	if !foundBoxInt {
		t.Fatal("template instantiation occurrence Box<int> not found")
	}
	if !foundOther {
		t.Fatal("nested template argument occurrence Other not found")
	}
}

func TestScopeQualifierOccurrences(t *testing.T) {
	rt := testRuntime(t)
	src := `namespace ns {
struct Box { int get(); };
int Box::get() { return 0; }
}
`
	facts := extractSrc(t, rt, model.LangCPP, src)
	nsOff := uint32(strings.Index(src, "namespace ns") + len("namespace "))
	boxOff := uint32(strings.Index(src, "Box::get"))
	foundNS, foundBox := false, false
	for _, occ := range facts.Occurrences {
		if occ.Kind != model.OccurrenceIdent || occ.NS != model.NameSpaceOrdinary {
			continue
		}
		if occ.Span.Start == nsOff && occ.Name == "ns" {
			foundNS = true
		}
		if occ.Span.Start == boxOff && occ.Name == "Box" {
			foundBox = true
		}
	}
	if !foundNS {
		t.Fatal("namespace definition identifier occurrence not found")
	}
	if !foundBox {
		t.Fatal("out-of-line class scope identifier occurrence not found")
	}
}
