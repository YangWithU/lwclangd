package text

import (
	"strings"
	"testing"
)

func TestLineIndex_Lines(t *testing.T) {
	cases := []struct {
		name       string
		src        []byte
		wantStarts []int
		wantEnds   []int
	}{
		{
			name:       "empty",
			src:        []byte(""),
			wantStarts: []int{0},
			wantEnds:   []int{0},
		},
		{
			name:       "single line no newline",
			src:        []byte("abc"),
			wantStarts: []int{0},
			wantEnds:   []int{3},
		},
		{
			name:       "trailing lf",
			src:        []byte("abc\n"),
			wantStarts: []int{0, 4},
			wantEnds:   []int{3, 4},
		},
		{
			name:       "trailing crlf",
			src:        []byte("abc\r\n"),
			wantStarts: []int{0, 5},
			wantEnds:   []int{3, 5},
		},
		{
			name:       "mixed endings",
			src:        []byte("a\r\nb\nc\rd"),
			wantStarts: []int{0, 3, 5, 7},
			wantEnds:   []int{1, 4, 6, 8},
		},
		{
			name:       "consecutive lf",
			src:        []byte("\n\n"),
			wantStarts: []int{0, 1, 2},
			wantEnds:   []int{0, 1, 2},
		},
		{
			name:       "crlf then lf",
			src:        []byte("\r\n\n"),
			wantStarts: []int{0, 2, 3},
			wantEnds:   []int{0, 2, 3},
		},
		{
			name:       "blank line",
			src:        []byte("a\n\nb"),
			wantStarts: []int{0, 2, 3},
			wantEnds:   []int{1, 2, 4},
		},
		{
			name:       "trailing cr",
			src:        []byte("a\r"),
			wantStarts: []int{0, 2},
			wantEnds:   []int{1, 2},
		},
		{
			name:       "crlf crlf",
			src:        []byte("\r\n\r\n"),
			wantStarts: []int{0, 2, 4},
			wantEnds:   []int{0, 2, 4},
		},
		{
			name:       "utf8 content",
			src:        []byte("a\u4e2d\U0001F600\nb"),
			wantStarts: []int{0, 9},
			wantEnds:   []int{8, 10},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idx := NewLineIndex(tc.src)
			if got := idx.LineCount(); got != len(tc.wantStarts) {
				t.Fatalf("LineCount = %d, want %d", got, len(tc.wantStarts))
			}
			for line, want := range tc.wantStarts {
				if got := idx.LineStart(line); got != want {
					t.Errorf("LineStart(%d) = %d, want %d", line, got, want)
				}
			}
			for line, want := range tc.wantEnds {
				if got := idx.LineEnd(line); got != want {
					t.Errorf("LineEnd(%d) = %d, want %d", line, got, want)
				}
			}
			count := len(tc.wantStarts)
			if got := idx.LineStart(-1); got != 0 {
				t.Errorf("LineStart(-1) = %d, want 0", got)
			}
			if got := idx.LineStart(count); got != len(tc.src) {
				t.Errorf("LineStart(%d) = %d, want %d", count, got, len(tc.src))
			}
			if got := idx.LineStart(count + 3); got != len(tc.src) {
				t.Errorf("LineStart(%d) = %d, want %d", count+3, got, len(tc.src))
			}
			if got := idx.LineEnd(-1); got != 0 {
				t.Errorf("LineEnd(-1) = %d, want 0", got)
			}
			if got := idx.LineEnd(count); got != len(tc.src) {
				t.Errorf("LineEnd(%d) = %d, want %d", count, got, len(tc.src))
			}
			if got := idx.LineEnd(count + 2); got != len(tc.src) {
				t.Errorf("LineEnd(%d) = %d, want %d", count+2, got, len(tc.src))
			}
		})
	}
}

func TestLineIndex_PositionAt(t *testing.T) {
	const mixed = "a\u00e9\r\n\u4e2d\t\U0001F600\nlast"
	cases := []struct {
		name   string
		src    []byte
		offset int
		want   Position
	}{
		{name: "empty zero", src: []byte(""), offset: 0, want: Position{Line: 0, Column: 0}},
		{name: "empty negative", src: []byte(""), offset: -5, want: Position{Line: 0, Column: 0}},
		{name: "empty past end", src: []byte(""), offset: 5, want: Position{Line: 0, Column: 0}},
		{name: "ascii start", src: []byte("abc"), offset: 0, want: Position{Line: 0, Column: 0}},
		{name: "ascii mid", src: []byte("abc"), offset: 1, want: Position{Line: 0, Column: 1}},
		{name: "ascii end", src: []byte("abc"), offset: 3, want: Position{Line: 0, Column: 3}},
		{name: "ascii past end", src: []byte("abc"), offset: 4, want: Position{Line: 0, Column: 3}},
		{name: "ascii negative", src: []byte("abc"), offset: -1, want: Position{Line: 0, Column: 0}},
		{name: "lf at newline", src: []byte("ab\ncd"), offset: 2, want: Position{Line: 0, Column: 2}},
		{name: "lf after newline", src: []byte("ab\ncd"), offset: 3, want: Position{Line: 1, Column: 0}},
		{name: "lf second line", src: []byte("ab\ncd"), offset: 4, want: Position{Line: 1, Column: 1}},
		{name: "lf eof", src: []byte("ab\ncd"), offset: 5, want: Position{Line: 1, Column: 2}},
		{name: "lf past eof", src: []byte("ab\ncd"), offset: 99, want: Position{Line: 1, Column: 2}},
		{name: "crlf at cr", src: []byte("ab\r\ncd"), offset: 2, want: Position{Line: 0, Column: 2}},
		{name: "crlf at lf rounds down", src: []byte("ab\r\ncd"), offset: 3, want: Position{Line: 0, Column: 2}},
		{name: "crlf after pair", src: []byte("ab\r\ncd"), offset: 4, want: Position{Line: 1, Column: 0}},
		{name: "crlf second line", src: []byte("ab\r\ncd"), offset: 5, want: Position{Line: 1, Column: 1}},
		{name: "crlf eof", src: []byte("ab\r\ncd"), offset: 6, want: Position{Line: 1, Column: 2}},
		{name: "crlf past eof", src: []byte("ab\r\ncd"), offset: 7, want: Position{Line: 1, Column: 2}},
		{name: "lone cr at break", src: []byte("ab\rcd"), offset: 2, want: Position{Line: 0, Column: 2}},
		{name: "lone cr next line", src: []byte("ab\rcd"), offset: 3, want: Position{Line: 1, Column: 0}},
		{name: "lone cr eof", src: []byte("ab\rcd"), offset: 5, want: Position{Line: 1, Column: 2}},
		{name: "trailing lf eof", src: []byte("a\n"), offset: 2, want: Position{Line: 1, Column: 0}},
		{name: "trailing lf past eof", src: []byte("a\n"), offset: 3, want: Position{Line: 1, Column: 0}},
		{name: "bmp start", src: []byte("\u4e2d\u6587x"), offset: 0, want: Position{Line: 0, Column: 0}},
		{name: "bmp inside first rune", src: []byte("\u4e2d\u6587x"), offset: 1, want: Position{Line: 0, Column: 0}},
		{name: "bmp after first rune", src: []byte("\u4e2d\u6587x"), offset: 3, want: Position{Line: 0, Column: 1}},
		{name: "bmp inside second rune", src: []byte("\u4e2d\u6587x"), offset: 5, want: Position{Line: 0, Column: 1}},
		{name: "bmp after second rune", src: []byte("\u4e2d\u6587x"), offset: 6, want: Position{Line: 0, Column: 2}},
		{name: "bmp ascii end", src: []byte("\u4e2d\u6587x"), offset: 7, want: Position{Line: 0, Column: 3}},
		{name: "non bmp start", src: []byte("\U0001F600x"), offset: 0, want: Position{Line: 0, Column: 0}},
		{name: "non bmp inside", src: []byte("\U0001F600x"), offset: 2, want: Position{Line: 0, Column: 0}},
		{name: "non bmp after", src: []byte("\U0001F600x"), offset: 4, want: Position{Line: 0, Column: 2}},
		{name: "non bmp ascii end", src: []byte("\U0001F600x"), offset: 5, want: Position{Line: 0, Column: 3}},
		{name: "tab counts one", src: []byte("a\tb"), offset: 2, want: Position{Line: 0, Column: 2}},
		{name: "tab end", src: []byte("a\tb"), offset: 3, want: Position{Line: 0, Column: 3}},
		{name: "mixed start", src: []byte(mixed), offset: 0, want: Position{Line: 0, Column: 0}},
		{name: "mixed after a", src: []byte(mixed), offset: 1, want: Position{Line: 0, Column: 1}},
		{name: "mixed line0 end", src: []byte(mixed), offset: 3, want: Position{Line: 0, Column: 2}},
		{name: "mixed crlf lf", src: []byte(mixed), offset: 4, want: Position{Line: 0, Column: 2}},
		{name: "mixed line1 start", src: []byte(mixed), offset: 5, want: Position{Line: 1, Column: 0}},
		{name: "mixed after bmp", src: []byte(mixed), offset: 8, want: Position{Line: 1, Column: 1}},
		{name: "mixed after tab", src: []byte(mixed), offset: 9, want: Position{Line: 1, Column: 2}},
		{name: "mixed line1 end", src: []byte(mixed), offset: 13, want: Position{Line: 1, Column: 4}},
		{name: "mixed line2 start", src: []byte(mixed), offset: 14, want: Position{Line: 2, Column: 0}},
		{name: "mixed eof", src: []byte(mixed), offset: 18, want: Position{Line: 2, Column: 4}},
		{name: "invalid byte", src: []byte{0xFF}, offset: 1, want: Position{Line: 0, Column: 1}},
		{name: "incomplete prefix", src: []byte{0xE4, 0xB8}, offset: 1, want: Position{Line: 0, Column: 1}},
		{name: "incomplete full eof", src: []byte{0xE4, 0xB8}, offset: 2, want: Position{Line: 0, Column: 2}},
		{name: "invalid lead then bad continuation", src: []byte{0xE4, 0xC9}, offset: 1, want: Position{Line: 0, Column: 1}},
		{name: "invalid lead then bad continuation eof", src: []byte{0xE4, 0xC9}, offset: 2, want: Position{Line: 0, Column: 2}},
		{name: "incomplete before lf", src: []byte{0xE4, 0xB8, '\n'}, offset: 2, want: Position{Line: 0, Column: 2}},
		{name: "incomplete next line", src: []byte{0xE4, 0xB8, '\n'}, offset: 3, want: Position{Line: 1, Column: 0}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idx := NewLineIndex(tc.src)
			if got := idx.PositionAt(tc.offset); got != tc.want {
				t.Errorf("PositionAt(%d) = %+v, want %+v", tc.offset, got, tc.want)
			}
		})
	}
}

func TestLineIndex_ByteOffsetAt(t *testing.T) {
	const mixed = "a\u00e9\r\n\u4e2d\t\U0001F600\nlast"
	cases := []struct {
		name string
		src  []byte
		line int
		col  int
		want int
	}{
		{name: "empty zero", src: []byte(""), line: 0, col: 0, want: 0},
		{name: "empty col", src: []byte(""), line: 0, col: 5, want: 0},
		{name: "empty line", src: []byte(""), line: 1, col: 0, want: 0},
		{name: "ascii start", src: []byte("abc"), line: 0, col: 0, want: 0},
		{name: "ascii mid", src: []byte("abc"), line: 0, col: 2, want: 2},
		{name: "ascii end", src: []byte("abc"), line: 0, col: 3, want: 3},
		{name: "ascii past end", src: []byte("abc"), line: 0, col: 99, want: 3},
		{name: "ascii negative col", src: []byte("abc"), line: 0, col: -1, want: 0},
		{name: "ascii negative line", src: []byte("abc"), line: -1, col: 2, want: 2},
		{name: "ascii line past end", src: []byte("abc"), line: 1, col: 0, want: 3},
		{name: "lf line end", src: []byte("ab\ncd"), line: 0, col: 2, want: 2},
		{name: "lf line end clamped", src: []byte("ab\ncd"), line: 0, col: 3, want: 2},
		{name: "lf next line start", src: []byte("ab\ncd"), line: 1, col: 0, want: 3},
		{name: "lf next line mid", src: []byte("ab\ncd"), line: 1, col: 1, want: 4},
		{name: "lf next line end", src: []byte("ab\ncd"), line: 1, col: 2, want: 5},
		{name: "lf next line past end", src: []byte("ab\ncd"), line: 1, col: 9, want: 5},
		{name: "lf line past end", src: []byte("ab\ncd"), line: 2, col: 0, want: 5},
		{name: "crlf line end", src: []byte("ab\r\ncd"), line: 0, col: 2, want: 2},
		{name: "crlf line end past", src: []byte("ab\r\ncd"), line: 0, col: 5, want: 2},
		{name: "crlf next line start", src: []byte("ab\r\ncd"), line: 1, col: 0, want: 4},
		{name: "crlf next line mid", src: []byte("ab\r\ncd"), line: 1, col: 1, want: 5},
		{name: "crlf next line end", src: []byte("ab\r\ncd"), line: 1, col: 2, want: 6},
		{name: "lone cr line end", src: []byte("ab\rcd"), line: 0, col: 2, want: 2},
		{name: "lone cr next line", src: []byte("ab\rcd"), line: 1, col: 0, want: 3},
		{name: "lone cr next line mid", src: []byte("ab\rcd"), line: 1, col: 1, want: 4},
		{name: "bmp start", src: []byte("\u4e2d\U0001F600x"), line: 0, col: 0, want: 0},
		{name: "bmp after", src: []byte("\u4e2d\U0001F600x"), line: 0, col: 1, want: 3},
		{name: "non bmp inside pair", src: []byte("\u4e2d\U0001F600x"), line: 0, col: 2, want: 3},
		{name: "non bmp after", src: []byte("\u4e2d\U0001F600x"), line: 0, col: 3, want: 7},
		{name: "non bmp ascii end", src: []byte("\u4e2d\U0001F600x"), line: 0, col: 4, want: 8},
		{name: "non bmp past end", src: []byte("\u4e2d\U0001F600x"), line: 0, col: 5, want: 8},
		{name: "non bmp negative col", src: []byte("\u4e2d\U0001F600x"), line: 0, col: -3, want: 0},
		{name: "mixed line0 end", src: []byte(mixed), line: 0, col: 2, want: 3},
		{name: "mixed line0 past", src: []byte(mixed), line: 0, col: 3, want: 3},
		{name: "mixed line1 start", src: []byte(mixed), line: 1, col: 0, want: 5},
		{name: "mixed line1 col1", src: []byte(mixed), line: 1, col: 1, want: 8},
		{name: "mixed line1 col2", src: []byte(mixed), line: 1, col: 2, want: 9},
		{name: "mixed line1 inside pair", src: []byte(mixed), line: 1, col: 3, want: 9},
		{name: "mixed line1 end", src: []byte(mixed), line: 1, col: 4, want: 13},
		{name: "mixed line2 start", src: []byte(mixed), line: 2, col: 0, want: 14},
		{name: "mixed line2 end", src: []byte(mixed), line: 2, col: 4, want: 18},
		{name: "mixed line2 past", src: []byte(mixed), line: 2, col: 5, want: 18},
		{name: "mixed line past end", src: []byte(mixed), line: 3, col: 0, want: 18},
		{name: "invalid byte first", src: []byte{0xFF, 'a'}, line: 0, col: 1, want: 1},
		{name: "invalid byte second", src: []byte{0xFF, 'a'}, line: 0, col: 2, want: 2},
		{name: "incomplete tail first byte", src: []byte{0xE4, 0xB8}, line: 0, col: 1, want: 1},
		{name: "invalid lead bad continuation", src: []byte{0xE4, 0xC9}, line: 0, col: 1, want: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idx := NewLineIndex(tc.src)
			if got := idx.ByteOffsetAt(tc.line, tc.col); got != tc.want {
				t.Errorf("ByteOffsetAt(%d, %d) = %d, want %d", tc.line, tc.col, got, tc.want)
			}
		})
	}
}

func TestLineIndex_RoundTripAndMonotonic(t *testing.T) {
	const src = "a\u00e9\r\n\u4e2d\t\U0001F600\nlast"
	idx := NewLineIndex([]byte(src))

	validOffsets := []int{0, 1, 3, 5, 8, 9, 13, 14, 15, 16, 17, 18}
	for _, off := range validOffsets {
		pos := idx.PositionAt(off)
		if got := idx.ByteOffsetAt(pos.Line, pos.Column); got != off {
			t.Errorf("offset %d -> %+v -> %d, want round trip", off, pos, got)
		}
	}

	prev := idx.PositionAt(0)
	for off := 0; off <= len(src); off++ {
		cur := idx.PositionAt(off)
		if cur.Line < prev.Line || (cur.Line == prev.Line && cur.Column < prev.Column) {
			t.Fatalf("PositionAt not monotonic: offset %d -> %+v after %+v", off, cur, prev)
		}
		prev = cur
	}
}

func TestLineIndex_UTF16Len(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want int
	}{
		{name: "empty", in: nil, want: 0},
		{name: "ascii", in: []byte("abc"), want: 3},
		{name: "bmp", in: []byte("\u00e9\u4e2d"), want: 2},
		{name: "non bmp", in: []byte("\U0001F600"), want: 2},
		{name: "mixed", in: []byte("a\u4e2d\U0001F600b"), want: 5},
		{name: "tab", in: []byte("\t"), want: 1},
		{name: "invalid byte", in: []byte{0xFF}, want: 1},
		{name: "invalid between ascii", in: []byte{'a', 0xFF, 'b'}, want: 3},
		{name: "truncated sequence", in: []byte{0xE4, 0xB8}, want: 2},
		{name: "literal replacement rune", in: []byte{0xEF, 0xBF, 0xBD}, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := UTF16Len(tc.in); got != tc.want {
				t.Errorf("UTF16Len(% x) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestLineIndex_LongLine(t *testing.T) {
	const asciiLen = 100000
	src := []byte(strings.Repeat("a", asciiLen) + "\u4e2d\U0001F600")
	idx := NewLineIndex(src)

	if got := idx.LineCount(); got != 1 {
		t.Fatalf("LineCount = %d, want 1", got)
	}
	if got := idx.LineStart(0); got != 0 {
		t.Errorf("LineStart(0) = %d, want 0", got)
	}
	if got := idx.LineEnd(0); got != len(src) {
		t.Errorf("LineEnd(0) = %d, want %d", got, len(src))
	}
	if got := idx.PositionAt(len(src)); got != (Position{Line: 0, Column: asciiLen + 3}) {
		t.Errorf("PositionAt(eof) = %+v, want {0 %d}", got, asciiLen+3)
	}
	cases := []struct {
		col  int
		want int
	}{
		{col: asciiLen, want: asciiLen},
		{col: asciiLen + 1, want: asciiLen + 3},
		{col: asciiLen + 2, want: asciiLen + 3},
		{col: asciiLen + 3, want: asciiLen + 7},
		{col: asciiLen + 4, want: asciiLen + 7},
	}
	for _, tc := range cases {
		if got := idx.ByteOffsetAt(0, tc.col); got != tc.want {
			t.Errorf("ByteOffsetAt(0, %d) = %d, want %d", tc.col, got, tc.want)
		}
	}
}

func TestLineIndex_ZeroValue(t *testing.T) {
	var idx LineIndex
	if got := idx.LineCount(); got != 1 {
		t.Errorf("LineCount = %d, want 1", got)
	}
	if got := idx.LineStart(0); got != 0 {
		t.Errorf("LineStart(0) = %d, want 0", got)
	}
	if got := idx.LineStart(2); got != 0 {
		t.Errorf("LineStart(2) = %d, want 0", got)
	}
	if got := idx.LineEnd(0); got != 0 {
		t.Errorf("LineEnd(0) = %d, want 0", got)
	}
	if got := idx.PositionAt(0); got != (Position{}) {
		t.Errorf("PositionAt(0) = %+v, want zero", got)
	}
	if got := idx.PositionAt(5); got != (Position{}) {
		t.Errorf("PositionAt(5) = %+v, want zero", got)
	}
	if got := idx.ByteOffsetAt(0, 0); got != 0 {
		t.Errorf("ByteOffsetAt(0, 0) = %d, want 0", got)
	}
	if got := idx.ByteOffsetAt(0, 5); got != 0 {
		t.Errorf("ByteOffsetAt(0, 5) = %d, want 0", got)
	}
	if got := idx.ByteOffsetAt(2, 0); got != 0 {
		t.Errorf("ByteOffsetAt(2, 0) = %d, want 0", got)
	}
}

func BenchmarkLineIndex_PositionAt(b *testing.B) {
	src := []byte(strings.Repeat("line with ascii and \u4e2d\U0001F600 text\r\n", 200))
	idx := NewLineIndex(src)
	offsets := []int{0, len(src) / 4, len(src) / 2, len(src) - 1}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = idx.PositionAt(offsets[i%len(offsets)])
	}
}

func BenchmarkLineIndex_ByteOffsetAt(b *testing.B) {
	src := []byte(strings.Repeat("line with ascii and \u4e2d\U0001F600 text\r\n", 200))
	idx := NewLineIndex(src)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		line := i % idx.LineCount()
		_ = idx.ByteOffsetAt(line, 10)
	}
}
