package analysis

import "lwclangd/internal/model"

// ExprKind classifies an expression node used for type inference.
type ExprKind uint8

const (
	ExprUnknown ExprKind = iota
	ExprIdent
	ExprMember
	ExprSubscript
	ExprDeref
	ExprAddr
	ExprCast
	ExprParen
	ExprCall
	ExprLiteral
	ExprNew
	ExprTemp
	ExprThis
	ExprType
	ExprUnsupported
)

// Expr is a minimal expression tree. It is an optional input for analysis:
// Facts implementations that also implement SyntaxProvider can expose
// expressions for use sites. Facts without it still support symbol-level
// queries.
type Expr struct {
	Kind     ExprKind
	Name     string
	Type     model.Type
	TypeArgs []model.Type
	Child    *Expr
	Args     []Expr
	Index    *Expr
	Arrow    bool
	Array    bool
	Why      model.UnknownWhy
	Span     model.Span
}

// OccurrenceKind classifies a name occurrence in a file.
type OccurrenceKind uint8

const (
	OccurrenceIdent OccurrenceKind = iota
	OccurrenceMember
	OccurrenceCall
	OccurrenceType
	OccurrenceMacro
)

// Occurrence is one identifier or member occurrence in a file. It is used for
// use-site navigation and local highlights.
type Occurrence struct {
	Span  model.Span
	Name  string
	Kind  OccurrenceKind
	NS    model.NameSpace
	Write bool
	Expr  *Expr
}

// SyntaxProvider is an optional capability implemented by Facts. It exposes
// the expression at a cursor and all name occurrences in a file.
type SyntaxProvider interface {
	ExprAt(file model.FileID, offset uint32) (Expr, bool)
	Occurrences(file model.FileID) []Occurrence
}

// InitializerProvider is an optional capability implemented by Facts. It
// exposes the initializer expression of a symbol so auto declarations can be
// deduced.
type InitializerProvider interface {
	Initializer(file model.FileID, sym model.SymbolID) (Expr, bool)
}

// BaseProvider is an optional capability implemented by Facts. It exposes the
// direct base classes of a record symbol.
type BaseProvider interface {
	Bases(file model.FileID, rec model.SymbolID) []model.SymbolID
}
