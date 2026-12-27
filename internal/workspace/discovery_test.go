package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lwclangd/internal/config"
	"lwclangd/internal/model"
)

func TestDiscoveryWorkspaceRootAndExcludes(t *testing.T) {
	root := t.TempDir()
	a := writeFile(t, filepath.Join(root, "src", "a.c"), "int a;\n")
	h := writeFile(t, filepath.Join(root, "inc", "a.h"), "int a;\n")
	z := writeFile(t, filepath.Join(root, "out", "z.c"), "int z;\n")
	writeFile(t, filepath.Join(root, "build", "gen.c"), "int gen;\n")
	writeFile(t, filepath.Join(root, ".git", "x.c"), "int x;\n")
	writeFile(t, filepath.Join(root, "sub", "generated", "y.c"), "int y;\n")

	env := newTestEnv(t, testConfig(root), false)
	mustScan(t, env.ws)

	if got := env.pipeline.submitCount(); got != 3 {
		t.Fatalf("submit count = %d, want 3", got)
	}
	if st := env.ws.Status(); st.Updates.Loaded != 3 || st.Files != 3 {
		t.Fatalf("status updates=%+v files=%d, want Loaded=3 Files=3", st.Updates, st.Files)
	}
	snap := env.ws.Snapshot()
	for _, p := range []string{a, h, z} {
		id, ok := snap.FileByPath(p)
		if !ok {
			t.Fatalf("FileByPath(%s) not found", p)
		}
		if id != model.ComputeFileID(PathKey(p)) {
			t.Fatalf("FileID(%s) = %d, want %d", p, id, model.ComputeFileID(PathKey(p)))
		}
	}
	if _, ok := snap.FileByPath(filepath.Join(root, "build", "gen.c")); ok {
		t.Fatal("excluded build file was discovered")
	}
	roots := snap.Roots()
	if len(roots) != 1 || roots[0].Name != config.DefaultRootName {
		t.Fatalf("Roots() = %+v", roots)
	}

	// Verify request content and language.
	for _, req := range env.pipeline.submits {
		if len(req.Content) == 0 {
			t.Fatalf("empty content for %s", req.Path)
		}
		if req.File != model.ComputeFileID(PathKey(req.Path)) {
			t.Fatalf("request FileID mismatch for %s", req.Path)
		}
		switch filepath.Base(req.Path) {
		case "a.c", "z.c":
			if req.Lang != model.LangC {
				t.Fatalf("%s lang = %v, want C", req.Path, req.Lang)
			}
		case "a.h":
			if req.Lang != model.LangUnknown {
				t.Fatalf("a.h lang = %v, want Unknown under auto", req.Lang)
			}
		}
	}
}

func TestDiscoveryLibraryHeadersOnlyAndExtensions(t *testing.T) {
	root := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(root, "src", "main.c"), "int main(void){return 0;}\n")
	writeFile(t, filepath.Join(lib, "Include", "foo.h"), "int foo;\n")
	writeFile(t, filepath.Join(lib, "Include", "sub", "bar.hpp"), "int bar;\n")
	writeFile(t, filepath.Join(lib, "Include", "mod.cppm"), "export module mod;\n")
	writeFile(t, filepath.Join(lib, "Include", "weird.hh"), "int weird;\n")
	writeFile(t, filepath.Join(lib, "Include", "extra.inc"), "int extra;\n")
	writeFile(t, filepath.Join(lib, "Src", "impl.c"), "int impl;\n")
	writeFile(t, filepath.Join(lib, "Src", "impl2.cpp"), "int impl2;\n")

	cfg := testConfig(root)
	cfg.Roots = append(cfg.Roots, model.Root{
		Name:        "lib",
		Path:        lib,
		Kind:        model.RootLibrary,
		Priority:    10,
		HeadersOnly: true,
		Extensions:  []string{".inc"},
	})
	env := newTestEnv(t, cfg, false)
	mustScan(t, env.ws)

	if got := env.pipeline.submitCount(); got != 5 {
		t.Fatalf("headers_only submit count = %d, want 5", got)
	}
	snap := env.ws.Snapshot()
	for _, want := range []string{
		filepath.Join(root, "src", "main.c"),
		filepath.Join(lib, "Include", "foo.h"),
		filepath.Join(lib, "Include", "sub", "bar.hpp"),
		filepath.Join(lib, "Include", "mod.cppm"),
		filepath.Join(lib, "Include", "extra.inc"),
	} {
		if _, ok := snap.FileByPath(want); !ok {
			t.Fatalf("expected %s to be discovered", want)
		}
	}
	for _, unwanted := range []string{
		filepath.Join(lib, "Src", "impl.c"),
		filepath.Join(lib, "Src", "impl2.cpp"),
		filepath.Join(lib, "Include", "weird.hh"),
	} {
		if _, ok := snap.FileByPath(unwanted); ok {
			t.Fatalf("unexpected %s discovered under headers_only", unwanted)
		}
	}

	// headers_only=false indexes library sources too.
	cfg2 := testConfig(root)
	cfg2.Roots = append(cfg2.Roots, model.Root{
		Name:        "lib",
		Path:        lib,
		Kind:        model.RootLibrary,
		Priority:    10,
		HeadersOnly: false,
		Extensions:  []string{".inc"},
	})
	env2 := newTestEnv(t, cfg2, false)
	mustScan(t, env2.ws)
	if got := env2.pipeline.submitCount(); got != 7 {
		t.Fatalf("headers_only=false submit count = %d, want 7", got)
	}
}

func TestDiscoveryLibraryDepthLimit(t *testing.T) {
	root := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(root, "main.c"), "int main;\n")

	// File at depth 12 (relative to Include) is included; depth 13 is not.
	dir11 := filepath.Join(lib, "Include")
	for i := 0; i < 11; i++ {
		dir11 = filepath.Join(dir11, "d")
	}
	deep12 := writeFile(t, filepath.Join(dir11, "ok.h"), "int ok;\n")
	deep13 := writeFile(t, filepath.Join(dir11, "d", "too_deep.h"), "int deep;\n")

	cfg := testConfig(root)
	cfg.Roots = append(cfg.Roots, model.Root{
		Name: "lib", Path: lib, Kind: model.RootLibrary, Priority: 10, HeadersOnly: true,
		Includes: []string{filepath.Join(lib, "Include")},
	})
	env := newTestEnv(t, cfg, false)
	mustScan(t, env.ws)
	snap := env.ws.Snapshot()
	if _, ok := snap.FileByPath(deep12); !ok {
		t.Fatalf("expected depth-12 file %s to be discovered", deep12)
	}
	if _, ok := snap.FileByPath(deep13); ok {
		t.Fatalf("depth-13 file %s should be skipped", deep13)
	}
}

func TestDiscoveryLanguageAndEncoding(t *testing.T) {
	root := t.TempDir()
	cPath := writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	cppPath := writeFile(t, filepath.Join(root, "b.cpp"), "int b;\n")
	hPath := writeFile(t, filepath.Join(root, "h.h"), "int h;\n")
	hppPath := writeFile(t, filepath.Join(root, "h2.hpp"), "int h2;\n")
	// GBK bytes for U+4E2D are D6 D0.
	gbkPath := writeBytes(t, filepath.Join(root, "gbk.c"), []byte("/* \xD6\xD0 */\nint g;\n"))

	cfg := testConfig(root)
	env := newTestEnv(t, cfg, false)
	mustScan(t, env.ws)
	langs := map[string]model.Lang{}
	for _, req := range env.pipeline.submits {
		langs[req.Path] = req.Lang
		if req.Path == gbkPath {
			want := "/* \u4e2d */\nint g;\n"
			if string(req.Content) != want {
				t.Fatalf("gbk decoded content = %q, want %q", req.Content, want)
			}
		}
	}
	if langs[cPath] != model.LangC || langs[cppPath] != model.LangCPP {
		t.Fatalf("source langs = %v/%v", langs[cPath], langs[cppPath])
	}
	if langs[hPath] != model.LangUnknown {
		t.Fatalf("h.h auto lang = %v, want Unknown", langs[hPath])
	}
	if langs[hppPath] != model.LangCPP {
		t.Fatalf("h2.hpp auto lang = %v, want CPP", langs[hppPath])
	}

	for _, tc := range []struct {
		hl   config.HeaderLanguage
		want model.Lang
	}{
		{config.HeaderLanguageC, model.LangC},
		{config.HeaderLanguageCPP, model.LangCPP},
	} {
		cfg2 := testConfig(root)
		cfg2.Workspace.HeaderLanguage = tc.hl
		env2 := newTestEnv(t, cfg2, false)
		mustScan(t, env2.ws)
		for _, req := range env2.pipeline.submits {
			if req.Path == hPath || req.Path == hppPath {
				if req.Lang != tc.want {
					t.Fatalf("header_language=%s: %s lang = %v, want %v", tc.hl, req.Path, req.Lang, tc.want)
				}
			}
		}
	}
}

func TestScanReconcileCountsAndHashes(t *testing.T) {
	root := t.TempDir()
	a := writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	b := writeFile(t, filepath.Join(root, "b.c"), "int b;\n")
	env := newTestEnv(t, testConfig(root), false)
	ctx := context.Background()
	mustScan(t, env.ws)
	if env.pipeline.submitCount() != 2 {
		t.Fatalf("initial submits = %d, want 2", env.pipeline.submitCount())
	}
	if st := env.ws.Status(); st.Updates.Loaded != 2 || st.Updates.Added != 0 || st.Updates.Changed != 0 || st.Updates.Removed != 0 {
		t.Fatalf("initial updates = %+v", st.Updates)
	}

	// No changes: reconcile must not resubmit.
	mustScan(t, env.ws)
	if env.pipeline.submitCount() != 2 {
		t.Fatalf("unchanged reconcile resubmitted: %d", env.pipeline.submitCount())
	}

	// Same mtime, different content: strong hash detects it.
	info, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a, []byte("int a2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(a, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	mustScan(t, env.ws)
	if env.pipeline.submitCount() != 3 {
		t.Fatalf("content change submits = %d, want 3", env.pipeline.submitCount())
	}
	reqs := env.pipeline.submitsFor(model.ComputeFileID(PathKey(a)))
	if len(reqs) != 2 || string(reqs[1].Content) != "int a2;\n" || reqs[1].Force {
		t.Fatalf("a.c requests = %+v", reqs)
	}
	if st := env.ws.Status(); st.Updates.Changed != 1 {
		t.Fatalf("Changed = %d, want 1", st.Updates.Changed)
	}

	// New file and removed file.
	c := writeFile(t, filepath.Join(root, "c.c"), "int c;\n")
	mustScan(t, env.ws)
	if st := env.ws.Status(); st.Updates.Added != 1 {
		t.Fatalf("Added = %d, want 1", st.Updates.Added)
	}
	if _, ok := env.ws.Snapshot().FileByPath(c); !ok {
		t.Fatal("new file missing from snapshot")
	}
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	mustScan(t, env.ws)
	if st := env.ws.Status(); st.Updates.Removed != 1 {
		t.Fatalf("Removed = %d, want 1", st.Updates.Removed)
	}
	if got := env.pipeline.deleteCount(); got != 1 {
		t.Fatalf("delete count = %d, want 1", got)
	}
	if _, ok := env.ws.Snapshot().FileByPath(b); ok {
		t.Fatal("removed file still in snapshot")
	}

	// Flag change forces re-extraction with Force=true.
	cfg2 := testConfig(root)
	cfg2.Roots[0].Defines = []string{"FEATURE=1"}
	before := env.pipeline.submitCount()
	if err := env.ws.UpdateConfig(ctx, cfg2); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if got := env.pipeline.submitCount() - before; got != 2 {
		t.Fatalf("flag change resubmitted %d files, want 2", got)
	}
	for _, req := range env.pipeline.submits[env.pipeline.submitCount()-2:] {
		if !req.Force {
			t.Fatalf("flag-change request for %s did not set Force", req.Path)
		}
	}
}

func TestEnsureFilePinnedSurvivesScan(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	env := newTestEnv(t, testConfig(root), false)
	ctx := context.Background()
	unsaved := filepath.Join(root, "new.c")
	id, err := env.ws.EnsureFile(unsaved)
	if err != nil {
		t.Fatal(err)
	}
	mustScan(t, env.ws)
	if got, ok := env.ws.FileID(unsaved); !ok || got != id {
		t.Fatalf("pinned file lost after scan: (%d,%v)", got, ok)
	}
	if err := env.ws.DidOpen(ctx, unsaved, []byte("int fresh;\n"), 1); err != nil {
		t.Fatal(err)
	}
	mustScan(t, env.ws)
	if _, ok := env.ws.Snapshot().FileByPath(unsaved); !ok {
		t.Fatal("open unsaved file lost after scan")
	}
}

func TestUpdateConfigRootChangeReResolvesIncludesOnly(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	if err := os.MkdirAll(inc, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "src", "main.c"), "#include \"target.h\"\nint main;\n")
	env := newTestEnv(t, testConfig(root), false)
	ctx := context.Background()
	mustScan(t, env.ws)

	srcID := model.ComputeFileID(PathKey(filepath.Join(root, "src", "main.c")))
	facts := model.FileFacts{
		File: srcID,
		Path: filepath.Join(root, "src", "main.c"),
		Lang: model.LangC,
		Includes: []model.IncludeEdge{{
			File: srcID, Line: 1, Raw: `"target.h"`, RawNorm: "target.h", TailKey: "target.h",
			Form: model.IncludeQuoted, Guard: model.NoGuard,
		}},
	}
	env.store.putFacts(t, facts)
	submitBefore := env.pipeline.submitCount()

	target := writeFile(t, filepath.Join(inc, "target.h"), "int target;\n")
	env.store.putFacts(t, model.FileFacts{
		File: model.ComputeFileID(PathKey(target)),
		Path: target,
		Lang: model.LangC,
	})
	cfg2 := testConfig(root)
	cfg2.Roots[0].Includes = []string{inc}
	if err := env.ws.UpdateConfig(ctx, cfg2); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	// New header is indexed, but the unchanged source is not re-submitted.
	if got := env.pipeline.submitCount() - submitBefore; got != 1 {
		t.Fatalf("UpdateConfig submits = %d, want 1 (new header only)", got)
	}
	got, err := env.store.FileFacts(ctx, srcID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Includes) != 1 {
		t.Fatalf("includes = %+v", got.Includes)
	}
	if got.Includes[0].Resolved != model.ComputeFileID(PathKey(target)) || got.Includes[0].Resolution != model.ResolutionIncludeRoot {
		t.Fatalf("include not re-resolved through new root: %+v", got.Includes[0])
	}
}

func TestDidChangeWatchedFilesEnqueues(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	env := newTestEnv(t, testConfig(root), false)
	ctx := context.Background()
	mustScan(t, env.ws)
	newFile := writeFile(t, filepath.Join(root, "b.c"), "int b;\n")
	if err := env.ws.DidChangeWatchedFiles(ctx, []Event{{Path: newFile, Kind: EventCreate}}); err != nil {
		t.Fatal(err)
	}
	// Not due before the debounce window.
	if err := env.ws.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if env.pipeline.submitCount() != 1 {
		t.Fatalf("event applied before debounce: submits=%d", env.pipeline.submitCount())
	}
	env.clock.Advance(50 * time.Millisecond)
	if err := env.ws.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if env.pipeline.submitCount() != 2 {
		t.Fatalf("event not applied after debounce: submits=%d", env.pipeline.submitCount())
	}
	if _, ok := env.ws.Snapshot().FileByPath(newFile); !ok {
		t.Fatal("new file missing")
	}
}
