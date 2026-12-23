package macroexpand

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Default resource limits. They protect against pathological input; hide sets,
// not these limits, are what terminate recursive macros.
const (
	// DefaultMaxDepth is the maximum number of simultaneously active macro
	// expansion layers.
	DefaultMaxDepth = 64
	// DefaultMaxSteps is the maximum number of macro expansions in one call.
	DefaultMaxSteps = 512
	// DefaultMaxTokens is the maximum number of tokens in one result.
	DefaultMaxTokens = 2048
	// DefaultMaxBodyBytes is the maximum macro body size accepted.
	DefaultMaxBodyBytes = 64 << 10
	// DefaultMaxArgBytes is the maximum total size of invocation arguments.
	DefaultMaxArgBytes = 64 << 10
	// DefaultMaxArgs is the maximum number of invocation arguments.
	DefaultMaxArgs = 64
	// DefaultMaxParams is the maximum number of parameters in a definition.
	DefaultMaxParams = 64
	// DefaultTimeBudget is the soft time budget of one expansion.
	DefaultTimeBudget = 10 * time.Millisecond
)

// Definition is a macro definition the expander can expand.
//
// FunctionLike distinguishes "#define F" (object-like, FunctionLike false)
// from "#define F()" (function-like with zero parameters, FunctionLike true),
// which model.Macro cannot represent by itself.
type Definition struct {
	// Name is the macro name. ExpandInvocation uses it as the invocation name;
	// Expand uses the identifier spelling from its input instead.
	Name string
	// Body is the replacement list. Comments and line continuations are
	// accepted and treated as whitespace.
	Body string
	// Params lists ordinary parameter names in order. It must be empty for an
	// object-like definition.
	Params []string
	// Variadic reports a variadic definition. Such definitions are rejected at
	// expansion time instead of being treated as ordinary macros.
	Variadic bool
	// FunctionLike reports whether the definition is function-like, including
	// zero-parameter function macros. It is never inferred from Params.
	FunctionLike bool
}

// Resolver returns the definition visible for a macro name.
//
// It must return (Definition{}, false) when no definition is visible. The
// expander never guesses or searches for definitions. A resolver should return
// the same definition for a name for the duration of one expansion.
type Resolver interface {
	Resolve(name string) (Definition, bool)
}

// ResolverFunc adapts a function to Resolver.
type ResolverFunc func(name string) (Definition, bool)

// Resolve calls f. A nil ResolverFunc resolves nothing.
func (f ResolverFunc) Resolve(name string) (Definition, bool) {
	if f == nil {
		return Definition{}, false
	}
	return f(name)
}

// Options bounds one expansion. A non-positive field selects the corresponding
// Default constant. To disable the time budget in tests, set TimeBudget to a
// very large duration.
type Options struct {
	MaxDepth     int
	MaxSteps     int
	MaxTokens    int
	MaxBodyBytes int
	MaxArgBytes  int
	MaxArgs      int
	MaxParams    int
	TimeBudget   time.Duration
}

// DefaultOptions returns the default resource limits.
func DefaultOptions() Options {
	return Options{
		MaxDepth:     DefaultMaxDepth,
		MaxSteps:     DefaultMaxSteps,
		MaxTokens:    DefaultMaxTokens,
		MaxBodyBytes: DefaultMaxBodyBytes,
		MaxArgBytes:  DefaultMaxArgBytes,
		MaxArgs:      DefaultMaxArgs,
		MaxParams:    DefaultMaxParams,
		TimeBudget:   DefaultTimeBudget,
	}
}

func (o Options) normalized() Options {
	if o.MaxDepth <= 0 {
		o.MaxDepth = DefaultMaxDepth
	}
	if o.MaxSteps <= 0 {
		o.MaxSteps = DefaultMaxSteps
	}
	if o.MaxTokens <= 0 {
		o.MaxTokens = DefaultMaxTokens
	}
	if o.MaxBodyBytes <= 0 {
		o.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if o.MaxArgBytes <= 0 {
		o.MaxArgBytes = DefaultMaxArgBytes
	}
	if o.MaxArgs <= 0 {
		o.MaxArgs = DefaultMaxArgs
	}
	if o.MaxParams <= 0 {
		o.MaxParams = DefaultMaxParams
	}
	if o.TimeBudget <= 0 {
		o.TimeBudget = DefaultTimeBudget
	}
	return o
}

// Status reports how an expansion ended.
type Status uint8

const (
	// StatusComplete means the visible input was expanded without hitting a
	// resource cap.
	StatusComplete Status = iota
	// StatusPartial means a resource cap or context cancellation interrupted
	// expansion. Tokens is the safe prefix produced before that event; Reason
	// names the cap or the cancellation.
	StatusPartial
	// StatusUnavailable means the definition is unsupported or invalid, for
	// example a variadic macro, an argument count mismatch or an invalid token
	// paste. Tokens is the safe prefix produced before the failure.
	StatusUnavailable
)

// String returns a short name for the status.
func (s Status) String() string {
	switch s {
	case StatusComplete:
		return "complete"
	case StatusPartial:
		return "partial"
	case StatusUnavailable:
		return "unavailable"
	default:
		return "unknown"
	}
}

// Result is the outcome of an expansion.
type Result struct {
	// Tokens is the expanded token sequence. For StatusPartial and
	// StatusUnavailable it is the safe prefix produced before the cap or
	// failure. Hide sets are stripped from these tokens.
	Tokens []Token
	// Text is Render(Tokens), the safe rendered form of Tokens.
	Text string
	// Status reports how expansion ended.
	Status Status
	// Reason is empty for StatusComplete and otherwise explains the cap or the
	// unsupported construct.
	Reason string
	// Truncated is true when Tokens is a prefix cut short by a resource cap or
	// a cancelled context. It is true exactly when Status is StatusPartial.
	Truncated bool
	// Steps counts macro expansions that were started, including expansions
	// inside argument prescans.
	Steps int
	// Depth is the greatest macro expansion nesting depth reached.
	Depth int
}

// Expand expands a preprocessing token sequence.
//
// Object-like and function-like macros are expanded recursively using hide
// sets. A function-like macro name is invoked only when the next preprocessing
// token is "(". A nil resolver expands only the tokens that are not macro
// names. Definitions are obtained fresh from resolver whenever a name is
// expanded.
//
// The returned error is non-nil only when ctx is cancelled or its deadline is
// exceeded. In that case Result holds the safe prefix produced so far and
// Status is StatusPartial; callers must not treat the error as a semantic
// unknown. Resource caps and unsupported constructs are reported through
// Result with a nil error. Results are deterministic unless the soft time
// budget is reached, which depends on elapsed time.
func Expand(ctx context.Context, input string, resolver Resolver, opts Options) (Result, error) {
	return expandWithClock(ctx, input, resolver, opts, time.Now)
}

// ExpandInvocation expands a use of def with the supplied raw argument texts.
//
// For an object-like definition it expands the macro name alone; args must be
// empty. For a function-like definition it builds "<name>(<arg>,...)" and
// expands that invocation. Each element of args is tokenized, so it may
// contain comments, literals and nested parentheses. An element must not
// contain a top-level comma, because commas separate arguments. The definition
// is supplied to the expander under def.Name, shadowing any resolver entry of
// the same name; other macro names are resolved normally.
//
// A definition with an empty or non-identifier Name returns StatusUnavailable.
func ExpandInvocation(ctx context.Context, def Definition, args []string, resolver Resolver, opts Options) (Result, error) {
	if def.Name == "" {
		return Result{Status: StatusUnavailable, Reason: "macro definition has an empty name"}, nil
	}
	if !isIdentifier(def.Name) {
		return Result{Status: StatusUnavailable, Reason: fmt.Sprintf("macro name %q is not an identifier", def.Name)}, nil
	}
	if !def.FunctionLike && len(args) > 0 {
		return Result{Status: StatusUnavailable, Reason: fmt.Sprintf("object-like macro %s takes no arguments", def.Name)}, nil
	}
	var b strings.Builder
	b.WriteString(def.Name)
	if def.FunctionLike {
		b.WriteByte('(')
		for i, arg := range args {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(arg)
		}
		b.WriteByte(')')
	}
	r := invocationResolver{def: def, next: resolver}
	return Expand(ctx, b.String(), r, opts)
}

type invocationResolver struct {
	def  Definition
	next Resolver
}

func (r invocationResolver) Resolve(name string) (Definition, bool) {
	if name == r.def.Name {
		return r.def, true
	}
	if r.next == nil {
		return Definition{}, false
	}
	return r.next.Resolve(name)
}

func expandWithClock(ctx context.Context, input string, resolver Resolver, opts Options, now func() time.Time) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Result{Status: StatusPartial, Truncated: true, Reason: err.Error()}, err
	}
	e := newExpander(ctx, resolver, opts, now)
	out, err := e.expandSequence(Tokenize(input), 0)
	res := e.result(out, err)
	if err != nil {
		var stop *stopError
		if errors.As(err, &stop) {
			return res, nil
		}
	}
	return res, err
}

func newExpander(ctx context.Context, resolver Resolver, opts Options, now func() time.Time) *expander {
	if now == nil {
		now = time.Now
	}
	opts = opts.normalized()
	start := now()
	return &expander{
		ctx:      ctx,
		resolver: resolver,
		opts:     opts,
		now:      now,
		deadline: start.Add(opts.TimeBudget),
	}
}

type expander struct {
	ctx      context.Context
	resolver Resolver
	opts     Options
	names    nameInterner
	sets     hideSets
	steps    int
	maxDepth int
	now      func() time.Time
	deadline time.Time
	ticks    int
}

type stopError struct {
	status Status
	reason string
}

func (s *stopError) Error() string { return s.reason }

func (e *expander) result(out []Token, err error) Result {
	res := Result{Tokens: stripHides(out), Steps: e.steps, Depth: e.maxDepth}
	res.Text = Render(res.Tokens)
	if err == nil {
		res.Status = StatusComplete
		return res
	}
	var stop *stopError
	if errors.As(err, &stop) {
		res.Status = stop.status
		res.Reason = stop.reason
		res.Truncated = stop.status == StatusPartial
		return res
	}
	res.Status = StatusPartial
	res.Truncated = true
	res.Reason = "context canceled during expansion"
	if ctxErr := e.ctx.Err(); ctxErr != nil {
		res.Reason = ctxErr.Error()
	}
	return res
}

func stripHides(tokens []Token) []Token {
	for i := range tokens {
		tokens[i].hide = nil
		tokens[i].pasteOp = false
	}
	return tokens
}

func (e *expander) check() error {
	e.ticks++
	if e.ticks%64 != 1 {
		return nil
	}
	if err := e.ctx.Err(); err != nil {
		return err
	}
	if !e.now().Before(e.deadline) {
		return &stopError{
			status: StatusPartial,
			reason: fmt.Sprintf("expansion time budget (%s) exceeded", e.opts.TimeBudget),
		}
	}
	return nil
}

func (e *expander) resolve(name string) (Definition, bool) {
	if e.resolver == nil {
		return Definition{}, false
	}
	return e.resolver.Resolve(name)
}

func (e *expander) hidden(tok Token, name string) bool {
	if tok.hide == nil {
		return false
	}
	id, ok := e.names.lookup(name)
	if !ok {
		return false
	}
	return tok.hide.contains(id)
}

func (e *expander) depthExceeded(depth int) error {
	if depth+1 > e.opts.MaxDepth {
		return &stopError{
			status: StatusPartial,
			reason: fmt.Sprintf("expansion depth limit (%d) reached", e.opts.MaxDepth),
		}
	}
	return nil
}

func (e *expander) stepsExceeded() error {
	if e.steps >= e.opts.MaxSteps {
		return &stopError{
			status: StatusPartial,
			reason: fmt.Sprintf("expansion step limit (%d) reached", e.opts.MaxSteps),
		}
	}
	return nil
}

func (e *expander) argCountExceeded() error {
	return &stopError{
		status: StatusPartial,
		reason: fmt.Sprintf("argument count limit (%d) reached", e.opts.MaxArgs),
	}
}

func (e *expander) argBytesExceeded() error {
	return &stopError{
		status: StatusPartial,
		reason: fmt.Sprintf("argument total exceeds %d-byte limit", e.opts.MaxArgBytes),
	}
}

func (e *expander) rejectVariadic(def Definition) error {
	if def.Variadic {
		return variadicUnsupported("variadic parameter list")
	}
	for _, p := range def.Params {
		if p == "__VA_ARGS__" || p == "__VA_OPT__" {
			return variadicUnsupported(p)
		}
		if strings.Contains(p, "...") {
			return variadicUnsupported("named variadic parameter " + p)
		}
	}
	return nil
}

func variadicUnsupported(feature string) error {
	reason := "variadic macros are not supported"
	if feature != "" {
		reason = "unsupported variadic feature " + feature + ": variadic macros are not supported"
	}
	return &stopError{status: StatusUnavailable, reason: reason}
}

type preparedDef struct {
	name         string
	body         []Token
	params       []string
	paramIndex   map[string]int
	functionLike bool
}

func (e *expander) prepareDefinition(def Definition, name string) (*preparedDef, error) {
	if len(def.Body) > e.opts.MaxBodyBytes {
		return nil, &stopError{
			status: StatusPartial,
			reason: fmt.Sprintf("macro body exceeds %d-byte limit", e.opts.MaxBodyBytes),
		}
	}
	if len(def.Params) > e.opts.MaxParams {
		return nil, &stopError{
			status: StatusPartial,
			reason: fmt.Sprintf("parameter count limit (%d) reached", e.opts.MaxParams),
		}
	}
	if !def.FunctionLike && len(def.Params) > 0 {
		return nil, &stopError{
			status: StatusUnavailable,
			reason: fmt.Sprintf("object-like macro %s has parameters", name),
		}
	}
	params := append([]string(nil), def.Params...)
	var index map[string]int
	if def.FunctionLike {
		index = make(map[string]int, len(params))
		for i, p := range params {
			if !isIdentifier(p) {
				return nil, &stopError{
					status: StatusUnavailable,
					reason: fmt.Sprintf("parameter %q of macro %s is not an identifier", p, name),
				}
			}
			if _, dup := index[p]; dup {
				return nil, &stopError{
					status: StatusUnavailable,
					reason: fmt.Sprintf("duplicate parameter %s in macro %s", p, name),
				}
			}
			index[p] = i
		}
	}
	body := Tokenize(def.Body)
	for _, t := range body {
		if t.Kind == KindIdent && (t.Text == "__VA_ARGS__" || t.Text == "__VA_OPT__") {
			return nil, variadicUnsupported(t.Text)
		}
	}
	prep := &preparedDef{
		name:         name,
		body:         body,
		params:       params,
		paramIndex:   index,
		functionLike: def.FunctionLike,
	}
	if err := validateOperators(prep); err != nil {
		return nil, err
	}
	return prep, nil
}

// validateOperators checks the static # and ## constraints of C11 6.10.3.2 and
// 6.10.3.3. A # is an operator only in a function-like macro; in an object-like
// macro it is an ordinary token and may itself be pasted by ##.
func validateOperators(p *preparedDef) error {
	body := p.body
	for i, t := range body {
		if t.Kind != KindPunct {
			continue
		}
		if t.Text == "##" {
			if i == 0 || i == len(body)-1 {
				return &stopError{
					status: StatusUnavailable,
					reason: fmt.Sprintf("macro %s: ## must not appear at the start or end of a replacement list", p.name),
				}
			}
			prev := body[i-1]
			next := body[i+1]
			if prev.Kind == KindPunct && prev.Text == "##" || next.Kind == KindPunct && next.Text == "##" {
				return &stopError{
					status: StatusUnavailable,
					reason: fmt.Sprintf("macro %s: consecutive ## operators are not allowed", p.name),
				}
			}
			continue
		}
		if t.Text != "#" {
			continue
		}
		if !p.functionLike {
			continue
		}
		if i+1 >= len(body) || body[i+1].Kind != KindIdent {
			return &stopError{
				status: StatusUnavailable,
				reason: fmt.Sprintf("macro %s: # must be followed by a parameter", p.name),
			}
		}
		if _, ok := p.paramIndex[body[i+1].Text]; !ok {
			return &stopError{
				status: StatusUnavailable,
				reason: fmt.Sprintf("macro %s: # must be followed by a parameter, not %q", p.name, body[i+1].Text),
			}
		}
	}
	return nil
}

type segment struct {
	tokens []Token
	depth  int
}

type sequence struct {
	e       *expander
	stack   []segment
	pending int
	out     []Token
}

func (s *sequence) push(tokens []Token, depth int) error {
	if len(tokens) == 0 {
		return nil
	}
	limit := s.e.opts.MaxTokens * 4
	if s.pending+len(tokens) > limit {
		return &stopError{
			status: StatusPartial,
			reason: fmt.Sprintf("worklist token limit (%d) reached", limit),
		}
	}
	s.stack = append(s.stack, segment{tokens: tokens, depth: depth})
	s.pending += len(tokens)
	return nil
}

func (s *sequence) pop() (Token, int, bool) {
	for len(s.stack) > 0 {
		top := &s.stack[len(s.stack)-1]
		if len(top.tokens) == 0 {
			s.stack = s.stack[:len(s.stack)-1]
			continue
		}
		tok := top.tokens[0]
		depth := top.depth
		top.tokens = top.tokens[1:]
		s.pending--
		return tok, depth, true
	}
	return Token{}, 0, false
}

func (s *sequence) peek() (Token, int, bool) {
	for len(s.stack) > 0 {
		top := &s.stack[len(s.stack)-1]
		if len(top.tokens) == 0 {
			s.stack = s.stack[:len(s.stack)-1]
			continue
		}
		return top.tokens[0], top.depth, true
	}
	return Token{}, 0, false
}

func (s *sequence) emit(tok Token) error {
	if len(s.out) >= s.e.opts.MaxTokens {
		return &stopError{
			status: StatusPartial,
			reason: fmt.Sprintf("output token limit (%d) reached", s.e.opts.MaxTokens),
		}
	}
	s.out = append(s.out, tok)
	return nil
}

func (e *expander) expandSequence(tokens []Token, baseDepth int) ([]Token, error) {
	s := &sequence{e: e}
	if len(tokens) > 0 {
		if err := s.push(tokens, baseDepth); err != nil {
			return nil, err
		}
	}
	for {
		if err := e.check(); err != nil {
			return s.out, err
		}
		tok, depth, ok := s.pop()
		if !ok {
			return s.out, nil
		}
		if tok.Kind != KindIdent {
			if err := s.emit(tok); err != nil {
				return s.out, err
			}
			continue
		}
		if e.hidden(tok, tok.Text) {
			if err := s.emit(tok); err != nil {
				return s.out, err
			}
			continue
		}
		def, found := e.resolve(tok.Text)
		if !found {
			if err := s.emit(tok); err != nil {
				return s.out, err
			}
			continue
		}
		if def.FunctionLike {
			if err := e.expandFunction(s, tok, depth, def); err != nil {
				return s.out, err
			}
			continue
		}
		if err := e.expandObject(s, tok, depth, def); err != nil {
			return s.out, err
		}
	}
}

func (e *expander) expandObject(s *sequence, nameTok Token, depth int, def Definition) error {
	if err := e.rejectVariadic(def); err != nil {
		return err
	}
	if err := e.depthExceeded(depth); err != nil {
		return err
	}
	if err := e.stepsExceeded(); err != nil {
		return err
	}
	name := nameTok.Text
	prep, err := e.prepareDefinition(def, name)
	if err != nil {
		return err
	}
	next := depth + 1
	e.steps++
	if next > e.maxDepth {
		e.maxDepth = next
	}
	hs := e.sets.add(nameTok.hide, e.names.intern(name))
	repl, err := e.substitute(prep, nameTok, nil, next, hs)
	if err != nil {
		return err
	}
	if len(repl) > 0 {
		repl[0].Space = nameTok.Space
	}
	return s.push(repl, next)
}

func (e *expander) expandFunction(s *sequence, nameTok Token, depth int, def Definition) error {
	next, _, ok := s.peek()
	if !ok || next.Kind != KindPunct || next.Text != "(" {
		return s.emit(nameTok)
	}
	if err := e.rejectVariadic(def); err != nil {
		return err
	}
	if err := e.depthExceeded(depth); err != nil {
		return err
	}
	if err := e.stepsExceeded(); err != nil {
		return err
	}
	name := nameTok.Text
	prep, err := e.prepareDefinition(def, name)
	if err != nil {
		return err
	}
	open, _, ok := s.pop()
	if !ok || open.Kind != KindPunct || open.Text != "(" {
		return &stopError{status: StatusUnavailable, reason: fmt.Sprintf("macro %s: missing invocation parenthesis", name)}
	}
	rawArgs, emptyInvocation, rparen, err := e.collectArgs(s, name)
	if err != nil {
		return err
	}
	args := rawArgs
	if emptyInvocation {
		if len(prep.params) == 0 {
			args = nil
		} else {
			args = make([]argState, 1)
		}
	}
	if len(args) != len(prep.params) {
		return &stopError{
			status: StatusUnavailable,
			reason: fmt.Sprintf("macro %s expects %d argument(s), invocation has %d", name, len(prep.params), len(args)),
		}
	}
	nextDepth := depth + 1
	e.steps++
	if nextDepth > e.maxDepth {
		e.maxDepth = nextDepth
	}
	hs := e.sets.add(e.sets.intersect(nameTok.hide, rparen.hide), e.names.intern(name))
	repl, err := e.substitute(prep, nameTok, args, nextDepth, hs)
	if err != nil {
		return err
	}
	if len(repl) > 0 {
		repl[0].Space = nameTok.Space
	}
	return s.push(repl, nextDepth)
}

type argState struct {
	raw          []Token
	expanded     []Token
	expandedDone bool
}

func (e *expander) collectArgs(s *sequence, macroName string) ([]argState, bool, Token, error) {
	var (
		args     []argState
		cur      []Token
		nested   int
		anyToken bool
		argBytes int
	)
	for {
		if err := e.check(); err != nil {
			return nil, false, Token{}, err
		}
		tok, _, ok := s.pop()
		if !ok {
			return nil, false, Token{}, &stopError{
				status: StatusUnavailable,
				reason: "unterminated invocation of macro " + macroName,
			}
		}
		if tok.Kind == KindPunct {
			switch tok.Text {
			case "(":
				nested++
				cur = append(cur, tok)
				anyToken = true
				argBytes += len(tok.Text)
				if argBytes > e.opts.MaxArgBytes {
					return nil, false, Token{}, e.argBytesExceeded()
				}
				continue
			case ")":
				if nested > 0 {
					nested--
					cur = append(cur, tok)
					anyToken = true
					argBytes += len(tok.Text)
					if argBytes > e.opts.MaxArgBytes {
						return nil, false, Token{}, e.argBytesExceeded()
					}
					continue
				}
				if !anyToken {
					return nil, true, tok, nil
				}
				args = append(args, argState{raw: cur})
				if len(args) > e.opts.MaxArgs {
					return nil, false, Token{}, e.argCountExceeded()
				}
				return args, false, tok, nil
			case ",":
				if nested > 0 {
					cur = append(cur, tok)
					anyToken = true
					argBytes += len(tok.Text)
					if argBytes > e.opts.MaxArgBytes {
						return nil, false, Token{}, e.argBytesExceeded()
					}
					continue
				}
				if len(args)+2 > e.opts.MaxArgs {
					return nil, false, Token{}, e.argCountExceeded()
				}
				args = append(args, argState{raw: cur})
				cur = nil
				anyToken = true
				continue
			}
		}
		cur = append(cur, tok)
		anyToken = true
		argBytes += len(tok.Text)
		if argBytes > e.opts.MaxArgBytes {
			return nil, false, Token{}, e.argBytesExceeded()
		}
	}
}
