package extract

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// CondState is the three-valued result of evaluating a preprocessor
// conditional expression.
type CondState uint8

const (
	CondUnknown CondState = iota
	CondFalse
	CondTrue
)

func (s CondState) String() string {
	switch s {
	case CondFalse:
		return "false"
	case CondTrue:
		return "true"
	default:
		return "unknown"
	}
}

// CondDefinedState is the result of looking up whether a name is defined in
// the preprocessor environment. Unanswered means the environment cannot say.
type CondDefinedState uint8

const (
	CondUnanswered CondDefinedState = iota
	CondDefined
	CondUndefined
)

// CondMacro describes a macro definition available to the #if evaluator.
type CondMacro struct {
	Body     string
	Params   []string
	Variadic bool
}

// CondEnv supplies macro facts to EvalCondition. Implementations must be
// deterministic and side-effect free.
type CondEnv interface {
	CondDefined(name string) CondDefinedState
	CondMacro(name string) (CondMacro, bool)
}

// StaticCondEnv is a simple in-memory CondEnv backed by maps. Names in
// Undefined are explicitly known not to be defined; any other unknown name is
// Unanswered.
type StaticCondEnv struct {
	Macros    map[string]CondMacro
	Undefined map[string]bool
}

func (e StaticCondEnv) CondDefined(name string) CondDefinedState {
	if _, ok := e.Macros[name]; ok {
		return CondDefined
	}
	if e.Undefined[name] {
		return CondUndefined
	}
	return CondUnanswered
}

func (e StaticCondEnv) CondMacro(name string) (CondMacro, bool) {
	m, ok := e.Macros[name]
	return m, ok
}

// CondOptions controls #if evaluation.
type CondOptions struct {
	// AssumeUndefined treats unanswered names as 0 and marks the result
	// assumed. It must default to false.
	AssumeUndefined bool
}

// CondResult is the result of evaluating one #if expression.
type CondResult struct {
	State   CondState
	Assumed bool
}

// Bool returns the boolean value and whether it is known.
func (r CondResult) Bool() (value bool, known bool) {
	switch r.State {
	case CondTrue:
		return true, true
	case CondFalse:
		return false, true
	default:
		return false, false
	}
}

const (
	condMaxDepth    = 32
	condMaxShift    = 64
	condMaxInputLen = 1 << 20
)

// EvalCondition evaluates a C preprocessor #if expression with three-valued
// logic. Unknown identifiers are Unknown unless opts.AssumeUndefined is set.
// Macro values are expanded recursively with cycle detection and a depth limit
// of 32.
func EvalCondition(expr string, env CondEnv, opts CondOptions) CondResult {
	if env == nil {
		env = StaticCondEnv{}
	}
	if len(expr) > condMaxInputLen {
		return CondResult{State: CondUnknown}
	}
	tokens, ok := tokenizeCond(expr)
	if !ok {
		return CondResult{State: CondUnknown}
	}
	p := condParser{tokens: tokens}
	node, ok := p.parse()
	if !ok {
		return CondResult{State: CondUnknown}
	}
	ctx := &condCtx{
		env:      env,
		opts:     opts,
		stackSet: make(map[string]bool),
		memo:     make(map[string]condNum),
		memoOK:   make(map[string]bool),
	}
	v := ctx.evalNode(node)
	if !v.known {
		return CondResult{State: CondUnknown, Assumed: ctx.assumed}
	}
	if v.truth() {
		return CondResult{State: CondTrue, Assumed: ctx.assumed}
	}
	return CondResult{State: CondFalse, Assumed: ctx.assumed}
}

// condNum is a 64-bit integer value with C signedness. Unknown values carry no
// numeric payload.
type condNum struct {
	known    bool
	unsigned bool
	i        int64
	u        uint64
}

func signedNum(i int64) condNum    { return condNum{known: true, i: i} }
func unsignedNum(u uint64) condNum { return condNum{known: true, unsigned: true, u: u} }
func unknownNum() condNum          { return condNum{} }

func boolNum(b bool) condNum {
	if b {
		return signedNum(1)
	}
	return signedNum(0)
}

func (v condNum) truth() bool {
	if v.unsigned {
		return v.u != 0
	}
	return v.i != 0
}

func (v condNum) asUint() uint64 {
	if v.unsigned {
		return v.u
	}
	return uint64(v.i)
}

func convertPair(a, b condNum) (condNum, condNum) {
	if a.unsigned || b.unsigned {
		return unsignedNum(a.asUint()), unsignedNum(b.asUint())
	}
	return a, b
}

type condTokKind uint8

const (
	condTokEOF condTokKind = iota
	condTokNumber
	condTokChar
	condTokIdent
	condTokOp
	condTokLParen
	condTokRParen
	condTokComma
	condTokQuestion
	condTokColon
)

type condToken struct {
	kind condTokKind
	text string
}

func isCondIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isCondIdentPart(c byte) bool {
	return isCondIdentStart(c) || (c >= '0' && c <= '9')
}

func tokenizeCond(s string) ([]condToken, bool) {
	var tokens []condToken
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\v' || c == '\f':
			i++
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				return nil, false
			}
			i += 2 + j + 2
		case c == '\'' || ((c == 'L' || c == 'u' || c == 'U') && i+1 < len(s) && s[i+1] == '\''):
			start := i
			if c != '\'' {
				i++
			}
			i++ // opening quote
			closed := false
			for i < len(s) {
				if s[i] == '\\' {
					if i+1 >= len(s) {
						return nil, false
					}
					i += 2
					continue
				}
				if s[i] == '\'' {
					i++
					closed = true
					break
				}
				if s[i] == '\n' {
					return nil, false
				}
				i++
			}
			if !closed {
				return nil, false
			}
			tokens = append(tokens, condToken{kind: condTokChar, text: s[start:i]})
		case c >= '0' && c <= '9':
			start := i
			for i < len(s) {
				d := s[i]
				if d == '_' || d == '.' || (d >= '0' && d <= '9') || (d >= 'a' && d <= 'z') || (d >= 'A' && d <= 'Z') {
					i++
					continue
				}
				break
			}
			tokens = append(tokens, condToken{kind: condTokNumber, text: s[start:i]})
		case isCondIdentStart(c):
			start := i
			i++
			for i < len(s) && isCondIdentPart(s[i]) {
				i++
			}
			tokens = append(tokens, condToken{kind: condTokIdent, text: s[start:i]})
		case c == '(':
			tokens = append(tokens, condToken{kind: condTokLParen, text: "("})
			i++
		case c == ')':
			tokens = append(tokens, condToken{kind: condTokRParen, text: ")"})
			i++
		case c == ',':
			tokens = append(tokens, condToken{kind: condTokComma, text: ","})
			i++
		case c == '?':
			tokens = append(tokens, condToken{kind: condTokQuestion, text: "?"})
			i++
		case c == ':':
			tokens = append(tokens, condToken{kind: condTokColon, text: ":"})
			i++
		default:
			if i+1 < len(s) {
				two := s[i : i+2]
				switch two {
				case "<<", ">>", "<=", ">=", "==", "!=", "&&", "||":
					tokens = append(tokens, condToken{kind: condTokOp, text: two})
					i += 2
					continue
				}
			}
			switch c {
			case '+', '-', '*', '/', '%', '&', '|', '^', '~', '!', '<', '>', '=':
				tokens = append(tokens, condToken{kind: condTokOp, text: string(c)})
				i++
			default:
				return nil, false
			}
		}
	}
	tokens = append(tokens, condToken{kind: condTokEOF})
	return tokens, true
}

// AST nodes.

type condNode interface{ isCondNode() }

type condNumNode struct{ num condNum }

func (*condNumNode) isCondNode() {}

type condIdentNode struct{ name string }

func (*condIdentNode) isCondNode() {}

type condCallNode struct {
	name string
	args []condNode
}

func (*condCallNode) isCondNode() {}

type condDefinedNode struct{ name string }

func (*condDefinedNode) isCondNode() {}

type condUnaryNode struct {
	op string
	x  condNode
}

func (*condUnaryNode) isCondNode() {}

type condBinaryNode struct {
	op   string
	l, r condNode
}

func (*condBinaryNode) isCondNode() {}

type condTernaryNode struct {
	c, t, f condNode
}

func (*condTernaryNode) isCondNode() {}

type condParser struct {
	tokens []condToken
	pos    int
}

func (p *condParser) peek() condToken {
	if p.pos >= len(p.tokens) {
		return condToken{kind: condTokEOF}
	}
	return p.tokens[p.pos]
}

func (p *condParser) next() condToken {
	t := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return t
}

func (p *condParser) parse() (condNode, bool) {
	if p.peek().kind == condTokEOF {
		return nil, false
	}
	node, ok := p.parseConditional()
	if !ok || p.peek().kind != condTokEOF {
		return nil, false
	}
	return node, true
}

func (p *condParser) parseConditional() (condNode, bool) {
	cond, ok := p.parseBinary(1)
	if !ok {
		return nil, false
	}
	if p.peek().kind != condTokQuestion {
		return cond, true
	}
	p.next()
	t, ok := p.parseConditional()
	if !ok {
		return nil, false
	}
	if p.peek().kind != condTokColon {
		return nil, false
	}
	p.next()
	f, ok := p.parseConditional()
	if !ok {
		return nil, false
	}
	return &condTernaryNode{c: cond, t: t, f: f}, true
}

func condBinaryPrecedence(op string) int {
	switch op {
	case "||":
		return 1
	case "&&":
		return 2
	case "|":
		return 3
	case "^":
		return 4
	case "&":
		return 5
	case "==", "!=":
		return 6
	case "<", "<=", ">", ">=":
		return 7
	case "<<", ">>":
		return 8
	case "+", "-":
		return 9
	case "*", "/", "%":
		return 10
	default:
		return 0
	}
}

func (p *condParser) parseBinary(minPrec int) (condNode, bool) {
	left, ok := p.parseUnary()
	if !ok {
		return nil, false
	}
	for {
		tok := p.peek()
		if tok.kind != condTokOp {
			return left, true
		}
		prec := condBinaryPrecedence(tok.text)
		if prec < minPrec {
			return left, true
		}
		p.next()
		right, ok := p.parseBinary(prec + 1)
		if !ok {
			return nil, false
		}
		left = &condBinaryNode{op: tok.text, l: left, r: right}
	}
}

func (p *condParser) parseUnary() (condNode, bool) {
	tok := p.peek()
	if tok.kind == condTokOp {
		switch tok.text {
		case "+", "-", "~", "!":
			p.next()
			x, ok := p.parseUnary()
			if !ok {
				return nil, false
			}
			return &condUnaryNode{op: tok.text, x: x}, true
		}
	}
	return p.parsePrimary()
}

func (p *condParser) parsePrimary() (condNode, bool) {
	tok := p.peek()
	switch tok.kind {
	case condTokNumber:
		p.next()
		num, ok := parseCondNumber(tok.text)
		if !ok {
			return nil, false
		}
		return &condNumNode{num: num}, true
	case condTokChar:
		p.next()
		num, ok := parseCondChar(tok.text)
		if !ok {
			return nil, false
		}
		return &condNumNode{num: num}, true
	case condTokIdent:
		p.next()
		if tok.text == "defined" {
			return p.parseDefined()
		}
		if p.peek().kind == condTokLParen {
			p.next()
			var args []condNode
			if p.peek().kind != condTokRParen {
				for {
					arg, ok := p.parseConditional()
					if !ok {
						return nil, false
					}
					args = append(args, arg)
					if p.peek().kind == condTokComma {
						p.next()
						continue
					}
					break
				}
			}
			if p.peek().kind != condTokRParen {
				return nil, false
			}
			p.next()
			return &condCallNode{name: tok.text, args: args}, true
		}
		return &condIdentNode{name: tok.text}, true
	case condTokLParen:
		p.next()
		node, ok := p.parseConditional()
		if !ok {
			return nil, false
		}
		if p.peek().kind != condTokRParen {
			return nil, false
		}
		p.next()
		return node, true
	default:
		return nil, false
	}
}

func (p *condParser) parseDefined() (condNode, bool) {
	if p.peek().kind == condTokLParen {
		p.next()
		tok := p.peek()
		if tok.kind != condTokIdent {
			return nil, false
		}
		p.next()
		if p.peek().kind != condTokRParen {
			return nil, false
		}
		p.next()
		return &condDefinedNode{name: tok.text}, true
	}
	tok := p.peek()
	if tok.kind != condTokIdent {
		return nil, false
	}
	p.next()
	return &condDefinedNode{name: tok.text}, true
}

func parseCondNumber(text string) (condNum, bool) {
	if text == "" {
		return condNum{}, false
	}
	base := 10
	digitsStart := 0
	unsignedSuffix := false
	switch {
	case strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X"):
		base = 16
		digitsStart = 2
	case strings.HasPrefix(text, "0b") || strings.HasPrefix(text, "0B"):
		base = 2
		digitsStart = 2
	case len(text) > 1 && text[0] == '0':
		base = 8
		digitsStart = 0
	}
	i := digitsStart
	for i < len(text) && isDigitForBase(text[i], base) {
		i++
	}
	if i == digitsStart {
		return condNum{}, false
	}
	digits := text[digitsStart:i]
	suffix := text[i:]
	if !validCondIntSuffix(suffix) {
		return condNum{}, false
	}
	unsignedSuffix = strings.ContainsAny(suffix, "uU")
	val, err := strconv.ParseUint(digits, base, 64)
	if err != nil {
		return condNum{}, false
	}
	if unsignedSuffix {
		return unsignedNum(val), true
	}
	if val <= math.MaxInt64 {
		return signedNum(int64(val)), true
	}
	if base == 10 {
		return condNum{}, false
	}
	return unsignedNum(val), true
}

func isDigitForBase(c byte, base int) bool {
	switch base {
	case 16:
		return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
	case 8:
		return c >= '0' && c <= '7'
	case 2:
		return c == '0' || c == '1'
	default:
		return c >= '0' && c <= '9'
	}
}

func validCondIntSuffix(suffix string) bool {
	if suffix == "" {
		return true
	}
	lower := strings.ToLower(suffix)
	switch lower {
	case "u", "l", "ul", "lu", "ll", "ull", "llu":
	default:
		return false
	}
	lChars := 0
	var firstL byte
	for i := 0; i < len(suffix); i++ {
		c := suffix[i]
		switch c {
		case 'u', 'U':
		case 'l', 'L':
			if lChars == 0 {
				firstL = c
			} else if c != firstL {
				return false
			}
			lChars++
		default:
			return false
		}
	}
	return lChars <= 2
}

func parseCondChar(text string) (condNum, bool) {
	if len(text) < 3 {
		return condNum{}, false
	}
	prefix := byte(0)
	s := text
	if s[0] == 'L' || s[0] == 'u' || s[0] == 'U' {
		prefix = s[0]
		s = s[1:]
	}
	if len(s) < 2 || s[0] != '\'' || s[len(s)-1] != '\'' {
		return condNum{}, false
	}
	inner := s[1 : len(s)-1]
	val, ok := decodeCondChar(inner)
	if !ok {
		return condNum{}, false
	}
	if prefix == 0 {
		return signedNum(int64(int8(byte(val)))), true
	}
	return signedNum(int64(val)), true
}

func decodeCondChar(inner string) (uint64, bool) {
	if inner == "" {
		return 0, false
	}
	var val uint64
	count := 0
	i := 0
	for i < len(inner) {
		var v uint64
		if inner[i] == '\\' {
			if i+1 >= len(inner) {
				return 0, false
			}
			c := inner[i+1]
			switch c {
			case 'n':
				v, i = 10, i+2
			case 't':
				v, i = 9, i+2
			case 'r':
				v, i = 13, i+2
			case 'a':
				v, i = 7, i+2
			case 'b':
				v, i = 8, i+2
			case 'f':
				v, i = 12, i+2
			case 'v':
				v, i = 11, i+2
			case '\\', '\'', '"', '?':
				v, i = uint64(c), i+2
			case 'x':
				j := i + 2
				start := j
				for j < len(inner) && isDigitForBase(inner[j], 16) {
					j++
				}
				if j == start {
					return 0, false
				}
				n, err := strconv.ParseUint(inner[start:j], 16, 64)
				if err != nil {
					return 0, false
				}
				v, i = n, j
			default:
				if c >= '0' && c <= '7' {
					j := i + 1
					for j < len(inner) && j < i+4 && inner[j] >= '0' && inner[j] <= '7' {
						j++
					}
					n, err := strconv.ParseUint(inner[i+1:j], 8, 64)
					if err != nil {
						return 0, false
					}
					v, i = n, j
				} else {
					return 0, false
				}
			}
		} else {
			r, size := utf8.DecodeRuneInString(inner[i:])
			if r == utf8.RuneError && size == 1 {
				v = uint64(inner[i])
				size = 1
			} else {
				v = uint64(r)
			}
			i += size
		}
		count++
		if count > 1 {
			return 0, false
		}
		val = v
	}
	if count != 1 {
		return 0, false
	}
	return val, true
}

type condCtx struct {
	env      CondEnv
	opts     CondOptions
	stack    []string
	stackSet map[string]bool
	memo     map[string]condNum
	memoOK   map[string]bool
	assumed  bool
}

func (c *condCtx) push(name string) {
	c.stack = append(c.stack, name)
	c.stackSet[name] = true
}

func (c *condCtx) pop(name string) {
	c.stack = c.stack[:len(c.stack)-1]
	delete(c.stackSet, name)
}

func (c *condCtx) evalNode(n condNode) condNum {
	switch x := n.(type) {
	case *condNumNode:
		return x.num
	case *condIdentNode:
		return c.evalIdent(x.name)
	case *condCallNode:
		return c.evalCall(x)
	case *condDefinedNode:
		return c.evalDefined(x.name)
	case *condUnaryNode:
		return c.evalUnary(x)
	case *condBinaryNode:
		return c.evalBinary(x)
	case *condTernaryNode:
		return c.evalTernary(x)
	default:
		return unknownNum()
	}
}

func (c *condCtx) evalDefined(name string) condNum {
	if isCondKeyword(name) {
		return boolNum(false)
	}
	switch c.env.CondDefined(name) {
	case CondDefined:
		return boolNum(true)
	case CondUndefined:
		return boolNum(false)
	}
	if isBuiltinCondMacro(name) {
		return boolNum(true)
	}
	if c.opts.AssumeUndefined {
		c.assumed = true
		return boolNum(false)
	}
	return unknownNum()
}

func (c *condCtx) evalIdent(name string) condNum {
	if c.stackSet[name] {
		return unknownNum()
	}
	if macro, ok := c.env.CondMacro(name); ok {
		if len(macro.Params) > 0 || macro.Variadic {
			// A function-like macro name not followed by arguments is not a
			// usable value in #if.
			return unknownNum()
		}
		if c.memoOK[name] {
			return c.memo[name]
		}
		if len(c.stack) >= condMaxDepth {
			return unknownNum()
		}
		body, ok := parseCondBody(macro.Body)
		if !ok {
			c.memoOK[name] = true
			c.memo[name] = unknownNum()
			return unknownNum()
		}
		c.push(name)
		res := c.evalNode(body)
		c.pop(name)
		c.memoOK[name] = true
		c.memo[name] = res
		return res
	}
	switch c.env.CondDefined(name) {
	case CondDefined:
		// Defined without a usable value.
		return unknownNum()
	case CondUndefined:
		return signedNum(0)
	}
	if c.opts.AssumeUndefined {
		c.assumed = true
		return signedNum(0)
	}
	return unknownNum()
}

func (c *condCtx) evalCall(call *condCallNode) condNum {
	if c.stackSet[call.name] {
		return unknownNum()
	}
	macro, ok := c.env.CondMacro(call.name)
	if !ok {
		return unknownNum()
	}
	if macro.Variadic || len(macro.Params) == 0 || len(call.args) != len(macro.Params) {
		return unknownNum()
	}
	if len(c.stack) >= condMaxDepth {
		return unknownNum()
	}
	body, ok := parseCondBody(macro.Body)
	if !ok {
		return unknownNum()
	}
	params := make(map[string]condNode, len(macro.Params))
	for i, name := range macro.Params {
		params[name] = call.args[i]
	}
	expanded := substituteCond(body, params)
	c.push(call.name)
	res := c.evalNode(expanded)
	c.pop(call.name)
	return res
}

func parseCondBody(body string) (condNode, bool) {
	tokens, ok := tokenizeCond(body)
	if !ok {
		return nil, false
	}
	p := condParser{tokens: tokens}
	return p.parse()
}

func substituteCond(n condNode, params map[string]condNode) condNode {
	switch x := n.(type) {
	case *condIdentNode:
		if rep, ok := params[x.name]; ok {
			return rep
		}
		return x
	case *condCallNode:
		args := make([]condNode, len(x.args))
		for i, a := range x.args {
			args[i] = substituteCond(a, params)
		}
		return &condCallNode{name: x.name, args: args}
	case *condUnaryNode:
		return &condUnaryNode{op: x.op, x: substituteCond(x.x, params)}
	case *condBinaryNode:
		return &condBinaryNode{op: x.op, l: substituteCond(x.l, params), r: substituteCond(x.r, params)}
	case *condTernaryNode:
		return &condTernaryNode{c: substituteCond(x.c, params), t: substituteCond(x.t, params), f: substituteCond(x.f, params)}
	default:
		return n
	}
}

func (c *condCtx) evalUnary(x *condUnaryNode) condNum {
	v := c.evalNode(x.x)
	if !v.known {
		return unknownNum()
	}
	switch x.op {
	case "+":
		return v
	case "-":
		if v.unsigned {
			return unsignedNum(0 - v.u)
		}
		if v.i == math.MinInt64 {
			return unknownNum()
		}
		return signedNum(-v.i)
	case "~":
		if v.unsigned {
			return unsignedNum(^v.u)
		}
		return signedNum(^v.i)
	case "!":
		return boolNum(!v.truth())
	default:
		return unknownNum()
	}
}

func (c *condCtx) evalBinary(x *condBinaryNode) condNum {
	switch x.op {
	case "&&":
		l := c.evalNode(x.l)
		if l.known && !l.truth() {
			return signedNum(0)
		}
		r := c.evalNode(x.r)
		if r.known && !r.truth() {
			return signedNum(0)
		}
		if l.known && l.truth() && r.known && r.truth() {
			return signedNum(1)
		}
		return unknownNum()
	case "||":
		l := c.evalNode(x.l)
		if l.known && l.truth() {
			return signedNum(1)
		}
		r := c.evalNode(x.r)
		if r.known && r.truth() {
			return signedNum(1)
		}
		if l.known && !l.truth() && r.known && !r.truth() {
			return signedNum(0)
		}
		return unknownNum()
	}
	l := c.evalNode(x.l)
	r := c.evalNode(x.r)
	if !l.known || !r.known {
		return unknownNum()
	}
	switch x.op {
	case "+", "-", "*", "/", "%":
		return condArith(x.op, l, r)
	case "<<", ">>":
		return condShift(x.op, l, r)
	case "&", "|", "^":
		al, ar := convertPair(l, r)
		switch x.op {
		case "&":
			if al.unsigned {
				return unsignedNum(al.u & ar.u)
			}
			return signedNum(al.i & ar.i)
		case "|":
			if al.unsigned {
				return unsignedNum(al.u | ar.u)
			}
			return signedNum(al.i | ar.i)
		default:
			if al.unsigned {
				return unsignedNum(al.u ^ ar.u)
			}
			return signedNum(al.i ^ ar.i)
		}
	case "==", "!=", "<", "<=", ">", ">=":
		al, ar := convertPair(l, r)
		var cmp int
		if al.unsigned {
			switch {
			case al.u < ar.u:
				cmp = -1
			case al.u > ar.u:
				cmp = 1
			}
		} else {
			switch {
			case al.i < ar.i:
				cmp = -1
			case al.i > ar.i:
				cmp = 1
			}
		}
		switch x.op {
		case "==":
			return boolNum(cmp == 0)
		case "!=":
			return boolNum(cmp != 0)
		case "<":
			return boolNum(cmp < 0)
		case "<=":
			return boolNum(cmp <= 0)
		case ">":
			return boolNum(cmp > 0)
		default:
			return boolNum(cmp >= 0)
		}
	default:
		return unknownNum()
	}
}

func condArith(op string, l, r condNum) condNum {
	al, ar := convertPair(l, r)
	if al.unsigned {
		switch op {
		case "+":
			return unsignedNum(al.u + ar.u)
		case "-":
			return unsignedNum(al.u - ar.u)
		case "*":
			return unsignedNum(al.u * ar.u)
		case "/":
			if ar.u == 0 {
				return unknownNum()
			}
			return unsignedNum(al.u / ar.u)
		case "%":
			if ar.u == 0 {
				return unknownNum()
			}
			return unsignedNum(al.u % ar.u)
		}
		return unknownNum()
	}
	switch op {
	case "+":
		if (ar.i > 0 && al.i > math.MaxInt64-ar.i) || (ar.i < 0 && al.i < math.MinInt64-ar.i) {
			return unknownNum()
		}
		return signedNum(al.i + ar.i)
	case "-":
		if (ar.i < 0 && al.i > math.MaxInt64+ar.i) || (ar.i > 0 && al.i < math.MinInt64+ar.i) {
			return unknownNum()
		}
		return signedNum(al.i - ar.i)
	case "*":
		if (al.i == math.MinInt64 && ar.i == -1) || (ar.i == math.MinInt64 && al.i == -1) {
			return unknownNum()
		}
		if al.i == 0 || ar.i == 0 {
			return signedNum(0)
		}
		res := al.i * ar.i
		if res/ar.i != al.i {
			return unknownNum()
		}
		return signedNum(res)
	case "/":
		if ar.i == 0 {
			return unknownNum()
		}
		if al.i == math.MinInt64 && ar.i == -1 {
			return unknownNum()
		}
		return signedNum(al.i / ar.i)
	case "%":
		if ar.i == 0 {
			return unknownNum()
		}
		if al.i == math.MinInt64 && ar.i == -1 {
			return unknownNum()
		}
		return signedNum(al.i % ar.i)
	default:
		return unknownNum()
	}
}

func condShift(op string, l, r condNum) condNum {
	var count uint64
	if r.unsigned {
		count = r.u
	} else {
		if r.i < 0 {
			return unknownNum()
		}
		count = uint64(r.i)
	}
	if count >= condMaxShift {
		return unknownNum()
	}
	if l.unsigned {
		if op == "<<" {
			return unsignedNum(l.u << count)
		}
		return unsignedNum(l.u >> count)
	}
	if l.i < 0 {
		return unknownNum()
	}
	if op == "<<" {
		if count > 0 && l.i > (math.MaxInt64>>count) {
			return unknownNum()
		}
		return signedNum(l.i << count)
	}
	return signedNum(l.i >> count)
}

func (c *condCtx) evalTernary(x *condTernaryNode) condNum {
	cv := c.evalNode(x.c)
	if cv.known {
		if cv.truth() {
			tv := c.evalNode(x.t)
			if !tv.known {
				return unknownNum()
			}
			if fu, ok := condStaticUnsigned(x.f); ok && fu && !tv.unsigned {
				tv = unsignedNum(tv.asUint())
			}
			return tv
		}
		fv := c.evalNode(x.f)
		if !fv.known {
			return unknownNum()
		}
		if tu, ok := condStaticUnsigned(x.t); ok && tu && !fv.unsigned {
			fv = unsignedNum(fv.asUint())
		}
		return fv
	}
	tv := c.evalNode(x.t)
	fv := c.evalNode(x.f)
	if !tv.known || !fv.known {
		return unknownNum()
	}
	al, ar := convertPair(tv, fv)
	if al.unsigned {
		if al.u == ar.u {
			return al
		}
		return unknownNum()
	}
	if al.i == ar.i {
		return al
	}
	return unknownNum()
}

// condStaticUnsigned determines the signedness of a node without evaluating
// it, so ternary usual arithmetic conversions do not force evaluation of the
// untaken branch.
func condStaticUnsigned(n condNode) (unsigned bool, ok bool) {
	switch x := n.(type) {
	case *condNumNode:
		return x.num.unsigned, x.num.known
	case *condUnaryNode:
		if x.op == "!" {
			return false, true
		}
		return condStaticUnsigned(x.x)
	case *condBinaryNode:
		switch x.op {
		case "==", "!=", "<", "<=", ">", ">=", "&&", "||":
			return false, true
		case "<<", ">>":
			return condStaticUnsigned(x.l)
		default:
			lu, lok := condStaticUnsigned(x.l)
			ru, rok := condStaticUnsigned(x.r)
			if !lok || !rok {
				return false, false
			}
			return lu || ru, true
		}
	case *condTernaryNode:
		tu, tok := condStaticUnsigned(x.t)
		fu, fok := condStaticUnsigned(x.f)
		if !tok || !fok {
			return false, false
		}
		return tu || fu, true
	default:
		return false, false
	}
}

func isBuiltinCondMacro(name string) bool {
	switch name {
	case "__has_include", "__has_include_next", "__has_attribute", "__has_builtin",
		"__has_feature", "__has_extension", "__has_warning", "__has_cpp_attribute",
		"__has_c_attribute", "__has_embed":
		return true
	default:
		return false
	}
}

func isCondKeyword(name string) bool {
	switch name {
	case "auto", "break", "case", "char", "const", "continue", "default", "do",
		"double", "else", "enum", "extern", "float", "for", "goto", "if",
		"inline", "int", "long", "register", "restrict", "return", "short",
		"signed", "sizeof", "static", "struct", "switch", "typedef", "union",
		"unsigned", "void", "volatile", "while", "_Bool", "_Complex",
		"_Imaginary", "_Alignas", "_Alignof", "_Atomic", "_Generic",
		"_Noreturn", "_Static_assert", "_Thread_local", "bool", "true", "false",
		"class", "namespace", "template", "typename", "using", "public",
		"private", "protected", "virtual", "override", "final", "new", "delete",
		"this", "operator", "friend", "explicit", "mutable", "constexpr",
		"consteval", "constinit", "noexcept", "decltype", "nullptr", "static_assert",
		"try", "catch", "throw", "typeid", "dynamic_cast", "static_cast",
		"reinterpret_cast", "const_cast", "wchar_t", "char8_t", "char16_t", "char32_t":
		return true
	default:
		return false
	}
}
