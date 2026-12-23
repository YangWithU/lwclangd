package gotree

import (
	"bytes"
	"fmt"

	gts "github.com/odvcencio/gotreesitter"

	"lwclangd/internal/parse"
)

type utf16EditStep struct {
	edit      gts.UTF16Edit
	newSource []uint16
}

func pointAtBytes(src []byte, off uint32) parse.Point {
	if uint64(off) > uint64(len(src)) {
		return parse.Point{}
	}
	var row, col uint32
	for i := uint32(0); i < off; i++ {
		if src[i] == '\n' {
			row++
			col = 0
			continue
		}
		col++
	}
	return parse.Point{Row: row, Column: col}
}

func pointAtUTF16(src []uint16, off uint32) parse.Point {
	if uint64(off) > uint64(len(src)) {
		return parse.Point{}
	}
	var row, col uint32
	for i := uint32(0); i < off; i++ {
		if src[i] == '\n' {
			row++
			col = 0
			continue
		}
		col++
	}
	return parse.Point{Row: row, Column: col}
}

func utf16BoundaryAt(src []uint16, off uint32) bool {
	if uint64(off) > uint64(len(src)) {
		return false
	}
	if off == 0 || off == uint32(len(src)) {
		return true
	}
	// A boundary splits a surrogate pair when a high surrogate immediately
	// precedes a low surrogate.
	return !(src[off-1] >= 0xD800 && src[off-1] <= 0xDBFF && src[off] >= 0xDC00 && src[off] <= 0xDFFF)
}

func validateByteEdits(oldSrc, newSrc []byte, edits []parse.Edit) ([]gts.InputEdit, error) {
	work := append([]byte(nil), oldSrc...)
	out := make([]gts.InputEdit, 0, len(edits))
	var prevNewEnd uint32
	for i, e := range edits {
		if e.StartByte > e.OldEndByte || uint64(e.OldEndByte) > uint64(len(work)) || e.NewEndByte < e.StartByte {
			return nil, fmt.Errorf("%w: edit %d range out of bounds", parse.ErrEditsMismatch, i)
		}
		if i > 0 && e.StartByte < prevNewEnd {
			return nil, fmt.Errorf("%w: edit %d is not monotonic", parse.ErrEditsMismatch, i)
		}
		if uint64(e.NewEndByte) > uint64(len(newSrc)) {
			return nil, fmt.Errorf("%w: edit %d new range out of bounds", parse.ErrEditsMismatch, i)
		}
		if got := pointAtBytes(work, e.StartByte); got != e.StartPosition {
			return nil, fmt.Errorf("%w: edit %d start point mismatch", parse.ErrEditsMismatch, i)
		}
		if got := pointAtBytes(work, e.OldEndByte); got != e.OldEndPosition {
			return nil, fmt.Errorf("%w: edit %d old end point mismatch", parse.ErrEditsMismatch, i)
		}
		inserted := newSrc[e.StartByte:e.NewEndByte]
		next := make([]byte, 0, len(work)-int(e.OldEndByte-e.StartByte)+len(inserted))
		next = append(next, work[:e.StartByte]...)
		next = append(next, inserted...)
		next = append(next, work[e.OldEndByte:]...)
		if got := pointAtBytes(next, e.NewEndByte); got != e.NewEndPosition {
			return nil, fmt.Errorf("%w: edit %d new end point mismatch", parse.ErrEditsMismatch, i)
		}
		work = next
		prevNewEnd = e.NewEndByte
		out = append(out, gts.InputEdit{
			StartByte:   e.StartByte,
			OldEndByte:  e.OldEndByte,
			NewEndByte:  e.NewEndByte,
			StartPoint:  gts.Point{Row: e.StartPosition.Row, Column: e.StartPosition.Column},
			OldEndPoint: gts.Point{Row: e.OldEndPosition.Row, Column: e.OldEndPosition.Column},
			NewEndPoint: gts.Point{Row: e.NewEndPosition.Row, Column: e.NewEndPosition.Column},
		})
	}
	if !bytes.Equal(work, newSrc) {
		return nil, fmt.Errorf("%w: edits do not produce the supplied source", parse.ErrEditsMismatch)
	}
	return out, nil
}

func validateUTF16Edits(oldSrc, newSrc []uint16, edits []parse.UTF16Edit) ([]utf16EditStep, error) {
	work := append([]uint16(nil), oldSrc...)
	out := make([]utf16EditStep, 0, len(edits))
	var prevNewEnd uint32
	for i, e := range edits {
		if e.Start > e.OldEnd || uint64(e.OldEnd) > uint64(len(work)) || e.NewEnd < e.Start {
			return nil, fmt.Errorf("%w: edit %d range out of bounds", parse.ErrEditsMismatch, i)
		}
		if i > 0 && e.Start < prevNewEnd {
			return nil, fmt.Errorf("%w: edit %d is not monotonic", parse.ErrEditsMismatch, i)
		}
		if uint64(e.NewEnd) > uint64(len(newSrc)) {
			return nil, fmt.Errorf("%w: edit %d new range out of bounds", parse.ErrEditsMismatch, i)
		}
		if !utf16BoundaryAt(work, e.Start) || !utf16BoundaryAt(work, e.OldEnd) {
			return nil, fmt.Errorf("%w: edit %d splits a surrogate pair", parse.ErrEditsMismatch, i)
		}
		if got := pointAtUTF16(work, e.Start); got != e.StartPosition {
			return nil, fmt.Errorf("%w: edit %d start point mismatch", parse.ErrEditsMismatch, i)
		}
		if got := pointAtUTF16(work, e.OldEnd); got != e.OldEndPosition {
			return nil, fmt.Errorf("%w: edit %d old end point mismatch", parse.ErrEditsMismatch, i)
		}
		inserted := newSrc[e.Start:e.NewEnd]
		next := make([]uint16, 0, len(work)-int(e.OldEnd-e.Start)+len(inserted))
		next = append(next, work[:e.Start]...)
		next = append(next, inserted...)
		next = append(next, work[e.OldEnd:]...)
		if !utf16BoundaryAt(next, e.NewEnd) {
			return nil, fmt.Errorf("%w: edit %d new end splits a surrogate pair", parse.ErrEditsMismatch, i)
		}
		if got := pointAtUTF16(next, e.NewEnd); got != e.NewEndPosition {
			return nil, fmt.Errorf("%w: edit %d new end point mismatch", parse.ErrEditsMismatch, i)
		}
		work = next
		prevNewEnd = e.NewEnd
		out = append(out, utf16EditStep{
			edit: gts.UTF16Edit{
				StartCodeUnit:  e.Start,
				OldEndCodeUnit: e.OldEnd,
				NewEndCodeUnit: e.NewEnd,
			},
			newSource: work,
		})
	}
	if !equalUTF16(work, newSrc) {
		return nil, fmt.Errorf("%w: edits do not produce the supplied source", parse.ErrEditsMismatch)
	}
	return out, nil
}

func equalUTF16(a, b []uint16) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
