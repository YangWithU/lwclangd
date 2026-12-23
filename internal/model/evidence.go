package model

// Fidelity describes how directly a result was established.
type Fidelity uint8

const (
	FidelityNone Fidelity = iota
	FidelitySyntactic
	FidelityIndexed
	FidelityResolved
)

func (f Fidelity) String() string {
	switch f {
	case FidelitySyntactic:
		return "syntactic"
	case FidelityIndexed:
		return "indexed"
	case FidelityResolved:
		return "resolved"
	default:
		return "none"
	}
}

// Completeness describes how much of the relevant scope was searched.
type Completeness uint8

const (
	CompletenessScopeUnknown Completeness = iota
	CompletenessScopePartial
	CompletenessScopeTotal
)

func (c Completeness) String() string {
	switch c {
	case CompletenessScopePartial:
		return "scope-partial"
	case CompletenessScopeTotal:
		return "scope-total"
	default:
		return "scope-unknown"
	}
}

// Status is the high-level outcome of a query.
type Status uint8

const (
	StatusOK Status = iota
	StatusDegraded
	StatusPartial
	StatusUnsupported
	StatusRefused
)

func (s Status) String() string {
	switch s {
	case StatusDegraded:
		return "degraded"
	case StatusPartial:
		return "partial"
	case StatusUnsupported:
		return "unsupported"
	case StatusRefused:
		return "refused"
	default:
		return "ok"
	}
}

// Confidence describes the strength of a symbol binding or type result.
type Confidence uint8

const (
	ConfidenceUnknown Confidence = iota
	ConfidenceHeuristic
	ConfidenceWeak
	ConfidenceStrong
	ConfidenceExact
)

func (c Confidence) String() string {
	switch c {
	case ConfidenceHeuristic:
		return "heuristic"
	case ConfidenceWeak:
		return "weak"
	case ConfidenceStrong:
		return "strong"
	case ConfidenceExact:
		return "exact"
	default:
		return "unknown"
	}
}

// Caveat marks a condition that limits the authority of a result.
type Caveat uint8

const (
	CaveatGuardUnknown Caveat = iota
	CaveatGuardInactive
	CaveatHeadersOnly
	CaveatParseError
	CaveatParseStopped
	CaveatIndexIncomplete
	CaveatExcludedPath
	CaveatAssumed
	CaveatUnresolvedInclude
)

func (c Caveat) String() string {
	switch c {
	case CaveatGuardUnknown:
		return "guard-unknown"
	case CaveatGuardInactive:
		return "guard-inactive"
	case CaveatHeadersOnly:
		return "headers-only"
	case CaveatParseError:
		return "parse-error"
	case CaveatParseStopped:
		return "parse-stopped"
	case CaveatIndexIncomplete:
		return "index-incomplete"
	case CaveatExcludedPath:
		return "excluded-path"
	case CaveatAssumed:
		return "assumed"
	case CaveatUnresolvedInclude:
		return "unresolved-include"
	default:
		return "unknown"
	}
}

// Evidence is the two-axis evidence model plus caveats.
type Evidence struct {
	Fidelity     Fidelity
	Completeness Completeness
	Status       Status
	Caveats      []Caveat
	Answered     bool
	Lowered      bool
}

// SupportsNegativeClaim reports whether an empty result may be presented as
// a definitive "does not exist". Phase 1 pure-Go results are at most Indexed.
func (e Evidence) SupportsNegativeClaim() bool {
	return e.Fidelity == FidelityResolved && e.Completeness == CompletenessScopeTotal
}

// HasCaveat reports whether c is present.
func (e Evidence) HasCaveat(c Caveat) bool {
	for _, got := range e.Caveats {
		if got == c {
			return true
		}
	}
	return false
}

// Result is a generic query result carrying evidence and confidence.
type Result[T any] struct {
	Value      T
	Evidence   Evidence
	Confidence Confidence
}

// Lower only weakens evidence/confidence; it never strengthens a result.
func (r *Result[T]) Lower(f Fidelity, c Completeness, conf Confidence) {
	if f < r.Evidence.Fidelity {
		r.Evidence.Fidelity = f
	}
	if c < r.Evidence.Completeness {
		r.Evidence.Completeness = c
	}
	if conf < r.Confidence {
		r.Confidence = conf
	}
	r.Evidence.Lowered = true
}
