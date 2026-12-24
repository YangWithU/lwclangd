package workspace

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"lwclangd/internal/config"
	"lwclangd/internal/config/makefile"
	"lwclangd/internal/model"
)

func includeNextEdge(file model.FileID, raw string, angled bool) model.IncludeEdge {
	e := includeEdge(file, raw, angled)
	e.IsNext = true
	return e
}

func TestResolveIncludeNextSkipsCurrentDir(t *testing.T) {
	root := t.TempDir()
	gccDir := filepath.Join(root, "gcc")
	incDir := filepath.Join(root, "include")
	gccStdint := writeFile(t, filepath.Join(gccDir, "stdint.h"), "#include_next <stdint.h>\n")
	incStdint := writeFile(t, filepath.Join(incDir, "stdint.h"), "typedef int int32_t;\n")
	gccLimits := writeFile(t, filepath.Join(gccDir, "limits.h"), "#include \"syslimits.h\"\n")
	gccSyslimits := writeFile(t, filepath.Join(gccDir, "syslimits.h"), "#include_next <limits.h>\n")
	incLimits := writeFile(t, filepath.Join(incDir, "limits.h"), "#include_next <limits.h>\n")
	writeFile(t, filepath.Join(root, "include", "onlyabove.h"), "int above;\n")
	wrap := writeFile(t, filepath.Join(incDir, "wrap.h"), "#include_next \"onlyabove.h\"\n")

	cfg := testConfig(root)
	cfg.ImplicitIncludes = []string{gccDir, incDir}
	env := newTestEnv(t, cfg, false)

	id := func(p string) model.FileID { return model.ComputeFileID(PathKey(p)) }

	gccFacts := &model.FileFacts{
		File: id(gccStdint), Path: gccStdint,
		Includes: []model.IncludeEdge{
			includeNextEdge(id(gccStdint), `<stdint.h>`, true),
			includeNextEdge(id(gccStdint), `"stdint.h"`, false),
			includeEdge(id(gccStdint), `<stdint.h>`, true),
			includeEdge(id(gccStdint), `"stdint.h"`, false),
		},
	}
	mustResolve(t, env.ws, gccFacts)
	got := gccFacts.Includes
	if got[0].Resolved != id(incStdint) || got[0].Resolution != model.ResolutionIncludeRoot {
		t.Fatalf("angled include_next = %+v, want %s", got[0], incStdint)
	}
	if got[1].Resolved != id(incStdint) || got[1].Resolution != model.ResolutionIncludeRoot {
		t.Fatalf("quoted include_next = %+v, want %s (must skip current dir)", got[1], incStdint)
	}
	if got[2].Resolved != id(gccStdint) || got[2].Resolution != model.ResolutionIncludeRoot {
		t.Fatalf("normal angled include = %+v, want current dir %s", got[2], gccStdint)
	}
	if got[3].Resolved != id(gccStdint) || got[3].Resolution != model.ResolutionExact {
		t.Fatalf("normal quoted include = %+v, want current dir %s", got[3], gccStdint)
	}

	// Transitive nested include_next: gcc/limits.h -> quoted syslimits.h ->
	// include_next <limits.h> -> include/limits.h.
	limitsFacts := &model.FileFacts{
		File: id(gccLimits), Path: gccLimits,
		Includes: []model.IncludeEdge{includeEdge(id(gccLimits), `"syslimits.h"`, false)},
	}
	mustResolve(t, env.ws, limitsFacts)
	if got := limitsFacts.Includes[0]; got.Resolved != id(gccSyslimits) {
		t.Fatalf("limits.h -> syslimits.h = %+v, want %s", got, gccSyslimits)
	}
	sysFacts := &model.FileFacts{
		File: id(gccSyslimits), Path: gccSyslimits,
		Includes: []model.IncludeEdge{includeNextEdge(id(gccSyslimits), `<limits.h>`, true)},
	}
	mustResolve(t, env.ws, sysFacts)
	if got := sysFacts.Includes[0]; got.Resolved != id(incLimits) {
		t.Fatalf("syslimits include_next = %+v, want %s", got, incLimits)
	}

	// Last search directory: nothing remains, so include_next must not resolve
	// back to the current file itself.
	lastFacts := &model.FileFacts{
		File: id(incLimits), Path: incLimits,
		Includes: []model.IncludeEdge{includeNextEdge(id(incLimits), `<limits.h>`, true)},
	}
	mustResolve(t, env.ws, lastFacts)
	if got := lastFacts.Includes[0]; got.Resolved != 0 || got.Resolution != model.ResolutionUnresolved {
		t.Fatalf("last-dir include_next = %+v, want unresolved", got)
	}

	// include_next never falls back to above-directory or fuzzy resolution.
	wrapFacts := &model.FileFacts{
		File: id(wrap), Path: wrap,
		Includes: []model.IncludeEdge{includeNextEdge(id(wrap), `"onlyabove.h"`, false)},
	}
	mustResolve(t, env.ws, wrapFacts)
	if got := wrapFacts.Includes[0]; got.Resolved != 0 || got.Resolution != model.ResolutionUnresolved {
		t.Fatalf("quoted include_next above/fuzzy fallback = %+v, want unresolved", got)
	}
}

func TestResolveIncludeNextFallbackExcludesCurrentDir(t *testing.T) {
	root := t.TempDir()
	d1 := filepath.Join(root, "d1")
	d2 := filepath.Join(root, "d2")
	extra := filepath.Join(root, "extra")
	writeFile(t, filepath.Join(d1, "x.h"), "int first;\n")
	writeFile(t, filepath.Join(d2, "x.h"), "int second;\n")
	writeFile(t, filepath.Join(extra, "x.h"), "int self;\n")
	writeFile(t, filepath.Join(extra, "onlyself.h"), "int onlyself;\n")
	wrap := writeFile(t, filepath.Join(extra, "wrap.h"), "#include_next <x.h>\n")

	cfg := testConfig(root)
	cfg.ImplicitIncludes = []string{d1, d2}
	env := newTestEnv(t, cfg, false)
	id := func(p string) model.FileID { return model.ComputeFileID(PathKey(p)) }

	facts := &model.FileFacts{
		File: id(wrap), Path: wrap,
		Includes: []model.IncludeEdge{
			includeNextEdge(id(wrap), `<x.h>`, true),
			includeNextEdge(id(wrap), `<onlyself.h>`, true),
			includeEdge(id(wrap), `"onlyself.h"`, false),
		},
	}
	mustResolve(t, env.ws, facts)
	if got := facts.Includes[0]; got.Resolved != id(filepath.Join(d1, "x.h")) {
		t.Fatalf("fallback include_next x.h = %+v, want first search dir %s", got, filepath.Join(d1, "x.h"))
	}
	if got := facts.Includes[1]; got.Resolved != 0 || got.Resolution != model.ResolutionUnresolved {
		t.Fatalf("fallback include_next onlyself.h = %+v, want unresolved (exclude current dir)", got)
	}
	if got := facts.Includes[2]; got.Resolved != id(filepath.Join(extra, "onlyself.h")) || got.Resolution != model.ResolutionExact {
		t.Fatalf("normal quoted include = %+v, want current dir", got)
	}
}

func TestResolveIncludeNextHonorsConfiguredDirOrder(t *testing.T) {
	t.Run("compile_commands", func(t *testing.T) {
		root := t.TempDir()
		first := filepath.Join(root, "first")
		second := filepath.Join(root, "second")
		firstH := writeFile(t, filepath.Join(first, "x.h"), "#include_next <x.h>\n")
		secondH := writeFile(t, filepath.Join(second, "x.h"), "int second;\n")
		src := writeFile(t, filepath.Join(root, "src", "main.c"), "#include <x.h>\n")

		cfg := testConfig(root)
		cdb, err := json.Marshal([]map[string]any{{
			"directory": root,
			"file":      src,
			"arguments": []string{"cc", "-I" + first, "-I" + second, "-c", "src/main.c"},
		}})
		if err != nil {
			t.Fatalf("marshal compile_commands: %v", err)
		}
		cc, err := config.ParseCompileCommands(cdb, root)
		if err != nil {
			t.Fatalf("ParseCompileCommands: %v", err)
		}
		cfg = cfg.WithCompileCommands(cc)
		env := newTestEnv(t, cfg, false)
		id := func(p string) model.FileID { return model.ComputeFileID(PathKey(p)) }

		facts := &model.FileFacts{
			File: id(firstH), Path: firstH,
			Includes: []model.IncludeEdge{includeNextEdge(id(firstH), `<x.h>`, true)},
		}
		mustResolve(t, env.ws, facts)
		if got := facts.Includes[0]; got.Resolved != id(secondH) {
			t.Fatalf("compile_commands include_next = %+v, want %s", got, secondH)
		}
	})

	t.Run("makefile", func(t *testing.T) {
		root := t.TempDir()
		first := filepath.Join(root, "first")
		second := filepath.Join(root, "second")
		firstH := writeFile(t, filepath.Join(first, "x.h"), "#include_next <x.h>\n")
		secondH := writeFile(t, filepath.Join(second, "x.h"), "int second;\n")

		cfg := testConfig(root)
		res := &makefile.Result{Scopes: []makefile.Scope{{
			Directory: root,
			Makefile:  filepath.Join(root, "Makefile"),
			Flags: makefile.ExtractedFlags{
				Includes: []makefile.Include{{Path: first}, {Path: second}},
			},
		}}}
		cfg = cfg.WithMakefile(res)
		env := newTestEnv(t, cfg, false)
		id := func(p string) model.FileID { return model.ComputeFileID(PathKey(p)) }

		facts := &model.FileFacts{
			File: id(firstH), Path: firstH,
			Includes: []model.IncludeEdge{includeNextEdge(id(firstH), `<x.h>`, true)},
		}
		mustResolve(t, env.ws, facts)
		if got := facts.Includes[0]; got.Resolved != id(secondH) {
			t.Fatalf("makefile include_next = %+v, want %s", got, secondH)
		}
	})
}
