package extract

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
