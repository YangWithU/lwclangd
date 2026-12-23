package parsetest

import (
	"testing"

	"lwclangd/internal/parse"
)

func TestIsCleanTreePredicate(t *testing.T) {
	mk := func(root, child *testNode) *parse.Tree {
		return parse.NewTree(testOps{}, root, []byte("abc"), 1)
	}
	child := func() *testNode {
		return &testNode{
			kind: "identifier", start: 1, end: 2,
			sp: parse.Point{Column: 1}, ep: parse.Point{Column: 2}, named: true,
		}
	}
	root := func(c *testNode) *testNode {
		r := &testNode{
			kind: "source_file", start: 0, end: 3,
			sp: parse.Point{}, ep: parse.Point{Column: 3}, named: true,
		}
		if c != nil {
			r.children = []*testNode{c}
		}
		return r
	}

	if !IsCleanTree(mk(root(child()), nil)) {
		t.Fatal("clean full-span tree rejected")
	}

	// HasError is an aggregate flag and must not be used as the clean signal.
	hasErrRoot := root(child())
	hasErrRoot.hasErr = true
	if !IsCleanTree(mk(hasErrRoot, nil)) {
		t.Fatal("HasError alone must not make a full-span error-free tree unclean")
	}

	errChild := child()
	errChild.isErr = true
	if IsCleanTree(mk(root(errChild), nil)) {
		t.Fatal("tree with IsError child accepted as clean")
	}
	missingChild := child()
	missingChild.missing = true
	if IsCleanTree(mk(root(missingChild), nil)) {
		t.Fatal("tree with IsMissing child accepted as clean")
	}

	shortRoot := root(child())
	shortRoot.end = 2
	if IsCleanTree(mk(shortRoot, nil)) {
		t.Fatal("tree with non-full-span root accepted as clean")
	}
	shiftedRoot := root(child())
	shiftedRoot.start = 1
	if IsCleanTree(mk(shiftedRoot, nil)) {
		t.Fatal("tree with shifted root accepted as clean")
	}

	tree := mk(root(child()), nil)
	tree.Release()
	if IsCleanTree(tree) {
		t.Fatal("released tree accepted as clean")
	}
	if IsCleanTree(nil) {
		t.Fatal("nil tree accepted as clean")
	}
}
