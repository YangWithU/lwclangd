package makefile

import (
	"strings"
	"testing"
)

// randomTokenCorpus is the design 3.3 combination generator: a fast property
// test over 10k random token combinations (seeded, deterministic).
func TestRandomTokenCombinations(t *testing.T) {
	pieces := []string{
		"-D", "-DFOO", "-DFOO=1", "-I", "-Iinc", "-isystem", "-isystem sys",
		"-std=c99", "--std=c11", "-Wall", "-O2", "$(", ")", "shell", "wildcard",
		"ifeq (a,a)", "ifneq (a,b)", "ifdef X", "ifndef Y", "else", "endif",
		"\t", "\\\n", "=", ":=", "+=", "?=", "\n", " ", "#", "$(shell x)",
		"$(A)", "${A}", "include", "define", "endef", "\r\n", "\x00", "\xff",
	}
	rng := newSeededRand(42)
	for i := 0; i < 10_000; i++ {
		n := 1 + rng.Intn(12)
		var sb strings.Builder
		for j := 0; j < n; j++ {
			sb.WriteString(pieces[rng.Intn(len(pieces))])
		}
		text := sb.String()
		res, err := Parse([]byte(text), "/proj", nil, DefaultParseOptions())
		if err != nil && err != ErrTooLarge {
			t.Fatalf("input %q: unexpected error %v", text, err)
		}
		if err == nil {
			if len(res.Included) > DefaultParseOptions().MaxIncludeDepth {
				t.Fatalf("input %q: Included=%d exceeds depth", text, len(res.Included))
			}
		}
	}
}

type seededRand struct {
	s uint64
}

func newSeededRand(seed uint64) *seededRand { return &seededRand{s: seed} }

func (r *seededRand) Intn(n int) int {
	r.s = r.s*6364136223846793005 + 1442695040888963407
	return int((r.s >> 33) % uint64(n))
}

// FuzzParse asserts: (a) no panic; (b) bounded time (fuzz engine enforces);
// (c) len(Included) <= MaxIncludeDepth; (d) error is only ErrTooLarge.
func FuzzParse(f *testing.F) {
	seeds := []string{
		"",
		"CFLAGS = -Iinc -DFOO",
		"X = $(Y)\nY = $(X)\nCFLAGS = -I$(X)/inc",
		"ifeq (a,a)\nCFLAGS = -DA\nelse\nCFLAGS = -DB\nendif",
		"ifeq \"a\" 'b'\nendif",
		"include config.mk",
		"define M\n\techo\nendef",
		"\t@echo -DNOT",
		"\xEF\xBB\xBFCRLF = -DC\r\n",
		strings.Repeat("$(", 100) + "X" + strings.Repeat(")", 100),
		strings.Repeat("ifeq ($(shell u),x)\n", 40),
		"#" + strings.Repeat("x", 1<<16),
		"\x00\x01\xff\xfe binary garbage \r\x00",
		"A ?= -DQ\nA ?= -DR",
		"${$(X)}",
		"-std=c11 --std=gnu17",
		"override export F = -DX",
		"foo: CFLAGS += -DT",
		"-include missing.mk\nsinclude gone.mk",
		"include *.mk",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		res, err := Parse(data, "/proj", nil, DefaultParseOptions())
		if err != nil {
			if err != ErrTooLarge {
				t.Fatalf("unexpected error %v for %q", err, data)
			}
			return
		}
		if res == nil {
			t.Fatalf("nil result without error for %q", data)
		}
		if len(res.Included) > DefaultParseOptions().MaxIncludeDepth {
			t.Fatalf("Included=%d exceeds MaxIncludeDepth", len(res.Included))
		}
	})
}
