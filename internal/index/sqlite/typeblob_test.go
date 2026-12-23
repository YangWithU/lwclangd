package sqlite

import (
	"encoding/binary"
	"errors"
	"testing"

	"lwclangd/internal/model"
)

func deepPointerType(depth int) model.Type {
	t := model.Type{Kind: model.TBuiltin, Name: "int"}
	for i := 0; i < depth; i++ {
		elem := t
		t = model.Type{Kind: model.TPointer, Elem: &elem}
	}
	return t
}

func TestTypeBlobRoundTripAndDepthLimit(t *testing.T) {
	okType := deepPointerType(maxTypeDepth)
	blob, err := encodeType(okType)
	if err != nil {
		t.Fatalf("encodeType(depth %d): %v", maxTypeDepth, err)
	}
	decoded, err := decodeType(blob)
	if err != nil {
		t.Fatalf("decodeType(depth %d): %v", maxTypeDepth, err)
	}
	if !typesEqual(decoded, okType) {
		t.Fatal("decoded max-depth type does not match input")
	}

	tooDeep := deepPointerType(maxTypeDepth + 1)
	if _, err := encodeType(tooDeep); err == nil {
		t.Fatalf("encodeType accepted nesting depth %d", maxTypeDepth+1)
	}

	raw := rawNestedTypeBlob(maxTypeDepth + 2)
	if _, err := decodeType(raw); !errors.Is(err, errBadTypeBlob) {
		t.Fatalf("decodeType over-depth err = %v, want errBadTypeBlob", err)
	}
}

func typesEqual(a, b model.Type) bool {
	if a.Kind != b.Kind || a.Name != b.Name || a.Quals != b.Quals || a.Variadic != b.Variadic ||
		a.UnknownWhy != b.UnknownWhy || a.Target != b.Target {
		return false
	}
	if (a.Elem == nil) != (b.Elem == nil) {
		return false
	}
	if a.Elem != nil && !typesEqual(*a.Elem, *b.Elem) {
		return false
	}
	if (a.Ret == nil) != (b.Ret == nil) {
		return false
	}
	if a.Ret != nil && !typesEqual(*a.Ret, *b.Ret) {
		return false
	}
	if len(a.Params) != len(b.Params) {
		return false
	}
	for i := range a.Params {
		if !typesEqual(a.Params[i], b.Params[i]) {
			return false
		}
	}
	return true
}

// rawNestedTypeBlob builds a pointer chain of n nodes by hand so tests can
// exceed the encoder's depth limit.
func rawNestedTypeBlob(n int) []byte {
	buf := []byte{typeBlobMagic0, typeBlobMagic1, typeBlobMagic2, typeBlobMagic3, typeBlobVersion}
	for i := 0; i < n; i++ {
		buf = append(buf, byte(model.TPointer), 0, 0, 0, 0, 0)
		if i == n-1 {
			buf = append(buf, 0, 0, 0)
			continue
		}
		buf = append(buf, 1)
	}
	return buf
}

func TestTypeBlobRejectsMalformedData(t *testing.T) {
	valid, err := encodeType(model.Type{Kind: model.TBuiltin, Name: "int"})
	if err != nil {
		t.Fatalf("encodeType: %v", err)
	}
	header := []byte{typeBlobMagic0, typeBlobMagic1, typeBlobMagic2, typeBlobMagic3, typeBlobVersion}
	node := func(kind, why byte, hasElem, hasRet, hasParams byte) []byte {
		return []byte{kind, 0, 0, why, 0, 0, hasElem, hasRet, hasParams}
	}

	cases := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"short header", []byte{typeBlobMagic0, typeBlobMagic1, typeBlobMagic2}},
		{"bad magic", []byte{'X', 'W', 'T', 'Y', typeBlobVersion, 0, 0, 0, 0, 0, 0, 0, 0, 0}},
		{"bad version", []byte{typeBlobMagic0, typeBlobMagic1, typeBlobMagic2, typeBlobMagic3, typeBlobVersion + 1, 0, 0, 0, 0, 0, 0, 0, 0, 0}},
		{"trailing bytes", append(append([]byte{}, valid...), 0)},
		{"truncated", valid[:len(valid)-1]},
		{"invalid kind", append(append([]byte{}, header...), node(255, 0, 0, 0, 0)...)},
		{"invalid unknown reason", append(append([]byte{}, header...), node(byte(model.TUnknown), 255, 0, 0, 0)...)},
		{"invalid elem flag", append(append([]byte{}, header...), node(byte(model.TPointer), 0, 2, 0, 0)...)},
		{"invalid ret flag", append(append([]byte{}, header...), node(byte(model.TFunction), 0, 0, 2, 0)...)},
		{"invalid params flag", append(append([]byte{}, header...), node(byte(model.TFunction), 0, 0, 0, 2)...)},
		{"bad varint", append(append([]byte{}, header...), 0x80)},
	}
	// Huge parameter count must be rejected before allocating.
	huge := append(append([]byte{}, header...), node(byte(model.TFunction), 0, 0, 0, 1)...)
	huge = binary.AppendUvarint(huge, 1<<40)
	cases = append(cases, struct {
		name string
		data []byte
	}{"huge params", huge})
	// Invalid string length must not slice out of range.
	badLen := append(append([]byte{}, header...), byte(model.TBuiltin), 0, 0, 0)
	badLen = binary.AppendUvarint(badLen, 1<<20)
	cases = append(cases, struct {
		name string
		data []byte
	}{"huge name", badLen})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeType(tc.data)
			if !errors.Is(err, errBadTypeBlob) {
				t.Fatalf("decodeType err = %v, want errBadTypeBlob (type=%#v)", err, got)
			}
		})
	}

	// Ensure the valid blob is still accepted as a control.
	got, err := decodeType(valid)
	if err != nil {
		t.Fatalf("decodeType(valid): %v", err)
	}
	if got.Kind != model.TBuiltin || got.Name != "int" {
		t.Fatalf("decodeType(valid) = %#v", got)
	}
}
