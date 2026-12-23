package extract

import (
	"strconv"
	"testing"
)

func evalCond(expr string, env CondEnv, opts CondOptions) CondResult {
	return EvalCondition(expr, env, opts)
}

func requireCondState(t *testing.T, expr string, env CondEnv, opts CondOptions, want CondState) CondResult {
	t.Helper()
	got := evalCond(expr, env, opts)
	if got.State != want {
		t.Errorf("EvalCondition(%q) = %v (assumed=%v), want %v", expr, got.State, got.Assumed, want)
	}
	return got
}

func condTestEnv() StaticCondEnv {
	return StaticCondEnv{
		Macros: map[string]CondMacro{
			"VER":   {Body: "2"},
			"FLAGS": {Body: "1"},
			"MK":    {Body: "(((a)<<16)|(b))", Params: []string{"a", "b"}},
			"SQ":    {Body: "((x)*(x))", Params: []string{"x"}},
			"VA":    {Body: "1", Variadic: true},
		},
	}
}

func TestConditionIntegerLiterals(t *testing.T) {
	env := condTestEnv()
	cases := []struct {
		expr string
		want CondState
	}{
		{"010 == 8", CondTrue},
		{"0x1F == 31", CondTrue},
		{"0b101 == 5", CondTrue},
		{"10u == 10", CondTrue},
		{"10UL == 10", CondTrue},
		{"10ull == 10", CondTrue},
		{"10LLU == 10", CondTrue},
		{"10uu", CondUnknown},
		{"10lL", CondUnknown},
		{"10.0", CondUnknown},
		{"08", CondUnknown},
	}
	for _, tc := range cases {
		requireCondState(t, tc.expr, env, CondOptions{}, tc.want)
	}
}

func TestConditionCharLiterals(t *testing.T) {
	env := condTestEnv()
	cases := []struct {
		expr string
		want CondState
	}{
		{"'a' == 97", CondTrue},
		{"'\\n' == 10", CondTrue},
		{"'\\x41' == 65", CondTrue},
		{"'\\101' == 65", CondTrue},
		{"'\\377' < 0", CondTrue},
		{"L'a' == 97", CondTrue},
		{"'ab'", CondUnknown},
	}
	for _, tc := range cases {
		requireCondState(t, tc.expr, env, CondOptions{}, tc.want)
	}
}

func TestConditionOperatorsAndPrecedence(t *testing.T) {
	env := condTestEnv()
	cases := []struct {
		expr string
		want CondState
	}{
		{"VER+0 == 2", CondTrue},
		{"(FLAGS & 1) == 1", CondTrue},
		{"2+3*4 == 14", CondTrue},
		{"7/2 == 3 && -7/2 == -3 && -7%2 == -1", CondTrue},
		{"1<<4 == 16", CondTrue},
		{"1<2 == 1", CondTrue},
		{"VER == 2 ? 1 : 0", CondTrue},
		{"0 ? 1 : 2 ? 3 : 0", CondTrue},
	}
	for _, tc := range cases {
		requireCondState(t, tc.expr, env, CondOptions{}, tc.want)
	}
}

func TestConditionUnsignedArithmetic(t *testing.T) {
	env := condTestEnv()
	cases := []struct {
		expr string
		want CondState
	}{
		{"-1 > 0u", CondTrue},
		{"-1 > 0", CondFalse},
		{"0xFFFFFFFFFFFFFFFF == -1", CondTrue},
		{"-1u == 0xFFFFFFFFFFFFFFFF", CondTrue},
		{"0u - 1 > 0", CondTrue},
		{"(1 ? -1 : 0u) > 0", CondTrue},
	}
	for _, tc := range cases {
		requireCondState(t, tc.expr, env, CondOptions{}, tc.want)
	}
}

func TestConditionUndefinedOperationsAreUnknown(t *testing.T) {
	env := condTestEnv()
	exprs := []string{
		"UNKNOWN + 1",
		"1/0",
		"VER % 0",
		"1<<64",
		"1<<-1",
		"-1<<1",
		"0x7FFFFFFFFFFFFFFF + 1",
		"1, 2",
	}
	for _, expr := range exprs {
		requireCondState(t, expr, env, CondOptions{}, CondUnknown)
	}
}

func TestConditionShortCircuitAndTernary(t *testing.T) {
	env := condTestEnv()
	cases := []struct {
		expr string
		want CondState
	}{
		{"0 && UNKNOWN+1", CondFalse},
		{"1 || 1/0", CondTrue},
		{"0 && 1/0", CondFalse},
		{"UNKNOWN ? 1 : 1", CondTrue},
		{"1 ? 2 : 1/0", CondTrue},
		{"UNKNOWN || 0", CondUnknown},
		{"UNKNOWN && 1", CondUnknown},
		{"UNKNOWN || 1", CondTrue},
		{"UNKNOWN && 0", CondFalse},
	}
	for _, tc := range cases {
		requireCondState(t, tc.expr, env, CondOptions{}, tc.want)
	}
}

func TestConditionMacroValues(t *testing.T) {
	env := condTestEnv()
	cases := []struct {
		expr string
		want CondState
	}{
		{"MK(1,2) == 65538", CondTrue},
		{"MK(1)", CondUnknown},
		{"VA(1)", CondUnknown},
		{"SQ(VER+1) == 9", CondTrue},
	}
	for _, tc := range cases {
		requireCondState(t, tc.expr, env, CondOptions{}, tc.want)
	}
}

func TestConditionDefinedStates(t *testing.T) {
	env := StaticCondEnv{
		Macros: map[string]CondMacro{
			"CONFIG_SMP":   {Body: "1"},
			"CONFIG_DEBUG": {Body: "1"},
		},
		Undefined: map[string]bool{"UNDEF_X": true},
	}
	cases := []struct {
		expr string
		want CondState
	}{
		{"defined(CONFIG_SMP)", CondTrue},
		{"defined CONFIG_DEBUG", CondTrue},
		{"defined(HAVE_Z)", CondUnknown},
		{"defined(HAVE_Z) || defined(CONFIG_SMP)", CondTrue},
		{"defined(HAVE_Z) && defined(CONFIG_DEBUG)", CondUnknown},
		{"defined(HAVE_Z) && defined(CONFIG_SMP)", CondUnknown},
		{"defined(UNDEF_X)", CondFalse},
		{"UNDEF_X == 0", CondTrue},
	}
	for _, tc := range cases {
		requireCondState(t, tc.expr, env, CondOptions{}, tc.want)
	}
}

func TestConditionNoEnvironment(t *testing.T) {
	env := StaticCondEnv{}
	requireCondState(t, "0", env, CondOptions{}, CondFalse)
	requireCondState(t, "defined(X)", env, CondOptions{}, CondUnknown)
	requireCondState(t, "X == 1", env, CondOptions{}, CondUnknown)
	requireCondState(t, "(ARCH_SIZE==64", env, CondOptions{}, CondUnknown)
}

func TestConditionMacroRecursionAndDepth(t *testing.T) {
	macros := map[string]CondMacro{
		"ENABLE_SELF_TEST": {Body: "(0 && ENABLE_OPT && !WIN32)"},
		"ENABLE_ON":        {Body: "(1 || ENABLE_OPT)"},
		"LOOP_A":           {Body: "(LOOP_B && 1)"},
		"LOOP_B":           {Body: "(LOOP_A || 0)"},
	}
	// Build a 40-level chain whose left operand short-circuits the expansion.
	macros["LONG_0"] = CondMacro{Body: "(0 && X)"}
	for i := 1; i < 40; i++ {
		macros["LONG_"+strconv.Itoa(i)] = CondMacro{Body: "(0 && LONG_" + strconv.Itoa(i-1) + ")"}
	}
	macros["DEEP_0"] = CondMacro{Body: "1"}
	for i := 1; i < 40; i++ {
		macros["DEEP_"+strconv.Itoa(i)] = CondMacro{Body: "DEEP_" + strconv.Itoa(i-1)}
	}
	env := StaticCondEnv{Macros: macros}
	requireCondState(t, "ENABLE_SELF_TEST", env, CondOptions{}, CondFalse)
	requireCondState(t, "ENABLE_ON", env, CondOptions{}, CondTrue)
	requireCondState(t, "LOOP_A", env, CondOptions{}, CondUnknown)
	requireCondState(t, "LOOP_B", env, CondOptions{}, CondUnknown)
	requireCondState(t, "LONG_39", env, CondOptions{}, CondFalse)
	requireCondState(t, "DEEP_39", env, CondOptions{}, CondUnknown)
}

func TestConditionBuiltinAndKeywordDefined(t *testing.T) {
	env := StaticCondEnv{}
	requireCondState(t, "defined(int)", env, CondOptions{}, CondFalse)
	requireCondState(t, "defined(__has_include)", env, CondOptions{}, CondTrue)
	requireCondState(t, "__has_include(<foo.h>)", env, CondOptions{}, CondUnknown)
}

func TestConditionAssumeUndefined(t *testing.T) {
	env := StaticCondEnv{}
	requireCondState(t, "X == 1", env, CondOptions{}, CondUnknown)
	got := requireCondState(t, "X == 1", env, CondOptions{AssumeUndefined: true}, CondFalse)
	if !got.Assumed {
		t.Error("X == 1 with AssumeUndefined should be marked assumed")
	}
	got = requireCondState(t, "X == 0", env, CondOptions{AssumeUndefined: true}, CondTrue)
	if !got.Assumed {
		t.Error("X == 0 with AssumeUndefined should be marked assumed")
	}
	got = requireCondState(t, "0 && X", env, CondOptions{AssumeUndefined: true}, CondFalse)
	if got.Assumed {
		t.Error("short-circuited X should not mark result assumed")
	}
	requireCondState(t, "defined(X)", env, CondOptions{AssumeUndefined: true}, CondFalse)
}

func TestConditionDefinedWithoutValue(t *testing.T) {
	env := StaticCondEnv{Macros: map[string]CondMacro{"A_FEATURE_VALUE": {Body: ""}}}
	requireCondState(t, "defined(A_FEATURE_VALUE)", env, CondOptions{}, CondTrue)
	requireCondState(t, "A_FEATURE_VALUE == 1", env, CondOptions{}, CondUnknown)
}
