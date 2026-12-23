package gotree_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/parsetest"
)

type editStep struct {
	start       int
	oldEnd      int
	replacement string
}

func applyEditSteps(t *testing.T, src []byte, steps []editStep) ([]parse.Edit, []byte) {
	t.Helper()
	cur := append([]byte(nil), src...)
	out := make([]parse.Edit, 0, len(steps))
	for i, st := range steps {
		if st.start < 0 || st.oldEnd < st.start || st.oldEnd > len(cur) {
			t.Fatalf("edit step %d out of range: %d..%d (len=%d)", i, st.start, st.oldEnd, len(cur))
		}
		edit, next := parsetest.MakeByteEdit(cur, st.start, st.oldEnd, st.replacement)
		out = append(out, edit)
		cur = next
	}
	return out, cur
}

func subIndex(t *testing.T, src []byte, sub string) int {
	t.Helper()
	i := bytes.Index(src, []byte(sub))
	if i < 0 {
		t.Fatalf("substring %q not found in source", sub)
	}
	return i
}

func requireSameStructure(t *testing.T, inc, fresh *parse.Tree, label string) {
	t.Helper()
	if !parsetest.IsCleanTree(fresh) {
		t.Fatalf("%s: fresh tree is not clean", label)
	}
	if !parsetest.IsCleanTree(inc) {
		t.Fatalf("%s: incremental tree is not clean: %s", label, parsetest.FirstDifference(inc.Root(), fresh.Root()))
	}
	incDigest, err := parsetest.DigestTree(inc)
	if err != nil {
		t.Fatalf("%s: digest incremental: %v", label, err)
	}
	freshDigest, err := parsetest.DigestTree(fresh)
	if err != nil {
		t.Fatalf("%s: digest fresh: %v", label, err)
	}
	if incDigest != freshDigest {
		t.Fatalf("%s: digest mismatch inc=%x fresh=%x: %s", label, incDigest, freshDigest,
			parsetest.FirstDifference(inc.Root(), fresh.Root()))
	}
	if diff := parsetest.FirstDifference(inc.Root(), fresh.Root()); diff != "" {
		t.Fatalf("%s: structure mismatch: %s", label, diff)
	}
	incDump, err := parsetest.CanonicalDump(inc.Root())
	if err != nil {
		t.Fatalf("%s: canonical dump incremental: %v", label, err)
	}
	freshDump, err := parsetest.CanonicalDump(fresh.Root())
	if err != nil {
		t.Fatalf("%s: canonical dump fresh: %v", label, err)
	}
	if incDump != freshDump {
		t.Fatalf("%s: canonical dump mismatch: %s", label, firstCanonicalDifference(freshDump, incDump))
	}
}

func collectQuery(t *testing.T, rt parse.Runtime, lang parse.Lang, tree *parse.Tree, label string) []string {
	t.Helper()
	var out []string
	err := rt.Query(context.Background(), lang, tree, parse.QueryAll, func(m parse.Match) bool {
		caps := make([]string, 0, len(m.Captures))
		for _, c := range m.Captures {
			caps = append(caps, fmt.Sprintf("%s@%d..%d", c.Name, c.Span.Start, c.Span.End))
		}
		out = append(out, fmt.Sprintf("%d/%d:%s", m.Kind, m.Pattern, strings.Join(caps, ",")))
		return true
	})
	if err != nil {
		t.Fatalf("%s: Query: %v", label, err)
	}
	return out
}

func assertQueryAndTagsEqual(t *testing.T, rt parse.Runtime, lang parse.Lang, inc, fresh *parse.Tree, label string) {
	t.Helper()
	incQuery := collectQuery(t, rt, lang, inc, label+" inc")
	freshQuery := collectQuery(t, rt, lang, fresh, label+" fresh")
	if !reflect.DeepEqual(incQuery, freshQuery) {
		t.Fatalf("%s: query results differ (inc=%d fresh=%d)", label, len(incQuery), len(freshQuery))
	}
	incTags, err := rt.Tags(context.Background(), lang, inc)
	if err != nil {
		t.Fatalf("%s: tags incremental: %v", label, err)
	}
	freshTags, err := rt.Tags(context.Background(), lang, fresh)
	if err != nil {
		t.Fatalf("%s: tags fresh: %v", label, err)
	}
	if !reflect.DeepEqual(incTags, freshTags) {
		t.Fatalf("%s: tag results differ (inc=%d fresh=%d)", label, len(incTags), len(freshTags))
	}
}

func compareIncremental(t *testing.T, rt parse.Runtime, al *parsetest.IncrementalAllowlist, lang parse.Lang,
	editClass string, inc, fresh *parse.Tree, label string) {
	t.Helper()
	if !parsetest.IsCleanTree(fresh) {
		t.Fatalf("%s: fresh tree is not clean", label)
	}
	if !parsetest.IsCleanTree(inc) {
		if al != nil {
			if err := al.Check(langName(lang), editClass, inc.Root(), fresh.Root()); err == nil {
				return
			} else {
				t.Fatalf("%s: %v", label, err)
			}
		}
		t.Fatalf("%s: incremental tree is not clean: %s", label, parsetest.FirstDifference(inc.Root(), fresh.Root()))
	}
	incDigest, err := parsetest.DigestTree(inc)
	if err != nil {
		t.Fatalf("%s: digest incremental: %v", label, err)
	}
	freshDigest, err := parsetest.DigestTree(fresh)
	if err != nil {
		t.Fatalf("%s: digest fresh: %v", label, err)
	}
	if incDigest != freshDigest || parsetest.FirstDifference(inc.Root(), fresh.Root()) != "" {
		if al != nil {
			if err := al.Check(langName(lang), editClass, inc.Root(), fresh.Root()); err == nil {
				return
			} else {
				t.Fatalf("%s: %v", label, err)
			}
		}
		t.Fatalf("%s: incremental mismatch inc=%x fresh=%x: %s", label, incDigest, freshDigest,
			parsetest.FirstDifference(inc.Root(), fresh.Root()))
	}
	assertQueryAndTagsEqual(t, rt, lang, inc, fresh, label)
}

type incrementalCase struct {
	name      string
	lang      parse.Lang
	editClass string
	fixture   string
	steps     func(t *testing.T, src []byte) []editStep
}

func TestIncrementalCleanEquality(t *testing.T) {
	al, err := parsetest.LoadIncrementalAllowlist(filepath.Join("testdata", "incremental_allowlist.json"))
	if err != nil {
		t.Fatalf("load allowlist: %v", err)
	}
	rt := newTestRuntime(t, parse.Config{})
	cases := []incrementalCase{
		{
			name: "c_insert_end", lang: model.LangC, editClass: "insert", fixture: "c/basic.c",
			steps: func(t *testing.T, src []byte) []editStep {
				return []editStep{{start: len(src), oldEnd: len(src), replacement: "int tail;\n"}}
			},
		},
		{
			name: "c_insert_mid", lang: model.LangC, editClass: "insert", fixture: "c/basic.c",
			steps: func(t *testing.T, src []byte) []editStep {
				p := subIndex(t, src, "#define BUFFER_SIZE 64\n")
				p += len("#define BUFFER_SIZE 64\n")
				return []editStep{{start: p, oldEnd: p, replacement: "int inserted = 1;\n"}}
			},
		},
		{
			name: "c_delete_define", lang: model.LangC, editClass: "delete", fixture: "c/basic.c",
			steps: func(t *testing.T, src []byte) []editStep {
				p := subIndex(t, src, "#define BUFFER_SIZE 64\n")
				return []editStep{{start: p, oldEnd: p + len("#define BUFFER_SIZE 64\n")}}
			},
		},
		{
			name: "c_replace_same_len", lang: model.LangC, editClass: "replace", fixture: "c/basic.c",
			steps: func(t *testing.T, src []byte) []editStep {
				p := subIndex(t, src, "int add(int a, int b)")
				p += len("int ")
				return []editStep{{start: p, oldEnd: p + len("add"), replacement: "sub"}}
			},
		},
		{
			name: "c_replace_len_change", lang: model.LangC, editClass: "replace", fixture: "c/basic.c",
			steps: func(t *testing.T, src []byte) []editStep {
				p := subIndex(t, src, "return sum;")
				return []editStep{{start: p, oldEnd: p + len("return sum;"), replacement: "return sum + 1;"}}
			},
		},
		{
			name: "c_multi_insert", lang: model.LangC, editClass: "multi", fixture: "c/basic.c",
			steps: func(t *testing.T, src []byte) []editStep {
				first := "int first_multi;\n"
				p := subIndex(t, src, "static int add")
				return []editStep{
					{start: 0, oldEnd: 0, replacement: first},
					{start: p + len(first), oldEnd: p + len(first), replacement: "int second_multi;\n"},
				}
			},
		},
		{
			name: "cpp_insert_end", lang: model.LangCPP, editClass: "insert", fixture: "cpp/basic.cpp",
			steps: func(t *testing.T, src []byte) []editStep {
				return []editStep{{start: len(src), oldEnd: len(src), replacement: "int cpp_tail = 1;\n"}}
			},
		},
		{
			name: "cpp_insert_namespace", lang: model.LangCPP, editClass: "insert", fixture: "cpp/basic.cpp",
			steps: func(t *testing.T, src []byte) []editStep {
				p := subIndex(t, src, "namespace demo {\n")
				p += len("namespace demo {\n")
				return []editStep{{start: p, oldEnd: p, replacement: "int cpp_inserted = 1;\n"}}
			},
		},
		{
			name: "cpp_delete_define", lang: model.LangCPP, editClass: "delete", fixture: "cpp/basic.cpp",
			steps: func(t *testing.T, src []byte) []editStep {
				p := subIndex(t, src, "#define LIMIT 10\n")
				return []editStep{{start: p, oldEnd: p + len("#define LIMIT 10\n")}}
			},
		},
		{
			name: "cpp_replace_field", lang: model.LangCPP, editClass: "replace", fixture: "cpp/basic.cpp",
			steps: func(t *testing.T, src []byte) []editStep {
				p := subIndex(t, src, "int value_;")
				return []editStep{{start: p, oldEnd: p + len("int value_;"), replacement: "long value_;"}}
			},
		},
		{
			name: "cpp_replace_return", lang: model.LangCPP, editClass: "replace", fixture: "cpp/basic.cpp",
			steps: func(t *testing.T, src []byte) []editStep {
				p := subIndex(t, src, "return value_;")
				return []editStep{{start: p, oldEnd: p + len("return value_;"), replacement: "return value_ + 1;"}}
			},
		},
		{
			name: "cpp_multi_insert", lang: model.LangCPP, editClass: "multi", fixture: "cpp/basic.cpp",
			steps: func(t *testing.T, src []byte) []editStep {
				first := "/* multi */\n"
				p := subIndex(t, src, "namespace demo {\n")
				p += len("namespace demo {\n") + len(first)
				return []editStep{
					{start: 0, oldEnd: 0, replacement: first},
					{start: p, oldEnd: p, replacement: "int cpp_multi = 2;\n"},
				}
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			src := readFixture(t, tc.fixture)
			old := parseBytes(t, rt, tc.lang, src)
			oldRoot := old.Root()
			edits, next := applyEditSteps(t, src, tc.steps(t, src))
			inc, err := rt.Reparse(context.Background(), tc.lang, next, old, edits)
			if err != nil {
				t.Fatalf("Reparse: %v", err)
			}
			if !old.Released() || oldRoot.Valid() {
				t.Fatal("old tree/nodes must be invalid after Reparse")
			}
			if !bytes.Equal(inc.Source(), next) {
				t.Fatal("incremental tree source mismatch")
			}
			fresh := parseBytes(t, rt, tc.lang, next)
			defer fresh.Release()
			defer inc.Release()
			compareIncremental(t, rt, al, tc.lang, tc.editClass, inc, fresh, tc.name)
		})
	}

	for _, stale := range al.Stale() {
		t.Errorf("stale allowlist entry: %+v", stale)
	}
}

const sessionSeed uint32 = 4242
const sessionSteps = 72

type sessionLCG struct {
	state uint32
}

func (l *sessionLCG) next() uint32 {
	l.state = l.state*1664525 + 1013904223
	return l.state
}

func sessionSource(lang parse.Lang, count int) []byte {
	var b strings.Builder
	if lang == model.LangCPP {
		b.WriteString("namespace session {\n")
	}
	for i := 0; i < count; i++ {
		fmt.Fprintf(&b, "int session_fn_%d(int x) { return x + %d; }\n", i, i)
	}
	if lang == model.LangCPP {
		b.WriteString("}\n")
	}
	return []byte(b.String())
}

func lineRanges(src []byte) [][2]int {
	var out [][2]int
	start := 0
	for i, b := range src {
		if b == '\n' {
			out = append(out, [2]int{start, i + 1})
			start = i + 1
		}
	}
	if start < len(src) {
		out = append(out, [2]int{start, len(src)})
	}
	return out
}

func sessionEditableLines(lang parse.Lang, lines [][2]int) (int, int) {
	if lang == model.LangCPP {
		return 1, len(lines) - 2
	}
	return 0, len(lines) - 1
}

func TestIncrementalSession72(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})
	staged := make([]stagedGolden, 0, 2)
	for _, lang := range []parse.Lang{model.LangC, model.LangCPP} {
		lang := lang
		src := sessionSource(lang, 40)
		tree := parseBytes(t, rt, lang, src)
		finished := false
		defer func() {
			if !finished && tree != nil {
				tree.Release()
			}
		}()
		lcg := &sessionLCG{state: sessionSeed}
		hash := sha256.New()
		for step := 0; step < sessionSteps; step++ {
			lines := lineRanges(src)
			first, last := sessionEditableLines(lang, lines)
			if last < first {
				t.Fatalf("%s step %d: no editable lines", langName(lang), step)
			}
			op := lcg.next() % 3
			if op == 1 && last-first+1 <= 4 {
				op = 0
			}
			idx := first + int(lcg.next()%uint32(last-first+1))
			start, end := lines[idx][0], lines[idx][1]
			var replacement string
			switch op {
			case 0:
				end = start
				replacement = fmt.Sprintf("int session_step_%d(int x) { return x + %d; }\n", step, step)
			case 1:
				replacement = ""
			default:
				replacement = fmt.Sprintf("int session_step_%d(int x) { return x * %d; }\n", step, step+1)
			}
			edit, next := parsetest.MakeByteEdit(src, start, end, replacement)
			oldRoot := tree.Root()
			inc, err := rt.Reparse(context.Background(), lang, next, tree, []parse.Edit{edit})
			if err != nil {
				t.Fatalf("%s step %d: Reparse: %v", langName(lang), step, err)
			}
			if !tree.Released() || oldRoot.Valid() {
				t.Fatalf("%s step %d: old tree/nodes must be invalid", langName(lang), step)
			}
			fresh := parseBytes(t, rt, lang, next)
			label := fmt.Sprintf("%s step %d", langName(lang), step)
			compareIncremental(t, rt, nil, lang, "session", inc, fresh, label)
			digest, err := parsetest.DigestTree(fresh)
			if err != nil {
				t.Fatalf("%s: digest: %v", label, err)
			}
			fmt.Fprintf(hash, "%d:%d:", step, len(next))
			hash.Write(next)
			hash.Write(digest[:])
			fresh.Release()
			tree = inc
			src = next
		}
		finalDigest, err := parsetest.DigestTree(tree)
		if err != nil {
			t.Fatalf("%s final digest: %v", langName(lang), err)
		}
		tree.Release()
		finished = true

		content := fmt.Sprintf("format: incremental-session-v1\nlanguage: %s\nseed: %d\nsteps: %d\nsession_sha256: %s\nfinal_tree_digest: %x\n",
			langName(lang), sessionSeed, sessionSteps, hex.EncodeToString(hash.Sum(nil)), finalDigest)
		path := filepath.Join("testdata", "golden", "incremental", "session_"+langName(lang)+".golden")
		staged = append(staged, stagedGolden{path: path, data: []byte(content)})
	}
	compareOrStageGoldens(t, staged)
}
