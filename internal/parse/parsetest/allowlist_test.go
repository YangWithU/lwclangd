package parsetest

import (
	"os"
	"path/filepath"
	"testing"

	"lwclangd/internal/parse"
)

func allowlistTestNodes() (parse.Node, parse.Node) {
	child := &testNode{
		kind: "identifier", field: "name", start: 1, end: 2,
		sp: parse.Point{Column: 1}, ep: parse.Point{Column: 2}, named: true,
	}
	root := &testNode{
		kind: "source_file", start: 0, end: 3,
		sp: parse.Point{}, ep: parse.Point{Column: 3}, named: true,
		children: []*testNode{child},
	}
	otherChild := *child
	otherChild.end = 3
	otherChild.ep = parse.Point{Column: 3}
	otherRoot := *root
	otherRoot.children = []*testNode{&otherChild}
	got := parse.NewTree(testOps{}, root, []byte("abc"), 1).Root()
	want := parse.NewTree(testOps{}, &otherRoot, []byte("abc"), 1).Root()
	return got, want
}

func TestIncrementalAllowlistUnlistedAndStaleFail(t *testing.T) {
	got, want := allowlistTestNodes()
	sig := DifferenceSignature("c", "replace", got, want)
	if sig != "identifier:span" {
		t.Fatalf("signature = %q, want identifier:span", sig)
	}

	al := NewIncrementalAllowlist([]KnownDifference{{
		Language:  "c",
		EditClass: "replace",
		Signature: sig,
		Reason:    "test divergence",
	}})
	if err := al.Check("c", "replace", got, want); err != nil {
		t.Fatalf("listed divergence rejected: %v", err)
	}
	if stale := al.Stale(); len(stale) != 0 {
		t.Fatalf("matched entry reported stale: %+v", stale)
	}

	// An unlisted signature must fail.
	other := NewIncrementalAllowlist([]KnownDifference{{
		Language:  "c",
		EditClass: "insert",
		Signature: "identifier:span",
		Reason:    "wrong edit class",
	}})
	if err := other.Check("c", "replace", got, want); err == nil {
		t.Fatal("unlisted divergence was accepted")
	}
	// The unmatched entry is stale and must be reported.
	if stale := other.Stale(); len(stale) != 1 {
		t.Fatalf("stale entries = %+v, want one", stale)
	}
}

func TestIncrementalAllowlistLoadValidation(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "valid.json")
	if err := os.WriteFile(valid, []byte(`{"version":1,"entries":[{"language":"c","edit_class":"replace","signature":"identifier:span","reason":"known"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	al, err := LoadIncrementalAllowlist(valid)
	if err != nil {
		t.Fatalf("load valid allowlist: %v", err)
	}
	if len(al.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(al.Entries))
	}

	bad := map[string]string{
		"bad_version": `{"version":2,"entries":[]}`,
		"missing":     `{"version":1,"entries":[{"language":"c","edit_class":"replace","signature":"x:y"}]}`,
		"duplicate":   `{"version":1,"entries":[{"language":"c","edit_class":"replace","signature":"x:y","reason":"a"},{"language":"c","edit_class":"replace","signature":"x:y","reason":"b"}]}`,
	}
	for name, body := range bad {
		path := filepath.Join(dir, name+".json")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadIncrementalAllowlist(path); err == nil {
			t.Fatalf("%s: malformed allowlist accepted", name)
		}
	}
}
