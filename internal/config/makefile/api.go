package makefile

import "errors"

// SourceTag marks where an extracted item came from.
type SourceTag struct {
	// MakefilePath is the slash-normalized path of the top-level Makefile.
	MakefilePath string
	// Line is the 1-based line number in the file the item came from.
	Line int
	// File is the slash path of the file the line lives in: the top-level
	// Makefile for direct lines, the include target for included lines.
	File string
}

// Confidence grades how sure we are about an extracted item.
type Confidence int

const (
	ConfidenceHigh      Confidence = iota // direct -I/-D/-std= token, no ambiguity
	ConfidenceCondition                   // survived an unknown-condition "keep both" branch
	ConfidenceLow                         // inferred from a $(shell)/$(wildcard) neighborhood or fallback
)

func (c Confidence) String() string {
	switch c {
	case ConfidenceHigh:
		return "high"
	case ConfidenceCondition:
		return "condition"
	default:
		return "low"
	}
}

// CaveatKind enumerates non-fatal reasons a parse is incomplete.
type CaveatKind int

const (
	CaveatShellExpr    CaveatKind = iota // $(shell ...) / $(wildcard ...) dropped
	CaveatUnknownCond                    // ifeq/ifneq could not be decided; both branches kept
	CaveatIncludeLimit                   // include recursion depth or cycle exceeded
	CaveatUnsupported                    // known-unsupported construct (define/endef, target-specific, wildcard include)
)

func (k CaveatKind) String() string {
	switch k {
	case CaveatShellExpr:
		return "shell-expr"
	case CaveatUnknownCond:
		return "unknown-cond"
	case CaveatIncludeLimit:
		return "include-limit"
	default:
		return "unsupported"
	}
}

// Caveat is a non-fatal reason the parse is incomplete.
type Caveat struct {
	MakefilePath string
	Line         int
	Kind         CaveatKind
	Detail       string
}

// Define is one extracted -D value.
type Define struct {
	Value      string // "NAME=VAL" or "NAME"
	Source     SourceTag
	Confidence Confidence
}

// Include is one extracted -I / -isystem directory, resolved.
type Include struct {
	Path       string // resolved against the anchor directory, host separator
	IsSystem   bool   // -isystem instead of -I
	Source     SourceTag
	Confidence Confidence
}

// ExtractedFlags is the shared intermediate shape produced by both the
// compile_commands importer and the Makefile importer.
type ExtractedFlags struct {
	Defines  []Define
	Includes []Include
	Std      string
}

// Result is the immutable parse output.
type Result struct {
	Flags    ExtractedFlags
	Caveats  []Caveat
	Included []string
}

// ParseOptions tunes recursion and size limits.
type ParseOptions struct {
	MaxIncludeDepth int
	MaxCondDepth    int
	MaxExpandDepth  int
	MaxFileSize     int
}

// DefaultParseOptions returns the documented defaults: include depth 3,
// condition depth 32, expansion depth 32, file size 1 MiB.
func DefaultParseOptions() ParseOptions {
	return ParseOptions{
		MaxIncludeDepth: 3,
		MaxCondDepth:    32,
		MaxExpandDepth:  32,
		MaxFileSize:     1 << 20,
	}
}

// ErrTooLarge is the only error Parse can return (text exceeding MaxFileSize).
var ErrTooLarge = errors.New("makefile: text exceeds MaxFileSize")

// ReadFunc returns the content of a resolved include target. Return an error
// to skip that include with a caveat instead of failing the whole parse.
type ReadFunc func(resolvedSlashPath string) ([]byte, error)

const (
	// continuationMaxLines bounds a single backslash continuation chain.
	continuationMaxLines = 4096
	// maxLineLength bounds one logical line after joining (binary-garbage
	// protection); longer logical lines are truncated.
	maxLineLength = 1 << 20
)
