package workspace

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"lwclangd/internal/config"
	"lwclangd/internal/model"
)

type testVersions struct {
	extract string
	grammar string
	query   string
	ok      bool
}

func (v testVersions) configure(env *testEnv) {
	env.pipeline.mu.Lock()
	env.pipeline.versExt = v.extract
	env.pipeline.versGram = v.grammar
	env.pipeline.versQuery = v.query
	env.pipeline.versOK = v.ok
	env.pipeline.mu.Unlock()
}

type storedScanFixture struct {
	env  *testEnv
	cfg  *config.Config
	path string
	id   model.FileID
	info os.FileInfo
	hash [32]byte
}

func newStoredScanFixture(t *testing.T, content string, vers testVersions) storedScanFixture {
	t.Helper()
	root := t.TempDir()
	path := writeFile(t, filepath.Join(root, "src", "a.c"), content)
	cfg := testConfig(root)
	env := newTestEnv(t, cfg, false)
	vers.configure(env)
	flags := env.ws.effectiveFlagsFor(cfg, env.ws.roots, path, model.LangC, 0)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	hash := hashContent([]byte(content))
	id := model.ComputeFileID(PathKey(path))
	env.store.putFacts(t, model.FileFacts{
		File:           id,
		Path:           path,
		Lang:           model.LangC,
		Size:           info.Size(),
		MtimeNS:        info.ModTime().UnixNano(),
		ContentHash:    hash,
		FlagsHash:      flags.FlagsHash,
		ExtractVersion: vers.extract,
		GrammarHash:    vers.grammar,
		QueryHash:      vers.query,
	})
	env.store.resetCalls()
	return storedScanFixture{env: env, cfg: cfg, path: path, id: id, info: info, hash: hash}
}

func TestScanFastPathSkipsWithoutReadingOrSubmitting(t *testing.T) {
	vers := testVersions{extract: "ext-v1", grammar: "gram-v1", query: "query-v1", ok: true}
	fx := newStoredScanFixture(t, "int a;\n", vers)

	// Rewrite the file with different content of the same size and restore the
	// original mtime: only a scan that actually reads the file can notice.
	if err := os.WriteFile(fx.path, []byte("int b;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fx.path, fx.info.ModTime(), fx.info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(fx.path); err != nil {
		t.Fatal(err)
	} else if info.Size() != fx.info.Size() || info.ModTime().UnixNano() != fx.info.ModTime().UnixNano() {
		t.Fatalf("stat not restored: size=%d mtime=%d want %d/%d",
			info.Size(), info.ModTime().UnixNano(), fx.info.Size(), fx.info.ModTime().UnixNano())
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(fx.path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(fx.path, 0o644) })
	}

	mustScan(t, fx.env.ws)

	if got := fx.env.pipeline.submitCount(); got != 0 {
		t.Fatalf("fast-path scan submitted %d files, want 0", got)
	}
	st := fx.env.ws.Status()
	if st.Errors != 0 {
		t.Fatalf("fast-path scan recorded %d errors (last=%q)", st.Errors, st.LastError)
	}
	if st.Updates != (UpdateCounts{}) {
		t.Fatalf("fast-path scan updates = %+v, want zero", st.Updates)
	}
	counts := fx.env.store.callCounts()
	if counts.FileSummaries == 0 {
		t.Fatal("startup metadata load did not call FileSummaries")
	}
	if counts.FileFacts != 0 || counts.UpdateFileStat != 0 {
		t.Fatalf("fast-path store calls = %+v, want no FileFacts/UpdateFileStat", counts)
	}
	fx.env.ws.mu.RLock()
	entry, ok := fx.env.ws.files[PathKey(fx.path)]
	fx.env.ws.mu.RUnlock()
	if !ok || !entry.HasSubmitted ||
		entry.LastExtractVersion != vers.extract || entry.GrammarHash != vers.grammar || entry.QueryHash != vers.query ||
		entry.Size != fx.info.Size() || entry.MtimeNS != fx.info.ModTime().UnixNano() {
		t.Fatalf("prefilled/retained metadata = %+v, ok=%v", entry, ok)
	}
	if _, ok := fx.env.ws.Snapshot().FileByPath(fx.path); !ok {
		t.Fatal("skipped file missing from snapshot")
	}
}

func TestScanPrefillRemovesStoredFilesMissingOnDisk(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "src", "a.c"), "int a;\n")
	cfg := testConfig(root)
	env := newTestEnv(t, cfg, false)
	gone := filepath.Join(root, "src", "gone.c")
	goneID := model.ComputeFileID(PathKey(gone))
	env.store.putFacts(t, model.FileFacts{File: goneID, Path: gone})
	env.store.resetCalls()

	mustScan(t, env.ws)
	if counts := env.store.callCounts(); counts.FileSummaries == 0 || counts.DeleteFile == 0 {
		t.Fatalf("prefill/removal store calls = %+v", counts)
	}
	if _, err := env.store.FileFacts(context.Background(), goneID); err == nil {
		t.Fatal("stored file missing on disk was not deleted")
	}
	if _, ok := env.ws.Snapshot().FileByPath(gone); ok {
		t.Fatal("removed stored file still visible in snapshot")
	}
}

func TestScanFlagsOnlyChangeSubmitsWithMatchedMetadata(t *testing.T) {
	vers := testVersions{extract: "ext-v1", grammar: "gram-v1", query: "query-v1", ok: true}
	fx := newStoredScanFixture(t, "int a;\n", vers)
	mustScan(t, fx.env.ws)
	if got := fx.env.pipeline.submitCount(); got != 0 {
		t.Fatalf("unchanged scan submitted %d, want 0", got)
	}

	cfg2 := testConfig(fx.cfg.ConfigDir)
	cfg2.Roots[0].Defines = []string{"FEATURE=1"}
	if err := fx.env.ws.UpdateConfig(context.Background(), cfg2); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if got := fx.env.pipeline.submitCount(); got != 1 {
		t.Fatalf("flags-only change submits = %d, want 1", got)
	}
	reqs := fx.env.pipeline.submitsFor(fx.id)
	if len(reqs) != 1 {
		t.Fatalf("requests for file = %d, want 1", len(reqs))
	}
	req := reqs[0]
	if !req.Force {
		t.Fatalf("flags-only change request Force = false, want true")
	}
	if req.Size != fx.info.Size() || req.MtimeNS != fx.info.ModTime().UnixNano() || req.ContentHash != fx.hash {
		t.Fatalf("request metadata = size %d mtime %d hash %x, want %d/%d/%x",
			req.Size, req.MtimeNS, req.ContentHash, fx.info.Size(), fx.info.ModTime().UnixNano(), fx.hash)
	}
	if len(req.Defines) != 1 || req.Defines[0] != "FEATURE=1" {
		t.Fatalf("request defines = %v, want [FEATURE=1]", req.Defines)
	}
	counts := fx.env.store.callCounts()
	if counts.FileFacts != 0 || counts.ReplaceIncludes != 0 {
		t.Fatalf("flags-only store calls = %+v", counts)
	}
}

func TestScanContentSameStatChangedUpdatesStatOnly(t *testing.T) {
	vers := testVersions{extract: "ext-v1", grammar: "gram-v1", query: "query-v1", ok: true}
	fx := newStoredScanFixture(t, "int a;\n", vers)
	// Old stat metadata forces the slow path while content/flags/versions match.
	stored, err := fx.env.store.FileFacts(context.Background(), fx.id)
	if err != nil {
		t.Fatal(err)
	}
	stored.MtimeNS = fx.info.ModTime().UnixNano() - int64(time.Second)
	oldSize := stored.Size
	fx.env.store.mu.Lock()
	fx.env.store.facts[fx.id] = cloneFacts(stored)
	fx.env.store.mu.Unlock()
	fx.env.store.resetCalls()

	mustScan(t, fx.env.ws)

	if got := fx.env.pipeline.submitCount(); got != 0 {
		t.Fatalf("content-identical stat change submitted %d, want 0", got)
	}
	counts := fx.env.store.callCounts()
	if counts.UpdateFileStat != 1 {
		t.Fatalf("UpdateFileStat calls = %d, want 1 (calls=%+v)", counts.UpdateFileStat, counts)
	}
	if counts.FileFacts != 0 || counts.ReplaceFile != 0 || counts.ReplaceIncludes != 0 {
		t.Fatalf("unexpected store calls on stat-only change: %+v", counts)
	}
	got, err := fx.env.store.FileSummary(context.Background(), fx.id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Size != fx.info.Size() || got.MtimeNS != fx.info.ModTime().UnixNano() {
		t.Fatalf("stored stat = %d/%d, want %d/%d", got.Size, got.MtimeNS, fx.info.Size(), fx.info.ModTime().UnixNano())
	}
	if oldSize == got.Size && fx.info.ModTime().UnixNano() == stored.MtimeNS {
		t.Fatal("test setup did not change stat metadata")
	}
	fx.env.ws.mu.RLock()
	entry := fx.env.ws.files[PathKey(fx.path)]
	fx.env.ws.mu.RUnlock()
	if entry.MtimeNS != fx.info.ModTime().UnixNano() || entry.Size != fx.info.Size() {
		t.Fatalf("local entry stat = %d/%d, want %d/%d", entry.Size, entry.MtimeNS, fx.info.Size(), fx.info.ModTime().UnixNano())
	}
}

func TestScanVersionMismatchResubmits(t *testing.T) {
	oldVers := testVersions{extract: "ext-old", grammar: "gram-v1", query: "query-v1", ok: true}
	fx := newStoredScanFixture(t, "int a;\n", oldVers)
	newVers := testVersions{extract: "ext-new", grammar: "gram-v1", query: "query-v1", ok: true}
	newVers.configure(fx.env)

	mustScan(t, fx.env.ws)

	if got := fx.env.pipeline.submitCount(); got != 1 {
		t.Fatalf("version mismatch submits = %d, want 1", got)
	}
	reqs := fx.env.pipeline.submitsFor(fx.id)
	if len(reqs) != 1 || !reqs[0].Force {
		t.Fatalf("version mismatch requests = %+v, want one Force=true request", reqs)
	}
	if reqs[0].Size != fx.info.Size() || reqs[0].MtimeNS != fx.info.ModTime().UnixNano() || reqs[0].ContentHash != fx.hash {
		t.Fatalf("version mismatch request metadata = %+v", reqs[0])
	}
}

func TestScanVersionsUnknownFallsBackToContentHash(t *testing.T) {
	vers := testVersions{ok: false}
	fx := newStoredScanFixture(t, "int a;\n", vers)

	mustScan(t, fx.env.ws)
	if got := fx.env.pipeline.submitCount(); got != 0 {
		t.Fatalf("unchanged scan without version hashes submitted %d, want 0", got)
	}
	if counts := fx.env.store.callCounts(); counts.UpdateFileStat != 0 {
		t.Fatalf("without version hashes UpdateFileStat called %d, want 0", counts.UpdateFileStat)
	}
}

func TestIncludeReResolveUsesMinimalReplaceIncludes(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	mainPath := writeFile(t, filepath.Join(root, "src", "main.c"), "int main;\n")
	t1 := writeFile(t, filepath.Join(inc, "t1.h"), "int t1;\n")
	t2 := writeFile(t, filepath.Join(inc, "t2.h"), "int t2;\n")
	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{inc}
	env := newTestEnv(t, cfg, false)
	ctx := context.Background()

	mainID := model.ComputeFileID(PathKey(mainPath))
	keep := model.Symbol{
		Name: "main", QualifiedName: "main", Kind: model.SymbolFunction,
		NS: model.NameSpaceOrdinary, Guard: model.NoGuard, Span: model.Span{Start: 0, End: 4},
	}
	keep.ID = model.ComputeSymbolID(mainID, keep.Kind, keep.QualifiedName, "", keep.Span, keep.Span)
	env.store.putFacts(t, model.FileFacts{
		File: mainID, Path: mainPath, Lang: model.LangC,
		Symbols: []model.Symbol{keep},
		Includes: []model.IncludeEdge{
			{File: mainID, Line: 1, Raw: `"t1.h"`, RawNorm: "t1.h", TailKey: "t1.h", Form: model.IncludeQuoted},
			{File: mainID, Line: 2, Raw: `"t2.h"`, RawNorm: "t2.h", TailKey: "t2.h", Form: model.IncludeQuoted},
		},
	})
	for _, p := range []string{t1, t2} {
		env.store.putFacts(t, model.FileFacts{File: model.ComputeFileID(PathKey(p)), Path: p, Lang: model.LangC})
	}
	genBefore := env.store.generation()
	env.store.resetCalls()

	env.ws.NoteIndexedFiles(ctx, []string{t1, t2})

	counts := env.store.callCounts()
	if counts.FileFacts != 0 || counts.ReplaceFile != 0 {
		t.Fatalf("minimal include re-resolve used full-facts path: %+v", counts)
	}
	if counts.FileSummary == 0 || counts.FileIncludes == 0 || counts.ReplaceIncludes != 1 {
		t.Fatalf("minimal include re-resolve calls = %+v, want one ReplaceIncludes", counts)
	}
	got, err := env.store.FileFacts(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{t1, t2} {
		wantID := model.ComputeFileID(PathKey(want))
		if len(got.Includes) != 2 || got.Includes[i].Resolved != wantID ||
			got.Includes[i].Resolution != model.ResolutionIncludeRoot {
			t.Fatalf("include[%d] = %+v, want resolved %d include-root", i, got.Includes, wantID)
		}
	}
	if len(got.Symbols) != 1 || got.Symbols[0].ID != keep.ID {
		t.Fatalf("symbols changed by include-only replace: %+v", got.Symbols)
	}
	if env.store.generation() <= genBefore {
		t.Fatal("generation did not increase after ReplaceIncludes")
	}

	// A second pass with no resolution changes must not write to the store.
	env.store.resetCalls()
	env.ws.NoteIndexedFiles(ctx, []string{t1, t2})
	if counts := env.store.callCounts(); counts.ReplaceIncludes != 0 {
		t.Fatalf("no-change include re-resolve wrote store: %+v", counts)
	}
}

func TestScanMarksNewFilesWaitingForIncludeConvergence(t *testing.T) {
	root := t.TempDir()
	path := writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	env := newTestEnv(t, testConfig(root), false)
	mustScan(t, env.ws)
	if !env.ws.TakeIncludeWaiting(path) {
		t.Fatal("new scanned file was not marked waiting for include convergence")
	}
	if env.ws.TakeIncludeWaiting(path) {
		t.Fatal("waiting mark was not cleared after TakeIncludeWaiting")
	}
}

func TestLibraryMaxFilesZeroDisablesLimit(t *testing.T) {
	root := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(root, "src", "main.c"), "int main;\n")
	for _, name := range []string{"a.h", "b.h", "c.h"} {
		writeFile(t, filepath.Join(lib, name), "int h;\n")
	}
	cfg := testConfig(root)
	cfg.Roots = append(cfg.Roots, model.Root{
		Name:     "lib",
		Path:     lib,
		Kind:     model.RootLibrary,
		Priority: 10,
	})
	env := newTestEnvWithOptions(t, cfg, false, WithLibraryMaxFiles(0))
	mustScan(t, env.ws)
	if st := env.ws.Status(); len(st.ScanLimitHits) != 0 {
		t.Fatalf("ScanLimitHits = %+v, want none with 0 = unlimited", st.ScanLimitHits)
	}
	snap := env.ws.Snapshot()
	for _, name := range []string{"a.h", "b.h", "c.h"} {
		if _, ok := snap.FileByPath(filepath.Join(lib, name)); !ok {
			t.Fatalf("library file %s missing with unlimited scan", name)
		}
	}
}

// lazyRootEnv builds a workspace with a lazy library root holding one stored
// header, mirroring the bundled sysroot layout from a warm start.
func lazyRootEnv(t *testing.T) (*testEnv, *config.Config, model.FileID, string) {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "src", "a.c"), "int a;\n")
	sysDir := t.TempDir()
	hdr := writeFile(t, filepath.Join(sysDir, "include", "stdio.h"), "#define STDIO_H 1\n")

	cfg := testConfig(root)
	cfg.Roots = append(cfg.Roots, model.Root{
		Name:        "sysroot",
		Path:        sysDir,
		Kind:        model.RootLibrary,
		HeadersOnly: true,
		Priority:    config.DefaultLibraryPriority,
		Includes:    []string{"include"},
	})
	cfg.LazyRoots = []string{sysDir}
	vers := testVersions{extract: "ext-v1", grammar: "gram-v1", query: "query-v1", ok: true}
	env := newTestEnv(t, cfg, false)
	vers.configure(env)

	rootIdx, _ := rootForPath(env.ws.roots, hdr)
	flags := env.ws.effectiveFlagsFor(cfg, env.ws.roots, hdr, model.LangC, rootIdx)
	info, err := os.Stat(hdr)
	if err != nil {
		t.Fatal(err)
	}
	id := model.ComputeFileID(PathKey(hdr))
	env.store.putFacts(t, model.FileFacts{
		File:           id,
		Path:           hdr,
		Lang:           model.LangC,
		Size:           info.Size(),
		MtimeNS:        info.ModTime().UnixNano(),
		ContentHash:    hashContent([]byte("#define STDIO_H 1\n")),
		FlagsHash:      flags.FlagsHash,
		ExtractVersion: vers.extract,
		GrammarHash:    vers.grammar,
		QueryHash:      vers.query,
	})
	env.store.resetCalls()
	return env, cfg, id, hdr
}

func TestScanKeepsStoredLazyRootEntries(t *testing.T) {
	env, _, id, hdr := lazyRootEnv(t)

	mustScan(t, env.ws)
	mustScan(t, env.ws)

	if counts := env.store.callCounts(); counts.DeleteFile != 0 {
		t.Fatalf("DeleteFile calls = %d, want 0 for lazy root entries", counts.DeleteFile)
	}
	env.ws.mu.RLock()
	_, ok := env.ws.files[PathKey(hdr)]
	env.ws.mu.RUnlock()
	if !ok {
		t.Fatal("stored lazy root entry removed from workspace")
	}
	for _, req := range env.pipeline.submits {
		if req.File == id {
			t.Fatal("stored lazy root entry was re-submitted")
		}
	}
}

func TestResolveIncludesSkipsStoredLazyTarget(t *testing.T) {
	env, cfg, id, hdr := lazyRootEnv(t)
	mustScan(t, env.ws)
	submits := env.pipeline.submitCount()

	aPath := filepath.Join(cfg.ConfigDir, "src", "a.c")
	facts := &model.FileFacts{
		File: model.ComputeFileID(PathKey(aPath)),
		Path: aPath,
		Includes: []model.IncludeEdge{{
			Raw: "\"" + hdr + "\"",
		}},
	}
	mustResolve(t, env.ws, facts)
	if got := env.pipeline.submitCount(); got != submits {
		t.Fatalf("ResolveIncludes submitted %d requests, want 0", got-submits)
	}
	if facts.Includes[0].Resolved != id || facts.Includes[0].Resolution != model.ResolutionExact {
		t.Fatalf("include resolved = %d/%v, want %d/exact", facts.Includes[0].Resolved, facts.Includes[0].Resolution, id)
	}
}
