package extract

import (
	"testing"

	"lwclangd/internal/model"
)

func countGuards(facts model.FileFacts, kind model.GuardKind) int {
	n := 0
	for _, g := range facts.Guards {
		if g.Kind == kind {
			n++
		}
	}
	return n
}

func TestIncludeGuardRecognition(t *testing.T) {
	rt := testRuntime(t)
	cases := []struct {
		name string
		src  string
		want bool
	}{
		{"canonical", "#ifndef G\n#define G\nint x;\n#endif\n", true},
		{"not_defined", "#if !defined(G)\n#define G\nint x;\n#endif\n", true},
		{"not_defined_spaces", "#if ! defined (G)\n#define G\nint x;\n#endif\n", true},
		{"not_defined_bare", "#if !defined G\n#define G\nint x;\n#endif\n", true},
		{"different_define", "#ifndef G\n#define H\nint x;\n#endif\n", false},
		{"define_after_code", "#ifndef G\nint x;\n#define G\n#endif\n", false},
		{"code_before", "int before;\n#ifndef G\n#define G\nint x;\n#endif\n", false},
		{"not_covering_file", "#ifndef G\n#define G\nint x;\n#endif\nint after;\n", false},
		{"else_branch", "#ifndef G\n#define G\nint x;\n#else\nint y;\n#endif\n", false},
		{"nested_before_define", "#ifndef G\n#if A\nint x;\n#define G\n#endif\n#endif\n", false},
		{"trailing_comment", "#ifndef G\n#define G\nint x;\n#endif\n/* trailing */\n", true},
		{"ifdef_not_guard", "#ifdef G\nint x;\n#endif\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			facts := extractSrc(t, rt, model.LangC, tc.src)
			has := countGuards(facts, model.GuardIncludeGuard) > 0
			if has != tc.want {
				t.Fatalf("include guard recognized = %v, want %v; guards=%+v", has, tc.want, facts.Guards)
			}
			x, ok := findSymbol(facts, "x")
			if !ok {
				t.Fatalf("symbol x missing: %s", symbolNames(facts))
			}
			if tc.want {
				if x.Guard != model.NoGuard {
					t.Fatalf("include-guarded x must not carry a condition: guard=%d %+v", x.Guard, facts.Guards[x.Guard])
				}
				for _, g := range facts.Guards {
					if g.Kind == model.GuardIncludeGuard && g.Parent != model.NoGuard {
						t.Fatalf("include guard parent = %d, want NoGuard", g.Parent)
					}
				}
			} else if x.Guard == model.NoGuard {
				t.Fatalf("non-guard conditional x should carry a guard: %+v", facts.Guards)
			}
		})
	}
}

func TestPragmaOnceDepth(t *testing.T) {
	rt := testRuntime(t)
	facts := extractSrc(t, rt, model.LangC, "#pragma once\nint a;\n#if 0\n#pragma once\nint b;\n#endif\n")
	if n := countGuards(facts, model.GuardPragmaOnce); n != 1 {
		t.Fatalf("pragma once guards = %d, want 1: %+v", n, facts.Guards)
	}
	a := requireSymbol(t, facts, "a")
	if a.Guard != model.NoGuard {
		t.Fatalf("a guard = %d", a.Guard)
	}
	b := requireSymbol(t, facts, "b")
	if b.Guard == model.NoGuard || facts.Guards[b.Guard].State != model.GuardInactive {
		t.Fatalf("b guard = %d %+v", b.Guard, facts.Guards)
	}
	// #pragma once inside an include guard is not depth 0 and is ignored.
	facts2 := extractSrc(t, rt, model.LangC, "#ifndef G\n#define G\n#pragma once\nint x;\n#endif\n")
	if n := countGuards(facts2, model.GuardPragmaOnce); n != 0 {
		t.Fatalf("pragma once inside include guard counted: %+v", facts2.Guards)
	}
}

func TestGuardConditionEvaluatedAtOwnOffset(t *testing.T) {
	rt := testRuntime(t)
	src := "int before;\n#ifndef X\n#define X\nint inside;\n#endif\n"
	facts := extractSrc(t, rt, model.LangC, src)
	inside := requireSymbol(t, facts, "inside")
	if inside.Guard == model.NoGuard {
		t.Fatalf("inside guard = NoGuard, want conditional")
	}
	g := facts.Guards[inside.Guard]
	if g.Kind != model.GuardIfndef || g.State != model.GuardUnknown {
		t.Fatalf("guard = %+v, want #ifndef X Unknown (evaluated before #define X)", g)
	}
	if g.Assumed {
		t.Fatalf("guard unexpectedly assumed: %+v", g)
	}
	// With assume_undefined, #ifndef X holds at its own offset and is assumed.
	assumed := extractSrc(t, rt, model.LangC, src, WithAssumeUndefined(true))
	inside2 := requireSymbol(t, assumed, "inside")
	g2 := assumed.Guards[inside2.Guard]
	if g2.State != model.GuardActive || !g2.Assumed {
		t.Fatalf("assumed guard = %+v, want Active(assumed)", g2)
	}
}

func TestGuardShortCircuitAndBranchStates(t *testing.T) {
	rt := testRuntime(t)
	src := `
#if UNKNOWN || 1
int t1;
#endif
#if UNKNOWN && 0
int f1;
#endif
#if UNKNOWN
int u1;
#endif
#if 0
int d1;
#elif 1
int e1;
#endif
#if UNKNOWN
int u2;
#elif 1
int e2;
#endif
#if 1
int a2;
#elif 1
int d2;
#endif
`
	facts := extractSrc(t, rt, model.LangC, src)
	cases := []struct {
		name string
		want model.GuardState
	}{
		{"t1", model.GuardActive},
		{"f1", model.GuardInactive},
		{"u1", model.GuardUnknown},
		{"d1", model.GuardInactive},
		{"e1", model.GuardActive},
		{"u2", model.GuardUnknown},
		{"e2", model.GuardUnknown},
		{"a2", model.GuardActive},
		{"d2", model.GuardInactive},
	}
	for _, tc := range cases {
		s := requireSymbol(t, facts, tc.name)
		if s.Guard == model.NoGuard {
			t.Errorf("%s guard = NoGuard, want %v", tc.name, tc.want)
			continue
		}
		if got := facts.Guards[s.Guard].State; got != tc.want {
			t.Errorf("%s guard state = %v, want %v (guard=%+v)", tc.name, got, tc.want, facts.Guards[s.Guard])
		}
	}
}

func TestGuardMalformedEndif(t *testing.T) {
	rt := testRuntime(t)
	src := "#if A\nint x;\n#endif\n#endif\nint y;\n#if B\nint z;\n"
	facts := extractSrc(t, rt, model.LangC, src)
	x := requireSymbol(t, facts, "x")
	y := requireSymbol(t, facts, "y")
	z := requireSymbol(t, facts, "z")
	if x.Guard == model.NoGuard || facts.Guards[x.Guard].State != model.GuardUnknown {
		t.Fatalf("x guard = %d %+v", x.Guard, facts.Guards)
	}
	if y.Guard != model.NoGuard {
		t.Fatalf("y guard = %d, want NoGuard after extra #endif", y.Guard)
	}
	if z.Guard == model.NoGuard || facts.Guards[z.Guard].State != model.GuardUnknown {
		t.Fatalf("z guard = %d %+v", z.Guard, facts.Guards)
	}
	// Nested malformed/extra endif does not pop past the file scope.
	src2 := "#if A\n#if B\nint inner;\n#endif\n#endif\n#endif\nint outer;\n"
	facts2 := extractSrc(t, rt, model.LangC, src2)
	inner := requireSymbol(t, facts2, "inner")
	outer := requireSymbol(t, facts2, "outer")
	if inner.Guard == model.NoGuard || outer.Guard != model.NoGuard {
		t.Fatalf("nested guards inner=%d outer=%d guards=%+v", inner.Guard, outer.Guard, facts2.Guards)
	}
}

func TestGuardPreservesAllBranches(t *testing.T) {
	rt := testRuntime(t)
	src := `
#if 0
#define DEAD 1
#include "dead.h"
int dead_sym;
#else
int live_sym;
#endif
int after;
`
	facts := extractSrc(t, rt, model.LangC, src)
	dead := requireSymbol(t, facts, "dead_sym")
	live := requireSymbol(t, facts, "live_sym")
	after := requireSymbol(t, facts, "after")
	if facts.Guards[dead.Guard].State != model.GuardInactive {
		t.Fatalf("dead guard = %+v", facts.Guards[dead.Guard])
	}
	if facts.Guards[live.Guard].State != model.GuardActive {
		t.Fatalf("live guard = %+v", facts.Guards[live.Guard])
	}
	if after.Guard != model.NoGuard {
		t.Fatalf("after guard = %d", after.Guard)
	}
	m := macroByName(t, facts, "DEAD")
	if m.Guard == model.NoGuard || facts.Guards[m.Guard].State != model.GuardInactive {
		t.Fatalf("DEAD macro guard = %d", m.Guard)
	}
	if len(facts.Includes) != 1 || facts.Includes[0].Guard == model.NoGuard || facts.Guards[facts.Includes[0].Guard].State != model.GuardInactive {
		t.Fatalf("dead include = %+v", facts.Includes)
	}
}

func TestGuardUnbalancedBracesDoNotSwallowFollowingCode(t *testing.T) {
	rt := testRuntime(t)
	src := "#if 0\nvoid f() {\n#endif\nint x;\nstruct S { int y; };\n"
	facts := extractSrc(t, rt, model.LangC, src)
	x := requireSymbol(t, facts, "x")
	if x.Guard != model.NoGuard {
		t.Fatalf("x guard = %d, want NoGuard: %+v", x.Guard, facts.Guards)
	}
	s := requireSymbol(t, facts, "S")
	if s.Guard != model.NoGuard {
		t.Fatalf("S guard = %d, want NoGuard", s.Guard)
	}
	y := requireSymbol(t, facts, "y")
	if y.ScopePath != "S" {
		t.Fatalf("y scope = %q", y.ScopePath)
	}
}

func TestGuardIncludeGuardNestedConditional(t *testing.T) {
	rt := testRuntime(t)
	src := `#ifndef GMOCK_H_
#define GMOCK_H_
#ifndef GMOCK_PORT_H_
#define GMOCK_PORT_H_
#include "port.h"
#endif
#include "other.h"
#endif
`
	facts := extractSrc(t, rt, model.LangC, src)
	if countGuards(facts, model.GuardIncludeGuard) != 1 {
		t.Fatalf("outer guard not recognized: %+v", facts.Guards)
	}
	if len(facts.Includes) != 2 {
		t.Fatalf("includes = %+v", facts.Includes)
	}
	// First include is inside the nested #ifndef (Unknown, since GMOCK_PORT_H_ was
	// not defined at that offset); second is unconditional inside the outer guard.
	if facts.Includes[0].Guard == model.NoGuard {
		t.Fatalf("first include should be conditional: %+v", facts.Includes[0])
	}
	if facts.Includes[1].Guard != model.NoGuard {
		t.Fatalf("second include should be unconditional inside own guard: %+v", facts.Includes[1])
	}
}

func TestGuardHasInclude(t *testing.T) {
	rt := testRuntime(t)
	src := `
#if __has_include(<foo.h>)
int maybe;
#endif
#if defined(__has_include)
int known;
#endif
`
	facts := extractSrc(t, rt, model.LangC, src)
	maybe := requireSymbol(t, facts, "maybe")
	if maybe.Guard == model.NoGuard || facts.Guards[maybe.Guard].State != model.GuardUnknown {
		t.Fatalf("__has_include guard = %d %+v, want Unknown", maybe.Guard, facts.Guards)
	}
	known := requireSymbol(t, facts, "known")
	if known.Guard == model.NoGuard || facts.Guards[known.Guard].State != model.GuardActive {
		t.Fatalf("defined(__has_include) guard = %d %+v, want Active", known.Guard, facts.Guards)
	}
}
