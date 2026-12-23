package config

import (
	"reflect"
	"testing"

	"lwclangd/internal/config/makefile"
	"lwclangd/internal/model"
)

func mkResult() *makefile.Result {
	return &makefile.Result{
		Flags: makefile.ExtractedFlags{
			Defines: []makefile.Define{
				{Value: "FOO", Confidence: makefile.ConfidenceHigh},
				{Value: "BAR=1", Confidence: makefile.ConfidenceLow},
			},
			Includes: []makefile.Include{
				{Path: host("/proj/inc"), Confidence: makefile.ConfidenceHigh},
				{Path: host("/proj/sys"), IsSystem: true, Confidence: makefile.ConfidenceCondition},
			},
			Std: "c11",
		},
		Caveats: []makefile.Caveat{{Line: 1, Kind: makefile.CaveatUnknownCond}},
		Scopes: []makefile.Scope{
			{
				Directory: host("/proj"),
				Makefile:  host("/proj/Makefile"),
				Flags: makefile.ExtractedFlags{
					Defines: []makefile.Define{
						{Value: "FOO", Confidence: makefile.ConfidenceHigh},
						{Value: "BAR=1", Confidence: makefile.ConfidenceLow},
					},
					Includes: []makefile.Include{
						{Path: host("/proj/inc"), Confidence: makefile.ConfidenceHigh},
						{Path: host("/proj/sys"), IsSystem: true, Confidence: makefile.ConfidenceCondition},
					},
					Std: "c11",
				},
				Caveats: []makefile.Caveat{{Line: 1, Kind: makefile.CaveatUnknownCond}},
			},
			{
				Directory: host("/proj/sub"),
				Makefile:  host("/proj/sub/Makefile"),
				Flags: makefile.ExtractedFlags{
					Defines:  []makefile.Define{{Value: "SUB", Confidence: makefile.ConfidenceHigh}},
					Includes: []makefile.Include{{Path: host("/proj/sub/inc"), Confidence: makefile.ConfidenceHigh}},
					Std:      "gnu11",
				},
			},
			{
				Directory: host("/proj/sub/deep"),
				Makefile:  host("/proj/sub/deep/Makefile"),
				Flags: makefile.ExtractedFlags{
					Defines: []makefile.Define{{Value: "DEEP", Confidence: makefile.ConfidenceHigh}},
				},
			},
		},
	}
}

func TestWithMakefileAttachesWithoutFlattening(t *testing.T) {
	cfg := Default()
	cfg.ConfigDir = host("/proj")
	cfg.Roots[0].Includes = []string{host("/proj/toml_inc")}
	cfg.Roots[0].Defines = []string{"TOML_DEF"}
	out := cfg.WithMakefile(mkResult())
	if out == cfg {
		t.Fatal("WithMakefile returned the same pointer")
	}
	if !reflect.DeepEqual(out.Roots[0].Includes, []string{host("/proj/toml_inc")}) {
		t.Errorf("Includes = %v, want TOML only (no flattening)", out.Roots[0].Includes)
	}
	if !reflect.DeepEqual(out.Roots[0].Defines, []string{"TOML_DEF"}) {
		t.Errorf("Defines = %v, want TOML only (no flattening)", out.Roots[0].Defines)
	}
	if out.Makefile == nil {
		t.Fatal("Makefile not attached")
	}
	if out.MakefileStd() != "c11" {
		t.Errorf("MakefileStd = %q, want c11", out.MakefileStd())
	}
	if len(out.MakefileCaveats()) != 1 {
		t.Errorf("MakefileCaveats = %v", out.MakefileCaveats())
	}
	// cfg unchanged.
	if len(cfg.Roots[0].Includes) != 1 {
		t.Errorf("cfg mutated: %v", cfg.Roots[0].Includes)
	}
}

func TestMakefileFlagsForLongestPrefix(t *testing.T) {
	cfg := Default()
	cfg.ConfigDir = host("/proj")
	cfg = cfg.WithMakefile(mkResult())

	cases := []struct {
		path string
		want string // expected first define, empty for no match
	}{
		{host("/proj/main.c"), "FOO"},
		{host("/proj/sub/main.c"), "SUB"},
		{host("/proj/sub/deep/main.c"), "DEEP"},
		{host("/proj/sub2/main.c"), "FOO"}, // segment boundary: root only
		{host("/proj2/main.c"), ""},        // no match
	}
	for _, tc := range cases {
		f, ok := cfg.MakefileFlagsFor(tc.path)
		if tc.want == "" {
			if ok {
				t.Errorf("MakefileFlagsFor(%s) matched: %+v", tc.path, f)
			}
			continue
		}
		if !ok || len(f.Defines) == 0 || f.Defines[0].Value != tc.want {
			t.Errorf("MakefileFlagsFor(%s) = %+v, %v; want first define %s", tc.path, f, ok, tc.want)
		}
	}
	sub, ok := cfg.MakefileFlagsFor(host("/proj/sub/x.h"))
	if !ok || sub.Std != "gnu11" || len(sub.Includes) != 1 || sub.Includes[0].Path != host("/proj/sub/inc") {
		t.Errorf("sub flags = %+v, %v", sub, ok)
	}
	// Returned flags must be a copy.
	sub.Defines[0].Value = "MUTATED"
	again, _ := cfg.MakefileFlagsFor(host("/proj/sub/x.h"))
	if again.Defines[0].Value != "SUB" {
		t.Errorf("MakefileFlagsFor exposed internal slice: %v", again.Defines)
	}
}

func TestMakefileFlagsForRelativeScope(t *testing.T) {
	cfg := Default()
	cfg.ConfigDir = host("/proj")
	cfg = cfg.WithMakefile(&makefile.Result{Scopes: []makefile.Scope{{
		Directory: "sub",
		Flags: makefile.ExtractedFlags{
			Defines: []makefile.Define{{Value: "REL"}},
		},
	}}})
	f, ok := cfg.MakefileFlagsFor(host("sub/a.c"))
	if !ok || len(f.Defines) != 1 || f.Defines[0].Value != "REL" {
		t.Errorf("relative scope flags = %+v, %v", f, ok)
	}
}

func TestMakefileFlagsForWindowsCase(t *testing.T) {
	cfg := Default()
	cfg.ConfigDir = host("/proj")
	cfg = cfg.WithMakefile(&makefile.Result{Scopes: []makefile.Scope{{
		Directory: `C:\Proj\Sub`,
		Flags: makefile.ExtractedFlags{
			Defines: []makefile.Define{{Value: "WIN"}},
		},
	}}})
	if f, ok := cfg.MakefileFlagsFor("c:/proj/sub/inc/a.h"); !ok || len(f.Defines) != 1 || f.Defines[0].Value != "WIN" {
		t.Errorf("Windows case-insensitive match = %+v, %v", f, ok)
	}
	if _, ok := cfg.MakefileFlagsFor("C:/Proj/Sub2/a.c"); ok {
		t.Error("sibling directory matched Windows scope")
	}
}

func TestWithMakefileNil(t *testing.T) {
	cfg := Default()
	out := cfg.WithMakefile(nil)
	if out.Makefile != nil {
		t.Errorf("Makefile = %v, want nil", out.Makefile)
	}
	if out.MakefileStd() != "" {
		t.Errorf("MakefileStd = %q, want empty", out.MakefileStd())
	}
	if _, ok := out.MakefileFlagsFor(host("/proj/a.c")); ok {
		t.Error("MakefileFlagsFor matched without Makefile")
	}
	var nilCfg *Config
	if got := nilCfg.WithMakefile(mkResult()); got != nil {
		t.Errorf("nil cfg WithMakefile = %v, want nil", got)
	}
	if nilCfg.MakefileStd() != "" {
		t.Errorf("nil cfg MakefileStd should be empty")
	}
	if _, ok := nilCfg.MakefileFlagsFor(host("/proj/a.c")); ok {
		t.Error("nil cfg MakefileFlagsFor matched")
	}
}

func TestWithMakefileSkipsLibraryRoot(t *testing.T) {
	cfg := Default()
	cfg.Roots = append(cfg.Roots, model.Root{
		Name: "lib", Path: host("/lib"), Kind: model.RootLibrary, Priority: 10,
	})
	out := cfg.WithMakefile(mkResult())
	if len(out.Roots[1].Includes) != 0 || len(out.Roots[1].Defines) != 0 {
		t.Errorf("library root mutated: %+v", out.Roots[1])
	}
}
