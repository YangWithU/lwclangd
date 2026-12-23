package macroexpand

import "testing"

func TestHideSetsAreImmutableAndInterned(t *testing.T) {
	var names nameInterner
	a := names.intern("A")
	b := names.intern("B")
	c := names.intern("C")
	if a == b || b == c {
		t.Fatal("name IDs should be distinct")
	}

	var sets hideSets
	s1 := sets.add(nil, a)
	s2 := sets.add(s1, b)
	s3 := sets.add(s2, c)

	if !s1.contains(a) || s1.contains(b) {
		t.Fatal("adding B mutated the A set")
	}
	if !s2.contains(a) || !s2.contains(b) || s2.contains(c) {
		t.Fatal("s2 should contain exactly A and B")
	}
	if !s3.contains(a) || !s3.contains(b) || !s3.contains(c) {
		t.Fatal("s3 should contain A, B and C")
	}

	if got := sets.add(s1, b); got != s2 {
		t.Fatal("equal hide sets are not interned")
	}
	if got := sets.add(s2, a); got != s2 {
		t.Fatal("adding an existing ID should return the same set")
	}
	if got := sets.union(s1, s2); got != s2 {
		t.Fatal("union of a subset should return the superset")
	}
	if got := sets.union(s2, s1); got != s2 {
		t.Fatal("union is not symmetric")
	}
	if got := sets.intersect(s2, s3); got != s2 {
		t.Fatal("intersection should return the subset")
	}
	if got := sets.intersect(s1, s3); got != s1 {
		t.Fatal("intersection should return the subset")
	}
	if got := sets.union(nil, nil); got != nil {
		t.Fatal("union of empty sets should be nil")
	}
	if got := sets.intersect(s1, nil); got != nil {
		t.Fatal("intersection with empty set should be nil")
	}
	if s2.contains(99) {
		t.Fatal("s2 should not contain an unrelated ID")
	}
}
