package config

import (
	"strings"

	"lwclangd/internal/config/makefile"
)

// WithMakefile returns a copy of cfg with a Makefile parse result imported.
// The result is attached for per-path lookup through MakefileFlagsFor; flags
// are intentionally not flattened into workspace roots because each recursive
// make invocation has its own directory scope and parent flags must not leak
// into sibling or child directories. cfg is not modified. A nil result clears
// the attachment.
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
	return out
}

// MakefileStd returns the aggregate -std= value extracted from the Makefile,
// or empty when none was found. Per-path consumers should use
// MakefileFlagsFor instead.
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

// MakefileFlagsFor returns the flags of the Makefile scope whose Directory is
// the longest directory-prefix match for path. Paths are normalized with the
// same slash/cleaning/case rules as compile_commands lookup; relative paths
// resolve against ConfigDir. It reports false when no Makefile is attached or
// no scope matches.
func (cfg *Config) MakefileFlagsFor(path string) (makefile.ExtractedFlags, bool) {
	if cfg == nil || cfg.Makefile == nil || len(cfg.Makefile.Scopes) == 0 {
		return makefile.ExtractedFlags{}, false
	}
	resolved, err := resolveSlash(cfg.ConfigDir, path)
	if err != nil {
		return makefile.ExtractedFlags{}, false
	}
	key := pathKey(resolved)
	bestLen := -1
	bestIdx := -1
	for i, sc := range cfg.Makefile.Scopes {
		dirKey, ok := cfg.makefileScopeDirKey(sc.Directory)
		if !ok {
			continue
		}
		if !dirPrefixMatch(key, dirKey) {
			continue
		}
		if len(dirKey) > bestLen {
			bestLen = len(dirKey)
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return makefile.ExtractedFlags{}, false
	}
	return cloneExtractedFlags(cfg.Makefile.Scopes[bestIdx].Flags), true
}

func (cfg *Config) makefileScopeDirKey(dir string) (string, bool) {
	s := normalizeSlash(dir)
	if s == "" {
		return "", false
	}
	if !isAbsSlash(s) {
		resolved, err := resolveSlash(cfg.ConfigDir, s)
		if err != nil {
			return "", false
		}
		s = resolved
	} else {
		s = cleanSlash(s)
	}
	return pathKey(s), true
}

func dirPrefixMatch(pathKey, dirKey string) bool {
	if dirKey == "" {
		return false
	}
	if dirKey == "/" {
		return strings.HasPrefix(pathKey, "/")
	}
	trimmed := strings.TrimSuffix(dirKey, "/")
	if pathKey == trimmed {
		return true
	}
	if strings.HasSuffix(dirKey, "/") {
		return strings.HasPrefix(pathKey, dirKey)
	}
	return strings.HasPrefix(pathKey, dirKey+"/")
}

func cloneExtractedFlags(f makefile.ExtractedFlags) makefile.ExtractedFlags {
	out := makefile.ExtractedFlags{Std: f.Std}
	if f.Defines != nil {
		out.Defines = make([]makefile.Define, len(f.Defines))
		copy(out.Defines, f.Defines)
	}
	if f.Includes != nil {
		out.Includes = make([]makefile.Include, len(f.Includes))
		copy(out.Includes, f.Includes)
	}
	return out
}
