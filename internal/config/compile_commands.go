package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"lwclangd/internal/model"
)

// CompileFlags holds the flags imported from one compile_commands.json entry.
// Full command lines are intentionally not retained.
type CompileFlags struct {
	// Includes holds resolved -I directories.
	Includes []string
	// SystemIncludes holds resolved -isystem directories.
	SystemIncludes []string
	// Defines holds -D values in command-line order without the -D prefix.
	Defines []string
	// Undefines holds -U values in command-line order without the -U prefix.
	Undefines []string
	// Std holds the last -std= or --std= value, or empty.
	Std string
}

// AllIncludes returns Includes followed by SystemIncludes, deduplicated in
// order.
func (f CompileFlags) AllIncludes() []string {
	if len(f.SystemIncludes) == 0 {
		return cloneStrings(f.Includes)
	}
	out := make([]string, 0, len(f.Includes)+len(f.SystemIncludes))
	for _, d := range f.Includes {
		out = appendUnique(out, d)
	}
	for _, d := range f.SystemIncludes {
		out = appendUnique(out, d)
	}
	return out
}

func (f CompileFlags) clone() CompileFlags {
	return CompileFlags{
		Includes:       cloneStrings(f.Includes),
		SystemIncludes: cloneStrings(f.SystemIncludes),
		Defines:        cloneStrings(f.Defines),
		Undefines:      cloneStrings(f.Undefines),
		Std:            f.Std,
	}
}

// CompileEntry is one parsed translation unit from compile_commands.json with
// only the imported flags retained.
type CompileEntry struct {
	// Directory is the resolved working directory of the command.
	Directory string
	// File is the resolved source file path.
	File  string
	Flags CompileFlags
}

// Stamp identifies a compile_commands.json file version by modification time
// and size. Callers obtain these values from their own filesystem layer.
type Stamp struct {
	ModTimeUnixNano int64
	Size            int64
}

// CompileCommands is a pure, immutable view of an imported compilation
// database. ByFile and ByDir keys are normalized: forward slashes, resolved
// against BaseDir, and lower-cased for Windows-style paths (and on Windows
// hosts). Duplicate entries keep the first entry for map lookups; Entries
// retains all parsed entries in input order.
type CompileCommands struct {
	BaseDir string
	Entries []CompileEntry
	// ByFile maps a normalized source path to its first entry's flags.
	ByFile map[string]CompileFlags
	// ByDir maps a normalized source directory to the first entry's flags for
	// a source file in that directory. It is a fallback for headers that do not
	// have their own entry.
	ByDir map[string]CompileFlags
	// Stamp is the caller-provided file stamp recorded for reload checks.
	Stamp Stamp
}

type rawCompileEntry struct {
	Directory string   `json:"directory"`
	File      string   `json:"file"`
	Arguments []string `json:"arguments"`
	Command   string   `json:"command"`
}

// ParseCompileCommands parses compile_commands.json bytes without touching the
// filesystem. baseDir is the directory containing the database; relative
// "directory" fields resolve against it. A relative "file" resolves against
// the entry's "directory", and relative include directories resolve against
// the entry's "directory". Both "arguments" and "command" are supported; when
// "arguments" is non-empty it takes precedence. Unknown JSON fields are
// ignored. An empty JSON array yields an empty database without error.
func ParseCompileCommands(data []byte, baseDir string) (*CompileCommands, error) {
	var raw []rawCompileEntry
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("config: parse compile_commands: %w", err)
	}
	base := cleanBaseDir(baseDir)
	cc := &CompileCommands{
		BaseDir: filepath.FromSlash(base),
		Entries: make([]CompileEntry, 0, len(raw)),
		ByFile:  make(map[string]CompileFlags, len(raw)),
		ByDir:   make(map[string]CompileFlags, len(raw)),
	}
	for i, re := range raw {
		entry, fileSlash, err := parseCompileEntry(re, base)
		if err != nil {
			return nil, fmt.Errorf("config: compile_commands[%d]: %w", i, err)
		}
		cc.Entries = append(cc.Entries, entry)

		fileKey := pathKey(fileSlash)
		if _, exists := cc.ByFile[fileKey]; !exists {
			cc.ByFile[fileKey] = entry.Flags.clone()
		}
		dirKey := pathKey(slashDir(fileSlash))
		if _, exists := cc.ByDir[dirKey]; !exists {
			cc.ByDir[dirKey] = entry.Flags.clone()
		}
	}
	return cc, nil
}

func parseCompileEntry(re rawCompileEntry, base string) (CompileEntry, string, error) {
	if strings.TrimSpace(re.Directory) == "" {
		return CompileEntry{}, "", errors.New("missing directory")
	}
	dirSlash, err := resolveSlash(base, re.Directory)
	if err != nil {
		return CompileEntry{}, "", fmt.Errorf("directory: %w", err)
	}
	if strings.TrimSpace(re.File) == "" {
		return CompileEntry{}, "", errors.New("missing file")
	}
	fileSlash, err := resolveSlash(dirSlash, re.File)
	if err != nil {
		return CompileEntry{}, "", fmt.Errorf("file: %w", err)
	}
	args, err := compileArgs(re)
	if err != nil {
		return CompileEntry{}, "", err
	}
	flags, err := extractFlags(args, dirSlash)
	if err != nil {
		return CompileEntry{}, "", err
	}
	return CompileEntry{
		Directory: filepath.FromSlash(dirSlash),
		File:      filepath.FromSlash(fileSlash),
		Flags:     flags,
	}, fileSlash, nil
}

func compileArgs(re rawCompileEntry) ([]string, error) {
	if len(re.Arguments) > 0 {
		return re.Arguments, nil
	}
	if strings.TrimSpace(re.Command) != "" {
		args, err := splitCommand(re.Command)
		if err != nil {
			return nil, fmt.Errorf("command: %w", err)
		}
		if len(args) == 0 {
			return nil, errors.New("missing command or arguments")
		}
		return args, nil
	}
	return nil, errors.New("missing command or arguments")
}

// splitCommand splits a compile command string into tokens. Whitespace
// separates tokens. Single quotes group literally; double quotes group and
// recognize only \" as an escaped quote. Outside quotes a backslash is a
// literal character, so unescaped Windows paths survive. Quotes may appear
// inside a token and are removed. An unbalanced quote is an error.
func splitCommand(cmd string) ([]string, error) {
	const (
		quoteNone = iota
		quoteSingle
		quoteDouble
	)
	var (
		args    []string
		cur     strings.Builder
		inToken bool
		quote   = quoteNone
	)
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch quote {
		case quoteSingle:
			if c == '\'' {
				quote = quoteNone
				continue
			}
			cur.WriteByte(c)
		case quoteDouble:
			if c == '"' {
				quote = quoteNone
				continue
			}
			if c == '\\' && i+1 < len(cmd) && cmd[i+1] == '"' {
				i++
				cur.WriteByte('"')
				continue
			}
			cur.WriteByte(c)
		default:
			switch c {
			case '\'', '"':
				quote = quoteSingle
				if c == '"' {
					quote = quoteDouble
				}
				inToken = true
			case ' ', '\t', '\r', '\n':
				if inToken {
					args = append(args, cur.String())
					cur.Reset()
					inToken = false
				}
			default:
				cur.WriteByte(c)
				inToken = true
			}
		}
	}
	if quote != quoteNone {
		return nil, errors.New("unbalanced quote")
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}

func extractFlags(args []string, dirSlash string) (CompileFlags, error) {
	var f CompileFlags
	addInclude := func(dst *[]string, raw, flag string) error {
		if raw == "" {
			return fmt.Errorf("%s requires a directory", flag)
		}
		resolved, err := resolveSlash(dirSlash, raw)
		if err != nil {
			return fmt.Errorf("%s: %w", flag, err)
		}
		*dst = appendUniquePath(*dst, resolved)
		return nil
	}
	addValue := func(dst *[]string, raw, flag string) error {
		if raw == "" {
			return fmt.Errorf("%s requires a value", flag)
		}
		*dst = appendUnique(*dst, raw)
		return nil
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-I":
			if i+1 >= len(args) {
				return f, errors.New("-I requires a directory")
			}
			i++
			if err := addInclude(&f.Includes, args[i], "-I"); err != nil {
				return f, err
			}
		case strings.HasPrefix(a, "-I") && len(a) > 2:
			if err := addInclude(&f.Includes, a[2:], "-I"); err != nil {
				return f, err
			}
		case a == "-isystem":
			if i+1 >= len(args) {
				return f, errors.New("-isystem requires a directory")
			}
			i++
			if err := addInclude(&f.SystemIncludes, args[i], "-isystem"); err != nil {
				return f, err
			}
		case strings.HasPrefix(a, "-isystem") && len(a) > len("-isystem"):
			val := strings.TrimPrefix(a[len("-isystem"):], "=")
			if err := addInclude(&f.SystemIncludes, val, "-isystem"); err != nil {
				return f, err
			}
		case a == "-D":
			if i+1 >= len(args) {
				return f, errors.New("-D requires a value")
			}
			i++
			if err := addValue(&f.Defines, args[i], "-D"); err != nil {
				return f, err
			}
		case strings.HasPrefix(a, "-D") && len(a) > 2:
			if err := addValue(&f.Defines, a[2:], "-D"); err != nil {
				return f, err
			}
		case a == "-U":
			if i+1 >= len(args) {
				return f, errors.New("-U requires a value")
			}
			i++
			if err := addValue(&f.Undefines, args[i], "-U"); err != nil {
				return f, err
			}
		case strings.HasPrefix(a, "-U") && len(a) > 2:
			if err := addValue(&f.Undefines, a[2:], "-U"); err != nil {
				return f, err
			}
		case strings.HasPrefix(a, "-std="):
			v := a[len("-std="):]
			if v == "" {
				return f, errors.New("-std= requires a value")
			}
			f.Std = v
		case strings.HasPrefix(a, "--std="):
			v := a[len("--std="):]
			if v == "" {
				return f, errors.New("--std= requires a value")
			}
			f.Std = v
		}
	}
	return f, nil
}

// ForFile returns the flags of the first entry for path. Relative paths are
// resolved against BaseDir.
func (c *CompileCommands) ForFile(p string) (CompileFlags, bool) {
	if c == nil {
		return CompileFlags{}, false
	}
	resolved, err := resolveSlash(c.BaseDir, p)
	if err != nil {
		return CompileFlags{}, false
	}
	f, ok := c.ByFile[pathKey(resolved)]
	if !ok {
		return CompileFlags{}, false
	}
	return f.clone(), true
}

// ForDir returns the directory-level flags for dir. Relative paths are
// resolved against BaseDir.
func (c *CompileCommands) ForDir(dir string) (CompileFlags, bool) {
	if c == nil {
		return CompileFlags{}, false
	}
	resolved, err := resolveSlash(c.BaseDir, dir)
	if err != nil {
		return CompileFlags{}, false
	}
	f, ok := c.ByDir[pathKey(resolved)]
	if !ok {
		return CompileFlags{}, false
	}
	return f.clone(), true
}

// Lookup returns flags for path, trying an exact file entry first and then the
// directory-level fallback for path's parent directory.
func (c *CompileCommands) Lookup(p string) (CompileFlags, bool) {
	if c == nil {
		return CompileFlags{}, false
	}
	resolved, err := resolveSlash(c.BaseDir, p)
	if err != nil {
		return CompileFlags{}, false
	}
	key := pathKey(resolved)
	if f, ok := c.ByFile[key]; ok {
		return f.clone(), true
	}
	if f, ok := c.ByDir[pathKey(slashDir(resolved))]; ok {
		return f.clone(), true
	}
	return CompileFlags{}, false
}

// NeedsReload reports whether a database loaded with c should be reloaded
// given the current file stamp. A nil database always needs a load.
func (c *CompileCommands) NeedsReload(stamp Stamp) bool {
	if c == nil {
		return true
	}
	return c.Stamp != stamp
}

// WithStamp returns a copy of c with stamp recorded. Entries and maps are
// shared and treated as immutable.
func (c *CompileCommands) WithStamp(stamp Stamp) *CompileCommands {
	if c == nil {
		return nil
	}
	out := *c
	out.Stamp = stamp
	return &out
}

// AllIncludes returns the deduplicated include directories of all entries:
// regular -I directories first, then -isystem directories, in entry order.
func (c *CompileCommands) AllIncludes() []string {
	if c == nil {
		return nil
	}
	var out []string
	for _, e := range c.Entries {
		for _, d := range e.Flags.Includes {
			out = appendUnique(out, d)
		}
	}
	for _, e := range c.Entries {
		for _, d := range e.Flags.SystemIncludes {
			out = appendUnique(out, d)
		}
	}
	return out
}

// AllDefines returns the deduplicated -D values of all entries in entry order.
func (c *CompileCommands) AllDefines() []string {
	if c == nil {
		return nil
	}
	var out []string
	for _, e := range c.Entries {
		for _, d := range e.Flags.Defines {
			out = appendUnique(out, d)
		}
	}
	return out
}

// WithCompileCommands returns a copy of cfg with cc imported. Include
// directories and defines from cc are merged into the first workspace root
// (existing values first, then database values, deduplicated in order). The
// database is attached so per-file overrides, including standard selection,
// remain available through CompileFlagsFor. cfg is not modified.
func (cfg *Config) WithCompileCommands(cc *CompileCommands) *Config {
	if cfg == nil {
		return nil
	}
	out := cloneConfig(cfg)
	if cc == nil {
		out.CompileCommands = nil
		return out
	}
	out.CompileCommands = cc
	for i := range out.Roots {
		if out.Roots[i].Kind != model.RootWorkspace {
			continue
		}
		for _, inc := range cc.AllIncludes() {
			out.Roots[i].Includes = appendUnique(out.Roots[i].Includes, inc)
		}
		for _, def := range cc.AllDefines() {
			out.Roots[i].Defines = appendUnique(out.Roots[i].Defines, def)
		}
		break
	}
	return out
}

// CompileFlagsFor returns compile database flags for path, falling back to the
// directory-level entry. It reports false when no database is attached or no
// entry matches.
func (cfg *Config) CompileFlagsFor(path string) (CompileFlags, bool) {
	if cfg == nil || cfg.CompileCommands == nil {
		return CompileFlags{}, false
	}
	return cfg.CompileCommands.Lookup(path)
}

func appendUnique(dst []string, v string) []string {
	for _, x := range dst {
		if x == v {
			return dst
		}
	}
	return append(dst, v)
}

func appendUniquePath(dst []string, resolvedSlash string) []string {
	key := pathKey(resolvedSlash)
	for _, x := range dst {
		if pathKey(x) == key {
			return dst
		}
	}
	return append(dst, filepath.FromSlash(resolvedSlash))
}
