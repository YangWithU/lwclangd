package parse

import (
	"time"

	"lwclangd/internal/model"
)

// Lang is an alias of the domain language enum.
type Lang = model.Lang

// Span is an alias of the domain byte span.
type Span = model.Span

// Point is a zero-based row and byte column.
type Point struct {
	Row    uint32
	Column uint32
}

// Edit describes one text change. OldEnd and NewEnd are offsets in the text
// before and after the edit respectively.
type Edit struct {
	StartByte      uint32
	OldEndByte     uint32
	NewEndByte     uint32
	StartPosition  Point
	OldEndPosition Point
	NewEndPosition Point
}

// UTF16Edit is the UTF-16 variant of Edit. Offsets and positions are UTF-16
// code units.
type UTF16Edit struct {
	Start          uint32
	OldEnd         uint32
	NewEnd         uint32
	StartPosition  Point
	OldEndPosition Point
	NewEndPosition Point
}

// UTF16Span is a half-open UTF-16 code-unit range.
type UTF16Span struct {
	Start uint32
	End   uint32
}

// WorkLimits are explicit parser work limits. Setting them disables
// incremental reuse, so they must only be used for fresh parses.
type WorkLimits struct {
	IterationLimit int
	NodeLimit      int
}

// Config configures a Runtime. Zero values select runtime defaults.
type Config struct {
	MaxSourceBytes    int
	Timeout           time.Duration
	MemoryBudgetBytes int64
	MaxMatches        uint32
	WorkLimits        *WorkLimits
}

// QueryKind is a bitmask selecting curated query families.
type QueryKind uint32

const (
	QuerySymbols QueryKind = 1 << iota
	QueryScopes
	QueryCalls
	QueryFields
	QueryMacros

	QueryAll = QuerySymbols | QueryScopes | QueryCalls | QueryFields | QueryMacros
)

// Capture is one named capture in a query match. Captures are valid only for
// the duration of the MatchFunc callback.
type Capture struct {
	Name string
	Span Span
	Node Node
}

// Match is one query match. Captures must not be retained after the callback
// returns. Truncated is set when MaxMatches was reached.
type Match struct {
	Kind      QueryKind
	Pattern   uint32
	Captures  []Capture
	Truncated bool
}

// MatchFunc receives query matches. Returning false stops iteration.
type MatchFunc func(Match) bool

// Tag is a definition or reference tag produced by the curated tags query.
type Tag struct {
	Kind     string
	Name     string
	Span     Span
	NameSpan Span
}

// StopReason identifies why a parse stopped early.
type StopReason uint8

const (
	StopNone StopReason = iota
	StopTimeout
	StopMemoryBudget
	StopWorkLimit
	StopNodeLimit
	StopCancelled
)

func (r StopReason) String() string {
	switch r {
	case StopTimeout:
		return "timeout"
	case StopMemoryBudget:
		return "memory_budget"
	case StopWorkLimit:
		return "work_limit"
	case StopNodeLimit:
		return "node_limit"
	case StopCancelled:
		return "cancelled"
	default:
		return "none"
	}
}
