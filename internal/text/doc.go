// Package text provides encoding detection/decoding, line indexing and
// byte-offset <-> (line, UTF-16 column) conversion. It is pure: it performs no
// filesystem I/O, starts no goroutines and keeps no package-level mutable state.
package text
