package model

import (
	"crypto/sha256"
	"encoding/binary"
)

// The helpers in this file define deterministic, content-derived IDs. Extract
// computes them; the index persists them unchanged and must not renumber
// symbols, scopes or files.

// ComputeFileID derives a nonzero FileID from a normalized path key.
func ComputeFileID(pathKey string) FileID {
	sum := sha256.Sum256([]byte(pathKey))
	v := int64(binary.BigEndian.Uint64(sum[:8]) & 0x7fffffffffffffff)
	if v == 0 {
		v = 1
	}
	return FileID(v)
}

// ComputeSymbolID derives a nonzero SymbolID from a file and symbol identity.
// Span disambiguates multiple declarations with the same qualified name and
// signature (for example overloads); nameSpan keeps error-recovered
// declarators that share one enclosing span distinct.
func ComputeSymbolID(file FileID, kind SymbolKind, qualifiedName, signature string, span, nameSpan Span) SymbolID {
	h := sha256.New()
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(file))
	h.Write(buf[:])
	buf[0] = byte(kind)
	h.Write(buf[:1])
	h.Write([]byte(qualifiedName))
	h.Write([]byte{0})
	h.Write([]byte(signature))
	h.Write([]byte{0})
	binary.BigEndian.PutUint32(buf[:4], span.Start)
	binary.BigEndian.PutUint32(buf[4:8], span.End)
	h.Write(buf[:])
	binary.BigEndian.PutUint32(buf[:4], nameSpan.Start)
	binary.BigEndian.PutUint32(buf[4:8], nameSpan.End)
	h.Write(buf[:])
	sum := h.Sum(nil)
	v := binary.BigEndian.Uint64(sum[:8])
	if v == 0 {
		v = 1
	}
	return SymbolID(v)
}

// ComputeScopeID derives a nonzero ScopeID from a file and scope identity.
func ComputeScopeID(file FileID, kind ScopeKind, qualified string, span Span) ScopeID {
	h := sha256.New()
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(file))
	h.Write(buf[:])
	buf[0] = byte(kind)
	h.Write(buf[:1])
	h.Write([]byte(qualified))
	h.Write([]byte{0})
	binary.BigEndian.PutUint32(buf[:4], span.Start)
	binary.BigEndian.PutUint32(buf[4:8], span.End)
	h.Write(buf[:])
	sum := h.Sum(nil)
	v := int64(binary.BigEndian.Uint64(sum[:8]) & 0x7fffffffffffffff)
	if v == 0 {
		v = 1
	}
	return ScopeID(v)
}
