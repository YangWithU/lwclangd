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
	CaveatShellExpr      CaveatKind = iota // $(shell ...) / $(wildcard ...) dropped
	CaveatUnknownCond                      // ifeq/ifneq could not be decided; both branches kept
	CaveatIncludeLimit                     // include recursion depth or cycle exceeded
	CaveatUnsupported                      // known-unsupported construct (define/endef, target-specific, wildcard include)
	CaveatRecursionLimit                   // recursive make depth/file/cycle limit exceeded
)

func (k CaveatKind) String() string {
	switch k {
	case CaveatShellExpr:
		return "shell-expr"
	case CaveatUnknownCond:
		return "unknown-cond"
	case CaveatIncludeLimit:
		return "include-limit"
	case CaveatRecursionLimit:
		return "recursion-limit"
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

// Scope is the flags extracted for one make invocation. Directory is the
// invocation working directory (cleaned, host path separator); Makefile is the
// makefile read by that invocation (cleaned, host path separator, empty when
// unknown for single-file Parse). Flags contain only flags extracted in that
// invocation and its includes; Caveats contains that invocation's caveats.
type Scope struct {
	Directory string
	Makefile  string
	Flags     ExtractedFlags
	Caveats   []Caveat
}

// Result is the immutable parse output. Scopes holds one entry per make
// invocation (in parse order); Flags is the deduplicated union of all scopes'
// flags for compatibility with single-file consumers.
type Result struct {
	Flags    ExtractedFlags
	Caveats  []Caveat
	Included []string
	Scopes   []Scope
}

// ListDirsFunc returns the immediate subdirectory names of dirSlash (a cleaned
// slash path). It is optional and only used for the bounded directory-scan
// fallback when a recursive make invocation cannot be followed statically
// (for example $(MAKE) --directory=$@).
type ListDirsFunc func(dirSlash string) ([]string, error)

// ParseOptions tunes recursion and size limits. Zero values select the
// documented defaults in DefaultParseOptions.
type ParseOptions struct {
	MaxIncludeDepth int
	MaxCondDepth    int
	MaxExpandDepth  int
	MaxFileSize     int
	// MaxMakeDepth bounds recursive make nesting (root invocation is depth 0).
	MaxMakeDepth int
	// MaxMakeFiles bounds the total number of make files parsed in one tree
	// (top makefiles and includes).
	MaxMakeFiles int
	// MaxCaveats bounds the total number of caveats recorded in a result.
	MaxCaveats int
	// MaxExpandSteps bounds function/variable expansion work per tree.
	MaxExpandSteps int
	// Env supplies environment variables visible to the root invocation. They
	// are defined and exported to child invocations. The map is copied.
	Env map[string]string
	// ListDirs is an optional callback for the bounded directory-scan fallback
	// used by recursive make invocations whose directory depends on automatic
	// variables such as $@.
	ListDirs ListDirsFunc
}

// DefaultParseOptions returns the documented defaults: include depth 8,
// condition depth 32, expansion depth 32, file size 1 MiB, make recursion depth
// 8, 512 total make files, 256 caveats, and 100000 expansion steps.
func DefaultParseOptions() ParseOptions {
	return ParseOptions{
		MaxIncludeDepth: 8,
		MaxCondDepth:    32,
		MaxExpandDepth:  32,
		MaxFileSize:     1 << 20,
		MaxMakeDepth:    8,
		MaxMakeFiles:    512,
		MaxCaveats:      256,
		MaxExpandSteps:  100000,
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
	// maxExpansionBytes bounds one expansion result.
	maxExpansionBytes = 4 << 20
	// maxForeachItems bounds $(foreach) iteration count per call.
	maxForeachItems = 1024
	// maxCallParams bounds $(call) numbered parameters.
	maxCallParams = 64
	// maxScanDirs bounds the directory-scan fallback fan-out.
	maxScanDirs = 64
)
