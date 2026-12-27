package model

import "testing"

func TestDeterministicIDs(t *testing.T) {
	f1 := ComputeFileID("/a/b.c")
	if f1 == 0 || f1 != ComputeFileID("/a/b.c") {
		t.Fatalf("file ID is not deterministic/nonzero: %d", f1)
	}
	if f1 == ComputeFileID("/a/c.c") {
		t.Fatalf("different paths produced the same file ID")
	}
	s1 := ComputeSymbolID(f1, SymbolFunction, "ns::f", "int f(int)", Span{Start: 1, End: 9}, Span{Start: 1, End: 9})
	if s1 == 0 || s1 != ComputeSymbolID(f1, SymbolFunction, "ns::f", "int f(int)", Span{Start: 1, End: 9}, Span{Start: 1, End: 9}) {
		t.Fatalf("symbol ID is not deterministic/nonzero: %d", s1)
	}
	if s1 == ComputeSymbolID(f1, SymbolFunction, "ns::f", "int f(int)", Span{Start: 1, End: 10}, Span{Start: 1, End: 9}) {
		t.Fatalf("different spans produced the same symbol ID")
	}
	sc := ComputeScopeID(f1, ScopeFunction, "f", Span{Start: 1, End: 9})
	if sc == 0 || sc != ComputeScopeID(f1, ScopeFunction, "f", Span{Start: 1, End: 9}) {
		t.Fatalf("scope ID is not deterministic/nonzero: %d", sc)
	}
}
