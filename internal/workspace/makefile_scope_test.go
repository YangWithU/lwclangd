package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"lwclangd/internal/config"
	"lwclangd/internal/config/makefile"
	"lwclangd/internal/model"
)

func findSubmit(t *testing.T, submits []model.IndexRequest, path string) model.IndexRequest {
	t.Helper()
	for _, req := range submits {
		if req.Path == path {
			return req
		}
	}
	t.Fatalf("no submit for %s", path)
	return model.IndexRequest{}
}

func TestMakefileScopesPerPath(t *testing.T) {
	root := t.TempDir()
	rootInc := filepath.Join(root, "root_inc")
	subInc := filepath.Join(root, "sub", "inc")
	rH := writeFile(t, filepath.Join(rootInc, "r.h"), "int r;\n")
	sH := writeFile(t, filepath.Join(subInc, "s.h"), "int s;\n")
	rootC := writeFile(t, filepath.Join(root, "src", "root.c"), "#include \"r.h\"\nint root;\n")
	subMain := writeFile(t, filepath.Join(root, "sub", "main.c"), "#include \"s.h\"\nint sub;\n")

	cfg := testConfig(root)
	res := &makefile.Result{Scopes: []makefile.Scope{
		{
			Directory: root,
			Makefile:  filepath.Join(root, "Makefile"),
			Flags: makefile.ExtractedFlags{
				Defines:  []makefile.Define{{Value: "ROOT"}},
				Includes: []makefile.Include{{Path: rootInc}},
			},
		},
		{
			Directory: filepath.Join(root, "sub"),
			Makefile:  filepath.Join(root, "sub", "Makefile"),
			Flags: makefile.ExtractedFlags{
				Defines:  []makefile.Define{{Value: "SUB"}},
				Includes: []makefile.Include{{Path: subInc}},
			},
		},
	}}
	cfg = cfg.WithMakefile(res)
	env := newTestEnv(t, cfg, false)
	mustScan(t, env.ws)

	rootReq := findSubmit(t, env.pipeline.submits, rootC)
	subReq := findSubmit(t, env.pipeline.submits, subMain)
	if !hasString(rootReq.Defines, "ROOT") || hasString(rootReq.Defines, "SUB") {
		t.Errorf("root.c defines = %v, want ROOT only", rootReq.Defines)
	}
	if !hasString(subReq.Defines, "SUB") || hasString(subReq.Defines, "ROOT") {
		t.Errorf("sub/main.c defines = %v, want SUB only", subReq.Defines)
	}

	subDirs := env.ws.includeSearchDirs(cfg, env.ws.roots, subMain, 0)
	if len(subDirs) == 0 || subDirs[0] != subInc {
		t.Errorf("sub include dirs = %v, want %s first", subDirs, subInc)
	}
	if hasString(subDirs, rootInc) {
		t.Errorf("sub include dirs leaked root scope: %v", subDirs)
	}
	rootDirs := env.ws.includeSearchDirs(cfg, env.ws.roots, rootC, 0)
	if len(rootDirs) == 0 || rootDirs[0] != rootInc {
		t.Errorf("root include dirs = %v, want %s first", rootDirs, rootInc)
	}

	edgeFor := func(file, target model.FileID, raw string) model.IncludeEdge {
		return model.IncludeEdge{
			File: file, Line: 1, Raw: `"` + raw + `"`, RawNorm: raw,
			TailKey: filepath.Base(raw), Form: model.IncludeQuoted,
			Resolved: target, Resolution: model.ResolutionExact, Guard: model.NoGuard,
		}
	}
	id := func(p string) model.FileID { return model.ComputeFileID(PathKey(p)) }
	facts := model.FileFacts{
		File: id(subMain), Path: subMain, Lang: model.LangC,
		Includes: []model.IncludeEdge{edgeFor(id(subMain), id(sH), "s.h")},
	}
	mustResolve(t, env.ws, &facts)
	if facts.Includes[0].Resolved != id(sH) {
		t.Errorf("s.h resolved = %d, want %d", facts.Includes[0].Resolved, id(sH))
	}
	rootFacts := model.FileFacts{
		File: id(rootC), Path: rootC, Lang: model.LangC,
		Includes: []model.IncludeEdge{edgeFor(id(rootC), id(rH), "r.h")},
	}
	mustResolve(t, env.ws, &rootFacts)
	if rootFacts.Includes[0].Resolved != id(rH) {
		t.Errorf("r.h resolved = %d, want %d", rootFacts.Includes[0].Resolved, id(rH))
	}
}

func TestMakefileFlagsPriority(t *testing.T) {
	root := t.TempDir()
	ccInc := filepath.Join(root, "cc_inc")
	tomlInc := filepath.Join(root, "toml_inc")
	subInc := filepath.Join(root, "sub", "inc")
	subMain := writeFile(t, filepath.Join(root, "sub", "main.c"), "int sub;\n")
	for _, dir := range []string{ccInc, tomlInc, subInc} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{tomlInc}
	cfg.Roots[0].Defines = []string{"TOML"}
	cfg = cfg.WithMakefile(&makefile.Result{Scopes: []makefile.Scope{{
		Directory: filepath.Join(root, "sub"),
		Makefile:  filepath.Join(root, "sub", "Makefile"),
		Flags: makefile.ExtractedFlags{
			Defines:  []makefile.Define{{Value: "SUB"}},
			Includes: []makefile.Include{{Path: subInc}},
			Std:      "gnu11",
		},
	}}})

	env := newTestEnv(t, cfg, false)
	flags := env.ws.effectiveFlagsFor(cfg, env.ws.roots, subMain, model.LangC, 0)
	if flags.Std != "gnu11" {
		t.Errorf("without compile_commands Std = %q, want gnu11", flags.Std)
	}
	if got := flags.Defines; len(got) != 2 || got[0] != "SUB" || got[1] != "TOML" {
		t.Errorf("without compile_commands defines = %v, want [SUB TOML]", got)
	}
	if len(flags.Includes) < 2 || flags.Includes[0] != subInc || flags.Includes[1] != tomlInc {
		t.Errorf("without compile_commands includes = %v, want [%s %s ...]", flags.Includes, subInc, tomlInc)
	}

	cc, err := config.ParseCompileCommands([]byte(`[
		{"directory": ".", "file": "sub/main.c", "arguments": ["cc", "-Icc_inc", "-DCC", "-std=c11", "-c", "sub/main.c"]}
	]`), root)
	if err != nil {
		t.Fatalf("ParseCompileCommands: %v", err)
	}
	cfg2 := cfg.WithCompileCommands(cc)
	env2 := newTestEnv(t, cfg2, false)
	flags2 := env2.ws.effectiveFlagsFor(cfg2, env2.ws.roots, subMain, model.LangC, 0)
	if flags2.Std != "c11" {
		t.Errorf("compile_commands Std = %q, want c11", flags2.Std)
	}
	if len(flags2.Defines) < 3 || flags2.Defines[0] != "CC" || flags2.Defines[1] != "SUB" || flags2.Defines[2] != "TOML" {
		t.Errorf("defines = %v, want [CC SUB TOML ...]", flags2.Defines)
	}
	if len(flags2.Includes) < 3 || flags2.Includes[0] != ccInc || flags2.Includes[1] != subInc || flags2.Includes[2] != tomlInc {
		t.Errorf("includes = %v, want [cc_inc sub/inc toml_inc ...]", flags2.Includes)
	}
}

func TestHeaderContextUsesMakefileScopeCandidate(t *testing.T) {
	root := t.TempDir()
	h := writeFile(t, filepath.Join(root, "inc", "h.h"), "int h;\n")
	a := writeFile(t, filepath.Join(root, "src", "a.c"), "int a;\n")
	b := writeFile(t, filepath.Join(root, "b.c"), "int b;\n")

	cfg := testConfig(root)
	cfg = cfg.WithMakefile(&makefile.Result{Scopes: []makefile.Scope{{
		Directory: filepath.Join(root, "src"),
		Makefile:  filepath.Join(root, "src", "Makefile"),
		Flags: makefile.ExtractedFlags{
			Defines: []makefile.Define{{Value: "SRC_SCOPE"}},
		},
	}}})
	env := newTestEnv(t, cfg, false)
	mustScan(t, env.ws)

	id := func(p string) model.FileID { return model.ComputeFileID(PathKey(p)) }
	edge := func(file, target model.FileID, raw string) model.IncludeEdge {
		return model.IncludeEdge{
			File: file, Line: 1, Raw: `"` + raw + `"`, RawNorm: raw,
			TailKey: filepath.Base(raw), Form: model.IncludeQuoted,
			Resolved: target, Resolution: model.ResolutionExact, Guard: model.NoGuard,
		}
	}
	env.store.putFacts(t, model.FileFacts{
		File: id(a), Path: a, Lang: model.LangC,
		Includes: []model.IncludeEdge{edge(id(a), id(h), "h.h")},
	})
	env.store.putFacts(t, model.FileFacts{
		File: id(b), Path: b, Lang: model.LangC,
		Includes: []model.IncludeEdge{edge(id(b), id(a), "a.c")},
	})
	snap := env.ws.Snapshot()
	if got, ok := snap.HeaderContext(id(h)); !ok || got != id(a) {
		t.Errorf("header context = %d, %v; want %d (source in makefile scope)", got, ok, id(a))
	}
}

func hasString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
