package gotree

import (
	"sync/atomic"

	gts "github.com/odvcencio/gotreesitter"

	"lwclangd/internal/parse"
)

// treeImpl is the raw value stored in parse.Tree. It owns one gotreesitter
// tree together with its language and canonical UTF-8 source view.
type treeImpl struct {
	owner    *Adapter
	lang     *gts.Language
	langID   parse.Lang
	tree     *gts.Tree
	src      []byte
	ops      *treeOps
	released atomic.Bool
	stopped  bool
	stop     parse.StopReason
	utf16    bool
}

// treeOps is the TreeOps implementation bound to one tree. Binding ops to the
// tree lets Node.Valid observe tree release without a second owner field on
// parse.Node and without per-node allocations.
type treeOps struct {
	ti *treeImpl
}

func (o *treeOps) node(n parse.Node) *gts.Node {
	raw, ok := n.Raw().(*gts.Node)
	if !ok || raw == nil {
		return nil
	}
	return raw
}

func (o *treeOps) TreeRoot(t *parse.Tree) parse.Node {
	if o == nil || o.ti == nil || o.ti.tree == nil || o.ti.released.Load() {
		return parse.Node{}
	}
	root := o.ti.tree.RootNode()
	if root == nil {
		return parse.Node{}
	}
	return parse.MakeNode(o, root, o.ti.src)
}

func (o *treeOps) TreeStopped(t *parse.Tree) (bool, parse.StopReason) {
	if o == nil || o.ti == nil {
		return false, parse.StopNone
	}
	return o.ti.stopped, o.ti.stop
}

func (o *treeOps) ReleaseTree(t *parse.Tree) {
	if o == nil || o.ti == nil {
		return
	}
	if o.ti.released.Swap(true) {
		return
	}
	if o.ti.tree != nil {
		o.ti.tree.Release()
		o.ti.tree = nil
	}
}

func (o *treeOps) NodeKind(n parse.Node) string {
	gn := o.node(n)
	if gn == nil || o.ti == nil || o.ti.lang == nil {
		return ""
	}
	kind := gn.Type(o.ti.lang)
	// Align the NUL token name with the empty name used by the digest
	// contract and the C runtime.
	if kind == "\\0" || kind == "\x00" {
		return ""
	}
	return kind
}

func (o *treeOps) NodeField(n parse.Node) string {
	gn := o.node(n)
	if gn == nil || o.ti == nil || o.ti.lang == nil {
		return ""
	}
	parent := gn.Parent()
	if parent == nil {
		return ""
	}
	for i := 0; i < parent.ChildCount(); i++ {
		if parent.Child(i) == gn {
			return parent.FieldNameForChild(i, o.ti.lang)
		}
	}
	return ""
}

func (o *treeOps) NodeSpan(n parse.Node) parse.Span {
	gn := o.node(n)
	if gn == nil {
		return parse.Span{}
	}
	return parse.Span{Start: gn.StartByte(), End: gn.EndByte()}
}

func (o *treeOps) NodePoints(n parse.Node) (parse.Point, parse.Point) {
	gn := o.node(n)
	if gn == nil {
		return parse.Point{}, parse.Point{}
	}
	sp := gn.StartPoint()
	ep := gn.EndPoint()
	return parse.Point{Row: sp.Row, Column: sp.Column}, parse.Point{Row: ep.Row, Column: ep.Column}
}

func (o *treeOps) NodeIsNamed(n parse.Node) bool {
	gn := o.node(n)
	return gn != nil && gn.IsNamed()
}

func (o *treeOps) NodeIsExtra(n parse.Node) bool {
	gn := o.node(n)
	return gn != nil && gn.IsExtra()
}

func (o *treeOps) NodeIsError(n parse.Node) bool {
	gn := o.node(n)
	return gn != nil && gn.IsError()
}

func (o *treeOps) NodeIsMissing(n parse.Node) bool {
	gn := o.node(n)
	return gn != nil && gn.IsMissing()
}

func (o *treeOps) NodeHasError(n parse.Node) bool {
	gn := o.node(n)
	return gn != nil && gn.HasError()
}

func (o *treeOps) NodeChildCount(n parse.Node) int {
	gn := o.node(n)
	if gn == nil {
		return 0
	}
	return gn.ChildCount()
}

func (o *treeOps) NodeNamedChildCount(n parse.Node) int {
	gn := o.node(n)
	if gn == nil {
		return 0
	}
	return gn.NamedChildCount()
}

func (o *treeOps) NodeChild(n parse.Node, i int) parse.Node {
	gn := o.node(n)
	if gn == nil {
		return parse.Node{}
	}
	child := gn.Child(i)
	if child == nil {
		return parse.Node{}
	}
	return parse.MakeNode(o, child, n.Source())
}

func (o *treeOps) NodeNamedChild(n parse.Node, i int) parse.Node {
	gn := o.node(n)
	if gn == nil {
		return parse.Node{}
	}
	child := gn.NamedChild(i)
	if child == nil {
		return parse.Node{}
	}
	return parse.MakeNode(o, child, n.Source())
}

func (o *treeOps) NodeChildByField(n parse.Node, name string) parse.Node {
	gn := o.node(n)
	if gn == nil || o.ti == nil || o.ti.lang == nil {
		return parse.Node{}
	}
	child := gn.ChildByFieldName(name, o.ti.lang)
	if child == nil {
		return parse.Node{}
	}
	return parse.MakeNode(o, child, n.Source())
}

func (o *treeOps) NodeParent(n parse.Node) parse.Node {
	gn := o.node(n)
	if gn == nil {
		return parse.Node{}
	}
	parent := gn.Parent()
	if parent == nil {
		return parse.Node{}
	}
	return parse.MakeNode(o, parent, n.Source())
}

func (o *treeOps) NodeNextNamedSibling(n parse.Node) parse.Node {
	gn := o.node(n)
	if gn == nil {
		return parse.Node{}
	}
	for sibling := gn.NextSibling(); sibling != nil; sibling = sibling.NextSibling() {
		if sibling.IsNamed() {
			return parse.MakeNode(o, sibling, n.Source())
		}
	}
	return parse.Node{}
}

func (o *treeOps) NodeText(n parse.Node) string {
	gn := o.node(n)
	if gn == nil {
		return ""
	}
	src := n.Source()
	if src == nil && o.ti != nil {
		src = o.ti.src
	}
	return gn.Text(src)
}

func (o *treeOps) NodeValid(n parse.Node) bool {
	if o == nil || o.ti == nil || o.ti.released.Load() {
		return false
	}
	gn, ok := n.Raw().(*gts.Node)
	return ok && gn != nil
}
