package config

import (
	"fmt"
	"path/filepath"
	"strings"

	"lwclangd/internal/model"
)

// WithWorkspaceRoots returns a copy of cfg with additional workspace roots
// appended. The paths are typically workspaceFolders reported by an LSP
// client. Existing roots with the same normalized path are left untouched,
// and generated root names are unique within the result. cfg is not modified.
func (cfg *Config) WithWorkspaceRoots(paths []string) *Config {
	if cfg == nil || len(paths) == 0 {
		return cfg
	}
	out := cloneConfig(cfg)
	usedNames := make(map[string]bool, len(out.Roots))
	usedPaths := make(map[string]bool, len(out.Roots))
	for _, root := range out.Roots {
		usedNames[root.Name] = true
		usedPaths[pathKey(root.Path)] = true
	}
	for i, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			continue
		}
		key := pathKey(abs)
		if usedPaths[key] {
			continue
		}
		name := filepath.Base(abs)
		if name == "." || name == "" || name == string(filepath.Separator) || name == "/" {
			name = fmt.Sprintf("workspace-%d", i+2)
		}
		name = uniqueRootName(usedNames, name)
		usedNames[name] = true
		usedPaths[key] = true
		out.Roots = append(out.Roots, model.Root{
			Name:     name,
			Path:     abs,
			Kind:     model.RootWorkspace,
			Priority: DefaultWorkspacePriority,
		})
	}
	return out
}

func uniqueRootName(used map[string]bool, base string) string {
	if !used[base] {
		return base
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d", base, n)
		if !used[candidate] {
			return candidate
		}
	}
}
