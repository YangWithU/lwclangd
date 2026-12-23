package gotree_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
	"lwclangd/internal/parse/parsetest"
)

const treeGoldenFormat = "lwd-tree-v1"

type goldenTreeMeta struct {
	language       string
	grammarVersion string
	grammarBlob    string
	fixture        string
	sourceSHA      string
	treeDigest     string
	canonical      string
}

func langName(lang parse.Lang) string {
	switch lang {
	case model.LangC:
		return "c"
	case model.LangCPP:
		return "cpp"
	default:
		return "unknown"
	}
}

func treeGoldenPath(rel string) string {
	return filepath.Join("testdata", "golden", "tree", filepath.FromSlash(rel)+".golden")
}

func buildTreeGolden(t *testing.T, rt parse.Runtime, tc fixtureCase) (stagedGolden, goldenTreeMeta) {
	t.Helper()
	src := readFixture(t, tc.rel)
	tree := parseBytes(t, rt, tc.lang, src)
	defer tree.Release()

	root := tree.Root()
	if tc.clean {
		if !parsetest.IsCleanTree(tree) {
			t.Fatalf("%s: expected clean tree", tc.rel)
		}
	} else {
		if parsetest.IsCleanTree(tree) {
			t.Fatalf("%s: expected non-clean tree", tc.rel)
		}
		if tc.wantErrors && (!root.HasError() || !hasErrorOrMissing(root)) {
			t.Fatalf("%s: expected error-bearing tree", tc.rel)
		}
	}

	digest, err := parsetest.DigestTree(tree)
	if err != nil {
		t.Fatalf("%s: DigestTree: %v", tc.rel, err)
	}
	canonical, err := parsetest.CanonicalDump(root)
	if err != nil {
		t.Fatalf("%s: CanonicalDump: %v", tc.rel, err)
	}
	version, blob, declared, ok := gotree.GrammarIdentityForTest(tc.lang)
	if !ok || blob != declared {
		t.Fatalf("%s: grammar identity unavailable (ok=%v blob=%q declared=%q)", tc.rel, ok, blob, declared)
	}
	meta := goldenTreeMeta{
		language:       langName(tc.lang),
		grammarVersion: itoa(int(version)),
		grammarBlob:    blob,
		fixture:        tc.rel,
		sourceSHA:      sourceSHA(src),
		treeDigest:     fmt.Sprintf("%x", digest),
		canonical:      canonical,
	}
	var b strings.Builder
	fmt.Fprintf(&b, "format: %s\n", treeGoldenFormat)
	fmt.Fprintf(&b, "language: %s\n", meta.language)
	fmt.Fprintf(&b, "grammar_version: %s\n", meta.grammarVersion)
	fmt.Fprintf(&b, "grammar_blob_sha256: %s\n", meta.grammarBlob)
	fmt.Fprintf(&b, "fixture: %s\n", meta.fixture)
	fmt.Fprintf(&b, "source_sha256: %s\n", meta.sourceSHA)
	fmt.Fprintf(&b, "tree_digest: %s\n", meta.treeDigest)
	b.WriteString("canonical_dump:\n")
	b.WriteString(canonical)
	return stagedGolden{path: treeGoldenPath(tc.rel), data: []byte(b.String())}, meta
}

func hasErrorOrMissing(root parse.Node) bool {
	found := false
	root.Walk(func(n parse.Node) bool {
		if n.IsError() || n.IsMissing() {
			found = true
		}
		return !found
	})
	return found
}

func parseGoldenMeta(data []byte) goldenTreeMeta {
	var meta goldenTreeMeta
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if line == "canonical_dump:" {
			meta.canonical = strings.Join(lines[i+1:], "\n")
			break
		}
		key, val, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		switch key {
		case "language":
			meta.language = val
		case "grammar_version":
			meta.grammarVersion = val
		case "grammar_blob_sha256":
			meta.grammarBlob = val
		case "fixture":
			meta.fixture = val
		case "source_sha256":
			meta.sourceSHA = val
		case "tree_digest":
			meta.treeDigest = val
		}
	}
	return meta
}

func firstCanonicalDifference(want, got string) string {
	wantLines := strings.Split(want, "\n")
	gotLines := strings.Split(got, "\n")
	limit := len(wantLines)
	if len(gotLines) < limit {
		limit = len(gotLines)
	}
	for i := 0; i < limit; i++ {
		if wantLines[i] != gotLines[i] {
			return fmt.Sprintf("line %d:\n  want: %s\n  got:  %s", i+1, wantLines[i], gotLines[i])
		}
	}
	if len(wantLines) != len(gotLines) {
		return fmt.Sprintf("line count want=%d got=%d", len(wantLines), len(gotLines))
	}
	return ""
}

func TestTreeDigestGolden(t *testing.T) {
	rt := gotree.New(parse.Config{})
	defer rt.Close()

	type built struct {
		tc   fixtureCase
		file stagedGolden
		meta goldenTreeMeta
	}
	all := make([]built, 0, len(fixtures))
	for _, tc := range fixtures {
		file, meta := buildTreeGolden(t, rt, tc)
		all = append(all, built{tc: tc, file: file, meta: meta})
	}

	if *updateGolden {
		for _, b := range all {
			writeFileAtomic(t, b.file.path, b.file.data)
		}
		return
	}

	for _, b := range all {
		raw, err := os.ReadFile(b.file.path)
		if err != nil {
			t.Fatalf("read golden %s: %v (run with -update to create)", b.file.path, err)
		}
		want := parseGoldenMeta(raw)

		// Grammar identity is checked before the tree digest so a grammar
		// change is reported as such instead of as an opaque tree diff.
		if want.grammarVersion != b.meta.grammarVersion || want.grammarBlob != b.meta.grammarBlob {
			t.Fatalf("grammar identity changed for %s: golden version=%s blob=%s, runtime version=%s blob=%s",
				b.tc.rel, want.grammarVersion, want.grammarBlob, b.meta.grammarVersion, b.meta.grammarBlob)
		}
		if want.language != b.meta.language || want.fixture != b.meta.fixture || want.sourceSHA != b.meta.sourceSHA {
			t.Fatalf("golden metadata mismatch for %s: golden=%+v runtime=%+v", b.tc.rel, want, b.meta)
		}
		if want.treeDigest != b.meta.treeDigest {
			diff := firstCanonicalDifference(want.canonical, b.meta.canonical)
			t.Fatalf("tree digest mismatch for %s (lang=%s version=%s blob=%s):\ngolden digest: %s\nruntime digest: %s\nfirst difference: %s",
				b.tc.rel, b.meta.language, b.meta.grammarVersion, b.meta.grammarBlob,
				want.treeDigest, b.meta.treeDigest, diff)
		}
		if diff := firstCanonicalDifference(want.canonical, b.meta.canonical); diff != "" {
			t.Fatalf("canonical dump mismatch for %s: %s", b.tc.rel, diff)
		}
	}
}

func TestTreeGoldenMeta(t *testing.T) {
	root := filepath.Join("testdata", "golden", "tree")
	seen := make(map[string]bool)
	sawError := false
	sawAnonymous := false
	sawField := false
	if _, err := os.ReadDir(root); err != nil {
		t.Fatalf("read golden tree dir: %v (run with -update to create)", err)
	}
	var walk func(dir string) error
	walk = func(dir string) error {
		items, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, item := range items {
			path := filepath.Join(dir, item.Name())
			if item.IsDir() {
				if err := walk(path); err != nil {
					return err
				}
				continue
			}
			if !strings.HasSuffix(item.Name(), ".golden") {
				continue
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			meta := parseGoldenMeta(raw)
			if meta.language == "" || meta.grammarVersion == "" || meta.grammarBlob == "" ||
				meta.fixture == "" || meta.sourceSHA == "" || meta.treeDigest == "" || meta.canonical == "" {
				t.Errorf("%s: incomplete golden metadata", path)
			}
			if len(meta.treeDigest) != 64 || strings.Trim(meta.treeDigest, "0123456789abcdef") != "" {
				t.Errorf("%s: invalid tree digest %q", path, meta.treeDigest)
			}
			seen[meta.fixture] = true
			for _, line := range strings.Split(meta.canonical, "\n") {
				if !strings.HasPrefix(line, "node ") {
					continue
				}
				flags := canonicalFlags(line)
				if strings.ContainsAny(flags, "em") {
					sawError = true
				}
				if !strings.Contains(flags, "n") {
					sawAnonymous = true
				}
				if !strings.Contains(line, `field=""`) {
					sawField = true
				}
			}
		}
		return nil
	}
	if err := walk(root); err != nil {
		t.Fatal(err)
	}
	for _, tc := range fixtures {
		if !seen[tc.rel] {
			t.Errorf("missing golden for fixture %s", tc.rel)
		}
	}
	if !sawError {
		t.Error("golden set has no error-bearing fixture")
	}
	if !sawAnonymous {
		t.Error("golden set has no anonymous node")
	}
	if !sawField {
		t.Error("golden set has no field-bearing edge")
	}
}

func canonicalFlags(line string) string {
	const key = " flags="
	i := strings.Index(line, key)
	if i < 0 {
		return ""
	}
	rest := line[i+len(key):]
	if j := strings.IndexByte(rest, ' '); j >= 0 {
		rest = rest[:j]
	}
	return rest
}
