package parsetest

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"lwclangd/internal/parse"
)

// NodeRecord is the canonical lwd-tree-v1 record for one node.
type NodeRecord struct {
	Kind       string
	Field      string
	Start      uint32
	End        uint32
	StartPoint parse.Point
	EndPoint   parse.Point
	Named      bool
	Extra      bool
	Missing    bool
	Error      bool
	HasError   bool
	ChildCount uint32
}

const digestMagic = "lwd-tree-v1\x00"

// TreeRecords collects the pre-order node records of root. It fails closed on
// invalid handles, reversed spans, invalid UTF-8 node names, or truncated
// child lists.
func TreeRecords(root parse.Node) ([]NodeRecord, error) {
	if !root.Valid() {
		return nil, errors.New("lwd-tree-v1: invalid root node")
	}
	records := make([]NodeRecord, 0, 64)
	stack := []parse.Node{root}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !n.Valid() {
			return nil, errors.New("lwd-tree-v1: invalid node during traversal")
		}
		kind := n.Kind()
		if !utf8.ValidString(kind) {
			return nil, errors.New("lwd-tree-v1: node kind is not valid UTF-8")
		}
		field := n.Field()
		if !utf8.ValidString(field) {
			return nil, errors.New("lwd-tree-v1: node field is not valid UTF-8")
		}
		span := n.Span()
		if span.End < span.Start {
			return nil, fmt.Errorf("lwd-tree-v1: reversed span %d..%d", span.Start, span.End)
		}
		sp, ep := n.Points()
		if pointLess(ep, sp) {
			return nil, fmt.Errorf("lwd-tree-v1: reversed points %+v..%+v", sp, ep)
		}
		count := n.ChildCount()
		if count < 0 {
			return nil, fmt.Errorf("lwd-tree-v1: negative child count %d", count)
		}
		records = append(records, NodeRecord{
			Kind:       kind,
			Field:      field,
			Start:      span.Start,
			End:        span.End,
			StartPoint: sp,
			EndPoint:   ep,
			Named:      n.IsNamed(),
			Extra:      n.IsExtra(),
			Missing:    n.IsMissing(),
			Error:      n.IsError(),
			HasError:   n.HasError(),
			ChildCount: uint32(count),
		})
		for i := count - 1; i >= 0; i-- {
			child := n.Child(i)
			if !child.Valid() {
				return nil, fmt.Errorf("lwd-tree-v1: missing child %d of %q", i, kind)
			}
			stack = append(stack, child)
		}
	}
	return records, nil
}

func pointLess(a, b parse.Point) bool {
	if a.Row != b.Row {
		return a.Row < b.Row
	}
	return a.Column < b.Column
}

// EncodeRecords encodes records as lwd-tree-v1 and returns the SHA-256 digest.
// The stream is self-delimiting: an open-node counter starts at one, every
// record consumes one and adds its child count, and the final count must be
// zero. Incomplete, extra, reversed, or non-UTF-8 records fail closed.
func EncodeRecords(records []NodeRecord) ([32]byte, error) {
	var zero [32]byte
	h := sha256.New()
	_, _ = h.Write([]byte(digestMagic))
	open := int64(1)
	var buf [4]byte
	writeU32 := func(v uint32) {
		binary.LittleEndian.PutUint32(buf[:], v)
		_, _ = h.Write(buf[:])
	}
	writeString := func(s string) error {
		if !utf8.ValidString(s) {
			return errors.New("lwd-tree-v1: record string is not valid UTF-8")
		}
		if len(s) > int(^uint32(0)) {
			return errors.New("lwd-tree-v1: record string too long")
		}
		writeU32(uint32(len(s)))
		_, _ = h.Write([]byte(s))
		return nil
	}
	for i, rec := range records {
		if open <= 0 {
			return zero, fmt.Errorf("lwd-tree-v1: extra node record %d", i)
		}
		if rec.End < rec.Start {
			return zero, fmt.Errorf("lwd-tree-v1: reversed span in record %d", i)
		}
		if pointLess(rec.EndPoint, rec.StartPoint) {
			return zero, fmt.Errorf("lwd-tree-v1: reversed points in record %d", i)
		}
		open--
		if err := writeString(rec.Kind); err != nil {
			return zero, err
		}
		if err := writeString(rec.Field); err != nil {
			return zero, err
		}
		writeU32(rec.Start)
		writeU32(rec.End)
		writeU32(rec.StartPoint.Row)
		writeU32(rec.StartPoint.Column)
		writeU32(rec.EndPoint.Row)
		writeU32(rec.EndPoint.Column)
		var flags byte
		if rec.Named {
			flags |= 1 << 0
		}
		if rec.Extra {
			flags |= 1 << 1
		}
		if rec.Missing {
			flags |= 1 << 2
		}
		if rec.Error {
			flags |= 1 << 3
		}
		if rec.HasError {
			flags |= 1 << 4
		}
		_, _ = h.Write([]byte{flags})
		writeU32(rec.ChildCount)
		open += int64(rec.ChildCount)
	}
	if open != 0 {
		return zero, fmt.Errorf("lwd-tree-v1: incomplete tree stream (open=%d)", open)
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}

// DigestTree computes the lwd-tree-v1 digest of a parsed tree.
func DigestTree(tree *parse.Tree) ([32]byte, error) {
	var zero [32]byte
	if tree == nil || tree.Released() {
		return zero, errors.New("lwd-tree-v1: tree is nil or released")
	}
	records, err := TreeRecords(tree.Root())
	if err != nil {
		return zero, err
	}
	return EncodeRecords(records)
}

// DigestNode computes the lwd-tree-v1 digest of a node subtree.
func DigestNode(root parse.Node) ([32]byte, error) {
	records, err := TreeRecords(root)
	if err != nil {
		var zero [32]byte
		return zero, err
	}
	return EncodeRecords(records)
}

// CanonicalDump renders records as deterministic text for small golden files.
func CanonicalDump(root parse.Node) (string, error) {
	records, err := TreeRecords(root)
	if err != nil {
		return "", err
	}
	return FormatRecords(records), nil
}

// FormatRecords renders records in the canonical dump format.
func FormatRecords(records []NodeRecord) string {
	var b strings.Builder
	for i, rec := range records {
		fmt.Fprintf(&b, "node %d kind=%q field=%q span=%d..%d points=%d:%d..%d:%d flags=%s children=%d\n",
			i, rec.Kind, rec.Field, rec.Start, rec.End,
			rec.StartPoint.Row, rec.StartPoint.Column,
			rec.EndPoint.Row, rec.EndPoint.Column,
			formatFlags(rec), rec.ChildCount)
	}
	return b.String()
}

func formatFlags(rec NodeRecord) string {
	var b strings.Builder
	if rec.Named {
		b.WriteByte('n')
	}
	if rec.Extra {
		b.WriteByte('x')
	}
	if rec.Missing {
		b.WriteByte('m')
	}
	if rec.Error {
		b.WriteByte('e')
	}
	if rec.HasError {
		b.WriteByte('h')
	}
	if b.Len() == 0 {
		return "-"
	}
	return b.String()
}

// FirstDifference returns a human-readable first divergence between two
// trees, or the empty string when they match. Paths look like
// /source_file/function_definition[0].
func FirstDifference(got, want parse.Node) string {
	if !got.Valid() || !want.Valid() {
		if got.Valid() == want.Valid() {
			return ""
		}
		return fmt.Sprintf("root validity: got=%v want=%v", got.Valid(), want.Valid())
	}
	kind := got.Kind()
	if kind == "" {
		kind = want.Kind()
	}
	return firstDifferenceAt(got, want, "/"+kind)
}

func firstDifferenceAt(got, want parse.Node, path string) string {
	gotKind, wantKind := got.Kind(), want.Kind()
	if gotKind != wantKind {
		return fmt.Sprintf("%s: kind got=%q want=%q", path, gotKind, wantKind)
	}
	if gotField, wantField := got.Field(), want.Field(); gotField != wantField {
		return fmt.Sprintf("%s: field got=%q want=%q", path, gotField, wantField)
	}
	if gotSpan, wantSpan := got.Span(), want.Span(); gotSpan != wantSpan {
		return fmt.Sprintf("%s: span got=%d..%d want=%d..%d", path, gotSpan.Start, gotSpan.End, wantSpan.Start, wantSpan.End)
	}
	gotSP, gotEP := got.Points()
	wantSP, wantEP := want.Points()
	if gotSP != wantSP || gotEP != wantEP {
		return fmt.Sprintf("%s: points got=%+v..%+v want=%+v..%+v", path, gotSP, gotEP, wantSP, wantEP)
	}
	if flags(got) != flags(want) {
		return fmt.Sprintf("%s: flags got=%s want=%s", path, flags(got), flags(want))
	}
	gotCount, wantCount := got.ChildCount(), want.ChildCount()
	if gotCount != wantCount {
		return fmt.Sprintf("%s: childCount got=%d want=%d", path, gotCount, wantCount)
	}
	for i := 0; i < gotCount; i++ {
		gotChild, wantChild := got.Child(i), want.Child(i)
		childKind := gotChild.Kind()
		if childKind == "" {
			childKind = wantChild.Kind()
		}
		childPath := fmt.Sprintf("%s/%s[%d]", path, childKind, i)
		if diff := firstDifferenceAt(gotChild, wantChild, childPath); diff != "" {
			return diff
		}
	}
	return ""
}

func flags(n parse.Node) string {
	rec := NodeRecord{
		Named:    n.IsNamed(),
		Extra:    n.IsExtra(),
		Missing:  n.IsMissing(),
		Error:    n.IsError(),
		HasError: n.HasError(),
	}
	return formatFlags(rec)
}

// IsCleanTree reports whether tree has a full-span root and contains no
// recursive error or missing node. HasError is deliberately not used as the
// clean predicate.
func IsCleanTree(tree *parse.Tree) bool {
	if tree == nil || tree.Released() {
		return false
	}
	root := tree.Root()
	if !root.Valid() {
		return false
	}
	span := root.Span()
	if span.Start != 0 || uint64(span.End) != uint64(len(tree.Source())) {
		return false
	}
	stack := []parse.Node{root}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !n.Valid() || n.IsError() || n.IsMissing() {
			return false
		}
		count := n.ChildCount()
		for i := 0; i < count; i++ {
			child := n.Child(i)
			if !child.Valid() {
				return false
			}
			stack = append(stack, child)
		}
	}
	return true
}
