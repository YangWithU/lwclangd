package extract

import (
	"testing"

	"lwclangd/internal/model"
)

func TestIncludeRawFields(t *testing.T) {
	rt := testRuntime(t)
	src := `#include "a/b.h"
# include <c.h> /* trailing */
#include <sys/types.h>
#include MACRO_HEADER
#include_next <next.h>
#ifdef FEATURE
#include "guarded.h"
#endif
`
	facts := extractSrc(t, rt, model.LangC, src)
	if len(facts.Includes) != 6 {
		t.Fatalf("includes = %d, want 6: %+v", len(facts.Includes), facts.Includes)
	}
	cases := []struct {
		line    uint32
		raw     string
		rawNorm string
		tail    string
		angled  bool
		form    model.IncludeForm
		res     model.Resolution
		isNext  bool
		guarded bool
	}{
		{0, `"a/b.h"`, "a/b.h", "b.h", false, model.IncludeQuoted, model.ResolutionUnresolved, false, false},
		{1, `<c.h>`, "c.h", "c.h", true, model.IncludeAngled, model.ResolutionUnresolved, false, false},
		{2, `<sys/types.h>`, "sys/types.h", "types.h", true, model.IncludeAngled, model.ResolutionUnresolved, false, false},
		{3, "MACRO_HEADER", "MACRO_HEADER", "macro_header", false, model.IncludeMacro, model.ResolutionMacroUnresolved, false, false},
		{4, `<next.h>`, "next.h", "next.h", true, model.IncludeAngled, model.ResolutionUnresolved, true, false},
		{6, `"guarded.h"`, "guarded.h", "guarded.h", false, model.IncludeQuoted, model.ResolutionUnresolved, false, true},
	}
	for i, tc := range cases {
		got := facts.Includes[i]
		if got.File != facts.File {
			t.Errorf("edge %d file = %d", i, got.File)
		}
		if got.Line != tc.line {
			t.Errorf("edge %d line = %d, want %d", i, got.Line, tc.line)
		}
		if got.Raw != tc.raw {
			t.Errorf("edge %d raw = %q, want %q", i, got.Raw, tc.raw)
		}
		if got.RawNorm != tc.rawNorm {
			t.Errorf("edge %d rawNorm = %q, want %q", i, got.RawNorm, tc.rawNorm)
		}
		if got.TailKey != tc.tail {
			t.Errorf("edge %d tail = %q, want %q", i, got.TailKey, tc.tail)
		}
		if got.Angled != tc.angled {
			t.Errorf("edge %d angled = %v, want %v", i, got.Angled, tc.angled)
		}
		if got.Form != tc.form {
			t.Errorf("edge %d form = %v, want %v", i, got.Form, tc.form)
		}
		if got.Resolution != tc.res {
			t.Errorf("edge %d resolution = %v, want %v", i, got.Resolution, tc.res)
		}
		if got.IsNext != tc.isNext {
			t.Errorf("edge %d isNext = %v, want %v", i, got.IsNext, tc.isNext)
		}
		if got.Resolved != 0 {
			t.Errorf("edge %d resolved = %d, want unresolved 0", i, got.Resolved)
		}
		if tc.guarded {
			if got.Guard == model.NoGuard {
				t.Errorf("edge %d should be guarded: %+v", i, got)
			}
		} else if got.Guard != model.NoGuard {
			t.Errorf("edge %d guard = %d, want NoGuard", i, got.Guard)
		}
	}
	if facts.Includes[5].Guard != model.NoGuard && facts.Guards[facts.Includes[5].Guard].State != model.GuardUnknown {
		t.Fatalf("guarded include state = %+v", facts.Guards[facts.Includes[5].Guard])
	}
}

func TestIncludeInsideOwnGuardIsUnconditional(t *testing.T) {
	rt := testRuntime(t)
	src := "#ifndef G\n#define G\n#include \"a.h\"\n#endif\n"
	facts := extractSrc(t, rt, model.LangC, src)
	if len(facts.Includes) != 1 {
		t.Fatalf("includes = %+v", facts.Includes)
	}
	if facts.Includes[0].Guard != model.NoGuard {
		t.Fatalf("include inside own guard guard = %d, want NoGuard", facts.Includes[0].Guard)
	}
}

func TestIncludeInDeadBranchPreserved(t *testing.T) {
	rt := testRuntime(t)
	src := "#if 0\n#include \"dead.h\"\n#endif\n#include <live.h>\n"
	facts := extractSrc(t, rt, model.LangC, src)
	if len(facts.Includes) != 2 {
		t.Fatalf("includes = %+v", facts.Includes)
	}
	dead := facts.Includes[0]
	if dead.Guard == model.NoGuard || facts.Guards[dead.Guard].State != model.GuardInactive {
		t.Fatalf("dead include guard = %d", dead.Guard)
	}
	live := facts.Includes[1]
	if live.Guard != model.NoGuard || live.Angled != true || live.RawNorm != "live.h" {
		t.Fatalf("live include = %+v", live)
	}
}

func TestNormalizeIncludePath(t *testing.T) {
	cases := []struct {
		raw  string
		norm string
		tail string
	}{
		{`a\b\c.h`, "a/b/c.h", "c.h"},
		{"./a/./b.h", "a/b.h", "b.h"},
		{"../inc/x.h", "../inc/x.h", "x.h"},
		{"inc//target.h", "inc/target.h", "target.h"},
		{"/abs/dir/Foo.H", "/abs/dir/Foo.H", "foo.h"},
		{"dir/", "dir", "dir"},
	}
	for _, tc := range cases {
		norm, tail := normalizeIncludePath(tc.raw)
		if norm != tc.norm || tail != tc.tail {
			t.Errorf("normalizeIncludePath(%q) = (%q,%q), want (%q,%q)", tc.raw, norm, tail, tc.norm, tc.tail)
		}
	}
}
