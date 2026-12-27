package workspace

import (
	"context"
	"path/filepath"
	"testing"

	"lwclangd/internal/config"
	"lwclangd/internal/model"
)

func convergenceEdge(file model.FileID, raw string, angled bool) model.IncludeEdge {
	form := model.IncludeQuoted
	spelling := raw
	if angled {
		form = model.IncludeAngled
		spelling = raw
	}
	spelling = spelling[1 : len(spelling)-1]
	return model.IncludeEdge{
		File:       file,
		Line:       1,
		Raw:        raw,
		RawNorm:    spelling,
		TailKey:    filepath.Base(spelling),
		Angled:     angled,
		Form:       form,
		Resolution: model.ResolutionUnresolved,
		Guard:      model.NoGuard,
	}
}

func TestDeferredIncludeConvergenceSkipsImmediateReResolve(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	target := writeFile(t, filepath.Join(inc, "target.h"), "int target;\n")
	mainPath := writeFile(t, filepath.Join(root, "src", "main.c"), "#include \"target.h\"\nint main;\n")
	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{inc}
	env := newTestEnv(t, cfg, false)
	ctx := context.Background()
	mustScan(t, env.ws)

	mainID := fileIDForPath(mainPath)
	targetID := fileIDForPath(target)
	env.store.putFacts(t, model.FileFacts{File: targetID, Path: target, Lang: model.LangC})
	env.store.putFacts(t, model.FileFacts{
		File:     mainID,
		Path:     mainPath,
		Lang:     model.LangC,
		Includes: []model.IncludeEdge{convergenceEdge(mainID, `"target.h"`, false)},
	})

	env.ws.SetDeferIncludeConvergence(true)
	env.store.resetCalls()
	env.ws.NoteIndexedFiles(ctx, []string{target})
	env.ws.reResolveForNewFile(ctx, target)

	if counts := env.store.callCounts(); counts != (storeCallCounts{}) {
		t.Fatalf("deferred hooks touched store: %+v", counts)
	}
	facts, err := env.store.FileFacts(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Includes) != 1 || facts.Includes[0].Resolved != 0 {
		t.Fatalf("deferred hook changed include edges: %+v", facts.Includes)
	}
	st := env.ws.Status()
	if !st.PendingIncludeConvergence {
		t.Fatal("PendingIncludeConvergence = false, want true")
	}
	if st.Ready {
		t.Fatal("Status.Ready = true while include convergence is pending")
	}
}

func TestConvergeIncludesProcessesOnlyUnresolvedFiles(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	target := writeFile(t, filepath.Join(inc, "target.h"), "int target;\n")
	unresolvedPath := writeFile(t, filepath.Join(root, "src", "a.c"), "#include \"target.h\"\nint a;\n")
	resolvedPath := writeFile(t, filepath.Join(root, "src", "b.c"), "#include \"target.h\"\nint b;\n")
	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{inc}
	env := newTestEnv(t, cfg, false)
	ctx := context.Background()
	mustScan(t, env.ws)

	targetID := fileIDForPath(target)
	unresolvedID := fileIDForPath(unresolvedPath)
	resolvedID := fileIDForPath(resolvedPath)
	env.store.putFacts(t, model.FileFacts{File: targetID, Path: target, Lang: model.LangC})
	env.store.putFacts(t, model.FileFacts{
		File:     unresolvedID,
		Path:     unresolvedPath,
		Lang:     model.LangC,
		Includes: []model.IncludeEdge{convergenceEdge(unresolvedID, `"target.h"`, false)},
	})
	resolvedEdge := convergenceEdge(resolvedID, `"target.h"`, false)
	resolvedEdge.Resolved = targetID
	resolvedEdge.Resolution = model.ResolutionIncludeRoot
	env.store.putFacts(t, model.FileFacts{
		File:     resolvedID,
		Path:     resolvedPath,
		Lang:     model.LangC,
		Includes: []model.IncludeEdge{resolvedEdge},
	})

	env.ws.SetDeferIncludeConvergence(true)
	env.store.resetCalls()
	genBefore := env.store.generation()

	changed, err := env.ws.ConvergeIncludes(ctx)
	if err != nil {
		t.Fatalf("ConvergeIncludes: %v", err)
	}
	if !changed {
		t.Fatal("ConvergeIncludes changed = false, want true")
	}
	counts := env.store.callCounts()
	if counts.UnresolvedIncludeFileIDs != 1 {
		t.Fatalf("UnresolvedIncludeFileIDs calls = %d, want 1", counts.UnresolvedIncludeFileIDs)
	}
	if counts.FileSummary != 1 || counts.FileIncludes != 1 {
		t.Fatalf("per-file reads = summary %d includes %d, want 1/1 (unresolved file only)",
			counts.FileSummary, counts.FileIncludes)
	}
	if counts.ReplaceIncludesMany != 1 || counts.ReplaceIncludes != 0 {
		t.Fatalf("writes = many %d single %d, want 1/0", counts.ReplaceIncludesMany, counts.ReplaceIncludes)
	}
	if counts.FileFacts != 0 || counts.ReplaceFile != 0 || counts.ReplaceFiles != 0 {
		t.Fatalf("convergence used full-facts path: %+v", counts)
	}
	if got := env.store.generation(); got != genBefore+1 {
		t.Fatalf("generation = %d, want %d (one bump)", got, genBefore+1)
	}
	facts, err := env.store.FileFacts(ctx, unresolvedID)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Includes) != 1 || facts.Includes[0].Resolved != targetID ||
		facts.Includes[0].Resolution != model.ResolutionIncludeRoot {
		t.Fatalf("unresolved edge after convergence = %+v", facts.Includes)
	}
	resolvedFacts, err := env.store.FileFacts(ctx, resolvedID)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolvedFacts.Includes) != 1 || resolvedFacts.Includes[0].Resolved != targetID {
		t.Fatalf("resolved file changed: %+v", resolvedFacts.Includes)
	}
	st := env.ws.Status()
	if st.PendingIncludeConvergence || !st.Ready {
		t.Fatalf("status after convergence = pending:%v ready:%v, want false/true",
			st.PendingIncludeConvergence, st.Ready)
	}

	env.store.resetCalls()
	genAfter := env.store.generation()
	changed, err = env.ws.ConvergeIncludes(ctx)
	if err != nil {
		t.Fatalf("second ConvergeIncludes: %v", err)
	}
	if changed {
		t.Fatal("second ConvergeIncludes changed = true, want false")
	}
	counts = env.store.callCounts()
	if counts.FileIncludes != 0 || counts.FileSummary != 0 {
		t.Fatalf("stable round read files: %+v", counts)
	}
	if counts.ReplaceIncludesMany != 0 {
		t.Fatalf("stable round wrote store: %+v", counts)
	}
	if got := env.store.generation(); got != genAfter {
		t.Fatalf("stable round bumped generation to %d, want %d", got, genAfter)
	}
}

func TestConvergeIncludesNoChangeDoesNotWrite(t *testing.T) {
	root := t.TempDir()
	mainPath := writeFile(t, filepath.Join(root, "src", "main.c"), "#include \"missing.h\"\nint main;\n")
	env := newTestEnv(t, testConfig(root), false)
	ctx := context.Background()
	mustScan(t, env.ws)

	mainID := fileIDForPath(mainPath)
	env.store.putFacts(t, model.FileFacts{
		File:     mainID,
		Path:     mainPath,
		Lang:     model.LangC,
		Includes: []model.IncludeEdge{convergenceEdge(mainID, `"missing.h"`, false)},
	})
	env.ws.SetDeferIncludeConvergence(true)
	env.store.resetCalls()
	genBefore := env.store.generation()

	changed, err := env.ws.ConvergeIncludes(ctx)
	if err != nil {
		t.Fatalf("ConvergeIncludes: %v", err)
	}
	if changed {
		t.Fatal("ConvergeIncludes changed = true, want false")
	}
	counts := env.store.callCounts()
	if counts.FileIncludes != 1 || counts.ReplaceIncludesMany != 0 {
		t.Fatalf("no-change convergence calls = %+v, want includes 1 and no ReplaceIncludesMany", counts)
	}
	if got := env.store.generation(); got != genBefore {
		t.Fatalf("generation = %d, want unchanged %d", got, genBefore)
	}
}

func TestConvergeIncludesLazyRootSecondRoundStabilizes(t *testing.T) {
	root := t.TempDir()
	sysDir := t.TempDir()
	hdr := writeFile(t, filepath.Join(sysDir, "include", "stdio.h"), "#define STDIO_H 1\n")
	src := writeFile(t, filepath.Join(root, "src", "a.c"), "#include <stdio.h>\nint a;\n")

	cfg := testConfig(root)
	cfg.Roots = append(cfg.Roots, model.Root{
		Name:        "sysroot",
		Path:        sysDir,
		Kind:        model.RootLibrary,
		HeadersOnly: true,
		Priority:    config.DefaultLibraryPriority,
		Includes:    []string{filepath.Join(sysDir, "include")},
	})
	cfg.LazyRoots = []string{sysDir}
	cfg.ImplicitIncludes = []string{filepath.Join(sysDir, "include")}
	env := newTestEnv(t, cfg, false)
	ctx := context.Background()
	mustScan(t, env.ws)
	env.pipeline.resetCounts()

	srcID := fileIDForPath(src)
	hdrID := fileIDForPath(hdr)
	env.store.putFacts(t, model.FileFacts{
		File:     srcID,
		Path:     src,
		Lang:     model.LangC,
		Includes: []model.IncludeEdge{convergenceEdge(srcID, `<stdio.h>`, true)},
	})
	env.ws.SetDeferIncludeConvergence(true)

	changed, err := env.ws.ConvergeIncludes(ctx)
	if err != nil {
		t.Fatalf("round 1 ConvergeIncludes: %v", err)
	}
	if !changed {
		t.Fatal("round 1 changed = false, want true (resolution differs)")
	}
	if got := env.pipeline.submitCount(); got != 1 {
		t.Fatalf("round 1 lazy submits = %d, want 1", got)
	}
	reqs := env.pipeline.submitsFor(hdrID)
	if len(reqs) != 1 || reqs[0].Path != hdr {
		t.Fatalf("round 1 lazy request = %+v, want header %s", reqs, hdr)
	}
	st := env.ws.Status()
	if !st.PendingIncludeConvergence || st.Ready {
		t.Fatalf("after lazy round status = pending:%v ready:%v, want true/false",
			st.PendingIncludeConvergence, st.Ready)
	}

	// Simulate the pipeline storing the lazy header before the next round.
	env.store.putFacts(t, model.FileFacts{File: hdrID, Path: hdr, Lang: model.LangC})

	changed, err = env.ws.ConvergeIncludes(ctx)
	if err != nil {
		t.Fatalf("round 2 ConvergeIncludes: %v", err)
	}
	if !changed {
		t.Fatal("round 2 changed = false, want true (header now stored)")
	}
	facts, err := env.store.FileFacts(ctx, srcID)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Includes) != 1 || facts.Includes[0].Resolved != hdrID ||
		facts.Includes[0].Resolution != model.ResolutionIncludeRoot {
		t.Fatalf("round 2 include = %+v, want resolved %d include-root", facts.Includes, hdrID)
	}
	if got := env.pipeline.submitCount(); got != 1 {
		t.Fatalf("round 2 submitted %d lazy requests, want no duplicate", got)
	}
	st = env.ws.Status()
	if st.PendingIncludeConvergence || !st.Ready {
		t.Fatalf("after round 2 status = pending:%v ready:%v, want false/true",
			st.PendingIncludeConvergence, st.Ready)
	}

	env.store.resetCalls()
	changed, err = env.ws.ConvergeIncludes(ctx)
	if err != nil {
		t.Fatalf("round 3 ConvergeIncludes: %v", err)
	}
	if changed {
		t.Fatal("round 3 changed = true, want stable false")
	}
	if counts := env.store.callCounts(); counts.ReplaceIncludesMany != 0 {
		t.Fatalf("stable round wrote store: %+v", counts)
	}
}

func TestConvergeIncludesSingleBatchGenerationBump(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{inc}
	env := newTestEnv(t, cfg, false)
	ctx := context.Background()
	mustScan(t, env.ws)

	targetFacts := []model.FileFacts{}
	sourceIDs := make([]model.FileID, 0, 3)
	for i := 0; i < 3; i++ {
		name := string(rune('a' + i))
		target := writeFile(t, filepath.Join(inc, name+".h"), "int "+name+";\n")
		srcPath := writeFile(t, filepath.Join(root, "src", name+".c"), "#include \""+name+".h\"\nint "+name+"_src;\n")
		targetID := fileIDForPath(target)
		sourceID := fileIDForPath(srcPath)
		targetFacts = append(targetFacts, model.FileFacts{File: targetID, Path: target, Lang: model.LangC})
		env.store.putFacts(t, model.FileFacts{
			File:     sourceID,
			Path:     srcPath,
			Lang:     model.LangC,
			Includes: []model.IncludeEdge{convergenceEdge(sourceID, `"`+name+`.h"`, false)},
		})
		sourceIDs = append(sourceIDs, sourceID)
	}
	for _, f := range targetFacts {
		env.store.putFacts(t, f)
	}

	env.ws.SetDeferIncludeConvergence(true)
	env.store.resetCalls()
	genBefore := env.store.generation()
	changed, err := env.ws.ConvergeIncludes(ctx)
	if err != nil {
		t.Fatalf("ConvergeIncludes: %v", err)
	}
	if !changed {
		t.Fatal("ConvergeIncludes changed = false, want true")
	}
	counts := env.store.callCounts()
	if counts.ReplaceIncludesMany != 1 {
		t.Fatalf("ReplaceIncludesMany calls = %d, want 1", counts.ReplaceIncludesMany)
	}
	if counts.FileIncludes != len(sourceIDs) {
		t.Fatalf("FileIncludes calls = %d, want %d", counts.FileIncludes, len(sourceIDs))
	}
	if got := env.store.generation(); got != genBefore+1 {
		t.Fatalf("generation = %d, want %d (single batch bump)", got, genBefore+1)
	}
	for _, id := range sourceIDs {
		facts, err := env.store.FileFacts(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(facts.Includes) != 1 || facts.Includes[0].Resolved == 0 {
			t.Fatalf("source %d include = %+v, want resolved", id, facts.Includes)
		}
	}
}

func TestDeferredModeOffRestoresImmediateIncludeReResolve(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	target := writeFile(t, filepath.Join(inc, "target.h"), "int target;\n")
	mainPath := writeFile(t, filepath.Join(root, "src", "main.c"), "#include \"target.h\"\nint main;\n")
	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{inc}
	env := newTestEnv(t, cfg, false)
	ctx := context.Background()
	mustScan(t, env.ws)

	mainID := fileIDForPath(mainPath)
	targetID := fileIDForPath(target)
	env.store.putFacts(t, model.FileFacts{File: targetID, Path: target, Lang: model.LangC})
	env.store.putFacts(t, model.FileFacts{
		File:     mainID,
		Path:     mainPath,
		Lang:     model.LangC,
		Includes: []model.IncludeEdge{convergenceEdge(mainID, `"target.h"`, false)},
	})

	env.ws.SetDeferIncludeConvergence(true)
	env.ws.NoteIndexedFiles(ctx, []string{target})
	env.ws.SetDeferIncludeConvergence(false)

	env.store.resetCalls()
	env.ws.NoteIndexedFiles(ctx, []string{target})
	counts := env.store.callCounts()
	if counts.FileIncludes != 1 || counts.ReplaceIncludes != 1 || counts.ReplaceIncludesMany != 0 {
		t.Fatalf("immediate hook calls after disable = %+v, want one ReplaceIncludes", counts)
	}
	facts, err := env.store.FileFacts(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Includes) != 1 || facts.Includes[0].Resolved != targetID {
		t.Fatalf("include after immediate hook = %+v, want resolved %d", facts.Includes, targetID)
	}

	// The watcher path re-resolves a new header immediately as well.
	late := writeFile(t, filepath.Join(inc, "late.h"), "int late;\n")
	lateID := fileIDForPath(late)
	lateMain := writeFile(t, filepath.Join(root, "src", "late.c"), "#include \"late.h\"\nint late_main;\n")
	lateMainID := fileIDForPath(lateMain)
	env.store.putFacts(t, model.FileFacts{
		File:     lateMainID,
		Path:     lateMain,
		Lang:     model.LangC,
		Includes: []model.IncludeEdge{convergenceEdge(lateMainID, `"late.h"`, false)},
	})
	env.store.putFacts(t, model.FileFacts{File: lateID, Path: late, Lang: model.LangC})
	env.store.resetCalls()
	env.ws.reResolveForNewFile(ctx, late)
	counts = env.store.callCounts()
	if counts.ReplaceIncludes != 1 {
		t.Fatalf("watcher re-resolve calls after disable = %+v, want one ReplaceIncludes", counts)
	}
	facts, err = env.store.FileFacts(ctx, lateMainID)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Includes) != 1 || facts.Includes[0].Resolved != lateID {
		t.Fatalf("watcher include after disable = %+v, want resolved %d", facts.Includes, lateID)
	}

	// UpdateConfig keeps immediate include re-resolution.
	cfg2 := testConfig(root)
	cfg2.Roots[0].Includes = []string{inc}
	env.store.resetCalls()
	if err := env.ws.UpdateConfig(ctx, cfg2); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if counts := env.store.callCounts(); counts.FileIncludes == 0 {
		t.Fatalf("UpdateConfig did not re-resolve includes: %+v", counts)
	}
}

func TestDeferredIncludeWaitingIsConsumedAndCleared(t *testing.T) {
	root := t.TempDir()
	paths := []string{
		writeFile(t, filepath.Join(root, "a.c"), "int a;\n"),
		writeFile(t, filepath.Join(root, "b.c"), "int b;\n"),
		writeFile(t, filepath.Join(root, "c.c"), "int c;\n"),
	}
	env := newTestEnv(t, testConfig(root), false)
	env.ws.SetDeferIncludeConvergence(true)
	mustScan(t, env.ws)

	env.ws.mu.RLock()
	waiting := len(env.ws.includeWaiting)
	env.ws.mu.RUnlock()
	if waiting != len(paths) {
		t.Fatalf("includeWaiting size after deferred scan = %d, want %d", waiting, len(paths))
	}
	for _, p := range paths {
		if !env.ws.TakeIncludeWaiting(p) {
			t.Fatalf("TakeIncludeWaiting(%s) = false, want true", p)
		}
	}
	env.ws.mu.RLock()
	waiting = len(env.ws.includeWaiting)
	env.ws.mu.RUnlock()
	if waiting != 0 {
		t.Fatalf("includeWaiting size after batch hook consumption = %d, want 0", waiting)
	}

	// Repeated marking of the same path stays bounded.
	for i := 0; i < 100; i++ {
		env.ws.markIncludeWaiting(paths[0])
	}
	env.ws.mu.RLock()
	waiting = len(env.ws.includeWaiting)
	env.ws.mu.RUnlock()
	if waiting != 1 {
		t.Fatalf("includeWaiting size after repeated marks = %d, want 1", waiting)
	}

	// A settled convergence round clears leftover waiting marks.
	env.store.resetCalls()
	if _, err := env.ws.ConvergeIncludes(context.Background()); err != nil {
		t.Fatalf("ConvergeIncludes: %v", err)
	}
	env.ws.mu.RLock()
	waiting = len(env.ws.includeWaiting)
	env.ws.mu.RUnlock()
	if waiting != 0 {
		t.Fatalf("includeWaiting size after convergence = %d, want 0", waiting)
	}
}

func TestStatusReadyRequiresIncludeConvergence(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	env := newTestEnv(t, testConfig(root), false)
	env.ws.SetDeferIncludeConvergence(true)
	mustScan(t, env.ws)
	st := env.ws.Status()
	if !st.PendingIncludeConvergence || st.Ready {
		t.Fatalf("status after deferred scan = pending:%v ready:%v, want true/false",
			st.PendingIncludeConvergence, st.Ready)
	}
	changed, err := env.ws.ConvergeIncludes(context.Background())
	if err != nil {
		t.Fatalf("ConvergeIncludes: %v", err)
	}
	if changed {
		t.Fatal("empty convergence changed = true, want false")
	}
	st = env.ws.Status()
	if st.PendingIncludeConvergence || !st.Ready {
		t.Fatalf("status after convergence = pending:%v ready:%v, want false/true",
			st.PendingIncludeConvergence, st.Ready)
	}
	env.ws.SetDeferIncludeConvergence(false)
	st = env.ws.Status()
	if st.PendingIncludeConvergence || !st.Ready {
		t.Fatalf("status after disable = pending:%v ready:%v, want false/true",
			st.PendingIncludeConvergence, st.Ready)
	}
}

func TestDeferredConvergenceClearsWaitingWhenDisabled(t *testing.T) {
	root := t.TempDir()
	mainPath := writeFile(t, filepath.Join(root, "src", "main.c"), "#include \"missing.h\"\nint main;\n")
	env := newTestEnv(t, testConfig(root), false)
	ctx := context.Background()
	mustScan(t, env.ws)
	env.store.putFacts(t, model.FileFacts{
		File:     fileIDForPath(mainPath),
		Path:     mainPath,
		Lang:     model.LangC,
		Includes: []model.IncludeEdge{convergenceEdge(fileIDForPath(mainPath), `"missing.h"`, false)},
	})
	env.ws.SetDeferIncludeConvergence(true)
	env.ws.SetDeferIncludeConvergence(false)
	env.store.resetCalls()
	changed, err := env.ws.ConvergeIncludes(ctx)
	if err != nil {
		t.Fatalf("ConvergeIncludes after disable: %v", err)
	}
	if changed {
		t.Fatal("ConvergeIncludes changed = true, want false")
	}
	if st := env.ws.Status(); st.PendingIncludeConvergence {
		t.Fatal("PendingIncludeConvergence stuck true after convergence with deferred mode off")
	}
}

func TestDeferredConvergenceDoesNotDeadlockWithStoreHook(t *testing.T) {
	root := t.TempDir()
	sysDir := t.TempDir()
	hdr := writeFile(t, filepath.Join(sysDir, "include", "stdio.h"), "#define STDIO_H 1\n")
	mainPath := writeFile(t, filepath.Join(root, "src", "main.c"), "#include <stdio.h>\nint main;\n")
	cfg := testConfig(root)
	cfg.Roots = append(cfg.Roots, model.Root{
		Name:        "sysroot",
		Path:        sysDir,
		Kind:        model.RootLibrary,
		HeadersOnly: true,
		Priority:    config.DefaultLibraryPriority,
		Includes:    []string{filepath.Join(sysDir, "include")},
	})
	cfg.LazyRoots = []string{sysDir}
	cfg.ImplicitIncludes = []string{filepath.Join(sysDir, "include")}
	env := newTestEnv(t, cfg, false)
	ctx := context.Background()
	mustScan(t, env.ws)

	mainID := fileIDForPath(mainPath)
	env.store.putFacts(t, model.FileFacts{
		File:     mainID,
		Path:     mainPath,
		Lang:     model.LangC,
		Includes: []model.IncludeEdge{convergenceEdge(mainID, `<stdio.h>`, true)},
	})
	// Model the writer hook firing while convergence is active.
	env.pipeline.mu.Lock()
	env.pipeline.onSubmit = func(req model.IndexRequest) {
		if req.Path == hdr {
			env.ws.NoteIndexedFiles(ctx, []string{hdr})
		}
	}
	env.pipeline.mu.Unlock()

	env.ws.SetDeferIncludeConvergence(true)
	done := make(chan error, 1)
	go func() {
		_, err := env.ws.ConvergeIncludes(ctx)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ConvergeIncludes: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("ConvergeIncludes deadlocked")
	}
}

func TestConvergeIncludesSkipsMissingSummary(t *testing.T) {
	root := t.TempDir()
	mainPath := writeFile(t, filepath.Join(root, "src", "main.c"), "#include \"missing.h\"\nint main;\n")
	env := newTestEnv(t, testConfig(root), false)
	ctx := context.Background()
	mustScan(t, env.ws)

	mainID := fileIDForPath(mainPath)
	env.store.putFacts(t, model.FileFacts{
		File:     mainID,
		Path:     mainPath,
		Lang:     model.LangC,
		Includes: []model.IncludeEdge{convergenceEdge(mainID, `"missing.h"`, false)},
	})
	env.store.mu.Lock()
	env.store.unresolvedExtra = []model.FileID{999999}
	env.store.mu.Unlock()
	env.store.resetCalls()
	changed, err := env.ws.ConvergeIncludes(ctx)
	if err != nil {
		t.Fatalf("ConvergeIncludes: %v", err)
	}
	if changed {
		t.Fatal("ConvergeIncludes changed = true, want false")
	}
	counts := env.store.callCounts()
	if counts.FileIncludes != 1 {
		t.Fatalf("FileIncludes calls = %d, want 1 (missing id skipped)", counts.FileIncludes)
	}
	if counts.FileSummary != 2 {
		t.Fatalf("FileSummary calls = %d, want 2 (missing id + real file)", counts.FileSummary)
	}
}
