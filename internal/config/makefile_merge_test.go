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
	}
}

func TestWithMakefileAppendsToFirstWorkspaceRoot(t *testing.T) {
	cfg := Default()
	cfg.Roots[0].Includes = []string{host("/proj/toml_inc")}
	cfg.Roots[0].Defines = []string{"TOML_DEF"}
	out := cfg.WithMakefile(mkResult())
	wantInc := []string{host("/proj/toml_inc"), host("/proj/inc"), host("/proj/sys")}
	if !reflect.DeepEqual(out.Roots[0].Includes, wantInc) {
		t.Errorf("Includes = %v, want %v (TOML first, Makefile appended)", out.Roots[0].Includes, wantInc)
	}
	wantDef := []string{"TOML_DEF", "FOO", "BAR=1"}
	if !reflect.DeepEqual(out.Roots[0].Defines, wantDef) {
		t.Errorf("Defines = %v, want %v", out.Roots[0].Defines, wantDef)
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

func TestWithMakefileNil(t *testing.T) {
	cfg := Default()
	out := cfg.WithMakefile(nil)
	if out.Makefile != nil {
		t.Errorf("Makefile = %v, want nil", out.Makefile)
	}
	if out.MakefileStd() != "" {
		t.Errorf("MakefileStd = %q, want empty", out.MakefileStd())
	}
	var nilCfg *Config
	if got := nilCfg.WithMakefile(mkResult()); got != nil {
		t.Errorf("nil cfg WithMakefile = %v, want nil", got)
	}
	if nilCfg.MakefileStd() != "" {
		t.Errorf("nil cfg MakefileStd should be empty")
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

func TestWithMakefileDeduplicates(t *testing.T) {
	cfg := Default()
	cfg.Roots[0].Defines = []string{"FOO"}
	res := mkResult()
	out := cfg.WithMakefile(res)
	if got := out.Roots[0].Defines; got[0] != "FOO" || len(got) != 2 {
		t.Errorf("Defines = %v, want [FOO BAR=1] (dedup)", got)
	}
}
