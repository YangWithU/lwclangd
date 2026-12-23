package lsp

import (
	"strings"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/text"
)

func TestEncodeSemanticTokensDelta(t *testing.T) {
	src := []byte("int alpha; int beta;\n😀 int gamma;\n")
	idx := text.NewLineIndex(src)
	span := func(needle string) model.Span {
		off := strings.Index(string(src), needle)
		if off < 0 {
			t.Fatalf("needle %q not found", needle)
		}
		return model.Span{Start: uint32(off), End: uint32(off + len(needle))}
	}
	tokens := []SemanticToken{
		{Span: span("beta"), Type: SemanticTokenFunction},
		{Span: span("alpha"), Type: SemanticTokenVariable},
		{Span: span("gamma"), Type: SemanticTokenParameter},
	}
	got := encodeSemanticTokens(idx, tokens)
	want := []uint32{
		0, 4, 5, uint32(SemanticTokenVariable), 0,
		0, 11, 4, uint32(SemanticTokenFunction), 0,
		1, 7, 5, uint32(SemanticTokenParameter), 0,
	}
	if len(got) != len(want) {
		t.Fatalf("data = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("data = %v, want %v", got, want)
		}
	}
}

func TestEncodeSemanticTokensDropsEmptyAndClipsLines(t *testing.T) {
	src := []byte("abc\ndef\n")
	idx := text.NewLineIndex(src)
	tokens := []SemanticToken{
		{Span: model.Span{Start: 1, End: 1}, Type: SemanticTokenVariable},
		{Span: model.Span{Start: 1, End: 6}, Type: SemanticTokenVariable},
	}
	got := encodeSemanticTokens(idx, tokens)
	want := []uint32{0, 1, 2, uint32(SemanticTokenVariable), 0}
	if len(got) != len(want) {
		t.Fatalf("data = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("data = %v, want %v", got, want)
		}
	}
}
