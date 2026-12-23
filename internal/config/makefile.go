package config

import (
		"lwclangd/internal/config/makefile"
	"lwclangd/internal/model"
)

// WithMakefile returns a copy of cfg with a Makefile parse result imported.
// Include directories and defines from the result are appended into the first
// workspace root (existing values first, then Makefile values, deduplicated in
// order), mirroring WithCompileCommands. The raw result is attached so
// diagnostics can surface source/confidence provenance. cfg is not modified.
// A nil result clears the attachment.
func (cfg *Config) WithMakefile(res *makefile.Result) *Config {
	if cfg == nil {
		return nil
	}
	out := cloneConfig(cfg)
	if res == nil {
		out.Makefile = nil
		return out
	}
	out.Makefile = res
	for i := range out.Roots {
		if out.Roots[i].Kind != model.RootWorkspace {
			continue
		}
		for _, inc := range res.Flags.Includes {
			out.Roots[i].Includes = appendUnique(out.Roots[i].Includes, inc.Path)
		}
		for _, def := range res.Flags.Defines {
			out.Roots[i].Defines = appendUnique(out.Roots[i].Defines, def.Value)
		}
		break
	}
	return out
}

// MakefileStd returns the -std= value extracted from the Makefile, or empty
// when none was found. Callers apply compile_commands std with priority over
// it.
func (cfg *Config) MakefileStd() string {
	if cfg == nil || cfg.Makefile == nil {
		return ""
	}
	return cfg.Makefile.Flags.Std
}

// MakefileCaveats returns the caveat summary of the attached Makefile result,
// or nil when none is attached.
func (cfg *Config) MakefileCaveats() []makefile.Caveat {
	if cfg == nil || cfg.Makefile == nil {
		return nil
	}
	return cfg.Makefile.Caveats
}
