package model

import "fmt"

// Lang identifies the source language used for parsing a file.
type Lang uint8

const (
	LangUnknown Lang = iota
	LangC
	LangCPP
)

func (l Lang) String() string {
	switch l {
	case LangC:
		return "c"
	case LangCPP:
		return "cpp"
	default:
		return "unknown"
	}
}

// FileID is the stable identifier of an indexed file. Zero is invalid.
type FileID int64

// SymbolID is the stable identifier of a file-level symbol. Zero is invalid.
type SymbolID uint64

// ScopeID is the identifier of a scope. Zero is invalid.
type ScopeID int64

// GuardID is an index into FileFacts.Guards. NoGuard means no enclosing guard.
type GuardID int32

const NoGuard GuardID = -1

// Point is a zero-based line and UTF-8 byte column.
type Point struct {
	Line   uint32
	Column uint32
}

// Span is a half-open byte range [Start, End) in the original file bytes.
type Span struct {
	Start uint32
	End   uint32
}

// Valid reports whether the span is ordered and non-empty.
func (s Span) Valid() bool { return s.Start < s.End }

// Contains reports whether off is inside [Start, End).
func (s Span) Contains(off uint32) bool { return off >= s.Start && off < s.End }

// Len returns the span length in bytes, or zero for an inverted span.
func (s Span) Len() uint32 {
	if s.End <= s.Start {
		return 0
	}
	return s.End - s.Start
}

// NameSpace is a C/C++ lookup namespace. C++ class and namespace names use
// NameSpaceOrdinary; C tag names use NameSpaceTag.
type NameSpace uint8

const (
	NameSpaceNone NameSpace = iota
	NameSpaceOrdinary
	NameSpaceTag
	NameSpaceMember
	NameSpaceLabel
	NameSpaceMacro
)

func (ns NameSpace) String() string {
	switch ns {
	case NameSpaceOrdinary:
		return "ordinary"
	case NameSpaceTag:
		return "tag"
	case NameSpaceMember:
		return "member"
	case NameSpaceLabel:
		return "label"
	case NameSpaceMacro:
		return "macro"
	default:
		return "none"
	}
}

// SymbolKind classifies a file-level symbol.
type SymbolKind uint8

const (
	SymbolUnknown SymbolKind = iota
	SymbolFunction
	SymbolVariable
	SymbolParameter
	SymbolField
	SymbolStruct
	SymbolUnion
	SymbolClass
	SymbolEnum
	SymbolEnumerator
	SymbolTypedef
	SymbolTypeAlias
	SymbolNamespace
	SymbolMacro
	SymbolLabel
)

func (k SymbolKind) String() string {
	switch k {
	case SymbolFunction:
		return "function"
	case SymbolVariable:
		return "variable"
	case SymbolParameter:
		return "parameter"
	case SymbolField:
		return "field"
	case SymbolStruct:
		return "struct"
	case SymbolUnion:
		return "union"
	case SymbolClass:
		return "class"
	case SymbolEnum:
		return "enum"
	case SymbolEnumerator:
		return "enumerator"
	case SymbolTypedef:
		return "typedef"
	case SymbolTypeAlias:
		return "type_alias"
	case SymbolNamespace:
		return "namespace"
	case SymbolMacro:
		return "macro"
	case SymbolLabel:
		return "label"
	default:
		return "unknown"
	}
}

// SymbolFlags carries declaration and extraction attributes.
type SymbolFlags uint32

const (
	FlagStatic SymbolFlags = 1 << iota
	FlagExtern
	FlagInline
	FlagDefinition
	FlagDeclaration
	FlagLocal
	FlagClean
	FlagSplitByDirective
	FlagAnonymous
	FlagImplicit
	FlagAssumed
	// FlagVirtual marks a method declared virtual or with an explicit
	// override specifier (single-inheritance resolution only).
	FlagVirtual
	// FlagPureVirtual marks a virtual method declared with "= 0".
	FlagPureVirtual
	// FlagTemplate marks a declaration extracted under a template_prefix
	// (the template-lite detector does not instantiate anything).
	FlagTemplate
)

// Has reports whether all bits in mask are set.
func (f SymbolFlags) Has(mask SymbolFlags) bool { return f&mask == mask }

// SymbolOrigin records how a symbol was established.
type SymbolOrigin uint8

const (
	OriginUnknown SymbolOrigin = iota
	OriginSyntactic
	OriginIndexed
	OriginResolved
)

// Linkage describes C/C++ linkage of a symbol.
type Linkage uint8

const (
	LinkageNone Linkage = iota
	LinkageExternal
	LinkageInternal
)

// TypeKind classifies a Type node.
type TypeKind uint8

const (
	TUnknown TypeKind = iota
	TBuiltin
	TNamed
	TPointer
	TArray
	TFunction
	TReference
)

func (k TypeKind) String() string {
	switch k {
	case TBuiltin:
		return "builtin"
	case TNamed:
		return "named"
	case TPointer:
		return "pointer"
	case TArray:
		return "array"
	case TFunction:
		return "function"
	case TReference:
		return "reference"
	default:
		return "unknown"
	}
}

// QualSet is a bitmask of type qualifiers. Qualifiers are stored per Type node
// so that "const int *" and "int * const" remain distinguishable.
type QualSet uint8

const (
	QualConst QualSet = 1 << iota
	QualVolatile
	QualRestrict
	QualAtomic
)

func (q QualSet) Has(mask QualSet) bool { return q&mask == mask }

// UnknownWhy is a closed reason code for an unknown type.
type UnknownWhy uint8

const (
	UnknownNone UnknownWhy = iota
	UnknownMacro
	UnknownTypeofExpr
	UnknownParseError
	UnknownInitializer
	UnknownTemplate
	UnknownUnresolvedTypedef
	UnknownDepth
	UnknownOverload
	UnknownAmbiguous
	UnknownUnsupported
)

func (w UnknownWhy) String() string {
	switch w {
	case UnknownMacro:
		return "macro"
	case UnknownTypeofExpr:
		return "typeof-expr"
	case UnknownParseError:
		return "parse-error"
	case UnknownInitializer:
		return "initializer"
	case UnknownTemplate:
		return "template"
	case UnknownUnresolvedTypedef:
		return "unresolved-typedef"
	case UnknownDepth:
		return "depth"
	case UnknownOverload:
		return "overload"
	case UnknownAmbiguous:
		return "ambiguous"
	case UnknownUnsupported:
		return "unsupported"
	default:
		return "none"
	}
}

// Type is the lightweight type model used by extraction and analysis.
type Type struct {
	Kind       TypeKind
	Name       string
	Target     SymbolID
	Elem       *Type
	Ret        *Type
	Params     []Type
	Variadic   bool
	Quals      QualSet
	UnknownWhy UnknownWhy
}

// IsUnknown reports whether the type could not be determined.
func (t Type) IsUnknown() bool { return t.Kind == TUnknown }

// UnknownType returns a TUnknown value with the given reason.
func UnknownType(why UnknownWhy) Type {
	return Type{Kind: TUnknown, UnknownWhy: why}
}

// ScopeKind classifies a lexical or semantic scope.
type ScopeKind uint8

const (
	ScopeFile ScopeKind = iota
	ScopeFunction
	ScopeBlock
	ScopeFor
	ScopeRecord
	ScopeEnum
	ScopeNamespace
	ScopeClass
	ScopePrototype
	ScopeLinkage
)

func (k ScopeKind) String() string {
	switch k {
	case ScopeFile:
		return "file"
	case ScopeFunction:
		return "function"
	case ScopeBlock:
		return "block"
	case ScopeFor:
		return "for"
	case ScopeRecord:
		return "record"
	case ScopeEnum:
		return "enum"
	case ScopeNamespace:
		return "namespace"
	case ScopeClass:
		return "class"
	case ScopePrototype:
		return "prototype"
	case ScopeLinkage:
		return "linkage"
	default:
		return "unknown"
	}
}

// Scope is a scope node. Only file-level scopes are persisted; local scopes
// are computed from the open file's facts.
type Scope struct {
	ID        ScopeID
	Parent    ScopeID
	Kind      ScopeKind
	Name      string
	Qualified string
	Span      Span
}

// Symbol is a file-level declaration or definition.
type Symbol struct {
	ID            SymbolID
	File          FileID
	Name          string
	QualifiedName string
	Kind          SymbolKind
	NS            NameSpace
	Scope         ScopeID
	ScopePath     string
	Span          Span
	NameSpan      Span
	Signature     string
	Doc           string
	Type          Type
	Target        SymbolID
	USR           string
	Flags         SymbolFlags
	Linkage       Linkage
	Origin        SymbolOrigin
	Guard         GuardID
}

// IsDefinition reports whether the symbol carries a body or definition.
func (s Symbol) IsDefinition() bool { return s.Flags.Has(FlagDefinition) }

// MacroClass classifies a macro for the one-phase macro strategy.
type MacroClass uint8

const (
	MacroUnknown MacroClass = iota
	MacroObject
	MacroFunction
	MacroQualifier
	MacroAttribute
	MacroTypeName
	MacroValue
	MacroOpaque
	MacroConstant
)

func (c MacroClass) String() string {
	switch c {
	case MacroObject:
		return "object"
	case MacroFunction:
		return "function"
	case MacroQualifier:
		return "qualifier"
	case MacroAttribute:
		return "attribute"
	case MacroTypeName:
		return "type-name"
	case MacroValue:
		return "value"
	case MacroOpaque:
		return "opaque"
	case MacroConstant:
		return "constant"
	default:
		return "unknown"
	}
}

// Macro is a recorded #define.
type Macro struct {
	File     FileID
	Name     string
	Body     string
	BodySpan Span
	Params   []string
	Variadic bool
	Class    MacroClass
	Mods     []string
	Guard    GuardID
	Span     Span
	Value    *int64
	Alias    string
	// Injected marks a synthetic macro merged from injected defines
	// (-D, platform macros, macro table) rather than a #define in the file.
	Injected bool
}

// IncludeForm describes the syntax of an #include directive.
type IncludeForm uint8

const (
	IncludeUnknown IncludeForm = iota
	IncludeQuoted
	IncludeAngled
	IncludeMacro
)

// Resolution describes how an include edge was resolved.
type Resolution uint8

const (
	ResolutionUnresolved Resolution = iota
	ResolutionExact
	ResolutionIncludeRoot
	ResolutionAbove
	ResolutionTailMatch
	ResolutionCaseInsensitive
	ResolutionMacroUnresolved
)

func (r Resolution) String() string {
	switch r {
	case ResolutionExact:
		return "exact"
	case ResolutionIncludeRoot:
		return "include-root"
	case ResolutionAbove:
		return "above"
	case ResolutionTailMatch:
		return "tail-match"
	case ResolutionCaseInsensitive:
		return "case-insensitive"
	case ResolutionMacroUnresolved:
		return "macro-unresolved"
	default:
		return "unresolved"
	}
}

// IncludeEdge is a raw #include fact plus its resolution result. Raw fields
// are retained even when the target is unresolved so new headers can be found
// by tail_key or raw_norm later.
type IncludeEdge struct {
	File       FileID
	Line       uint32
	Raw        string
	RawNorm    string
	TailKey    string
	Angled     bool
	Form       IncludeForm
	Resolved   FileID
	Resolution Resolution
	Guard      GuardID
	IsNext     bool
}

// GuardKind classifies a conditional-compilation directive.
type GuardKind uint8

const (
	GuardIf GuardKind = iota
	GuardIfdef
	GuardIfndef
	GuardElif
	GuardElse
	GuardEndif
	GuardPragmaOnce
	GuardIncludeGuard
)

// GuardState is the result of evaluating a guard condition.
type GuardState uint8

const (
	GuardActive GuardState = iota
	GuardUnknown
	GuardInactive
)

func (s GuardState) String() string {
	switch s {
	case GuardActive:
		return "active"
	case GuardUnknown:
		return "unknown"
	case GuardInactive:
		return "inactive"
	default:
		return "unknown"
	}
}

// Guard is one entry of a file's conditional-compilation table. GuardID is
// the index of the entry in FileFacts.Guards.
type Guard struct {
	Parent   GuardID
	Kind     GuardKind
	CondText string
	Branch   uint8
	Span     Span
	Region   Span
	State    GuardState
	Assumed  bool
}

// RootKind classifies a configured root.
type RootKind uint8

const (
	RootWorkspace RootKind = iota
	RootLibrary
)

// Root is a configured workspace or library root.
type Root struct {
	Name        string
	Path        string
	Kind        RootKind
	Priority    int
	Includes    []string
	Defines     []string
	HeadersOnly bool
	Extensions  []string
	Encoding    string
}

// FileFacts is the complete per-file extraction result. It is immutable after
// extract returns it and is stored as a single unit by the index.
type FileFacts struct {
	File           FileID
	Path           string
	Lang           Lang
	Size           int64
	MtimeNS        int64
	ContentHash    [32]byte
	FlagsHash      [32]byte
	ExtractVersion string
	GrammarHash    string
	QueryHash      string
	Symbols        []Symbol
	Scopes         []Scope
	Macros         []Macro
	Includes       []IncludeEdge
	Guards         []Guard
	Occurrences    []SymbolOccurrence
	ParseErrors    int
	ParseStopped   bool
	Caveats        []Caveat
}

// OccurrenceKind classifies a use-site name occurrence produced by extract.
// The numbering mirrors the analysis.OccurrenceKind values so the workspace
// snapshot can map facts into analysis syntax providers without a switch on
// strings.
type OccurrenceKind uint8

const (
	// OccurrenceIdent is a plain identifier use: variable reads and writes,
	// function call callee names and enum constant uses.
	OccurrenceIdent OccurrenceKind = iota
	// OccurrenceCall is the parenthesized call site itself; Args holds the
	// number of arguments for arity-based candidate filtering.
	OccurrenceCall
	// OccurrenceType is a type name use: type_identifiers in declarations,
	// casts and sizeof expressions.
	OccurrenceType
	// OccurrenceMacro is a macro invocation use site.
	OccurrenceMacro
	// OccurrenceMember is a field or method access name after '.' or '->'.
	OccurrenceMember
)

// SymbolOccurrence is one use-site name occurrence in a file. Occurrences are
// syntactic facts: they record where a name is used so queries at a call site
// or a plain identifier use can navigate even when the offset does not fall
// inside any symbol's own span. Definition spans are carried by Symbol; an
// occurrence never duplicates them.
type SymbolOccurrence struct {
	// File is the file containing the occurrence.
	File FileID
	// Span covers the name text only (the identifier token, not the whole
	// call expression).
	Span Span
	// Name is the exact source spelling of the identifier.
	Name string
	// Kind classifies the syntactic role of the occurrence.
	Kind OccurrenceKind
	// NS is the lookup namespace the occurrence syntactically belongs to
	// (Ordinary for identifiers, Tag for type names in C, Member for field
	// accesses, Macro for invocations).
	NS NameSpace
	// Args is the argument count for OccurrenceCall sites; zero otherwise.
	Args uint16
	// Write marks assignments and other writes to the name.
	Write bool
	// Guard is the conditional-compilation region the occurrence sits in.
	Guard GuardID
}

// IndexRequest is the unit of work handed from workspace to the indexer
// pipeline. Content is already decoded to UTF-8 by the caller.
type IndexRequest struct {
	File        FileID
	Path        string
	Content     []byte
	Size        int64
	MtimeNS     int64
	ContentHash [32]byte
	Lang        Lang
	FlagsHash   [32]byte
	Force       bool

	// Defines carries the per-file -D defines (NAME=BODY or bare NAME,
	// without the -D prefix) that reached the request through the workspace
	// decode layer. The indexer injects them into extraction: #if evaluation
	// and macro classification. When empty, extraction behaves exactly as
	// before (no defines channel).
	Defines []string
}

// PipelineStatus is a cheap snapshot of indexer work for progress reporting.
type PipelineStatus struct {
	Queued        int
	InFlight      int
	PendingWrites int
	Completed     int
	Failed        int
	// Timeout, Budget, TooLarge and OtherFailed partition Failed by failure
	// cause: parse.StopTimeout, other parse stop reasons, parse.ErrTooLarge
	// and everything else respectively.
	Timeout     int
	Budget      int
	TooLarge    int
	OtherFailed int
}

// UnresolvedCall records a call site whose target could not be resolved.
type UnresolvedCall struct {
	Span           Span
	Name           string
	Reason         string
	CandidateCount int
}

func (g GuardState) StringWithAssumed(assumed bool) string {
	if assumed {
		return fmt.Sprintf("%s(assumed)", g)
	}
	return g.String()
}
