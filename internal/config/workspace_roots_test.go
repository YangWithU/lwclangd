package config_test

import (
	"path/filepath"
	"testing"

	"lwclangd/internal/config"
	"lwclangd/internal/model"
)

func TestWithWorkspaceRootsAppendsUniqueRoots(t *testing.T) {
	base := t.TempDir()
	cfg := config.Default()
	cfg.ConfigDir = base
	cfg.Roots[0].Path = base

	one := filepath.Join(base, "one")
	two := filepath.Join(base, "two")
	out := cfg.WithWorkspaceRoots([]string{base, one, two, one, ""})
	if out == cfg {
		t.Fatal("WithWorkspaceRoots must return a copy")
	}
	if len(out.Roots) != 3 {
		t.Fatalf("roots = %d, want 3: %+v", len(out.Roots), out.Roots)
	}
	if out.Roots[1].Path != one || out.Roots[2].Path != two {
		t.Fatalf("root paths = %q, %q", out.Roots[1].Path, out.Roots[2].Path)
	}
	for _, root := range out.Roots {
		if root.Kind != model.RootWorkspace {
			t.Fatalf("root kind = %v, want workspace", root.Kind)
		}
	}
	seen := map[string]bool{}
	for _, root := range out.Roots {
		if seen[root.Name] {
			t.Fatalf("duplicate root name %q", root.Name)
		}
		seen[root.Name] = true
	}
	if len(cfg.Roots) != 1 {
		t.Fatalf("input config mutated: %+v", cfg.Roots)
	}
}

func TestWithWorkspaceRootsHandlesNilAndEmpty(t *testing.T) {
	var nilCfg *config.Config
	if got := nilCfg.WithWorkspaceRoots([]string{"/tmp/a"}); got != nil {
		t.Fatalf("nil config result = %v, want nil", got)
	}
	cfg := config.Default()
	if got := cfg.WithWorkspaceRoots(nil); got != cfg {
		t.Fatal("empty paths should return the original config")
	}
}

func TestWithWorkspaceRootsGeneratesUniqueNames(t *testing.T) {
	base := t.TempDir()
	cfg := config.Default()
	cfg.Roots[0].Name = "lib"
	cfg.Roots = append(cfg.Roots, model.Root{
		Name: "dup", Path: filepath.Join(base, "x"), Kind: model.RootLibrary, Priority: 2,
	})

	out := cfg.WithWorkspaceRoots([]string{
		filepath.Join(base, "dup"),
		filepath.Join(base, "dup2"),
	})
	if len(out.Roots) != 4 {
		t.Fatalf("roots = %d, want 4", len(out.Roots))
	}
	names := map[string]bool{}
	for _, root := range out.Roots {
		if names[root.Name] {
			t.Fatalf("duplicate root name %q", root.Name)
		}
		names[root.Name] = true
	}
}
