package parse

import "errors"

var (
	// ErrClosed indicates the Runtime has been closed.
	ErrClosed = errors.New("parse: runtime closed")
	// ErrTreeClosed indicates a Tree handle has been released.
	ErrTreeClosed = errors.New("parse: tree closed")
	// ErrUnsupportedLang indicates no grammar is available for the language.
	ErrUnsupportedLang = errors.New("parse: unsupported language")
	// ErrStopped indicates parsing stopped early. Use errors.Is with this
	// sentinel and inspect StopError for the concrete reason.
	ErrStopped = errors.New("parse: stopped early")
	// ErrTooLarge indicates the source exceeds MaxSourceBytes.
	ErrTooLarge = errors.New("parse: source too large")
	// ErrEditsMismatch indicates edits do not match the old source.
	ErrEditsMismatch = errors.New("parse: edits mismatch")
	// ErrTruncated indicates a query stopped at MaxMatches.
	ErrTruncated = errors.New("parse: query truncated")
	// ErrInternal indicates an adapter panic or invariant violation.
	ErrInternal = errors.New("parse: internal error")
	// ErrInvalidArgument indicates a nil argument, an empty query kind, or a
	// tree handle that does not belong to the runtime.
	ErrInvalidArgument = errors.New("parse: invalid argument")
)

// StopError carries the reason a parse stopped early. Partial reports whether
// a partial tree was returned alongside the error.
type StopError struct {
	Reason  StopReason
	Partial bool
}

func (e *StopError) Error() string {
	if e == nil {
		return "parse: stopped early"
	}
	if e.Partial {
		return "parse: stopped early (" + e.Reason.String() + ", partial tree)"
	}
	return "parse: stopped early (" + e.Reason.String() + ")"
}

// Unwrap makes errors.Is(err, ErrStopped) true.
func (e *StopError) Unwrap() error { return ErrStopped }
