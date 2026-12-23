package config

import (
	"path/filepath"

	"lwclangd/internal/model"
)

// WithSysroot returns a copy of cfg with an implicit sysroot library root,
// its include search directories and its target platform defines attached.
// cfg is not modified and the user's .lwclangd.toml is never rewritten.
//
// includeDirs are added to ImplicitIncludes so every file (workspace and
// library roots) searches them after its own root and compile_commands
// includes, in the order given. defines are stored as PlatformDefines and are
// injected at the lowest precedence by the workspace flags layer.
func (cfg *Config) WithSysroot(root model.Root, includeDirs, defines []string) *Config {
	if cfg == nil {
		return nil
	}
	out := cloneConfig(cfg)
	out.Roots = append(out.Roots, cloneRoot(root))
	if root.Path != "" {
		out.LazyRoots = appendUniquePath(out.LazyRoots, filepath.ToSlash(root.Path))
	}
	for _, dir := range includeDirs {
		if dir == "" {
			continue
		}
		out.ImplicitIncludes = appendUniquePath(out.ImplicitIncludes, filepath.ToSlash(dir))
	}
	out.PlatformDefines = append([]string(nil), defines...)
	return out
}
