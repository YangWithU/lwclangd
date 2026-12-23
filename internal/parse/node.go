package parse

// TreeOps is implemented by a concrete parser adapter. Every method receives a
// Node created by the same adapter; the raw parser node is available through
// Node.Raw and the immutable source through Node.Source.
type TreeOps interface {
	TreeRoot(t *Tree) Node
	TreeStopped(t *Tree) (bool, StopReason)
	ReleaseTree(t *Tree)

	NodeKind(n Node) string
	NodeField(n Node) string
	NodeSpan(n Node) Span
	NodeIsNamed(n Node) bool
	NodeIsError(n Node) bool
	NodeIsMissing(n Node) bool
	NodeHasError(n Node) bool
	NodeChildCount(n Node) int
	NodeNamedChildCount(n Node) int
	NodeChild(n Node, i int) Node
	NodeNamedChild(n Node, i int) Node
	NodeChildByField(n Node, name string) Node
	NodeParent(n Node) Node
	NodeNextNamedSibling(n Node) Node
	NodeText(n Node) string
	NodeValid(n Node) bool
}

// NodePointsOps is an optional TreeOps extension that reports node start and
// end points. Adapters without it expose zero points.
type NodePointsOps interface {
	NodePoints(n Node) (Point, Point)
}

// NodeExtraOps is an optional TreeOps extension that reports whether a node
// is an extra (non-syntactic) node.
type NodeExtraOps interface {
	NodeIsExtra(n Node) bool
}

// Node is a value-type handle to a parser node. It is safe to copy and does
// not allocate per child access.
type Node struct {
	ops TreeOps
	raw any
	src []byte
}

// MakeNode constructs a Node. It is intended for TreeOps implementations.
func MakeNode(ops TreeOps, raw any, src []byte) Node {
	return Node{ops: ops, raw: raw, src: src}
}

// Raw returns the adapter-specific node value.
func (n Node) Raw() any { return n.raw }

// Source returns the immutable source bytes the node belongs to.
func (n Node) Source() []byte { return n.src }

// Valid reports whether the node handle is usable.
func (n Node) Valid() bool {
	if n.ops == nil || n.raw == nil {
		return false
	}
	return n.ops.NodeValid(n)
}

func (n Node) Kind() string {
	if !n.Valid() {
		return ""
	}
	return n.ops.NodeKind(n)
}

func (n Node) Field() string {
	if !n.Valid() {
		return ""
	}
	return n.ops.NodeField(n)
}

func (n Node) Span() Span {
	if !n.Valid() {
		return Span{}
	}
	return n.ops.NodeSpan(n)
}

// Points returns the node's start and end points. Adapters that do not
// implement NodePointsOps return zero points.
func (n Node) Points() (Point, Point) {
	if !n.Valid() {
		return Point{}, Point{}
	}
	ops, ok := n.ops.(NodePointsOps)
	if !ok {
		return Point{}, Point{}
	}
	return ops.NodePoints(n)
}

// IsExtra reports whether the node is an extra node. Adapters that do not
// implement NodeExtraOps report false.
func (n Node) IsExtra() bool {
	if !n.Valid() {
		return false
	}
	ops, ok := n.ops.(NodeExtraOps)
	if !ok {
		return false
	}
	return ops.NodeIsExtra(n)
}

func (n Node) IsNamed() bool {
	if !n.Valid() {
		return false
	}
	return n.ops.NodeIsNamed(n)
}

func (n Node) IsError() bool {
	if !n.Valid() {
		return false
	}
	return n.ops.NodeIsError(n)
}

func (n Node) IsMissing() bool {
	if !n.Valid() {
		return false
	}
	return n.ops.NodeIsMissing(n)
}

func (n Node) HasError() bool {
	if !n.Valid() {
		return false
	}
	return n.ops.NodeHasError(n)
}

// HasErrorOrMissing reports whether this node itself is an error/missing node
// or its subtree contains an error. It is not a clean-tree predicate; callers
// that need clean-tree semantics must check every node recursively.
func (n Node) HasErrorOrMissing() bool {
	return n.IsError() || n.IsMissing() || n.HasError()
}

func (n Node) ChildCount() int {
	if !n.Valid() {
		return 0
	}
	return n.ops.NodeChildCount(n)
}

func (n Node) NamedChildCount() int {
	if !n.Valid() {
		return 0
	}
	return n.ops.NodeNamedChildCount(n)
}

func (n Node) Child(i int) Node {
	if !n.Valid() || i < 0 || i >= n.ChildCount() {
		return Node{}
	}
	return n.ops.NodeChild(n, i)
}

func (n Node) NamedChild(i int) Node {
	if !n.Valid() || i < 0 || i >= n.NamedChildCount() {
		return Node{}
	}
	return n.ops.NodeNamedChild(n, i)
}

func (n Node) ChildByField(name string) Node {
	if !n.Valid() || name == "" {
		return Node{}
	}
	return n.ops.NodeChildByField(n, name)
}

func (n Node) Parent() Node {
	if !n.Valid() {
		return Node{}
	}
	return n.ops.NodeParent(n)
}

func (n Node) NextNamedSibling() Node {
	if !n.Valid() {
		return Node{}
	}
	return n.ops.NodeNextNamedSibling(n)
}

// Text returns the node text. The adapter owns the exact slicing behavior.
func (n Node) Text() string {
	if !n.Valid() {
		return ""
	}
	return n.ops.NodeText(n)
}

// Walk calls fn in pre-order and stops when fn returns false.
func (n Node) Walk(fn func(Node) bool) {
	if !n.Valid() || fn == nil {
		return
	}
	if !fn(n) {
		return
	}
	for i := 0; i < n.ChildCount(); i++ {
		n.Child(i).Walk(fn)
	}
}
