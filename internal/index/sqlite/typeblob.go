package sqlite

import (
	"encoding/binary"
	"errors"
	"fmt"

	"lwclangd/internal/model"
)

const (
	typeBlobMagic0   = 'L'
	typeBlobMagic1   = 'W'
	typeBlobMagic2   = 'T'
	typeBlobMagic3   = 'Y'
	typeBlobVersion  = 1
	typeBlobHeader   = 5
	maxTypeDepth     = 64
	maxTypeNodes     = 1 << 20
	minEncodedTypeSz = 9
)

var errBadTypeBlob = errors.New("index/sqlite: malformed type blob")

// encodeType serializes a model.Type into a self-describing, versioned blob.
// The encoding is:
//
//	header: "LWTY" version(1)
//	node:   kind(1) quals(1) flags(1) unknownWhy(1)
//	        nameLen(uvarint) name bytes
//	        target(uvarint)
//	        hasElem(1) [elem node]
//	        hasRet(1) [ret node]
//	        hasParams(1) [paramCount(uvarint) [param nodes...]]
//
// Recursion is bounded by maxTypeDepth on both encode and decode.
func encodeType(t model.Type) ([]byte, error) {
	buf := make([]byte, 0, 32)
	buf = append(buf, typeBlobMagic0, typeBlobMagic1, typeBlobMagic2, typeBlobMagic3, typeBlobVersion)
	nodes := 0
	out, err := appendType(buf, t, 0, &nodes)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func appendType(buf []byte, t model.Type, depth int, nodes *int) ([]byte, error) {
	if depth > maxTypeDepth {
		return nil, fmt.Errorf("index/sqlite: type nesting exceeds %d levels", maxTypeDepth)
	}
	*nodes++
	if *nodes > maxTypeNodes {
		return nil, fmt.Errorf("index/sqlite: type has more than %d nodes", maxTypeNodes)
	}
	if t.Kind > model.TReference {
		return nil, fmt.Errorf("index/sqlite: invalid type kind %d", t.Kind)
	}
	if t.UnknownWhy > model.UnknownUnsupported {
		return nil, fmt.Errorf("index/sqlite: invalid unknown reason %d", t.UnknownWhy)
	}
	buf = append(buf, byte(t.Kind), byte(t.Quals))
	var flags byte
	if t.Variadic {
		flags |= 1
	}
	buf = append(buf, flags, byte(t.UnknownWhy))
	buf = binary.AppendUvarint(buf, uint64(len(t.Name)))
	buf = append(buf, t.Name...)
	buf = binary.AppendUvarint(buf, uint64(t.Target))
	if t.Elem != nil {
		buf = append(buf, 1)
		var err error
		buf, err = appendType(buf, *t.Elem, depth+1, nodes)
		if err != nil {
			return nil, err
		}
	} else {
		buf = append(buf, 0)
	}
	if t.Ret != nil {
		buf = append(buf, 1)
		var err error
		buf, err = appendType(buf, *t.Ret, depth+1, nodes)
		if err != nil {
			return nil, err
		}
	} else {
		buf = append(buf, 0)
	}
	if t.Params == nil {
		buf = append(buf, 0)
		return buf, nil
	}
	buf = append(buf, 1)
	buf = binary.AppendUvarint(buf, uint64(len(t.Params)))
	for _, p := range t.Params {
		var err error
		buf, err = appendType(buf, p, depth+1, nodes)
		if err != nil {
			return nil, err
		}
	}
	return buf, nil
}

// decodeType decodes a blob produced by encodeType. It rejects unknown
// versions, invalid kinds, truncated data, trailing bytes and excessive
// nesting.
func decodeType(data []byte) (model.Type, error) {
	if len(data) < typeBlobHeader {
		return model.Type{}, fmt.Errorf("%w: truncated header", errBadTypeBlob)
	}
	if data[0] != typeBlobMagic0 || data[1] != typeBlobMagic1 || data[2] != typeBlobMagic2 || data[3] != typeBlobMagic3 {
		return model.Type{}, fmt.Errorf("%w: bad magic", errBadTypeBlob)
	}
	if data[4] != typeBlobVersion {
		return model.Type{}, fmt.Errorf("%w: unsupported version %d", errBadTypeBlob, data[4])
	}
	r := typeReader{data: data, off: typeBlobHeader}
	nodes := 0
	t, err := r.readType(0, &nodes)
	if err != nil {
		return model.Type{}, err
	}
	if r.off != len(data) {
		return model.Type{}, fmt.Errorf("%w: %d trailing bytes", errBadTypeBlob, len(data)-r.off)
	}
	return t, nil
}

type typeReader struct {
	data []byte
	off  int
}

func (r *typeReader) readByte() (byte, error) {
	if r.off >= len(r.data) {
		return 0, fmt.Errorf("%w: unexpected end", errBadTypeBlob)
	}
	b := r.data[r.off]
	r.off++
	return b, nil
}

func (r *typeReader) readUvarint() (uint64, error) {
	v, n := binary.Uvarint(r.data[r.off:])
	if n <= 0 {
		return 0, fmt.Errorf("%w: invalid varint", errBadTypeBlob)
	}
	r.off += n
	return v, nil
}

func (r *typeReader) readString() (string, error) {
	n, err := r.readUvarint()
	if err != nil {
		return "", err
	}
	if n > uint64(len(r.data)-r.off) {
		return "", fmt.Errorf("%w: string length %d exceeds remaining data", errBadTypeBlob, n)
	}
	s := string(r.data[r.off : r.off+int(n)])
	r.off += int(n)
	return s, nil
}

func (r *typeReader) readType(depth int, nodes *int) (model.Type, error) {
	if depth > maxTypeDepth {
		return model.Type{}, fmt.Errorf("%w: nesting exceeds %d levels", errBadTypeBlob, maxTypeDepth)
	}
	*nodes++
	if *nodes > maxTypeNodes {
		return model.Type{}, fmt.Errorf("%w: node count exceeds %d", errBadTypeBlob, maxTypeNodes)
	}
	var t model.Type
	kind, err := r.readByte()
	if err != nil {
		return model.Type{}, err
	}
	if kind > byte(model.TReference) {
		return model.Type{}, fmt.Errorf("%w: invalid type kind %d", errBadTypeBlob, kind)
	}
	t.Kind = model.TypeKind(kind)
	quals, err := r.readByte()
	if err != nil {
		return model.Type{}, err
	}
	t.Quals = model.QualSet(quals)
	flags, err := r.readByte()
	if err != nil {
		return model.Type{}, err
	}
	t.Variadic = flags&1 != 0
	why, err := r.readByte()
	if err != nil {
		return model.Type{}, err
	}
	if why > byte(model.UnknownUnsupported) {
		return model.Type{}, fmt.Errorf("%w: invalid unknown reason %d", errBadTypeBlob, why)
	}
	t.UnknownWhy = model.UnknownWhy(why)
	t.Name, err = r.readString()
	if err != nil {
		return model.Type{}, err
	}
	target, err := r.readUvarint()
	if err != nil {
		return model.Type{}, err
	}
	t.Target = model.SymbolID(target)
	hasElem, err := r.readByte()
	if err != nil {
		return model.Type{}, err
	}
	if hasElem != 0 && hasElem != 1 {
		return model.Type{}, fmt.Errorf("%w: invalid elem flag %d", errBadTypeBlob, hasElem)
	}
	if hasElem == 1 {
		elem, err := r.readType(depth+1, nodes)
		if err != nil {
			return model.Type{}, err
		}
		t.Elem = &elem
	}
	hasRet, err := r.readByte()
	if err != nil {
		return model.Type{}, err
	}
	if hasRet != 0 && hasRet != 1 {
		return model.Type{}, fmt.Errorf("%w: invalid ret flag %d", errBadTypeBlob, hasRet)
	}
	if hasRet == 1 {
		ret, err := r.readType(depth+1, nodes)
		if err != nil {
			return model.Type{}, err
		}
		t.Ret = &ret
	}
	hasParams, err := r.readByte()
	if err != nil {
		return model.Type{}, err
	}
	if hasParams != 0 && hasParams != 1 {
		return model.Type{}, fmt.Errorf("%w: invalid params flag %d", errBadTypeBlob, hasParams)
	}
	if hasParams == 0 {
		return t, nil
	}
	count, err := r.readUvarint()
	if err != nil {
		return model.Type{}, err
	}
	remaining := len(r.data) - r.off
	if count > maxTypeNodes || count > uint64(remaining/minEncodedTypeSz) {
		return model.Type{}, fmt.Errorf("%w: invalid parameter count %d", errBadTypeBlob, count)
	}
	t.Params = make([]model.Type, int(count))
	for i := range t.Params {
		p, err := r.readType(depth+1, nodes)
		if err != nil {
			return model.Type{}, err
		}
		t.Params[i] = p
	}
	return t, nil
}
