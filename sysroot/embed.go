// Package sysroot holds the curated Linux/x86_64/glibc sysroot tree checked
// into sysroot/linux-x86_64 and exposes it as an embed.FS.
//
// The go:embed directive lives here instead of in internal/sysroot because
// embed patterns cannot refer to parent directories, and duplicating the
// ~11 MB header tree in two places would let the copies drift. The internal
// sysroot package imports this package for the filesystem and provides the
// materialization and predefined-macro API.
package sysroot

import "embed"

// Embedded is the committed sysroot/linux-x86_64 tree (include/, gcc-include/
// and VERSIONS). The all: prefix is required because glibc ships headers whose
// names begin with an underscore (for example bits/types/__FILE.h), which a
// plain directory embed pattern skips.
//
//go:embed all:linux-x86_64
var Embedded embed.FS
