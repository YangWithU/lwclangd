package parse_test

import (
	"errors"
	"testing"
	"time"

	"lwclangd/internal/parse"
)

func TestConfigDefaults(t *testing.T) {
	cfg := parse.Config{}
	if got := cfg.EffectiveMaxSourceBytes(); got != 4<<20 {
		t.Fatalf("EffectiveMaxSourceBytes() = %d, want %d", got, 4<<20)
	}
	if got := cfg.EffectiveTimeout(); got != 2*time.Second {
		t.Fatalf("EffectiveTimeout() = %v, want 2s", got)
	}
	if got := cfg.EffectiveMaxMatches(); got != 200000 {
		t.Fatalf("EffectiveMaxMatches() = %d, want 200000", got)
	}
	if got := cfg.EffectiveMemoryBudget(1024); got != 128<<20 {
		t.Fatalf("EffectiveMemoryBudget(small) = %d, want 128 MiB", got)
	}
	if got := cfg.EffectiveMemoryBudget(4 << 20); got != 256<<20 {
		t.Fatalf("EffectiveMemoryBudget(4MiB) = %d, want 256 MiB", got)
	}
	custom := parse.Config{
		MaxSourceBytes:    123,
		Timeout:           time.Millisecond,
		MemoryBudgetBytes: 456,
		MaxMatches:        7,
	}
	if custom.EffectiveMaxSourceBytes() != 123 || custom.EffectiveTimeout() != time.Millisecond ||
		custom.EffectiveMemoryBudget(1<<30) != 456 || custom.EffectiveMaxMatches() != 7 {
		t.Fatal("custom config values were not honored")
	}
}

func TestStopError(t *testing.T) {
	err := error(&parse.StopError{Reason: parse.StopTimeout, Partial: true})
	if !errors.Is(err, parse.ErrStopped) {
		t.Fatal("StopError must match ErrStopped")
	}
	var stop *parse.StopError
	if !errors.As(err, &stop) || stop.Reason != parse.StopTimeout || !stop.Partial {
		t.Fatalf("errors.As StopError = %+v", stop)
	}
	if err.Error() == "" {
		t.Fatal("empty StopError message")
	}
	if got := parse.StopNone.String(); got != "none" {
		t.Fatalf("StopNone.String() = %q", got)
	}
	if got := parse.StopMemoryBudget.String(); got != "memory_budget" {
		t.Fatalf("StopMemoryBudget.String() = %q", got)
	}
}

func TestQueryKindAll(t *testing.T) {
	want := parse.QuerySymbols | parse.QueryScopes | parse.QueryCalls | parse.QueryFields | parse.QueryMacros
	if parse.QueryAll != want {
		t.Fatalf("QueryAll = %d, want %d", parse.QueryAll, want)
	}
}

type fakeOps struct {
	released  int
	stopped   bool
	stop      parse.StopReason
	rootRaw   any
	rootChild []any
}

func (f *fakeOps) TreeRoot(t *parse.Tree) parse.Node {
	if f.rootRaw == nil {
		return parse.Node{}
	}
	return parse.MakeNode(f, f.rootRaw, t.Source())
}
func (f *fakeOps) TreeStopped(*parse.Tree) (bool, parse.StopReason) { return f.stopped, f.stop }
func (f *fakeOps) ReleaseTree(*parse.Tree)                          { f.released++ }
func (f *fakeOps) NodeKind(parse.Node) string                       { return "root" }
func (f *fakeOps) NodeField(parse.Node) string                      { return "" }
func (f *fakeOps) NodeSpan(parse.Node) parse.Span                   { return parse.Span{Start: 0, End: 3} }
func (f *fakeOps) NodeIsNamed(parse.Node) bool                      { return true }
func (f *fakeOps) NodeIsError(parse.Node) bool                      { return false }
func (f *fakeOps) NodeIsMissing(parse.Node) bool                    { return false }
func (f *fakeOps) NodeHasError(parse.Node) bool                     { return false }
func (f *fakeOps) NodeChildCount(parse.Node) int                    { return len(f.rootChild) }
func (f *fakeOps) NodeNamedChildCount(parse.Node) int               { return len(f.rootChild) }
func (f *fakeOps) NodeChild(n parse.Node, i int) parse.Node {
	if i < 0 || i >= len(f.rootChild) {
		return parse.Node{}
	}
	return parse.MakeNode(f, f.rootChild[i], n.Source())
}
func (f *fakeOps) NodeNamedChild(n parse.Node, i int) parse.Node  { return f.NodeChild(n, i) }
func (f *fakeOps) NodeChildByField(parse.Node, string) parse.Node { return parse.Node{} }
func (f *fakeOps) NodeParent(parse.Node) parse.Node               { return parse.Node{} }
func (f *fakeOps) NodeNextNamedSibling(parse.Node) parse.Node     { return parse.Node{} }
func (f *fakeOps) NodeText(parse.Node) string                     { return "abc" }
func (f *fakeOps) NodeValid(n parse.Node) bool                    { return n.Raw() != nil }

func TestTreeAndNodeLifecycle(t *testing.T) {
	ops := &fakeOps{rootRaw: "root", rootChild: []any{"child"}}
	tree := parse.NewTree(ops, "raw", []byte("abc"), 1)
	if tree.Lang() != 1 || string(tree.Source()) != "abc" {
		t.Fatal("tree metadata mismatch")
	}
	root := tree.Root()
	if !root.Valid() || root.Kind() != "root" || root.Text() != "abc" {
		t.Fatal("fake root node mismatch")
	}
	if root.ChildCount() != 1 || !root.Child(0).Valid() {
		t.Fatal("fake child mismatch")
	}
	if stopped, reason := tree.Stopped(); stopped || reason != parse.StopNone {
		t.Fatalf("Stopped = %v,%v", stopped, reason)
	}
	tree.Release()
	if ops.released != 1 {
		t.Fatalf("ReleaseTree calls = %d, want 1", ops.released)
	}
	tree.Release()
	if ops.released != 1 {
		t.Fatalf("second Release called ReleaseTree again: %d", ops.released)
	}
	if !tree.Released() || tree.Root().Valid() {
		t.Fatal("released tree still exposes a valid root")
	}
	if stopped, _ := tree.Stopped(); stopped {
		t.Fatal("released tree reported stopped")
	}
}

func TestZeroValues(t *testing.T) {
	var node parse.Node
	if node.Valid() || node.Kind() != "" || node.Field() != "" || node.Text() != "" ||
		node.ChildCount() != 0 || node.NamedChildCount() != 0 || node.Parent().Valid() ||
		node.NextNamedSibling().Valid() || node.IsNamed() || node.IsError() || node.IsMissing() ||
		node.HasError() || node.HasErrorOrMissing() || node.IsExtra() {
		t.Fatal("zero Node returned non-zero values")
	}
	sp, ep := node.Points()
	if sp != (parse.Point{}) || ep != (parse.Point{}) {
		t.Fatal("zero Node points are non-zero")
	}
	node.Walk(func(parse.Node) bool { t.Fatal("zero Node walked"); return true })
	node.Child(0)
	node.NamedChild(0)
	node.ChildByField("x")

	var tree *parse.Tree
	if tree.Raw() != nil || tree.Source() != nil || tree.Lang() != 0 || !tree.Released() {
		t.Fatal("nil Tree accessors returned non-zero values")
	}
	tree.Release()
	if tree.Root().Valid() || !tree.Released() {
		t.Fatal("nil Tree methods misbehaved")
	}
	if stopped, reason := tree.Stopped(); stopped || reason != parse.StopNone {
		t.Fatal("nil Tree Stopped misbehaved")
	}
}
