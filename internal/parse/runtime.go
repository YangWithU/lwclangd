package parse

import "context"

// QueryIssue describes a structural problem found in a curated query pattern.
type QueryIssue struct {
	Query   QueryKind
	Pattern uint32
	Message string
}

// Runtime parses and queries C/C++ source. Implementations must be safe for
// concurrent use unless documented otherwise; each Tree is read-only after
// Parse/Reparse returns.
type Runtime interface {
	Parse(ctx context.Context, lang Lang, src []byte) (*Tree, error)
	Reparse(ctx context.Context, lang Lang, src []byte, old *Tree, edits []Edit) (*Tree, error)
	Query(ctx context.Context, lang Lang, tree *Tree, kinds QueryKind, fn MatchFunc) error
	Tags(ctx context.Context, lang Lang, tree *Tree) ([]Tag, error)
	ParseUTF16(ctx context.Context, lang Lang, src []uint16) (*Tree, error)
	ReparseUTF16(ctx context.Context, lang Lang, src []uint16, old *Tree, edits []UTF16Edit) (*Tree, error)
	UTF16Range(tree *Tree, span Span) (UTF16Span, bool)
	ByteRange(tree *Tree, span UTF16Span) (Span, bool)
	ValidateQueryPatterns() []QueryIssue
	Close() error
}
