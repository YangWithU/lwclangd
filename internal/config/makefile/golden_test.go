package makefile

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// goldenCase mirrors the normalized JSON serialization of testdata/golden.
type goldenCase struct {
	Defines []goldenDefine `json:"defines"`
	Std     string         `json:"std"`
	// Includes entries are objects with path (host separator) and is_system.
	Includes []goldenInclude `json:"includes"`
	Caveats  []goldenCaveat  `json:"caveats"`
	Included []string        `json:"included"`
}

type goldenDefine struct {
	Value      string       `json:"value"`
	Source     goldenSource `json:"source"`
	Confidence string       `json:"confidence"`
}

type goldenInclude struct {
	Path       string       `json:"path"`
	IsSystem   bool         `json:"is_system"`
	Source     goldenSource `json:"source"`
	Confidence string       `json:"confidence"`
}

type goldenSource struct {
	MakefilePath string `json:"makefile_path"`
	Line         int    `json:"line"`
	File         string `json:"file"`
}

type goldenCaveat struct {
	MakefilePath string `json:"makefile_path"`
	Line         int    `json:"line"`
	Kind         string `json:"kind"`
	Detail       string `json:"detail"`
}

func goldenFromResult(res *Result) goldenCase {
	g := goldenCase{Std: res.Flags.Std}
	for _, d := range res.Flags.Defines {
		g.Defines = append(g.Defines, goldenDefine{
			Value:      d.Value,
			Source:     goldenSource{MakefilePath: d.Source.MakefilePath, Line: d.Source.Line, File: d.Source.File},
			Confidence: d.Confidence.String(),
		})
	}
	for _, inc := range res.Flags.Includes {
		g.Includes = append(g.Includes, goldenInclude{
			Path:       inc.Path,
			IsSystem:   inc.IsSystem,
			Source:     goldenSource{MakefilePath: inc.Source.MakefilePath, Line: inc.Source.Line, File: inc.Source.File},
			Confidence: inc.Confidence.String(),
		})
	}
	for _, c := range res.Caveats {
		g.Caveats = append(g.Caveats, goldenCaveat{
			MakefilePath: c.MakefilePath,
			Line:         c.Line,
			Kind:         c.Kind.String(),
			Detail:       c.Detail,
		})
	}
	g.Included = res.Included
	return g
}

var updateGolden = flag.Bool("update", false, "rewrite golden expected.json files")

func TestGolden(t *testing.T) {
	cases := []string{"simple", "conditional-sdk", "included-config", "kbuild-lite", "degenerate"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join("testdata", "golden", name)
			mkPath := filepath.Join(dir, "Makefile")
			data, err := os.ReadFile(mkPath)
			if err != nil {
				t.Fatalf("read Makefile: %v", err)
			}
			wantData, err := os.ReadFile(filepath.Join(dir, "expected.json"))
			if err != nil {
				t.Fatalf("read expected.json: %v", err)
			}

			anchor := "/proj"
			var read ReadFunc
			if name == "included-config" {
				files := map[string]string{
					"/proj/config.mk":       readFileString(t, filepath.Join(dir, "config.mk")),
					"/proj/config_depth.mk": "include config.mk\n",
				}
				read = func(p string) ([]byte, error) {
					if data, ok := files[p]; ok {
						return []byte(data), nil
					}
					return nil, os.ErrNotExist
				}
			}

			res, err := Parse(data, anchor, read, DefaultParseOptions())
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			got := goldenFromResult(res)

			var want goldenCase
			if err := json.Unmarshal(wantData, &want); err != nil {
				t.Fatalf("unmarshal expected.json: %v", err)
			}
			// Normalize host separators in the expected paths for comparison.
			for i := range want.Includes {
				want.Includes[i].Path = filepath.FromSlash(want.Includes[i].Path)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("golden mismatch\n got: %+v\nwant: %+v", got, want)
			}
		})
	}
}

func readFileString(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}
