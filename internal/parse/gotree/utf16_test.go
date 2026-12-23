package gotree_test

import (
	"context"
	"errors"
	"testing"
	"unicode/utf16"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

func TestUTF16OnlyForUTF16Trees(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})
	src := "int café(int a) { return a; } // 😀\n"

	utf8Tree := parseBytes(t, rt, model.LangC, []byte(src))
	if _, ok := rt.UTF16Range(utf8Tree, utf8Tree.Root().Span()); ok {
		t.Fatal("UTF-8 tree returned a UTF-16 range")
	}
	if _, ok := rt.ByteRange(utf8Tree, parse.UTF16Span{Start: 0, End: 1}); ok {
		t.Fatal("UTF-8 tree returned a byte range for UTF-16")
	}
	utf8Tree.Release()

	units := utf16.Encode([]rune(src))
	u16Tree, err := rt.ParseUTF16(context.Background(), model.LangC, units)
	if err != nil {
		t.Fatalf("ParseUTF16: %v", err)
	}
	defer u16Tree.Release()
	if _, ok := rt.UTF16Range(u16Tree, parse.Span{Start: 4, End: 2}); ok {
		t.Fatal("reversed byte span accepted by UTF16Range")
	}
	if _, ok := rt.ByteRange(u16Tree, parse.UTF16Span{Start: 4, End: 2}); ok {
		t.Fatal("reversed UTF-16 span accepted by ByteRange")
	}
	if _, ok := rt.ByteRange(u16Tree, parse.UTF16Span{Start: 0, End: uint32(len(units) + 10)}); ok {
		t.Fatal("out-of-range UTF-16 span accepted by ByteRange")
	}

	comment := findNode(u16Tree.Root(), "comment")
	if !comment.Valid() {
		t.Fatal("comment node missing")
	}
	byteSpan := comment.Span()
	u16Span, ok := rt.UTF16Range(u16Tree, byteSpan)
	if !ok {
		t.Fatal("UTF16Range failed on UTF-16 tree")
	}
	if u16Span.End-u16Span.Start >= byteSpan.End-byteSpan.Start {
		t.Fatalf("UTF-16 span %v is not smaller than byte span %v", u16Span, byteSpan)
	}
	back, ok := rt.ByteRange(u16Tree, u16Span)
	if !ok || back != byteSpan {
		t.Fatalf("ByteRange roundtrip = %+v,%v want %+v", back, ok, byteSpan)
	}
}

func TestReparseUTF16FallbackAndInvalidEdit(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})
	src := "int café(int a) { return a; } // 😀\n"
	units := utf16.Encode([]rune(src))

	// A UTF-8 base tree cannot be incrementally reparsed as UTF-16; the
	// adapter falls back to a fresh UTF-16 parse and consumes the old tree.
	oldUTF8 := parseBytes(t, rt, model.LangC, []byte(src))
	oldUTF8Root := oldUTF8.Root()
	converted, err := rt.ReparseUTF16(context.Background(), model.LangC, units, oldUTF8, nil)
	if err != nil {
		t.Fatalf("ReparseUTF16 from UTF-8 base: %v", err)
	}
	if !oldUTF8.Released() || oldUTF8Root.Valid() {
		t.Fatal("old UTF-8 tree/nodes must be invalid after UTF-16 fallback")
	}
	if _, ok := rt.UTF16Range(converted, converted.Root().Span()); !ok {
		t.Fatal("fallback tree is not a UTF-16 tree")
	}
	converted.Release()

	// No-edit UTF-16 Reparse with different source returns fresh and consumes old.
	old := parseBytesUTF16(t, rt, units)
	oldRoot := old.Root()
	nextSrc := "int café(int a) { return a; } // 😀 changed\n"
	nextUnits := utf16.Encode([]rune(nextSrc))
	freshResult, err := rt.ReparseUTF16(context.Background(), model.LangC, nextUnits, old, nil)
	if err != nil {
		t.Fatalf("ReparseUTF16 different source: %v", err)
	}
	if !old.Released() || oldRoot.Valid() {
		t.Fatal("old UTF-16 tree/nodes must be invalid after different-source ReparseUTF16")
	}
	fresh := parseBytesUTF16(t, rt, nextUnits)
	requireSameStructure(t, freshResult, fresh, "utf16_no_edit_different_source")
	freshResult.Release()
	fresh.Release()

	// An edit that splits a surrogate pair must be rejected and consume old.
	oldBad := parseBytesUTF16(t, rt, units)
	oldBadRoot := oldBad.Root()
	emoji := indexUTF16(units, 0xD83D, 0xDE00)
	if emoji < 0 {
		t.Fatal("emoji surrogate pair not found")
	}
	badEdit := parse.UTF16Edit{
		Start:  uint32(emoji + 1),
		OldEnd: uint32(emoji + 2),
		NewEnd: uint32(emoji + 2),
	}
	out, err := rt.ReparseUTF16(context.Background(), model.LangC, units, oldBad, []parse.UTF16Edit{badEdit})
	if !errors.Is(err, parse.ErrEditsMismatch) {
		t.Fatalf("surrogate-splitting edit error = %v, want ErrEditsMismatch", err)
	}
	if out != nil {
		out.Release()
		t.Fatal("invalid UTF-16 edit returned a tree")
	}
	if !oldBad.Released() || oldBadRoot.Valid() {
		t.Fatal("old tree/nodes must be invalid after invalid UTF-16 edit")
	}
}

func parseBytesUTF16(t *testing.T, rt parse.Runtime, units []uint16) *parse.Tree {
	t.Helper()
	tree, err := rt.ParseUTF16(context.Background(), model.LangC, units)
	if err != nil {
		t.Fatalf("ParseUTF16: %v", err)
	}
	if tree == nil {
		t.Fatal("ParseUTF16 returned nil tree")
	}
	return tree
}

func indexUTF16(units []uint16, hi, lo uint16) int {
	for i := 0; i+1 < len(units); i++ {
		if units[i] == hi && units[i+1] == lo {
			return i
		}
	}
	return -1
}
