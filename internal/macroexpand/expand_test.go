package macroexpand

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func objectMacro(name, body string) Definition {
	return Definition{Name: name, Body: body}
}

func functionMacro(name, body string, params ...string) Definition {
	return Definition{Name: name, Body: body, Params: params, FunctionLike: true}
}

func variadicMacro(name, body string, params ...string) Definition {
	return Definition{
		Name:         name,
		Body:         body,
		Params:       params,
		Variadic:     true,
		FunctionLike: true,
	}
}

func resolverFor(defs ...Definition) Resolver {
	m := make(map[string]Definition, len(defs))
	for _, d := range defs {
		m[d.Name] = d
	}
	return ResolverFunc(func(name string) (Definition, bool) {
		d, ok := m[name]
		return d, ok
	})
}

func deterministicOptions() Options {
	opts := DefaultOptions()
	opts.TimeBudget = time.Hour
	return opts
}

type expandCase struct {
	name       string
	defs       []Definition
	input      string
	opts       *Options
	clock      func() time.Time
	status     Status
	wantText   string
	wantReason string
	wantSteps  int
	wantDepth  int
}

func runExpandCase(t *testing.T, tc expandCase) {
	t.Helper()
	opts := deterministicOptions()
	if tc.opts != nil {
		opts = *tc.opts
	}
	resolver := resolverFor(tc.defs...)
	var (
		res Result
		err error
	)
	if tc.clock != nil {
		res, err = expandWithClock(context.Background(), tc.input, resolver, opts, tc.clock)
	} else {
		res, err = Expand(context.Background(), tc.input, resolver, opts)
	}
	if err != nil {
		t.Fatalf("Expand returned error: %v", err)
	}
	if res.Status != tc.status {
		t.Fatalf("status = %s, want %s (reason %q)", res.Status, tc.status, res.Reason)
	}
	if res.Text != tc.wantText {
		t.Fatalf("text = %q, want %q", res.Text, tc.wantText)
	}
	if got, want := res.Tokens, Tokenize(tc.wantText); !sameTokens(got, want) {
		t.Fatalf("tokens = %s, want %s", tokenSignatureList(got), tokenSignatureList(want))
	}
	if tc.status == StatusComplete {
		if res.Reason != "" {
			t.Fatalf("complete result has reason %q", res.Reason)
		}
		if res.Truncated {
			t.Fatalf("complete result is marked truncated")
		}
	}
	if tc.status != StatusComplete {
		if res.Reason == "" {
			t.Fatalf("non-complete result has no reason")
		}
		if tc.wantReason != "" && !strings.Contains(res.Reason, tc.wantReason) {
			t.Fatalf("reason = %q, want substring %q", res.Reason, tc.wantReason)
		}
	}
	if res.Truncated != (tc.status == StatusPartial) {
		t.Fatalf("truncated = %v for status %s", res.Truncated, res.Status)
	}
	if tc.wantSteps >= 0 && res.Steps != tc.wantSteps {
		t.Fatalf("steps = %d, want %d", res.Steps, tc.wantSteps)
	}
	if tc.wantDepth >= 0 && res.Depth != tc.wantDepth {
		t.Fatalf("depth = %d, want %d", res.Depth, tc.wantDepth)
	}
}

func tokenSignatureList(tokens []Token) string {
	parts := make([]string, len(tokens))
	for i, t := range tokens {
		parts[i] = fmt.Sprintf("%s:%q", t.Kind, t.Text)
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func TestExpand(t *testing.T) {
	tests := []expandCase{
		{
			name:      "object self reference",
			defs:      []Definition{objectMacro("A", "A")},
			input:     "A",
			wantText:  "A",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "mutual recursion M1",
			defs:      []Definition{objectMacro("M1", "M2"), objectMacro("M2", "M1")},
			input:     "M1",
			wantText:  "M1",
			wantSteps: 2,
			wantDepth: 2,
		},
		{
			name:      "mutual recursion M2",
			defs:      []Definition{objectMacro("M1", "M2"), objectMacro("M2", "M1")},
			input:     "M2",
			wantText:  "M2",
			wantSteps: 2,
			wantDepth: 2,
		},
		{
			name:      "chain",
			defs:      []Definition{objectMacro("C1", "C2"), objectMacro("C2", "C3"), objectMacro("C3", "42")},
			input:     "C1",
			wantText:  "42",
			wantSteps: 3,
			wantDepth: 3,
		},
		{
			name:      "indirect self reference",
			defs:      []Definition{objectMacro("foo", "(4 + foo)")},
			input:     "foo",
			wantText:  "(4 + foo)",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "argument prescan",
			defs:      []Definition{functionMacro("F", "((x)+(x))", "x"), objectMacro("ONE", "1")},
			input:     "F(ONE)",
			wantText:  "((1)+(1))",
			wantSteps: 2,
			wantDepth: 2,
		},
		{
			// C11 leaves this case unspecified. We follow Prosser's
			// right-parenthesis hide-set intersection, which yields 2*9*g;
			// gcc and clang -E -P agree.
			name: "prosser f(2)(9)",
			defs: []Definition{
				functionMacro("f", "a*g", "a"),
				functionMacro("g", "f(a)", "a"),
			},
			input:     "f(2)(9)",
			wantText:  "2*9*g",
			wantSteps: 3,
			wantDepth: 3,
		},
		{
			name: "SET_BIT and BIT",
			defs: []Definition{
				functionMacro("SET_BIT", "((REG) |= (BIT))", "REG", "BIT"),
				functionMacro("BIT", "(1UL << (n))", "n"),
			},
			input:     "SET_BIT(GPIOA->ODR, BIT(5))",
			wantText:  "((GPIOA->ODR) |= ((1UL << (5))))",
			wantSteps: 2,
			wantDepth: 2,
		},
		{
			name:      "function macro without parenthesis",
			defs:      []Definition{functionMacro("F", "x", "x")},
			input:     "F",
			wantText:  "F",
			wantSteps: 0,
			wantDepth: 0,
		},
		{
			name:      "function macro with empty argument",
			defs:      []Definition{functionMacro("F", "[x]", "x")},
			input:     "F()",
			wantText:  "[]",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "zero parameter function macro",
			defs:      []Definition{functionMacro("G", "[0]")},
			input:     "G()",
			wantText:  "[0]",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "identifiers inside literals are not expanded",
			defs:      []Definition{objectMacro("A", "1")},
			input:     `"A" A 'A'`,
			wantText:  `"A" 1 'A'`,
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "empty macro object",
			defs:      []Definition{objectMacro("EMPTY", "")},
			input:     "x EMPTY y",
			wantText:  "x y",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "empty macro only token",
			defs:      []Definition{objectMacro("EMPTY", "")},
			input:     "EMPTY",
			wantText:  "",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "empty body function macro",
			defs:      []Definition{functionMacro("F", "", "x")},
			input:     "F(1)",
			wantText:  "",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "stringize folds whitespace",
			defs:      []Definition{functionMacro("STR", "#x", "x")},
			input:     "STR(a   b)",
			wantText:  `"a b"`,
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "stringize empty argument",
			defs:      []Definition{functionMacro("STR", "#x", "x")},
			input:     "STR()",
			wantText:  `""`,
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "stringize escapes string literal",
			defs:      []Definition{functionMacro("STR", "#x", "x")},
			input:     `STR("q")`,
			wantText:  `"\"q\""`,
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "stringize escapes quote in char literal",
			defs:      []Definition{functionMacro("STR", "#x", "x")},
			input:     `STR('"')`,
			wantText:  `"'\"'"`,
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "stringize escapes backslashes in string literal",
			defs:      []Definition{functionMacro("STR", "#x", "x")},
			input:     `STR("a\\b")`,
			wantText:  `"\"a\\\\b\""`,
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "stringize comment becomes space",
			defs:      []Definition{functionMacro("STR", "#x", "x")},
			input:     "STR(a/*c*/b)",
			wantText:  `"a b"`,
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "token paste",
			defs:      []Definition{functionMacro("CAT", "a##b", "a", "b")},
			input:     "CAT(foo,bar)",
			wantText:  "foobar",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "token paste does not prescan operands",
			defs:      []Definition{functionMacro("CAT", "a##b", "a", "b"), objectMacro("OBJ", "one")},
			input:     "CAT(OBJ,2)",
			wantText:  "OBJ2",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "token paste left placemarker",
			defs:      []Definition{functionMacro("CAT", "a##b", "a", "b")},
			input:     "CAT(,x)",
			wantText:  "x",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "token paste right placemarker",
			defs:      []Definition{functionMacro("CAT", "a##b", "a", "b")},
			input:     "CAT(x,)",
			wantText:  "x",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "token paste both placemarkers",
			defs:      []Definition{functionMacro("CAT", "a##b", "a", "b")},
			input:     "CAT(,)",
			wantText:  "",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "chained token paste",
			defs:      []Definition{functionMacro("TRIPLE", "a##b##c", "a", "b", "c")},
			input:     "TRIPLE(x,,y)",
			wantText:  "xy",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "chained token paste all placemarkers",
			defs:      []Definition{functionMacro("TRIPLE", "a##b##c", "a", "b", "c")},
			input:     "TRIPLE(,,)",
			wantText:  "",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "token paste result is rescanned",
			defs:      []Definition{functionMacro("CAT", "a##b", "a", "b"), objectMacro("FOO", "42")},
			input:     "CAT(F,OO)",
			wantText:  "42",
			wantSteps: 2,
			wantDepth: 2,
		},
		{
			name: "C11 hash_hash and join example",
			defs: []Definition{
				objectMacro("hash_hash", "# ## #"),
				functionMacro("mkstr", "# a", "a"),
				functionMacro("in_between", "mkstr(a)", "a"),
				functionMacro("join", "in_between(c hash_hash d)", "c", "d"),
			},
			input:     "join(x, y)",
			wantText:  `"x ## y"`,
			wantSteps: 4,
			wantDepth: 3,
		},
		{
			name:      "hash in object macro is ordinary",
			defs:      []Definition{objectMacro("HASH", "#")},
			input:     "HASH",
			wantText:  "#",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "object macro pastes hashes",
			defs:      []Definition{objectMacro("HASH_HASH", "# ## #")},
			input:     "HASH_HASH",
			wantText:  "##",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "object macro token paste",
			defs:      []Definition{objectMacro("CAT_OBJ", "a ## b")},
			input:     "CAT_OBJ",
			wantText:  "ab",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "function macro not called before plus",
			defs:      []Definition{functionMacro("F", "x", "x")},
			input:     "F + 1",
			wantText:  "F + 1",
			wantSteps: 0,
			wantDepth: 0,
		},
		{
			name:      "function macro call allows comment before parenthesis",
			defs:      []Definition{functionMacro("F", "x", "x")},
			input:     "F /* c */ (1)",
			wantText:  "1",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "function macro distinguishes zero parameters from object macro",
			defs:      []Definition{functionMacro("F", "[0]")},
			input:     "F",
			wantText:  "F",
			wantSteps: 0,
			wantDepth: 0,
		},
		{
			name:      "object macro still expands before parenthesis",
			defs:      []Definition{objectMacro("F", "[0]")},
			input:     "F()",
			wantText:  "[0]()",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "arguments with nested parentheses",
			defs:      []Definition{functionMacro("ID", "x", "x")},
			input:     "ID(f(1,2))",
			wantText:  "f(1,2)",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "arguments with comma in string literal",
			defs:      []Definition{functionMacro("ID", "x", "x")},
			input:     `ID("a,b")`,
			wantText:  `"a,b"`,
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "arguments with comma in char literal",
			defs:      []Definition{functionMacro("ID", "x", "x")},
			input:     "ID(',')",
			wantText:  "','",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "comma inside nested call is not a separator",
			defs:      []Definition{functionMacro("SECOND", "b", "a", "b")},
			input:     "SECOND(1, f(2,3))",
			wantText:  "f(2,3)",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "comment inside argument",
			defs:      []Definition{functionMacro("ADD", "a+b", "a", "b")},
			input:     "ADD(1 /*x*/, 2)",
			wantText:  "1+2",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "paste from argument is not an operator",
			defs:      []Definition{functionMacro("ID", "x", "x")},
			input:     "ID(a ## b)",
			wantText:  "a ## b",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "hash from argument is not an operator",
			defs:      []Definition{functionMacro("ID", "x", "x")},
			input:     "ID(#a)",
			wantText:  "#a",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "identifier token boundary",
			defs:      []Definition{functionMacro("M", "x", "x")},
			input:     "M(a)M(b)",
			wantText:  "a b",
			wantSteps: 2,
			wantDepth: 1,
		},
		{
			name:      "plus token boundary",
			defs:      []Definition{functionMacro("P", "x", "x")},
			input:     "P(+)P(+)",
			wantText:  "+ +",
			wantSteps: 2,
			wantDepth: 1,
		},
		{
			name: "nested invocation",
			defs: []Definition{
				functionMacro("ADD", "((a)+(b))", "a", "b"),
				objectMacro("ONE", "1"),
			},
			input:     "ADD(ONE, ADD(2,3))",
			wantText:  "((1)+(((2)+(3))))",
			wantSteps: 3,
			wantDepth: 2,
		},
		{
			name:       "hash at end of function replacement",
			defs:       []Definition{functionMacro("BAD", "#")},
			input:      "BAD()",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "# must be followed by a parameter",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "hash before non parameter",
			defs:       []Definition{functionMacro("BAD", "# y", "x")},
			input:      "BAD(1)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "# must be followed by a parameter",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "hash then another operator",
			defs:       []Definition{functionMacro("BAD", "#x #", "x")},
			input:      "BAD(1)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "# must be followed by a parameter",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "paste at end",
			defs:       []Definition{functionMacro("BAD", "x ##", "x")},
			input:      "BAD(1)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "start or end",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "paste at start",
			defs:       []Definition{functionMacro("BAD", "## x", "x")},
			input:      "BAD(1)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "start or end",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "consecutive paste",
			defs:       []Definition{functionMacro("BAD", "x #### y", "x", "y")},
			input:      "BAD(1,2)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "consecutive ##",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "object paste at start",
			defs:       []Definition{objectMacro("BAD", "## x")},
			input:      "BAD",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "start or end",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "invalid paste punctuation",
			defs:       []Definition{functionMacro("CAT", "a##b", "a", "b")},
			input:      "CAT(+,-)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "invalid token paste",
			wantSteps:  1,
			wantDepth:  1,
		},
		{
			name:       "invalid paste forming comment",
			defs:       []Definition{functionMacro("CAT", "a##b", "a", "b")},
			input:      "CAT(/,*)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "invalid token paste",
			wantSteps:  1,
			wantDepth:  1,
		},
		{
			name:       "invalid paste two dots",
			defs:       []Definition{functionMacro("CAT", "a##b", "a", "b")},
			input:      "CAT(.,.)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "invalid token paste",
			wantSteps:  1,
			wantDepth:  1,
		},
		{
			name:      "paste of identifier and string literal",
			defs:      []Definition{functionMacro("CAT", "a##b", "a", "b")},
			input:     `CAT(L, "x")`,
			wantText:  `L"x"`,
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:       "variadic macro",
			defs:       []Definition{variadicMacro("LOG", "printf(fmt, __VA_ARGS__)", "fmt")},
			input:      `LOG("x", 1)`,
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "variadic",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "named variadic macro",
			defs:       []Definition{variadicMacro("NV", "args", "args")},
			input:      "NV(1)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "variadic",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "named variadic parameter without flag",
			defs:       []Definition{functionMacro("NV2", "args", "args...")},
			input:      "NV2(1)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "named variadic",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "VA_ARGS in body",
			defs:       []Definition{functionMacro("VA", "x __VA_ARGS__", "x")},
			input:      "VA(1)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "__VA_ARGS__",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "VA_OPT in body",
			defs:       []Definition{functionMacro("VO", "__VA_OPT__(x)", "x")},
			input:      "VO(1)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "__VA_OPT__",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "VA_ARGS in object body",
			defs:       []Definition{objectMacro("OA", "__VA_ARGS__")},
			input:      "OA",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "__VA_ARGS__",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "arity too few",
			defs:       []Definition{functionMacro("F", "x+y", "x", "y")},
			input:      "F(1)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "expects 2 argument(s), invocation has 1",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "arity too many",
			defs:       []Definition{functionMacro("F", "x", "x")},
			input:      "F(1,2)",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "expects 1 argument(s), invocation has 2",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "empty invocation is one empty argument",
			defs:       []Definition{functionMacro("F", "x+y", "x", "y")},
			input:      "F()",
			status:     StatusUnavailable,
			wantText:   "",
			wantReason: "expects 2 argument(s), invocation has 1",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:      "nil resolver leaves identifiers",
			input:     "A + B",
			wantText:  "A + B",
			wantSteps: 0,
			wantDepth: 0,
		},
		{
			name:      "empty input",
			input:     "",
			wantText:  "",
			wantSteps: 0,
			wantDepth: 0,
		},
		{
			name:      "comment in macro body",
			defs:      []Definition{objectMacro("A", "1 /* c */ + 2")},
			input:     "A",
			wantText:  "1 + 2",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "line continuation in macro body",
			defs:      []Definition{objectMacro("A", "1 + \\\n2")},
			input:     "A",
			wantText:  "1 + 2",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "pp-number is not an identifier",
			defs:      []Definition{objectMacro("A", "1")},
			input:     "1A A1 A",
			wantText:  "1A A1 1",
			wantSteps: 1,
			wantDepth: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runExpandCase(t, tc)
		})
	}
}

func TestExpandCaps(t *testing.T) {
	chain := make([]Definition, 65)
	for i := range chain {
		chain[i] = objectMacro(fmt.Sprintf("A%d", i), "1")
		if i+1 < len(chain) {
			chain[i].Body = fmt.Sprintf("A%d", i+1)
		}
	}
	base := time.Unix(0, 0)
	calls := 0
	paidClock := func() time.Time {
		calls++
		if calls == 1 {
			return base
		}
		return base.Add(2 * time.Millisecond)
	}
	timeOpts := deterministicOptions()
	timeOpts.TimeBudget = time.Millisecond
	stepOpts := deterministicOptions()
	stepOpts.MaxSteps = 1
	tokenOpts := deterministicOptions()
	tokenOpts.MaxTokens = 3
	worklistOpts := deterministicOptions()
	worklistOpts.MaxTokens = 4
	bodyOpts := deterministicOptions()
	bodyOpts.MaxBodyBytes = 8
	argBytesOpts := deterministicOptions()
	argBytesOpts.MaxArgBytes = 3
	argCountOpts := deterministicOptions()
	argCountOpts.MaxArgs = 1
	paramOpts := deterministicOptions()
	paramOpts.MaxParams = 2

	tests := []expandCase{
		{
			name:       "depth cap",
			defs:       chain,
			input:      "x A0",
			status:     StatusPartial,
			wantText:   "x",
			wantReason: "depth limit (64)",
			wantSteps:  64,
			wantDepth:  64,
		},
		{
			name:       "step cap",
			defs:       []Definition{objectMacro("A", "1")},
			input:      "A A",
			opts:       &stepOpts,
			status:     StatusPartial,
			wantText:   "1",
			wantReason: "step limit (1)",
			wantSteps:  1,
			wantDepth:  1,
		},
		{
			name:       "output token cap",
			defs:       []Definition{objectMacro("A", "a b c d")},
			input:      "A",
			opts:       &tokenOpts,
			status:     StatusPartial,
			wantText:   "a b c",
			wantReason: "output token limit (3)",
			wantSteps:  1,
			wantDepth:  1,
		},
		{
			name:       "worklist cap",
			defs:       []Definition{objectMacro("A", strings.Repeat("a ", 17))},
			input:      "A",
			opts:       &worklistOpts,
			status:     StatusPartial,
			wantText:   "",
			wantReason: "worklist token limit (16)",
			wantSteps:  1,
			wantDepth:  1,
		},
		{
			name:       "body cap",
			defs:       []Definition{objectMacro("A", "123456789")},
			input:      "A",
			opts:       &bodyOpts,
			status:     StatusPartial,
			wantText:   "",
			wantReason: "body exceeds 8-byte limit",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "argument byte cap",
			defs:       []Definition{functionMacro("F", "x", "x")},
			input:      "F(abcd)",
			opts:       &argBytesOpts,
			status:     StatusPartial,
			wantText:   "",
			wantReason: "argument total exceeds 3-byte limit",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "argument count cap",
			defs:       []Definition{functionMacro("F", "x", "x")},
			input:      "F(1,2)",
			opts:       &argCountOpts,
			status:     StatusPartial,
			wantText:   "",
			wantReason: "argument count limit (1)",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "parameter count cap",
			defs:       []Definition{functionMacro("F", "x", "x", "y", "z")},
			input:      "F(1,2,3)",
			opts:       &paramOpts,
			status:     StatusPartial,
			wantText:   "",
			wantReason: "parameter count limit (2)",
			wantSteps:  0,
			wantDepth:  0,
		},
		{
			name:       "time budget",
			input:      "x",
			opts:       &timeOpts,
			clock:      paidClock,
			status:     StatusPartial,
			wantText:   "",
			wantReason: "time budget (1ms)",
			wantSteps:  0,
			wantDepth:  0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runExpandCase(t, tc)
		})
	}
}

func TestExpandContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Expand(ctx, "A", resolverFor(objectMacro("A", "1")), deterministicOptions())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if res.Status != StatusPartial {
		t.Fatalf("status = %s, want partial", res.Status)
	}
	if res.Reason == "" || !strings.Contains(res.Reason, "context canceled") {
		t.Fatalf("reason = %q, want cancellation reason", res.Reason)
	}
	if !res.Truncated {
		t.Fatalf("result should be marked truncated")
	}
}

func TestExpandCancellationDuringExpansion(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defs := resolverFor(objectMacro("A", "1"))
	var calls int
	resolver := ResolverFunc(func(name string) (Definition, bool) {
		calls++
		if calls == 1 {
			cancel()
		}
		return defs.Resolve(name)
	})
	input := strings.Repeat("A ", 100)
	res, err := Expand(ctx, input, resolver, deterministicOptions())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if res.Status != StatusPartial || !res.Truncated {
		t.Fatalf("status = %s truncated = %v, want partial/truncated", res.Status, res.Truncated)
	}
}

func TestExpandInvocation(t *testing.T) {
	resolver := resolverFor(objectMacro("B", "7"))
	tests := []struct {
		name       string
		def        Definition
		args       []string
		resolver   Resolver
		status     Status
		wantText   string
		wantReason string
		wantSteps  int
		wantDepth  int
	}{
		{
			name:      "object",
			def:       objectMacro("A", "1"),
			status:    StatusComplete,
			wantText:  "1",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "function",
			def:       functionMacro("F", "[x]", "x"),
			args:      []string{"1+2"},
			status:    StatusComplete,
			wantText:  "[1+2]",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "zero parameter function",
			def:       functionMacro("G", "[0]"),
			status:    StatusComplete,
			wantText:  "[0]",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "empty argument",
			def:       functionMacro("F", "[x]", "x"),
			args:      []string{""},
			status:    StatusComplete,
			wantText:  "[]",
			wantSteps: 1,
			wantDepth: 1,
		},
		{
			name:      "resolver fills other names",
			def:       functionMacro("F", "B x", "x"),
			args:      []string{"1"},
			resolver:  resolver,
			status:    StatusComplete,
			wantText:  "7 1",
			wantSteps: 2,
			wantDepth: 2,
		},
		{
			name:       "object with arguments",
			def:        objectMacro("A", "1"),
			args:       []string{"x"},
			status:     StatusUnavailable,
			wantReason: "takes no arguments",
		},
		{
			name:       "empty name",
			def:        Definition{Body: "1"},
			status:     StatusUnavailable,
			wantReason: "empty name",
		},
		{
			name:       "non identifier name",
			def:        Definition{Name: "1bad", Body: "1"},
			status:     StatusUnavailable,
			wantReason: "not an identifier",
		},
		{
			name:       "variadic",
			def:        variadicMacro("V", "x", "x"),
			args:       []string{"1"},
			status:     StatusUnavailable,
			wantReason: "variadic",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ExpandInvocation(context.Background(), tc.def, tc.args, tc.resolver, deterministicOptions())
			if err != nil {
				t.Fatalf("ExpandInvocation returned error: %v", err)
			}
			if res.Status != tc.status {
				t.Fatalf("status = %s, want %s (reason %q)", res.Status, tc.status, res.Reason)
			}
			if res.Text != tc.wantText {
				t.Fatalf("text = %q, want %q", res.Text, tc.wantText)
			}
			if tc.wantReason != "" && !strings.Contains(res.Reason, tc.wantReason) {
				t.Fatalf("reason = %q, want substring %q", res.Reason, tc.wantReason)
			}
			if tc.wantSteps != 0 && res.Steps != tc.wantSteps {
				t.Fatalf("steps = %d, want %d", res.Steps, tc.wantSteps)
			}
			if tc.wantDepth != 0 && res.Depth != tc.wantDepth {
				t.Fatalf("depth = %d, want %d", res.Depth, tc.wantDepth)
			}
		})
	}
}
