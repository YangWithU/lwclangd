package text

import "unicode/utf8"

// Position is a zero-based line and UTF-16 code-unit column, matching the
// default LSP position encoding. Tabs count as one code unit and are not
// expanded. Columns inside a non-BMP surrogate pair do not exist; conversions
// clamp to the start of the rune.
type Position struct {
	Line   int
	Column int
}

// LineIndex maps byte offsets in UTF-8 text to line/column positions and back.
// It is an immutable value that references the source bytes; callers must not
// modify src while the index is in use. A zero LineIndex behaves like an index
// over empty input.
//
// Line breaks are "\n", "\r\n" and a lone "\r". CRLF counts as a single line
// break, so the position after a CRLF is the start of the next line. Byte
// offsets inside a line break or inside a multi-byte rune round down to the
// nearest character boundary for PositionAt.
type LineIndex struct {
	src        []byte
	lineStarts []int
}

// NewLineIndex builds a line index over UTF-8 bytes src. An empty input has
// one line. A trailing line break produces a final empty line.
func NewLineIndex(src []byte) LineIndex {
	starts := make([]int, 1, 1+countLineBreaksUpperBound(src))
	starts[0] = 0
	for i := 0; i < len(src); i++ {
		switch src[i] {
		case '\n':
			starts = append(starts, i+1)
		case '\r':
			if i+1 < len(src) && src[i+1] == '\n' {
				i++
			}
			starts = append(starts, i+1)
		}
	}
	return LineIndex{src: src, lineStarts: starts}
}

func countLineBreaksUpperBound(src []byte) int {
	n := 0
	for _, b := range src {
		if b == '\n' || b == '\r' {
			n++
		}
	}
	return n
}

// LineCount returns the number of lines, which is always at least one.
func (idx LineIndex) LineCount() int {
	if len(idx.lineStarts) == 0 {
		return 1
	}
	return len(idx.lineStarts)
}

// LineStart returns the byte offset of the first byte of line. Negative lines
// are treated as line 0; a line at or beyond LineCount returns len(src).
func (idx LineIndex) LineStart(line int) int {
	if line <= 0 {
		return 0
	}
	if line >= len(idx.lineStarts) {
		return len(idx.src)
	}
	return idx.lineStarts[line]
}

// LineEnd returns the byte offset just past the content of line, excluding
// its line terminator. Negative lines return 0; a line at or beyond LineCount
// returns len(src).
func (idx LineIndex) LineEnd(line int) int {
	if line < 0 {
		return 0
	}
	if line >= len(idx.lineStarts) {
		return len(idx.src)
	}
	start := idx.lineStarts[line]
	end := len(idx.src)
	if line+1 < len(idx.lineStarts) {
		end = idx.lineStarts[line+1]
	}
	return trimLineTerminator(idx.src, start, end)
}

func trimLineTerminator(src []byte, start, end int) int {
	if end <= start {
		return end
	}
	switch src[end-1] {
	case '\n':
		end--
		if end > start && src[end-1] == '\r' {
			end--
		}
	case '\r':
		end--
	}
	return end
}

// PositionAt converts a byte offset to a position. Offsets below zero are
// treated as zero and offsets past len(src) are clamped to len(src). Offsets
// inside a line break or multi-byte rune round down to the preceding boundary.
func (idx LineIndex) PositionAt(offset int) Position {
	if offset < 0 {
		offset = 0
	}
	if offset > len(idx.src) {
		offset = len(idx.src)
	}
	line := idx.lineForOffset(offset)
	start := idx.LineStart(line)
	end := idx.LineEnd(line)
	eff := offset
	if eff > end {
		eff = end
	}
	if eff < start {
		eff = start
	}
	return Position{Line: line, Column: utf16PrefixUnits(idx.src[start:end], eff-start)}
}

// ByteOffsetAt converts a position to a byte offset. A negative line is
// treated as line 0; a line at or beyond LineCount is treated as the end of
// the document. Columns are clamped to the line content: negative columns
// return the line start, columns past the line end return the line end (the
// offset of its terminator), and a column inside a surrogate pair rounds down
// to the start of the rune.
func (idx LineIndex) ByteOffsetAt(line, utf16Col int) int {
	if line < 0 {
		line = 0
	}
	if line >= idx.LineCount() {
		return len(idx.src)
	}
	start := idx.LineStart(line)
	end := idx.LineEnd(line)
	if utf16Col <= 0 {
		return start
	}
	return start + utf16OffsetInLine(idx.src[start:end], utf16Col)
}

func (idx LineIndex) lineForOffset(offset int) int {
	starts := idx.lineStarts
	if len(starts) == 0 {
		return 0
	}
	lo, hi := 0, len(starts)
	for lo+1 < hi {
		mid := int(uint(lo+hi) >> 1)
		if starts[mid] <= offset {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo
}

// UTF16Len reports the number of UTF-16 code units needed for UTF-8 bytes b.
// Non-BMP runes count as two units; bytes that are invalid UTF-8 count as one
// unit each.
func UTF16Len(b []byte) int {
	units := 0
	for len(b) > 0 {
		r, sz := utf8.DecodeRune(b)
		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
		b = b[sz:]
	}
	return units
}

// utf16PrefixUnits counts the UTF-16 code units of the characters that end at
// or before upto in line. An offset inside a multi-byte rune rounds down to
// the start of that rune. The full line is passed so that an incomplete byte
// sequence before a line break is classified as invalid rather than pending.
func utf16PrefixUnits(line []byte, upto int) int {
	if upto <= 0 {
		return 0
	}
	if upto > len(line) {
		upto = len(line)
	}
	units := 0
	for i := 0; i < upto; {
		r, sz := utf8.DecodeRune(line[i:])
		if i+sz > upto {
			break
		}
		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
		i += sz
	}
	return units
}

// utf16OffsetInLine returns the byte offset within line for a UTF-16 column.
func utf16OffsetInLine(line []byte, col int) int {
	units := 0
	for i := 0; i < len(line); {
		r, sz := utf8.DecodeRune(line[i:])
		width := 1
		if r >= 0x10000 {
			width = 2
		}
		if col < units+width {
			return i
		}
		units += width
		i += sz
	}
	return len(line)
}
