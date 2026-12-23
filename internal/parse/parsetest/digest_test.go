package parsetest

import (
	"strings"
	"testing"

	"lwclangd/internal/parse"
)

type testNode struct {
	kind, field string
	start, end  uint32
	sp, ep      parse.Point
	named       bool
	extra       bool
	missing     bool
	isErr       bool
	hasErr      bool
	children    []*testNode
}

type testOps struct{}

func (testOps) TreeRoot(t *parse.Tree) parse.Node {
	raw, _ := t.Raw().(*testNode)
	if raw == nil {
		return parse.Node{}
	}
	return parse.MakeNode(testOps{}, raw, t.Source())
}
func (testOps) TreeStopped(*parse.Tree) (bool, parse.StopReason) { return false, parse.StopNone }
func (testOps) ReleaseTree(*parse.Tree)                          {}
func (testOps) NodeKind(n parse.Node) string {
	r := n.Raw().(*testNode)
	return r.kind
}
func (testOps) NodeField(n parse.Node) string {
	r := n.Raw().(*testNode)
	return r.field
}
func (testOps) NodeSpan(n parse.Node) parse.Span {
	r := n.Raw().(*testNode)
	return parse.Span{Start: r.start, End: r.end}
}
func (testOps) NodePoints(n parse.Node) (parse.Point, parse.Point) {
	r := n.Raw().(*testNode)
	return r.sp, r.ep
}
func (testOps) NodeIsNamed(n parse.Node) bool   { return n.Raw().(*testNode).named }
func (testOps) NodeIsExtra(n parse.Node) bool   { return n.Raw().(*testNode).extra }
func (testOps) NodeIsError(n parse.Node) bool   { return n.Raw().(*testNode).isErr }
func (testOps) NodeIsMissing(n parse.Node) bool { return n.Raw().(*testNode).missing }
func (testOps) NodeHasError(n parse.Node) bool  { return n.Raw().(*testNode).hasErr }
func (testOps) NodeChildCount(n parse.Node) int { return len(n.Raw().(*testNode).children) }
func (testOps) NodeNamedChildCount(n parse.Node) int {
	r := n.Raw().(*testNode)
	c := 0
	for _, ch := range r.children {
		if ch.named {
			c++
		}
	}
	return c
}
func (testOps) NodeChild(n parse.Node, i int) parse.Node {
	r := n.Raw().(*testNode)
	if i < 0 || i >= len(r.children) {
		return parse.Node{}
	}
	return parse.MakeNode(testOps{}, r.children[i], n.Source())
}
func (testOps) NodeNamedChild(n parse.Node, i int) parse.Node {
	r := n.Raw().(*testNode)
	c := 0
	for _, ch := range r.children {
		if !ch.named {
			continue
		}
		if c == i {
			return parse.MakeNode(testOps{}, ch, n.Source())
		}
		c++
	}
	return parse.Node{}
}
func (testOps) NodeChildByField(n parse.Node, name string) parse.Node {
	r := n.Raw().(*testNode)
	for _, ch := range r.children {
		if ch.field == name {
			return parse.MakeNode(testOps{}, ch, n.Source())
		}
	}
	return parse.Node{}
}
func (testOps) NodeParent(parse.Node) parse.Node           { return parse.Node{} }
func (testOps) NodeNextNamedSibling(parse.Node) parse.Node { return parse.Node{} }
func (testOps) NodeText(parse.Node) string                 { return "" }
func (testOps) NodeValid(n parse.Node) bool                { _, ok := n.Raw().(*testNode); return ok }

func fixedRecords() []NodeRecord {
	return []NodeRecord{
		{
			Kind: "source_file", Start: 0, End: 3,
			StartPoint: parse.Point{}, EndPoint: parse.Point{Row: 0, Column: 3},
			Named: true, ChildCount: 1,
		},
		{
			Kind: "identifier", Field: "name", Start: 0, End: 3,
			StartPoint: parse.Point{}, EndPoint: parse.Point{Row: 0, Column: 3},
			Named: true,
		},
	}
}

func TestDigestEncodingFixed(t *testing.T) {
	digest, err := EncodeRecords(fixedRecords())
	if err != nil {
		t.Fatalf("EncodeRecords: %v", err)
	}
	const want = "56ae195d33d47167455098c224cc28eeeb3ebe7e3534c54b118456937ed9fbc9"
	got := strings.ToLower(strings.TrimSpace(hexString(digest[:])))
	if got != want {
		t.Fatalf("lwd-tree-v1 digest = %s, want %s", got, want)
	}
}

func hexString(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0x0f]
	}
	return string(out)
}

func TestDigestFailsClosed(t *testing.T) {
	cases := []struct {
		name    string
		records []NodeRecord
	}{
		{name: "empty", records: nil},
		{name: "incomplete", records: fixedRecords()[:1]},
		{name: "extra", records: append(fixedRecords(), NodeRecord{Kind: "extra"})},
		{name: "invalid_utf8_kind", records: []NodeRecord{{Kind: "\xff", Named: true}}},
		{name: "invalid_utf8_field", records: []NodeRecord{{Kind: "a", Field: "\xff", Named: true}}},
		{name: "reversed_span", records: []NodeRecord{{Kind: "a", Start: 5, End: 2, Named: true}}},
		{name: "reversed_points", records: []NodeRecord{{
			Kind: "a", Start: 0, End: 1,
			StartPoint: parse.Point{Row: 1, Column: 0},
			EndPoint:   parse.Point{Row: 0, Column: 1},
			Named:      true,
		}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := EncodeRecords(tc.records); err == nil {
				t.Fatal("EncodeRecords accepted malformed records")
			}
		})
	}
	if _, err := TreeRecords(parse.Node{}); err == nil {
		t.Fatal("TreeRecords accepted an invalid root")
	}
}

func TestDigestFlagsAndFieldsSensitive(t *testing.T) {
	base, err := EncodeRecords(fixedRecords())
	if err != nil {
		t.Fatal(err)
	}
	mutations := []func([]NodeRecord){
		func(r []NodeRecord) { r[0].Kind = "other" },
		func(r []NodeRecord) { r[1].Field = "other" },
		func(r []NodeRecord) { r[1].End = 4 },
		func(r []NodeRecord) { r[1].StartPoint = parse.Point{Column: 1} },
		func(r []NodeRecord) { r[1].Named = false },
		func(r []NodeRecord) { r[1].Extra = true },
		func(r []NodeRecord) { r[1].Missing = true },
		func(r []NodeRecord) { r[1].Error = true },
		func(r []NodeRecord) { r[1].HasError = true },
		func(r []NodeRecord) { r[0].ChildCount = 0 },
	}
	for i, mutate := range mutations {
		records := fixedRecords()
		mutate(records)
		got, err := EncodeRecords(records)
		if err != nil {
			// ChildCount 0 makes the second record extra, which must fail.
			if i == len(mutations)-1 {
				continue
			}
			t.Fatalf("mutation %d: %v", i, err)
		}
		if got == base {
			t.Fatalf("mutation %d did not change the digest", i)
		}
	}
}

func TestTreeRecordsAndFirstDifference(t *testing.T) {
	child := &testNode{
		kind: "identifier", field: "name", start: 1, end: 2,
		sp: parse.Point{Column: 1}, ep: parse.Point{Column: 2}, named: true,
	}
	root := &testNode{
		kind: "source_file", start: 0, end: 3,
		sp: parse.Point{}, ep: parse.Point{Column: 3}, named: true,
		children: []*testNode{child},
	}
	tree := parse.NewTree(testOps{}, root, []byte("abc"), 1)
	records, err := TreeRecords(tree.Root())
	if err != nil {
		t.Fatalf("TreeRecords: %v", err)
	}
	if len(records) != 2 || records[1].Kind != "identifier" || records[1].Field != "name" || !records[1].Named {
		t.Fatalf("unexpected records: %+v", records)
	}
	if !strings.Contains(FormatRecords(records), `kind="identifier" field="name"`) {
		t.Fatalf("canonical dump missing fields: %s", FormatRecords(records))
	}

	otherChild := *child
	otherChild.end = 3
	otherChild.ep = parse.Point{Column: 3}
	otherRoot := *root
	otherRoot.children = []*testNode{&otherChild}
	other := parse.NewTree(testOps{}, &otherRoot, []byte("abc"), 1)
	diff := FirstDifference(tree.Root(), other.Root())
	if !strings.Contains(diff, "/source_file/identifier[0]: span") {
		t.Fatalf("FirstDifference = %q", diff)
	}
	if got := FirstDifference(tree.Root(), tree.Root()); got != "" {
		t.Fatalf("identical trees differ: %s", got)
	}
}

func TestIsCleanTreeNil(t *testing.T) {
	if IsCleanTree(nil) {
		t.Fatal("nil tree reported clean")
	}
}
