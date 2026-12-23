package extract

import (
	"strconv"
	"strings"
	"testing"

	"lwclangd/internal/model"
)

func occurrenceAt(t *testing.T, facts model.FileFacts, name string, kind model.OccurrenceKind, at int) model.SymbolOccurrence {
	t.Helper()
	for _, occ := range facts.Occurrences {
		if occ.Name == name && occ.Kind == kind && int(occ.Span.Start) == at {
			return occ
		}
	}
	t.Fatalf("occurrence %q kind=%v at %d not found; occurrences=%+v", name, kind, at, facts.Occurrences)
	return model.SymbolOccurrence{}
}

func TestCallArgumentOccurrences(t *testing.T) {
	rt := testRuntime(t)
	src := `#define CAT(a, b) a##b
#define STR(x) #x
#define SOCK "/run/acd.sock"
struct Tag { int v; };
struct Conn { struct { int id; } user; int (*read)(int); };
int inner(int v) { return v; }
int outer(int a, int b) { return a + b; }
void use(struct Conn *ctx, int i, int (*fp)(int)) {
  int x = STR(CAT(au, th));
  outer(inner(x), ctx->user.id);
  ctx->read(i);
  fp(i);
  (fp)(i);
  ctx->user.id = outer((int)'a', (int)SOCK[0]);
  outer((struct Tag *)0, (int)'b', -x);
}
`
	facts := extractSrc(t, rt, model.LangC, src)

	// Nested macro-like call arguments: every identifier inside nested call
	// arguments gets an occurrence, not just the outer call.
	catOff := strings.Index(src, "CAT(au")
	strOff := strings.Index(src, "STR(CAT")
	auOff := strings.Index(src, "au, th")
	thOff := strings.Index(src, "th))")
	occurrenceAt(t, facts, "STR", model.OccurrenceIdent, strOff)
	occurrenceAt(t, facts, "CAT", model.OccurrenceIdent, catOff)
	occurrenceAt(t, facts, "au", model.OccurrenceIdent, auOff)
	occurrenceAt(t, facts, "th", model.OccurrenceIdent, thOff)

	// Nested call arguments and call arity spans.
	outerOff := strings.Index(src, "outer(inner")
	innerOff := strings.Index(src, "inner(x)")
	occurrenceAt(t, facts, "", model.OccurrenceCall, outerOff)
	occurrenceAt(t, facts, "", model.OccurrenceCall, innerOff)
	occurrenceAt(t, facts, "outer", model.OccurrenceIdent, outerOff)
	occurrenceAt(t, facts, "inner", model.OccurrenceIdent, innerOff)
	occurrenceAt(t, facts, "x", model.OccurrenceIdent, strings.Index(src, "inner(x)")+len("inner("))
	occurrenceAt(t, facts, "ctx", model.OccurrenceIdent, strings.Index(src, "ctx->user.id);"))

	// Field/member access inside arguments records the object, both member
	// names, and the member access kind.
	argCtxOff := strings.Index(src, "ctx->user.id);")
	occurrenceAt(t, facts, "user", model.OccurrenceMember, strings.Index(src, "user.id);"))
	occurrenceAt(t, facts, "id", model.OccurrenceMember, strings.Index(src, "id);"))
	if occ := occurrenceAt(t, facts, "ctx", model.OccurrenceIdent, argCtxOff); occ.NS != model.NameSpaceOrdinary {
		t.Fatalf("ctx namespace = %v, want ordinary", occ.NS)
	}

	// Member call callee inside a call-expression context: method member and
	// call-site arity are both kept.
	methodCallOff := strings.Index(src, "ctx->read(i)")
	occurrenceAt(t, facts, "read", model.OccurrenceMember, methodCallOff+len("ctx->"))
	occurrenceAt(t, facts, "", model.OccurrenceCall, methodCallOff)
	readArgOff := strings.Index(src, "read(i)") + len("read(")
	occurrenceAt(t, facts, "i", model.OccurrenceIdent, readArgOff)

	// Function pointer callees reached through parentheses or plain
	// identifiers are walked for the callee identifier.
	fpCallOff := strings.Index(src, "fp(i);")
	occurrenceAt(t, facts, "fp", model.OccurrenceIdent, fpCallOff)
	occurrenceAt(t, facts, "", model.OccurrenceCall, fpCallOff)
	parenCallOff := strings.Index(src, "(fp)(i)")
	occurrenceAt(t, facts, "fp", model.OccurrenceIdent, parenCallOff+1)
	occurrenceAt(t, facts, "", model.OccurrenceCall, parenCallOff)

	// Casts and unary/binary expressions in arguments: type names and
	// operands are recorded; string/char literals are not identifiers.
	tagOff := strings.Index(src, "struct Tag *") + len("struct ")
	occurrenceAt(t, facts, "Tag", model.OccurrenceType, tagOff)
	negXOff := strings.Index(src, "-x)") + 1
	occurrenceAt(t, facts, "x", model.OccurrenceIdent, negXOff)
	strStart := strings.Index(src, `"/run/acd.sock"`)
	charStart := strings.Index(src, "'a'")
	for _, occ := range facts.Occurrences {
		if int(occ.Span.Start) >= strStart && int(occ.Span.End) <= strStart+len(`"/run/acd.sock"`) {
			t.Fatalf("occurrence inside string literal: %+v", occ)
		}
		if int(occ.Span.Start) >= charStart && int(occ.Span.End) <= charStart+len("'a'") {
			t.Fatalf("occurrence inside char literal: %+v", occ)
		}
	}

	assertNoDuplicateOccurrences(t, facts.Occurrences)
}

func TestCallArgumentOccurrencesInactiveBranchGuard(t *testing.T) {
	rt := testRuntime(t)
	src := `int f(int x) { return x; }
#if 0
int g(void) { return f(dead); }
#else
int h(void) { return f(live); }
#endif
`
	facts := extractSrc(t, rt, model.LangC, src)
	deadOff := strings.Index(src, "dead")
	liveOff := strings.Index(src, "live")
	dead := occurrenceAt(t, facts, "dead", model.OccurrenceIdent, deadOff)
	live := occurrenceAt(t, facts, "live", model.OccurrenceIdent, liveOff)
	if dead.Guard == model.NoGuard || dead.Guard == live.Guard {
		t.Fatalf("guards dead=%d live=%d, want distinct regions", dead.Guard, live.Guard)
	}
	assertNoDuplicateOccurrences(t, facts.Occurrences)
}

func assertNoDuplicateOccurrences(t *testing.T, occs []model.SymbolOccurrence) {
	t.Helper()
	seen := make(map[string]bool, len(occs))
	for _, occ := range occs {
		key := strings.Join([]string{
			occ.Name, string(rune(occ.Kind)), string(rune(occ.NS)),
			strconv.Itoa(int(occ.Span.Start)), strconv.Itoa(int(occ.Span.End)),
		}, "|")
		if seen[key] {
			t.Fatalf("duplicate occurrence: %+v", occ)
		}
		seen[key] = true
	}
}
