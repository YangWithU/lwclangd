package parse

import "sync/atomic"

// Tree is a parsed syntax tree handle. Source is an immutable reference owned
// by the caller; the tree must not outlive the source's mutability contract.
type Tree struct {
	ops      TreeOps
	raw      any
	src      []byte
	lang     Lang
	released atomic.Bool
}

// NewTree constructs a Tree. It is intended for Runtime implementations.
func NewTree(ops TreeOps, raw any, src []byte, lang Lang) *Tree {
	return &Tree{ops: ops, raw: raw, src: src, lang: lang}
}

// Raw returns the adapter-specific tree value.
func (t *Tree) Raw() any {
	if t == nil {
		return nil
	}
	return t.raw
}

// Source returns the immutable source bytes associated with the tree.
func (t *Tree) Source() []byte {
	if t == nil {
		return nil
	}
	return t.src
}

// Lang returns the language of the tree.
func (t *Tree) Lang() Lang {
	if t == nil {
		return 0
	}
	return t.lang
}

// Root returns the root node, or an invalid Node if the tree is released.
func (t *Tree) Root() Node {
	if t == nil || t.released.Load() || t.ops == nil {
		return Node{}
	}
	return t.ops.TreeRoot(t)
}

// Stopped reports whether parsing stopped early and why.
func (t *Tree) Stopped() (bool, StopReason) {
	if t == nil || t.released.Load() || t.ops == nil {
		return false, StopNone
	}
	return t.ops.TreeStopped(t)
}

// Release releases the tree handle. It is idempotent and safe to call on nil.
func (t *Tree) Release() {
	if t == nil {
		return
	}
	if t.released.Swap(true) {
		return
	}
	if t.ops != nil {
		t.ops.ReleaseTree(t)
	}
}

// Released reports whether Release has been called.
func (t *Tree) Released() bool {
	if t == nil {
		return true
	}
	return t.released.Load()
}
