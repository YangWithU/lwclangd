package text

import (
	"errors"
	"testing"
	"unicode/utf8"
)

func FuzzPositions(f *testing.F) {
	seeds := [][]byte{
		{},
		[]byte("abc"),
		[]byte("a\r\nb\nc\rd"),
		[]byte("\n\n\r\n"),
		[]byte("\u4e2d\u6587\t\U0001F600"),
		[]byte("\u00e9\r\n\u4e2d\t\U0001F600\nlast"),
		{0xFF},
		{0xE4, 0xB8},
		{0xE4, 0xB8, '\n'},
		{0xE4, 0xC9},
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		idx := NewLineIndex(data)
		n := idx.LineCount()
		if n < 1 {
			t.Fatalf("LineCount = %d, want >= 1", n)
		}

		prevStart := -1
		for line := 0; line < n; line++ {
			start := idx.LineStart(line)
			end := idx.LineEnd(line)
			if start < 0 || start > len(data) {
				t.Fatalf("LineStart(%d) = %d out of range [0,%d]", line, start, len(data))
			}
			if end < start || end > len(data) {
				t.Fatalf("LineEnd(%d) = %d not within [%d,%d]", line, end, start, len(data))
			}
			if start <= prevStart {
				t.Fatalf("line starts not increasing at line %d: %d after %d", line, start, prevStart)
			}
			if line+1 < n && end > idx.LineStart(line+1) {
				t.Fatalf("LineEnd(%d) = %d exceeds next LineStart = %d", line, end, idx.LineStart(line+1))
			}
			prevStart = start
		}
		if got := idx.LineEnd(n - 1); got != len(data) {
			t.Fatalf("LineEnd(last) = %d, want %d", got, len(data))
		}

		prev := idx.PositionAt(0)
		for off := 0; off <= len(data); off++ {
			pos := idx.PositionAt(off)
			if pos.Line < 0 || pos.Line >= n || pos.Column < 0 {
				t.Fatalf("PositionAt(%d) = %+v out of range for %d lines", off, pos, n)
			}
			if pos.Line < prev.Line || (pos.Line == prev.Line && pos.Column < prev.Column) {
				t.Fatalf("PositionAt not monotonic at %d: %+v after %+v", off, pos, prev)
			}
			back := idx.ByteOffsetAt(pos.Line, pos.Column)
			if back < 0 || back > len(data) {
				t.Fatalf("ByteOffsetAt(%+v) = %d out of range [0,%d]", pos, back, len(data))
			}
			if back > off {
				t.Fatalf("ByteOffsetAt(PositionAt(%d)) = %d advanced past offset", off, back)
			}
			stable := idx.PositionAt(back)
			if stable != pos {
				t.Fatalf("position not stable: %+v -> offset %d -> %+v", pos, back, stable)
			}
			if got := idx.ByteOffsetAt(pos.Line, 0); got != idx.LineStart(pos.Line) {
				t.Fatalf("ByteOffsetAt(%d, 0) = %d, want LineStart = %d", pos.Line, got, idx.LineStart(pos.Line))
			}
			prev = pos
		}

		_ = idx.PositionAt(-1)
		_ = idx.PositionAt(len(data) + 10)
		_ = idx.ByteOffsetAt(-5, -5)
		_ = idx.ByteOffsetAt(n+10, 1<<30)
		if got := UTF16Len(data); got < 0 {
			t.Fatalf("UTF16Len = %d, want >= 0", got)
		}

		var zero LineIndex
		if zero.LineCount() != 1 || zero.PositionAt(0) != (Position{}) || zero.ByteOffsetAt(0, 0) != 0 {
			t.Fatalf("zero LineIndex is not empty")
		}
	})
}

func FuzzDecode(f *testing.F) {
	seeds := [][]byte{
		{},
		[]byte("hello\r\n"),
		{0xEF, 0xBB, 0xBF, 'a'},
		{0xFF, 0xFE, 'a', 0},
		{0xFE, 0xFF, 0, 'a'},
		{0xD6, 0xD0},
		{0x80},
		{0x84, 0x31, 0xA4, 0x37},
		{0xFF, 0xFF},
	}
	for _, s := range seeds {
		f.Add(s)
	}
	encodings := []Encoding{
		EncodingAuto,
		EncodingUTF8,
		EncodingGBK,
		EncodingGB18030,
		EncodingUTF16LE,
		EncodingUTF16BE,
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if got := DetectEncoding(data); got == EncodingAuto || got == "" {
			t.Fatalf("DetectEncoding returned non-concrete encoding %q", got)
		}
		for _, enc := range encodings {
			res, err := Decode(data, enc)
			if !utf8.Valid(res.Text) {
				t.Fatalf("Decode(% x, %s) produced invalid UTF-8 % x", data, enc, res.Text)
			}
			if res.Encoding == EncodingAuto || res.Encoding == "" {
				t.Fatalf("Decode(% x, %s) returned non-concrete encoding %q", data, enc, res.Encoding)
			}
			if err != nil && !errors.Is(err, ErrInvalidBytes) {
				t.Fatalf("Decode(% x, %s) error = %v, want ErrInvalidBytes", data, enc, err)
			}
			if err == nil && res.Replaced != 0 {
				t.Fatalf("Decode(% x, %s) Replaced = %d with nil error", data, enc, res.Replaced)
			}
			if err != nil && res.Replaced == 0 {
				t.Fatalf("Decode(% x, %s) error = %v with Replaced = 0", data, enc, err)
			}
		}
	})
}
