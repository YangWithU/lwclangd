package workspace

import (
	"path/filepath"
	"testing"

	"lwclangd/internal/model"
)

func TestHeaderContextOrderAndFallback(t *testing.T) {
	root := t.TempDir()
	fooH := writeFile(t, filepath.Join(root, "inc", "foo.h"), "int foo;\n")
	fooCPP := writeFile(t, filepath.Join(root, "inc", "foo.cpp"), "int foo;\n")
	barH := writeFile(t, filepath.Join(root, "inc", "bar.h"), "int bar;\n")
	wrapH := writeFile(t, filepath.Join(root, "inc", "wrap.h"), "int wrap;\n")
	innerH := writeFile(t, filepath.Join(root, "inc", "inner.h"), "int inner;\n")
	lonelyH := writeFile(t, filepath.Join(root, "inc", "lonely.h"), "int lonely;\n")
	mainC := writeFile(t, filepath.Join(root, "src", "main.c"), "int main;\n")
	otherC := writeFile(t, filepath.Join(root, "src", "other.c"), "int other;\n")

	cfg := testConfig(root)
	store := newFakeStore()
	pipeline := newFakePipeline()
	pipeline.store = store
	ws := New(cfg, store, pipeline, nil, newFakeClock())
	t.Cleanup(func() { _ = ws.Close() })
	mustScan(t, ws)

	id := func(p string) model.FileID { return model.ComputeFileID(PathKey(p)) }
	edge := func(file, target model.FileID, raw string) model.IncludeEdge {
		return model.IncludeEdge{
			File: file, Line: 1, Raw: `"` + raw + `"`, RawNorm: raw,
			TailKey: filepath.Base(raw), Form: model.IncludeQuoted,
			Resolved: target, Resolution: model.ResolutionExact, Guard: model.NoGuard,
		}
	}
	store.putFacts(t, model.FileFacts{
		File: id(mainC), Path: mainC, Lang: model.LangC,
		Includes: []model.IncludeEdge{
			edge(id(mainC), id(barH), "bar.h"),
			edge(id(mainC), id(wrapH), "wrap.h"),
		},
	})
	store.putFacts(t, model.FileFacts{
		File: id(wrapH), Path: wrapH, Lang: model.LangUnknown,
		Includes: []model.IncludeEdge{edge(id(wrapH), id(innerH), "inner.h")},
	})

	snap := ws.Snapshot()

	// 1. Sibling (.cpp) wins when there is no override/config.
	if got, ok := snap.HeaderContext(id(fooH)); !ok || got != id(fooCPP) {
		t.Fatalf("sibling context = %d, %v; want %d", got, ok, id(fooCPP))
	}
	// 2. Includer BFS: bar.h -> main.c.
	if got, ok := snap.HeaderContext(id(barH)); !ok || got != id(mainC) {
		t.Fatalf("includer context = %d, %v; want %d", got, ok, id(mainC))
	}
	// 2b. BFS traverses intermediate headers to a source root.
	if got, ok := snap.HeaderContext(id(innerH)); !ok || got != id(mainC) {
		t.Fatalf("nested includer context = %d, %v; want %d", got, ok, id(mainC))
	}
	// 3. No candidate -> false.
	if got, ok := snap.HeaderContext(id(lonelyH)); ok {
		t.Fatalf("lonely header context = %d, %v; want none", got, ok)
	}
	// 4. Non-header returns itself.
	if got, ok := snap.HeaderContext(id(mainC)); !ok || got != id(mainC) {
		t.Fatalf("source context = %d, %v", got, ok)
	}
	// 5. Unknown file -> false.
	if _, ok := snap.HeaderContext(123456789); ok {
		t.Fatal("unknown file got a header context")
	}

	// 6. Config mapping wins over sibling.
	store2 := newFakeStore()
	pipeline2 := newFakePipeline()
	pipeline2.store = store2
	ws2 := New(cfg, store2, pipeline2, nil, newFakeClock(), WithHeaderContext(map[string]string{
		"inc/foo.h": "src/other.c",
	}))
	t.Cleanup(func() { _ = ws2.Close() })
	mustScan(t, ws2)
	snap2 := ws2.Snapshot()
	if got, ok := snap2.HeaderContext(id(fooH)); !ok || got != id(otherC) {
		t.Fatalf("config context = %d, %v; want %d", got, ok, id(otherC))
	}

	// 7. Runtime override wins over config; switching updates new snapshots
	// while old snapshots keep their view.
	if err := ws2.SetHeaderContext("inc/foo.h", "src/main.c"); err != nil {
		t.Fatal(err)
	}
	snap3 := ws2.Snapshot()
	if got, ok := snap3.HeaderContext(id(fooH)); !ok || got != id(mainC) {
		t.Fatalf("override context = %d, %v; want %d", got, ok, id(mainC))
	}
	if got, ok := snap2.HeaderContext(id(fooH)); !ok || got != id(otherC) {
		t.Fatalf("old snapshot context changed: %d, %v", got, ok)
	}
	// Repeated set is a no-op.
	if err := ws2.SetHeaderContext("inc/foo.h", "src/main.c"); err != nil {
		t.Fatal(err)
	}
	if got, ok := ws2.Snapshot().HeaderContext(id(fooH)); !ok || got != id(mainC) {
		t.Fatalf("repeated set changed context: %d, %v", got, ok)
	}
	// Clear falls back to config.
	if err := ws2.ClearHeaderContext("inc/foo.h"); err != nil {
		t.Fatal(err)
	}
	if got, ok := ws2.Snapshot().HeaderContext(id(fooH)); !ok || got != id(otherC) {
		t.Fatalf("clear fallback = %d, %v; want %d", got, ok, id(otherC))
	}

	// 8. Stale override target falls back to sibling.
	if err := ws.SetHeaderContext("inc/foo.h", "src/does_not_exist.c"); err != nil {
		t.Fatal(err)
	}
	if got, ok := ws.Snapshot().HeaderContext(id(fooH)); !ok || got != id(fooCPP) {
		t.Fatalf("stale override fallback = %d, %v; want %d", got, ok, id(fooCPP))
	}
	if err := ws.ClearHeaderContext("inc/foo.h"); err != nil {
		t.Fatal(err)
	}
	if got, ok := ws.Snapshot().HeaderContext(id(fooH)); !ok || got != id(fooCPP) {
		t.Fatalf("clear sibling fallback = %d, %v", got, ok)
	}
	if err := ws.SetHeaderContext("", "x.c"); err == nil {
		t.Fatal("empty header accepted")
	}
	if err := ws.SetHeaderContext("inc/foo.h", ""); err == nil {
		t.Fatal("empty source accepted")
	}
}

func TestHeaderContextSiblingExtensionOrder(t *testing.T) {
	root := t.TempDir()
	h := writeFile(t, filepath.Join(root, "foo.h"), "int foo;\n")
	c := writeFile(t, filepath.Join(root, "foo.c"), "int foo;\n")
	cc := writeFile(t, filepath.Join(root, "foo.cc"), "int foo;\n")
	_ = cc
	env := newTestEnv(t, testConfig(root), false)
	mustScan(t, env.ws)
	snap := env.ws.Snapshot()
	// .cc precedes .c in the sibling extension order.
	if got, ok := snap.HeaderContext(model.ComputeFileID(PathKey(h))); !ok || got != model.ComputeFileID(PathKey(cc)) {
		t.Fatalf("sibling order = %d, %v; want %d (cc), not %d (c)", got, ok, model.ComputeFileID(PathKey(cc)), model.ComputeFileID(PathKey(c)))
	}
}
