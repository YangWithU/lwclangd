package parsetest

import "lwclangd/internal/parse"

// PointAtBytes returns the 0-based row and UTF-8 byte column at byte offset off.
func PointAtBytes(src []byte, off int) parse.Point {
	if off < 0 {
		off = 0
	}
	if off > len(src) {
		off = len(src)
	}
	var row, col uint32
	for i := 0; i < off; i++ {
		if src[i] == '\n' {
			row++
			col = 0
			continue
		}
		col++
	}
	return parse.Point{Row: row, Column: col}
}

// PointAtUTF16 returns the 0-based row and UTF-16 code-unit column at offset.
func PointAtUTF16(src []uint16, off int) parse.Point {
	if off < 0 {
		off = 0
	}
	if off > len(src) {
		off = len(src)
	}
	var row, col uint32
	for i := 0; i < off; i++ {
		if src[i] == '\n' {
			row++
			col = 0
			continue
		}
		col++
	}
	return parse.Point{Row: row, Column: col}
}

// MakeByteEdit replaces src[start:oldEnd] with replacement and returns the
// matching parse.Edit and the new source.
func MakeByteEdit(src []byte, start, oldEnd int, replacement string) (parse.Edit, []byte) {
	newSrc := make([]byte, 0, len(src)-(oldEnd-start)+len(replacement))
	newSrc = append(newSrc, src[:start]...)
	newSrc = append(newSrc, replacement...)
	newSrc = append(newSrc, src[oldEnd:]...)
	newEnd := start + len(replacement)
	edit := parse.Edit{
		StartByte:      uint32(start),
		OldEndByte:     uint32(oldEnd),
		NewEndByte:     uint32(newEnd),
		StartPosition:  PointAtBytes(src, start),
		OldEndPosition: PointAtBytes(src, oldEnd),
		NewEndPosition: PointAtBytes(newSrc, newEnd),
	}
	return edit, newSrc
}

// MakeUTF16Edit replaces src[start:oldEnd] with replacement and returns the
// matching parse.UTF16Edit and the new UTF-16 source.
func MakeUTF16Edit(src []uint16, start, oldEnd int, replacement []uint16) (parse.UTF16Edit, []uint16) {
	newSrc := make([]uint16, 0, len(src)-(oldEnd-start)+len(replacement))
	newSrc = append(newSrc, src[:start]...)
	newSrc = append(newSrc, replacement...)
	newSrc = append(newSrc, src[oldEnd:]...)
	newEnd := start + len(replacement)
	edit := parse.UTF16Edit{
		Start:          uint32(start),
		OldEnd:         uint32(oldEnd),
		NewEnd:         uint32(newEnd),
		StartPosition:  PointAtUTF16(src, start),
		OldEndPosition: PointAtUTF16(src, oldEnd),
		NewEndPosition: PointAtUTF16(newSrc, newEnd),
	}
	return edit, newSrc
}
