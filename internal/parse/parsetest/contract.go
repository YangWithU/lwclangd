package parsetest

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

// NewRuntimeFunc constructs a Runtime for the contract tests. The suite calls
// Close on every runtime it creates.
type NewRuntimeFunc func(t *testing.T, cfg parse.Config) parse.Runtime

const contractCSource = `#define SCALE 2
typedef struct Vec {
    int x;
    int y;
} Vec;

typedef enum Kind {
    KIND_A,
    KIND_B
} Kind;

static int sum(int a, int b) {
    return a + b;
}

int run(struct Vec *v) {
    struct Vec copy;
    copy.x = v->x;
    int total = sum(copy.x, SCALE);
    return total;
}
`

const contractCPPSource = `namespace ns {
#define CPLUS_LIMIT 4
using Size = unsigned long;
enum class Mode { Fast, Slow };
class Box {
public:
    Box(int v);
    ~Box();
    int get() const;
    void set(int v);
private:
    int value_;
};
Box::Box(int v) : value_(v) {}
Box::~Box() {}
int Box::get() const { return value_; }
void Box::set(int v) { value_ = v; }
template <typename T>
T pick(T a, T b) { return a > b ? a : b; }
int use(Box *b) {
    b->set(3);
    int m = pick<int>(1, 2);
    return b->get() + m + CPLUS_LIMIT;
}
}
`

// RunContract executes the shared parse.Runtime contract suite.
func RunContract(t *testing.T, newRuntime NewRuntimeFunc) {
	t.Helper()
	t.Run("ParseBasics", func(t *testing.T) { contractParseBasics(t, newRuntime) })
	t.Run("Traversal", func(t *testing.T) { contractTraversal(t, newRuntime) })
	t.Run("QueryAndTags", func(t *testing.T) { contractQueryAndTags(t, newRuntime) })
	t.Run("Lifecycle", func(t *testing.T) { contractLifecycle(t, newRuntime) })
	t.Run("Limits", func(t *testing.T) { contractLimits(t, newRuntime) })
	t.Run("UTF16", func(t *testing.T) { contractUTF16(t, newRuntime) })
	t.Run("Concurrency", func(t *testing.T) { contractConcurrency(t, newRuntime) })
	t.Run("Close", func(t *testing.T) { contractClose(t, newRuntime) })
	t.Run("ErrorSeeds", func(t *testing.T) { contractErrorSeeds(t, newRuntime) })
}

func makeRuntime(t *testing.T, newRuntime NewRuntimeFunc, cfg parse.Config) parse.Runtime {
	t.Helper()
	rt := newRuntime(t, cfg)
	if rt == nil {
		t.Fatal("newRuntime returned nil")
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

func mustParse(t *testing.T, rt parse.Runtime, lang parse.Lang, src string) *parse.Tree {
	t.Helper()
	tree, err := rt.Parse(context.Background(), lang, []byte(src))
	if err != nil {
		t.Fatalf("Parse(%v): %v", lang, err)
	}
	if tree == nil {
		t.Fatal("Parse returned nil tree")
	}
	return tree
}

func sameNode(a, b parse.Node) bool {
	if a.Valid() != b.Valid() {
		return false
	}
	if !a.Valid() {
		return true
	}
	if a.Kind() != b.Kind() || a.Field() != b.Field() || a.Span() != b.Span() || a.ChildCount() != b.ChildCount() {
		return false
	}
	asp, aep := a.Points()
	bsp, bep := b.Points()
	return asp == bsp && aep == bep
}

func findNode(root parse.Node, kind string) parse.Node {
	var found parse.Node
	root.Walk(func(n parse.Node) bool {
		if !found.Valid() && n.Kind() == kind {
			found = n
		}
		return !found.Valid()
	})
	return found
}

func hasErrorOrMissingNode(root parse.Node) bool {
	found := false
	root.Walk(func(n parse.Node) bool {
		if n.IsError() || n.IsMissing() {
			found = true
		}
		return !found
	})
	return found
}

func contractParseBasics(t *testing.T, newRuntime NewRuntimeFunc) {
	rt := makeRuntime(t, newRuntime, parse.Config{})

	if _, err := rt.Parse(context.Background(), model.LangUnknown, []byte("int x;")); !errors.Is(err, parse.ErrUnsupportedLang) {
		t.Fatalf("unknown lang error = %v, want ErrUnsupportedLang", err)
	}

	for _, tc := range []struct {
		name string
		lang parse.Lang
		src  string
	}{
		{name: "c", lang: model.LangC, src: contractCSource},
		{name: "cpp", lang: model.LangCPP, src: contractCPPSource},
		{name: "empty", lang: model.LangC, src: ""},
		{name: "comment", lang: model.LangC, src: "/* only a comment */\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := mustParse(t, rt, tc.lang, tc.src)
			defer tree.Release()
			if !bytes.Equal(tree.Source(), []byte(tc.src)) {
				t.Fatal("Tree.Source does not match input")
			}
			root := tree.Root()
			if !root.Valid() {
				t.Fatal("root node is invalid")
			}
			if root.Kind() != "translation_unit" {
				t.Fatalf("root kind = %q, want translation_unit", root.Kind())
			}
			span := root.Span()
			if span.Start != 0 || uint64(span.End) != uint64(len(tc.src)) {
				t.Fatalf("root span = %v, want 0..%d", span, len(tc.src))
			}
			if !IsCleanTree(tree) {
				t.Fatalf("fixture %s is not clean", tc.name)
			}
			if stopped, reason := tree.Stopped(); stopped || reason != parse.StopNone {
				t.Fatalf("Stopped = %v,%v, want false,none", stopped, reason)
			}
			if root.Text() != tc.src {
				t.Fatal("root text does not match source")
			}
		})
	}

	tree := mustParse(t, rt, model.LangC, "int add(int a, int b) { return a + b; }")
	root := tree.Root()
	fn := findNode(root, "function_definition")
	if !fn.Valid() {
		t.Fatal("function_definition not found")
	}
	if declarator := fn.ChildByField("declarator"); !declarator.Valid() {
		t.Fatal("function_definition declarator field missing")
	}
	if parent := fn.Parent(); !sameNode(parent, root) {
		t.Fatal("Parent did not round-trip to root")
	}
	id := findNode(root, "identifier")
	if !id.Valid() || id.Text() == "" {
		t.Fatal("identifier node missing or empty")
	}
	if id.Field() == "" {
		t.Fatal("identifier field should be populated")
	}
	tree.Release()
	if root.Valid() || fn.Valid() {
		t.Fatal("nodes must become invalid after Release")
	}

	errTree, err := rt.Parse(context.Background(), model.LangC, []byte("int x = ;"))
	if err != nil {
		t.Fatalf("syntax error must be tree data, got error %v", err)
	}
	if errTree == nil {
		t.Fatal("syntax error returned nil tree")
	}
	defer errTree.Release()
	errRoot := errTree.Root()
	if !errRoot.HasError() || !hasErrorOrMissingNode(errRoot) {
		t.Fatal("syntax error tree does not expose error nodes")
	}
	if IsCleanTree(errTree) {
		t.Fatal("syntax error tree reported clean")
	}
}

func collectWalk(root parse.Node) []string {
	var out []string
	root.Walk(func(n parse.Node) bool {
		span := n.Span()
		out = append(out, n.Kind()+"|"+n.Field()+"|"+itoa(span.Start)+"|"+itoa(span.End))
		return true
	})
	return out
}

func collectRecursive(root parse.Node) []string {
	var out []string
	var walk func(parse.Node)
	walk = func(n parse.Node) {
		span := n.Span()
		out = append(out, n.Kind()+"|"+n.Field()+"|"+itoa(span.Start)+"|"+itoa(span.End))
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(root)
	return out
}

func itoa(v uint32) string {
	if v == 0 {
		return "0"
	}
	var buf [10]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func contractTraversal(t *testing.T, newRuntime NewRuntimeFunc) {
	rt := makeRuntime(t, newRuntime, parse.Config{})
	tree := mustParse(t, rt, model.LangC, contractCSource)
	defer tree.Release()
	root := tree.Root()
	got := collectWalk(root)
	want := collectRecursive(root)
	if len(got) != len(want) {
		t.Fatalf("walk node count %d != recursive %d", len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("walk/recursive mismatch at %d: %q vs %q", i, got[i], want[i])
		}
	}
	var check func(parse.Node)
	check = func(n parse.Node) {
		named := n.NamedChildCount()
		if named > n.ChildCount() {
			t.Fatalf("%s: named children %d > children %d", n.Kind(), named, n.ChildCount())
		}
		var prev parse.Node
		for i := 0; i < named; i++ {
			child := n.NamedChild(i)
			if !child.Valid() {
				t.Fatalf("%s: named child %d invalid", n.Kind(), i)
			}
			if prev.Valid() && !sameNode(prev.NextNamedSibling(), child) {
				t.Fatalf("%s: NextNamedSibling mismatch at %d", n.Kind(), i)
			}
			if !sameNode(child.Parent(), n) {
				t.Fatalf("%s: child parent mismatch at %d", n.Kind(), i)
			}
			prev = child
		}
		for i := 0; i < n.ChildCount(); i++ {
			check(n.Child(i))
		}
	}
	check(root)
}

func contractQueryAndTags(t *testing.T, newRuntime NewRuntimeFunc) {
	rt := makeRuntime(t, newRuntime, parse.Config{})
	if issues := rt.ValidateQueryPatterns(); len(issues) != 0 {
		t.Fatalf("ValidateQueryPatterns returned %d issues: %+v", len(issues), issues)
	}
	kinds := []parse.QueryKind{
		parse.QuerySymbols,
		parse.QueryScopes,
		parse.QueryCalls,
		parse.QueryFields,
		parse.QueryMacros,
	}
	for _, tc := range []struct {
		lang parse.Lang
		src  string
	}{
		{lang: model.LangC, src: contractCSource},
		{lang: model.LangCPP, src: contractCPPSource},
	} {
		tree := mustParse(t, rt, tc.lang, tc.src)
		for _, kind := range kinds {
			count := 0
			err := rt.Query(context.Background(), tc.lang, tree, kind, func(m parse.Match) bool {
				count++
				if m.Kind != kind {
					t.Errorf("match kind = %v, want %v", m.Kind, kind)
				}
				for _, cap := range m.Captures {
					if !cap.Node.Valid() {
						t.Errorf("capture %q has invalid node", cap.Name)
					}
					if uint64(cap.Span.End) > uint64(len(tc.src)) || cap.Span.End < cap.Span.Start {
						t.Errorf("capture %q span out of bounds: %v", cap.Name, cap.Span)
					}
				}
				return true
			})
			if err != nil {
				t.Fatalf("Query(%v,%v): %v", tc.lang, kind, err)
			}
			if count == 0 {
				t.Fatalf("Query(%v,%v) had no fixture matches", tc.lang, kind)
			}
		}
		// Early stop returns nil, not ErrTruncated.
		stopped := 0
		if err := rt.Query(context.Background(), tc.lang, tree, parse.QueryAll, func(parse.Match) bool {
			stopped++
			return false
		}); err != nil {
			t.Fatalf("early stop error = %v", err)
		}
		if stopped != 1 {
			t.Fatalf("early stop callbacks = %d, want 1", stopped)
		}
		if err := rt.Query(context.Background(), tc.lang, tree, 0, func(parse.Match) bool { return true }); !errors.Is(err, parse.ErrInvalidArgument) {
			t.Fatalf("zero kind error = %v, want ErrInvalidArgument", err)
		}
		if err := rt.Query(context.Background(), tc.lang, tree, parse.QuerySymbols, nil); !errors.Is(err, parse.ErrInvalidArgument) {
			t.Fatalf("nil callback error = %v, want ErrInvalidArgument", err)
		}
		if err := rt.Query(context.Background(), tc.lang, nil, parse.QuerySymbols, func(parse.Match) bool { return true }); !errors.Is(err, parse.ErrTreeClosed) {
			t.Fatalf("nil tree query error = %v, want ErrTreeClosed", err)
		}
		tags, err := rt.Tags(context.Background(), tc.lang, tree)
		if err != nil {
			t.Fatalf("Tags: %v", err)
		}
		if len(tags) == 0 {
			t.Fatalf("Tags(%v) returned no tags", tc.lang)
		}
		for _, tag := range tags {
			if tag.Kind == "" || tag.Name == "" {
				t.Fatalf("incomplete tag: %+v", tag)
			}
			if !strings.HasPrefix(tag.Kind, "definition.") && !strings.HasPrefix(tag.Kind, "reference.") {
				t.Fatalf("unexpected tag kind %q", tag.Kind)
			}
			if uint64(tag.Span.End) > uint64(len(tc.src)) || tag.Span.End < tag.Span.Start {
				t.Fatalf("tag span out of bounds: %+v", tag)
			}
			if tag.NameSpan.Start < tag.Span.Start || tag.NameSpan.End > tag.Span.End {
				t.Fatalf("tag name span outside span: %+v", tag)
			}
		}
		tree.Release()
		if err := rt.Query(context.Background(), tc.lang, tree, parse.QuerySymbols, func(parse.Match) bool { return true }); !errors.Is(err, parse.ErrTreeClosed) {
			t.Fatalf("released tree query error = %v, want ErrTreeClosed", err)
		}
	}

	// C tags semantics: struct Vec copy; is a use, not a type definition.
	tree := mustParse(t, rt, model.LangC, contractCSource)
	defer tree.Release()
	tags, err := rt.Tags(context.Background(), model.LangC, tree)
	if err != nil {
		t.Fatalf("Tags: %v", err)
	}
	want := map[string]string{
		"Vec":   "definition.type",
		"sum":   "definition.function",
		"run":   "definition.function",
		"x":     "definition.field",
		"SCALE": "definition.macro",
	}
	for name, kind := range want {
		if !hasTag(tags, kind, name) {
			t.Fatalf("missing tag %s %s in %+v", kind, name, tags)
		}
	}
	useIdx := strings.Index(contractCSource, "struct Vec copy;")
	if useIdx < 0 {
		t.Fatal("fixture lost struct use")
	}
	for _, tag := range tags {
		if tag.Kind == "definition.type" && tag.Name == "Vec" {
			if int(tag.Span.Start) <= useIdx && useIdx < int(tag.Span.End) {
				t.Fatalf("struct use produced a type definition tag: %+v", tag)
			}
		}
	}

	cppTree := mustParse(t, rt, model.LangCPP, contractCPPSource)
	defer cppTree.Release()
	cppTags, err := rt.Tags(context.Background(), model.LangCPP, cppTree)
	if err != nil {
		t.Fatalf("C++ Tags: %v", err)
	}
	for _, wantTag := range []struct{ kind, name string }{
		{"definition.module", "ns"},
		{"definition.class", "Box"},
		{"definition.method", "get"},
		{"definition.field", "value_"},
		{"definition.type", "Size"},
		{"definition.macro", "CPLUS_LIMIT"},
	} {
		if !hasTag(cppTags, wantTag.kind, wantTag.name) {
			t.Fatalf("missing C++ tag %s %s in %+v", wantTag.kind, wantTag.name, cppTags)
		}
	}

	// Match limit truncation is explicit.
	truncRT := makeRuntime(t, newRuntime, parse.Config{MaxMatches: 1})
	truncTree := mustParse(t, truncRT, model.LangC, contractCSource)
	defer truncTree.Release()
	var got []parse.Match
	err = truncRT.Query(context.Background(), model.LangC, truncTree, parse.QueryAll, func(m parse.Match) bool {
		got = append(got, m)
		return true
	})
	if !errors.Is(err, parse.ErrTruncated) {
		t.Fatalf("truncated query error = %v, want ErrTruncated", err)
	}
	if len(got) != 1 || !got[0].Truncated {
		t.Fatalf("truncated query matches = %+v, want one match with Truncated", got)
	}
}

func hasTag(tags []parse.Tag, kind, name string) bool {
	for _, tag := range tags {
		if tag.Kind == kind && tag.Name == name {
			return true
		}
	}
	return false
}

func contractLifecycle(t *testing.T, newRuntime NewRuntimeFunc) {
	rt := makeRuntime(t, newRuntime, parse.Config{})
	src := []byte(contractCSource)

	tree := mustParse(t, rt, model.LangC, string(src))
	root := tree.Root()
	tree.Release()
	tree.Release()
	if !tree.Released() || root.Valid() {
		t.Fatal("release did not invalidate tree/nodes")
	}
	// Node accessors must be safe after release.
	if root.Kind() != "" || root.Text() != "" || root.ChildCount() != 0 || root.Parent().Valid() {
		t.Fatal("released node returned non-zero values")
	}
	next := mustParse(t, rt, model.LangC, "int y;")
	if !next.Root().Valid() {
		t.Fatal("double release damaged later parse")
	}
	next.Release()

	old := mustParse(t, rt, model.LangC, string(src))
	oldRoot := old.Root()
	same, err := rt.Reparse(context.Background(), model.LangC, append([]byte(nil), src...), old, nil)
	if err != nil {
		t.Fatalf("no-edit Reparse: %v", err)
	}
	if same != old || old.Released() {
		t.Fatal("no-edit same-source Reparse must return old without releasing it")
	}
	if !oldRoot.Valid() {
		t.Fatal("no-edit Reparse invalidated old nodes")
	}
	same.Release()
	same.Release()

	old2 := mustParse(t, rt, model.LangC, string(src))
	old2Root := old2.Root()
	newSrc := append([]byte(src), []byte("int extra;\n")...)
	diff, err := rt.Reparse(context.Background(), model.LangC, newSrc, old2, nil)
	if err != nil {
		t.Fatalf("no-edit different-source Reparse: %v", err)
	}
	if diff == old2 {
		t.Fatal("different-source Reparse returned old tree")
	}
	if !old2.Released() || old2Root.Valid() {
		t.Fatal("old tree/nodes must be invalid after consuming Reparse")
	}
	fresh := mustParse(t, rt, model.LangC, string(newSrc))
	if d1, e1 := DigestTree(diff); e1 != nil {
		t.Fatalf("digest diff: %v", e1)
	} else if d2, e2 := DigestTree(fresh); e2 != nil {
		t.Fatalf("digest fresh: %v", e2)
	} else if d1 != d2 {
		t.Fatalf("fresh fallback digest mismatch: %s", FirstDifference(diff.Root(), fresh.Root()))
	}
	diff.Release()
	fresh.Release()

	// Successful incremental edit consumes old and matches fresh.
	old3 := mustParse(t, rt, model.LangC, string(src))
	old3Root := old3.Root()
	edit, editedSrc := MakeByteEdit(src, len(src), len(src), "int tail;\n")
	inc, err := rt.Reparse(context.Background(), model.LangC, editedSrc, old3, []parse.Edit{edit})
	if err != nil {
		t.Fatalf("Reparse edit: %v", err)
	}
	if !old3.Released() || old3Root.Valid() {
		t.Fatal("old tree/nodes not invalid after successful Reparse")
	}
	old3.Release()
	freshEdited := mustParse(t, rt, model.LangC, string(editedSrc))
	if d1, e1 := DigestTree(inc); e1 != nil {
		t.Fatalf("digest inc: %v", e1)
	} else if d2, e2 := DigestTree(freshEdited); e2 != nil {
		t.Fatalf("digest fresh: %v", e2)
	} else if d1 != d2 {
		t.Fatalf("incremental digest mismatch: %s", FirstDifference(inc.Root(), freshEdited.Root()))
	}
	inc.Release()
	freshEdited.Release()

	// Invalid edits return ErrEditsMismatch and still consume old.
	validEdit, _ := MakeByteEdit(src, 0, 0, " ")
	badPoint := validEdit
	badPoint.StartPosition.Row += 1
	e1, _ := MakeByteEdit(src, 10, 10, "x")
	e2, _ := MakeByteEdit(src, 4, 4, "y")
	cases := []struct {
		name  string
		edits []parse.Edit
	}{
		{name: "start_after_old_end", edits: []parse.Edit{{StartByte: 5, OldEndByte: 3, NewEndByte: 5}}},
		{name: "old_end_out_of_bounds", edits: []parse.Edit{{StartByte: 0, OldEndByte: uint32(len(src) + 1), NewEndByte: 1}}},
		{name: "new_end_before_start", edits: []parse.Edit{{StartByte: 5, OldEndByte: 5, NewEndByte: 3}}},
		{name: "wrong_point", edits: []parse.Edit{badPoint}},
		{name: "non_monotonic", edits: []parse.Edit{e1, e2}},
	}
	for _, tc := range cases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			old := mustParse(t, rt, model.LangC, string(src))
			oldRoot := old.Root()
			out, err := rt.Reparse(context.Background(), model.LangC, []byte("int x;"), old, tc.edits)
			if !errors.Is(err, parse.ErrEditsMismatch) {
				t.Fatalf("error = %v, want ErrEditsMismatch", err)
			}
			if out != nil {
				out.Release()
				t.Fatal("invalid edit returned a tree")
			}
			if !old.Released() || oldRoot.Valid() {
				t.Fatal("old tree must be consumed on edit failure")
			}
		})
	}
	t.Run("invalid_source_mismatch", func(t *testing.T) {
		old := mustParse(t, rt, model.LangC, string(src))
		edit, _ := MakeByteEdit(src, 0, 0, " ")
		if _, err := rt.Reparse(context.Background(), model.LangC, []byte("int unrelated;"), old, []parse.Edit{edit}); !errors.Is(err, parse.ErrEditsMismatch) {
			t.Fatalf("error = %v, want ErrEditsMismatch", err)
		}
		if !old.Released() {
			t.Fatal("old tree must be consumed on edit mismatch")
		}
	})
}

func contractLimits(t *testing.T, newRuntime NewRuntimeFunc) {
	rt := makeRuntime(t, newRuntime, parse.Config{MaxSourceBytes: 6})
	tree, err := rt.Parse(context.Background(), model.LangC, []byte("int x;"))
	if err != nil {
		t.Fatalf("boundary source rejected: %v", err)
	}
	tree.Release()
	tooLarge := []byte("int xy;")
	if _, err := rt.Parse(context.Background(), model.LangC, tooLarge); !errors.Is(err, parse.ErrTooLarge) {
		t.Fatalf("too large error = %v, want ErrTooLarge", err)
	}
	if _, err := rt.ParseUTF16(context.Background(), model.LangC, utf16.Encode([]rune("int xyz;"))); !errors.Is(err, parse.ErrTooLarge) {
		t.Fatalf("UTF-16 too large error = %v, want ErrTooLarge", err)
	}

	// Context cancellation enters Runtime and produces StopError.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if tree, err := rt.Parse(ctx, model.LangC, []byte("int x;")); !errors.Is(err, parse.ErrStopped) || tree != nil {
		t.Fatalf("canceled parse = %v, %v; want nil, ErrStopped", tree, err)
	} else {
		var stop *parse.StopError
		if !errors.As(err, &stop) || stop.Reason != parse.StopCancelled || stop.Partial {
			t.Fatalf("canceled StopError = %+v", stop)
		}
	}
	deadlineCtx, deadlineCancel := context.WithDeadline(context.Background(), timeInPast())
	defer deadlineCancel()
	if tree, err := rt.Parse(deadlineCtx, model.LangC, []byte("int x;")); !errors.Is(err, parse.ErrStopped) || tree != nil {
		t.Fatalf("expired deadline parse = %v, %v; want nil, ErrStopped", tree, err)
	} else {
		var stop *parse.StopError
		if !errors.As(err, &stop) || stop.Reason != parse.StopTimeout || stop.Partial {
			t.Fatalf("deadline StopError = %+v", stop)
		}
	}

	limitsRT := makeRuntime(t, newRuntime, parse.Config{WorkLimits: &parse.WorkLimits{NodeLimit: 1}})
	stopTree, err := limitsRT.Parse(context.Background(), model.LangC, []byte(contractCSource))
	if !errors.Is(err, parse.ErrStopped) {
		t.Fatalf("node limit error = %v, want ErrStopped", err)
	}
	var stopErr *parse.StopError
	if !errors.As(err, &stopErr) || stopErr.Reason != parse.StopNodeLimit {
		t.Fatalf("node limit StopError = %+v", stopErr)
	}
	if stopTree != nil {
		if !stopErr.Partial {
			t.Fatal("partial tree returned but StopError.Partial is false")
		}
		if stopped, reason := stopTree.Stopped(); !stopped || reason != parse.StopNodeLimit {
			t.Fatalf("partial tree Stopped = %v,%v", stopped, reason)
		}
		stopTree.Release()
	}

	negRT := makeRuntime(t, newRuntime, parse.Config{WorkLimits: &parse.WorkLimits{IterationLimit: -1, NodeLimit: -1}})
	negTree := mustParse(t, negRT, model.LangC, contractCSource)
	if !IsCleanTree(negTree) {
		t.Fatal("negative work limits should normalize to defaults")
	}
	negTree.Release()

	// WorkLimits disable incremental reuse and fall back to a fresh parse.
	normal := makeRuntime(t, newRuntime, parse.Config{})
	old := mustParse(t, normal, model.LangC, contractCSource)
	edit, edited := MakeByteEdit([]byte(contractCSource), len(contractCSource), len(contractCSource), "int z;\n")
	limitedTree, err := limitsRT.Reparse(context.Background(), model.LangC, edited, old, []parse.Edit{edit})
	if !errors.Is(err, parse.ErrStopped) {
		t.Fatalf("WorkLimits Reparse error = %v, want ErrStopped (fresh fallback)", err)
	}
	var repStop *parse.StopError
	if !errors.As(err, &repStop) || repStop.Reason != parse.StopNodeLimit {
		t.Fatalf("WorkLimits Reparse StopError = %+v", repStop)
	}
	if !old.Released() {
		t.Fatal("old tree must be consumed by WorkLimits Reparse")
	}
	if limitedTree != nil {
		limitedTree.Release()
	}
}

func timeInPast() time.Time {
	return time.Now().Add(-time.Hour)
}

func contractUTF16(t *testing.T, newRuntime NewRuntimeFunc) {
	rt := makeRuntime(t, newRuntime, parse.Config{})
	src := "int café(int a) { return a; } // 😀 comment\n"
	units := utf16.Encode([]rune(src))
	tree, err := rt.ParseUTF16(context.Background(), model.LangC, units)
	if err != nil {
		t.Fatalf("ParseUTF16: %v", err)
	}
	root := tree.Root()
	if !root.Valid() {
		t.Fatal("UTF-16 root invalid")
	}
	if !bytes.Equal(tree.Source(), []byte(src)) {
		t.Fatal("UTF-16 tree canonical source mismatch")
	}
	span := root.Span()
	u16, ok := rt.UTF16Range(tree, span)
	if !ok || u16.Start != 0 || u16.End != uint32(len(units)) {
		t.Fatalf("root UTF16Range = %+v,%v; want 0..%d", u16, ok, len(units))
	}
	back, ok := rt.ByteRange(tree, u16)
	if !ok || back != span {
		t.Fatalf("ByteRange roundtrip = %+v,%v; want %+v", back, ok, span)
	}
	comment := findNode(root, "comment")
	if !comment.Valid() {
		t.Fatal("comment node missing")
	}
	cspan := comment.Span()
	cu16, ok := rt.UTF16Range(tree, cspan)
	if !ok || cu16.End <= cu16.Start {
		t.Fatalf("comment UTF16Range = %+v,%v", cu16, ok)
	}
	cback, ok := rt.ByteRange(tree, cu16)
	if !ok || cback != cspan {
		t.Fatalf("comment ByteRange roundtrip = %+v,%v; want %+v", cback, ok, cspan)
	}

	// Ordinary UTF-8 trees reject UTF-16 range conversion.
	utf8Tree := mustParse(t, rt, model.LangC, src)
	if _, ok := rt.UTF16Range(utf8Tree, utf8Tree.Root().Span()); ok {
		t.Fatal("UTF-8 tree returned a UTF-16 range")
	}
	if _, ok := rt.ByteRange(utf8Tree, parse.UTF16Span{Start: 0, End: 1}); ok {
		t.Fatal("UTF-8 tree returned a byte range for UTF-16")
	}
	utf8Tree.Release()

	// No-edit ReparseUTF16 returns the same tree.
	same, err := rt.ReparseUTF16(context.Background(), model.LangC, units, tree, nil)
	if err != nil {
		t.Fatalf("no-edit ReparseUTF16: %v", err)
	}
	if same != tree || tree.Released() {
		t.Fatal("no-edit ReparseUTF16 must return old without releasing it")
	}
	tree.Release()

	// UTF-16 incremental edit matches fresh.
	oldUnits := utf16.Encode([]rune(src))
	oldTree, err := rt.ParseUTF16(context.Background(), model.LangC, oldUnits)
	if err != nil {
		t.Fatalf("ParseUTF16 old: %v", err)
	}
	byteIdx := strings.Index(src, "café")
	startU := len(utf16.Encode([]rune(src[:byteIdx])))
	repl := utf16.Encode([]rune("cafè"))
	edit, newUnits := MakeUTF16Edit(oldUnits, startU, startU+4, repl)
	incTree, err := rt.ReparseUTF16(context.Background(), model.LangC, newUnits, oldTree, []parse.UTF16Edit{edit})
	if err != nil {
		t.Fatalf("ReparseUTF16: %v", err)
	}
	if !oldTree.Released() {
		t.Fatal("old UTF-16 tree not consumed")
	}
	freshTree, err := rt.ParseUTF16(context.Background(), model.LangC, newUnits)
	if err != nil {
		t.Fatalf("fresh ParseUTF16: %v", err)
	}
	if d1, e1 := DigestTree(incTree); e1 != nil {
		t.Fatalf("digest inc: %v", e1)
	} else if d2, e2 := DigestTree(freshTree); e2 != nil {
		t.Fatalf("digest fresh: %v", e2)
	} else if d1 != d2 {
		t.Fatalf("UTF-16 incremental mismatch: %s", FirstDifference(incTree.Root(), freshTree.Root()))
	}
	incTree.Release()
	freshTree.Release()

	// Lone surrogates must fail safely: either an error or the parser's
	// documented U+FFFD replacement, never ErrInternal or a panic.
	badTree, err := rt.ParseUTF16(context.Background(), model.LangC, []uint16{0xD800})
	if errors.Is(err, parse.ErrInternal) {
		t.Fatalf("lone surrogate produced ErrInternal: %v", err)
	}
	if err != nil {
		if badTree != nil {
			badTree.Release()
			t.Fatalf("lone surrogate parse returned tree and error: %v", err)
		}
	} else {
		if badTree == nil {
			t.Fatal("lone surrogate parse returned nil tree without error")
		}
		if !badTree.Root().Valid() {
			t.Fatal("lone surrogate tree root invalid")
		}
		if !bytes.Equal(badTree.Source(), []byte("\uFFFD")) {
			t.Fatalf("lone surrogate canonical source = %q, want U+FFFD", badTree.Source())
		}
		badTree.Release()
	}
}

func contractConcurrency(t *testing.T, newRuntime NewRuntimeFunc) {
	rt := makeRuntime(t, newRuntime, parse.Config{})
	tree := mustParse(t, rt, model.LangC, contractCSource)
	defer tree.Release()

	baseCount := 0
	if err := rt.Query(context.Background(), model.LangC, tree, parse.QuerySymbols, func(parse.Match) bool {
		baseCount++
		return true
	}); err != nil {
		t.Fatalf("base query: %v", err)
	}
	baseTags, err := rt.Tags(context.Background(), model.LangC, tree)
	if err != nil {
		t.Fatalf("base tags: %v", err)
	}
	baseDigest, err := DigestTree(tree)
	if err != nil {
		t.Fatalf("base digest: %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 8; i++ {
				count := 0
				if err := rt.Query(context.Background(), model.LangC, tree, parse.QuerySymbols, func(parse.Match) bool {
					count++
					return true
				}); err != nil {
					errCh <- err
					return
				}
				if count != baseCount {
					errCh <- errors.New("concurrent query count mismatch")
					return
				}
				tags, err := rt.Tags(context.Background(), model.LangC, tree)
				if err != nil {
					errCh <- err
					return
				}
				if len(tags) != len(baseTags) {
					errCh <- errors.New("concurrent tags count mismatch")
					return
				}
				parsed, err := rt.Parse(context.Background(), model.LangC, []byte(contractCSource))
				if err != nil {
					errCh <- err
					return
				}
				d, err := DigestTree(parsed)
				parsed.Release()
				if err != nil {
					errCh <- err
					return
				}
				if d != baseDigest {
					errCh <- errors.New("concurrent parse digest mismatch")
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent error: %v", err)
	}
}

func contractClose(t *testing.T, newRuntime NewRuntimeFunc) {
	rt := newRuntime(t, parse.Config{})
	tree := mustParse(t, rt, model.LangC, contractCSource)
	if err := rt.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := rt.Parse(context.Background(), model.LangC, []byte("int x;")); !errors.Is(err, parse.ErrClosed) {
		t.Fatalf("Parse after Close error = %v", err)
	}
	if _, err := rt.ParseUTF16(context.Background(), model.LangC, []uint16{'i'}); !errors.Is(err, parse.ErrClosed) {
		t.Fatalf("ParseUTF16 after Close error = %v", err)
	}
	if err := rt.Query(context.Background(), model.LangC, tree, parse.QuerySymbols, func(parse.Match) bool { return true }); !errors.Is(err, parse.ErrClosed) {
		t.Fatalf("Query after Close error = %v", err)
	}
	if _, err := rt.Tags(context.Background(), model.LangC, tree); !errors.Is(err, parse.ErrClosed) {
		t.Fatalf("Tags after Close error = %v", err)
	}
	if _, err := rt.Reparse(context.Background(), model.LangC, []byte("int y;"), tree, nil); !errors.Is(err, parse.ErrClosed) {
		t.Fatalf("Reparse after Close error = %v", err)
	}
	if !tree.Root().Valid() {
		t.Fatal("Close must not release caller-owned trees")
	}
	tree.Release()
}

func contractErrorSeeds(t *testing.T, newRuntime NewRuntimeFunc) {
	rt := makeRuntime(t, newRuntime, parse.Config{})
	seeds := []struct {
		lang parse.Lang
		src  string
	}{
		{model.LangC, ""},
		{model.LangC, "\x00\x00\x00"},
		{model.LangC, "int x = ;"},
		{model.LangC, "/* unterminated"},
		{model.LangC, "int f() { if (1) { return 1; }"},
		{model.LangC, "#define M(a,b) a##b\n#define N(a) M(a,\n"},
		{model.LangC, "#if 0\n{{{{\n#endif\nint ok;"},
		{model.LangC, "typedef struct { int a; } S; struct S v;"},
		{model.LangC, strings.Repeat("(", 64)},
		{model.LangC, "int f(void) { return 1; }\x80\xff"},
		{model.LangCPP, ""},
		{model.LangCPP, "namespace n { class C {"},
		{model.LangCPP, "auto s = R\"raw(unterminated"},
		{model.LangCPP, "template <typename T> T f(T x) { return x <; }"},
		{model.LangCPP, "/* truncated"},
		{model.LangCPP, strings.Repeat("{", 64)},
		{model.LangCPP, "int f() { return 1; }\xfe\xff"},
	}
	for i, seed := range seeds {
		lang, src := seed.lang, seed.src
		{
			tree, err := rt.Parse(context.Background(), lang, []byte(src))
			if errors.Is(err, parse.ErrInternal) {
				t.Fatalf("seed %v[%d] returned ErrInternal: %v", lang, i, err)
			}
			if err != nil && !errors.Is(err, parse.ErrStopped) && !errors.Is(err, parse.ErrTooLarge) {
				t.Fatalf("seed %v[%d] unexpected error: %v", lang, i, err)
			}
			if tree == nil {
				continue
			}
			root := tree.Root()
			if !root.Valid() {
				t.Fatalf("seed %v[%d] returned tree with invalid root", lang, i)
			}
			root.Walk(func(n parse.Node) bool {
				span := n.Span()
				if span.End < span.Start || uint64(span.End) > uint64(len(src)) {
					t.Errorf("seed %v[%d] node span out of bounds: %v", lang, i, span)
				}
				return true
			})
			tree.Release()
		}
	}
}
