package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/bmatcuk/doublestar/v4"

	"lwclangd/internal/config/makefile"
	"lwclangd/internal/extract/macrotable"
	"lwclangd/internal/model"
)

// Default values for configuration fields.
const (
	// DefaultRootName is the name of the implicit workspace root.
	DefaultRootName = "workspace"
	// DefaultWorkspacePriority is the default priority of a workspace root.
	DefaultWorkspacePriority = 1
	// DefaultLibraryPriority is the default priority of a library root.
	DefaultLibraryPriority = 10
	// DefaultSysrootRootName is the stable name of the implicit sysroot root
	// injected by the composition root when no user root uses it.
	DefaultSysrootRootName = "sysroot"
	// DefaultMemoryLimitMB is the default workspace memory limit in MiB.
	DefaultMemoryLimitMB = 200
	// DefaultCacheAutoPrune enables background cache pruning at startup.
	DefaultCacheAutoPrune = true
	// DefaultCacheMaxAgeDays is the default age threshold for cache pruning.
	DefaultCacheMaxAgeDays = 30
	// DefaultCacheMaxSizeMB is the default workspace cache size limit in MiB.
	DefaultCacheMaxSizeMB = 2048
	// DefaultJobs is the default [index] jobs value; 0 means automatic.
	DefaultJobs = 0
	// DefaultLibraryMaxFiles is the default per-library-root scan file cap.
	// 0 disables the cap.
	DefaultLibraryMaxFiles = 50_000
)

// HeaderLanguage selects how header files are parsed.
type HeaderLanguage string

const (
	HeaderLanguageAuto HeaderLanguage = "auto"
	HeaderLanguageC    HeaderLanguage = "c"
	HeaderLanguageCPP  HeaderLanguage = "cpp"
)

// Encoding selects how source bytes are decoded.
type Encoding string

const (
	EncodingAuto    Encoding = "auto"
	EncodingUTF8    Encoding = "utf-8"
	EncodingGBK     Encoding = "gbk"
	EncodingGB18030 Encoding = "gb18030"
	EncodingUTF16LE Encoding = "utf-16le"
	EncodingUTF16BE Encoding = "utf-16be"
)

// DefaultExclude returns the default exclusion globs. The returned slice is
// fresh on every call.
func DefaultExclude() []string {
	return []string{"build", "**/generated/**", "**/.git/**"}
}

// IndexConfig holds [index] settings.
type IndexConfig struct {
	// CacheDir is the resolved cache directory. It is empty when the caller
	// should derive a user cache directory plus a workspace hash.
	CacheDir string
	// Exclude holds forward-slash doublestar globs matched against workspace
	// relative paths.
	Exclude []string
	// Jobs is the number of parse/extract workers. Zero selects the automatic
	// value max(1, NumCPU-1); the valid range is 0..NumCPU.
	Jobs int
	// LibraryMaxFiles is the per-library-root file scan cap. Zero means
	// unlimited.
	LibraryMaxFiles int
}

// EffectiveJobs resolves jobs into a concrete positive worker count. A
// non-positive jobs value selects the automatic value max(1, numCPU-1).
func EffectiveJobs(jobs, numCPU int) int {
	if jobs > 0 {
		return jobs
	}
	if numCPU <= 1 {
		return 1
	}
	return numCPU - 1
}

// EffectiveJobs returns the concrete worker count for this config.
func (c IndexConfig) EffectiveJobs() int {
	return EffectiveJobs(c.Jobs, runtime.NumCPU())
}

// MacroTableConfig holds [macro_table] settings controlling which built-in
// vendor macro table namespaces participate in extraction. The table is
// enabled for every known namespace by default; Enable restricts it to the
// listed namespaces, Disable then removes entries (Disable wins over Enable).
// Unknown namespace names fail validation so typos cannot silently turn the
// table off.
type MacroTableConfig struct {
	// Enable lists namespaces to activate. Empty means all known namespaces.
	Enable []string
	// Disable lists namespaces to turn off after Enable resolution.
	Disable []string
}

// WorkspaceConfig holds [workspace] settings.
type WorkspaceConfig struct {
	HeaderLanguage HeaderLanguage
	Encoding       Encoding
	MemoryLimitMB  int
}

// HoverConfig holds [hover] settings.
type HoverConfig struct {
	// Debug includes detailed evidence in hover output. The default is false:
	// hover shows only a concise signature/type (and macro expansion).
	Debug bool
}

// CacheConfig holds [cache] settings controlling on-disk cache pruning.
type CacheConfig struct {
	// AutoPrune runs background cache pruning when serve or index starts.
	AutoPrune bool
	// MaxAgeDays removes workspace caches unused for this many days; 0 disables
	// time-based pruning.
	MaxAgeDays int
	// MaxSizeMB caps total workspace cache size in MiB; 0 disables size-based
	// pruning.
	MaxSizeMB int
}

// Config is the validated, immutable result of parsing .lwclangd.toml.
type Config struct {
	// AssumeUndefined makes undefined identifiers in #if evaluate to 0. The
	// resulting facts must be marked as assumed by downstream consumers.
	AssumeUndefined bool
	Index           IndexConfig
	// Roots lists configured roots. Paths and include entries are resolved
	// against ConfigDir and use the host path separator. An empty Includes
	// list means the root path itself.
	Roots     []model.Root
	Workspace WorkspaceConfig
	// MacroTable controls built-in vendor macro table namespace selection.
	MacroTable MacroTableConfig
	// Hover controls hover verbosity.
	Hover HoverConfig
	// Cache controls on-disk cache pruning.
	Cache CacheConfig
	// ConfigDir is the normalized directory of the configuration file. An
	// empty base directory passed to Parse is normalized to ".".
	ConfigDir string
	// CompileCommands holds the optional imported compilation database, or
	// nil when none was imported.
	CompileCommands *CompileCommands
	// Makefile holds the optional imported Makefile parse result, or nil when
	// no Makefile was found. Priority: compile_commands > Makefile > TOML.
	Makefile *makefile.Result
	// ImplicitIncludes are extra include directories appended to every file's
	// include search path after root and compile_commands includes. They are
	// populated by the composition root (for example from the bundled
	// sysroot) and are never read from .lwclangd.toml.
	ImplicitIncludes []string
	// PlatformDefines are target-profile -D defines (NAME or NAME=BODY)
	// injected into every indexed file at the lowest precedence: a user or
	// compile_commands define with the same name wins, and an in-file
	// #define/#undef still overrides it. They are populated by the
	// composition root and are never read from .lwclangd.toml.
	PlatformDefines []string
	// LazyRoots lists root paths whose files are indexed on demand when an
	// include resolves to them instead of being walked during the initial
	// scan. The bundled sysroot uses this so a workspace only pays for the
	// system headers it actually includes. Populated by the composition root,
	// never read from .lwclangd.toml.
	LazyRoots []string
}

// Default returns the built-in configuration used when no .lwclangd.toml is
// present. It contains a single workspace root at "." and default excludes.
func Default() *Config {
	return &Config{
		Index: IndexConfig{
			Exclude:         DefaultExclude(),
			Jobs:            DefaultJobs,
			LibraryMaxFiles: DefaultLibraryMaxFiles,
		},
		Roots: []model.Root{defaultWorkspaceRoot(".")},
		Workspace: WorkspaceConfig{
			HeaderLanguage: HeaderLanguageAuto,
			Encoding:       EncodingAuto,
			MemoryLimitMB:  DefaultMemoryLimitMB,
		},
		Cache: CacheConfig{
			AutoPrune:  DefaultCacheAutoPrune,
			MaxAgeDays: DefaultCacheMaxAgeDays,
			MaxSizeMB:  DefaultCacheMaxSizeMB,
		},
		ConfigDir:  ".",
		MacroTable: MacroTableConfig{}, // default: all namespaces enabled
	}
}

func defaultWorkspaceRoot(baseSlash string) model.Root {
	return model.Root{
		Name:        DefaultRootName,
		Path:        filepath.FromSlash(baseSlash),
		Kind:        model.RootWorkspace,
		Priority:    DefaultWorkspacePriority,
		HeadersOnly: false,
	}
}

type rawConfig struct {
	AssumeUndefined bool          `toml:"assume_undefined"`
	Index           rawIndex      `toml:"index"`
	Root            []rawRoot     `toml:"root"`
	Workspace       rawWorkspace  `toml:"workspace"`
	MacroTable      rawMacroTable `toml:"macro_table"`
	Hover           rawHover      `toml:"hover"`
	Cache           rawCache      `toml:"cache"`
}

type rawHover struct {
	Debug bool `toml:"debug"`
}

type rawCache struct {
	AutoPrune  *bool `toml:"auto_prune"`
	MaxAgeDays *int  `toml:"max_age_days"`
	MaxSizeMB  *int  `toml:"max_size_mb"`
}

type rawMacroTable struct {
	Enable  []string `toml:"enable"`
	Disable []string `toml:"disable"`
}

type rawIndex struct {
	CacheDir        string   `toml:"cache_dir"`
	Exclude         []string `toml:"exclude"`
	Jobs            *int     `toml:"jobs"`
	LibraryMaxFiles *int     `toml:"library_max_files"`
}

type rawRoot struct {
	Name        string   `toml:"name"`
	Path        string   `toml:"path"`
	Kind        *string  `toml:"kind"`
	Includes    []string `toml:"includes"`
	Defines     []string `toml:"defines"`
	HeadersOnly *bool    `toml:"headers_only"`
	Priority    *int     `toml:"priority"`
	Extensions  []string `toml:"extensions"`
	Encoding    string   `toml:"encoding"`
}

type rawWorkspace struct {
	HeaderLanguage *string `toml:"header_language"`
	Encoding       *string `toml:"encoding"`
	MemoryLimitMB  *int    `toml:"memory_limit_mb"`
}

// Parse parses and validates .lwclangd.toml bytes. baseDir is the directory
// containing the configuration file; relative root, include, and cache paths
// are resolved against it. Parse performs no filesystem access.
func Parse(data []byte, baseDir string) (*Config, error) {
	var raw rawConfig
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return nil, fmt.Errorf("config: parse toml: %w", err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		seen := make(map[string]bool, len(undecoded))
		for _, k := range undecoded {
			s := k.String()
			if seen[s] {
				continue
			}
			seen[s] = true
			keys = append(keys, s)
		}
		sort.Strings(keys)
		return nil, fmt.Errorf("config: unknown key(s): %s", strings.Join(keys, ", "))
	}

	base := cleanBaseDir(baseDir)
	cfg := &Config{
		AssumeUndefined: raw.AssumeUndefined,
		ConfigDir:       filepath.FromSlash(base),
		Index: IndexConfig{
			Exclude:         DefaultExclude(),
			Jobs:            DefaultJobs,
			LibraryMaxFiles: DefaultLibraryMaxFiles,
		},
		Workspace: WorkspaceConfig{
			HeaderLanguage: HeaderLanguageAuto,
			Encoding:       EncodingAuto,
			MemoryLimitMB:  DefaultMemoryLimitMB,
		},
		Hover: HoverConfig{Debug: raw.Hover.Debug},
		Cache: CacheConfig{
			AutoPrune:  DefaultCacheAutoPrune,
			MaxAgeDays: DefaultCacheMaxAgeDays,
			MaxSizeMB:  DefaultCacheMaxSizeMB,
		},
	}
	if err := parseIndex(&raw, md, base, &cfg.Index); err != nil {
		return nil, err
	}
	if err := parseWorkspace(&raw, &cfg.Workspace); err != nil {
		return nil, err
	}
	if err := parseMacroTable(&raw, &cfg.MacroTable); err != nil {
		return nil, err
	}
	if err := parseCache(&raw, &cfg.Cache); err != nil {
		return nil, err
	}
	roots, err := parseRoots(raw.Root, base)
	if err != nil {
		return nil, err
	}
	cfg.Roots = roots
	return cfg, nil
}

func parseMacroTable(raw *rawConfig, out *MacroTableConfig) error {
	known := map[string]bool{}
	for _, ns := range macrotable.Namespaces() {
		known[ns] = true
	}
	validate := func(field string, list []string) ([]string, error) {
		outList := make([]string, 0, len(list))
		for i, ns := range list {
			if ns == "" {
				return nil, fmt.Errorf("config: macro_table.%s[%d]: empty namespace", field, i)
			}
			if !known[ns] {
				return nil, fmt.Errorf("config: macro_table.%s[%d]: unknown namespace %q", field, i, ns)
			}
			outList = append(outList, ns)
		}
		return outList, nil
	}
	enable, err := validate("enable", raw.MacroTable.Enable)
	if err != nil {
		return err
	}
	disable, err := validate("disable", raw.MacroTable.Disable)
	if err != nil {
		return err
	}
	out.Enable = enable
	out.Disable = disable
	return nil
}

func parseIndex(raw *rawConfig, md toml.MetaData, base string, out *IndexConfig) error {
	if raw.Index.CacheDir != "" {
		resolved, err := resolvePath(base, raw.Index.CacheDir)
		if err != nil {
			return fmt.Errorf("config: index.cache_dir: %w", err)
		}
		out.CacheDir = resolved
	}
	if raw.Index.Jobs != nil {
		v := *raw.Index.Jobs
		if v < 0 || v > runtime.NumCPU() {
			return fmt.Errorf("config: index.jobs: must be in 0..%d, got %d", runtime.NumCPU(), v)
		}
		out.Jobs = v
	}
	if raw.Index.LibraryMaxFiles != nil {
		v := *raw.Index.LibraryMaxFiles
		if v < 0 {
			return fmt.Errorf("config: index.library_max_files: must be >= 0, got %d", v)
		}
		out.LibraryMaxFiles = v
	}
	if !md.IsDefined("index", "exclude") {
		return nil
	}
	patterns := make([]string, 0, len(raw.Index.Exclude))
	for i, pat := range raw.Index.Exclude {
		norm := normalizeSlash(pat)
		if norm == "" {
			return fmt.Errorf("config: index.exclude[%d]: empty glob", i)
		}
		if !doublestar.ValidatePattern(norm) {
			return fmt.Errorf("config: index.exclude[%d]: invalid glob %q", i, pat)
		}
		patterns = append(patterns, norm)
	}
	out.Exclude = patterns
	return nil
}

func parseWorkspace(raw *rawConfig, out *WorkspaceConfig) error {
	if raw.Workspace.HeaderLanguage != nil {
		hl, err := parseHeaderLanguage(*raw.Workspace.HeaderLanguage)
		if err != nil {
			return fmt.Errorf("config: workspace.header_language: %w", err)
		}
		out.HeaderLanguage = hl
	}
	if raw.Workspace.Encoding != nil {
		enc, err := parseEncoding(*raw.Workspace.Encoding)
		if err != nil {
			return fmt.Errorf("config: workspace.encoding: %w", err)
		}
		out.Encoding = enc
	}
	if raw.Workspace.MemoryLimitMB != nil {
		v := *raw.Workspace.MemoryLimitMB
		if v <= 0 {
			return fmt.Errorf("config: workspace.memory_limit_mb: must be > 0, got %d", v)
		}
		out.MemoryLimitMB = v
	}
	return nil
}

func parseCache(raw *rawConfig, out *CacheConfig) error {
	if raw.Cache.AutoPrune != nil {
		out.AutoPrune = *raw.Cache.AutoPrune
	}
	if raw.Cache.MaxAgeDays != nil {
		v := *raw.Cache.MaxAgeDays
		if v < 0 {
			return fmt.Errorf("config: cache.max_age_days: must be >= 0, got %d", v)
		}
		out.MaxAgeDays = v
	}
	if raw.Cache.MaxSizeMB != nil {
		v := *raw.Cache.MaxSizeMB
		if v < 0 {
			return fmt.Errorf("config: cache.max_size_mb: must be >= 0, got %d", v)
		}
		out.MaxSizeMB = v
	}
	return nil
}

func parseHeaderLanguage(s string) (HeaderLanguage, error) {
	switch HeaderLanguage(strings.ToLower(s)) {
	case HeaderLanguageAuto:
		return HeaderLanguageAuto, nil
	case HeaderLanguageC:
		return HeaderLanguageC, nil
	case HeaderLanguageCPP:
		return HeaderLanguageCPP, nil
	default:
		return "", fmt.Errorf("invalid value %q (want auto, c, or cpp)", s)
	}
}

func parseEncoding(s string) (Encoding, error) {
	switch Encoding(strings.ToLower(s)) {
	case EncodingAuto:
		return EncodingAuto, nil
	case EncodingUTF8:
		return EncodingUTF8, nil
	case EncodingGBK:
		return EncodingGBK, nil
	case EncodingGB18030:
		return EncodingGB18030, nil
	case EncodingUTF16LE:
		return EncodingUTF16LE, nil
	case EncodingUTF16BE:
		return EncodingUTF16BE, nil
	default:
		return "", fmt.Errorf("invalid value %q (want auto, utf-8, gbk, gb18030, utf-16le, or utf-16be)", s)
	}
}

func parseRoots(rawRoots []rawRoot, base string) ([]model.Root, error) {
	if len(rawRoots) == 0 {
		return []model.Root{defaultWorkspaceRoot(base)}, nil
	}
	roots := make([]model.Root, 0, len(rawRoots))
	seen := make(map[string]bool, len(rawRoots))
	for i, rr := range rawRoots {
		if strings.TrimSpace(rr.Name) == "" {
			return nil, fmt.Errorf("config: root[%d]: missing name", i)
		}
		label := fmt.Sprintf("root[%d] %q", i, rr.Name)
		if seen[rr.Name] {
			return nil, fmt.Errorf("config: %s: duplicate root name", label)
		}
		seen[rr.Name] = true
		root, err := parseRoot(rr, base)
		if err != nil {
			return nil, fmt.Errorf("config: %s: %w", label, err)
		}
		roots = append(roots, root)
	}
	return roots, nil
}

func parseRoot(rr rawRoot, base string) (model.Root, error) {
	if strings.TrimSpace(rr.Path) == "" {
		return model.Root{}, errors.New("missing path")
	}
	resolvedSlash, err := resolveSlash(base, rr.Path)
	if err != nil {
		return model.Root{}, fmt.Errorf("path: %w", err)
	}

	kind, err := parseRootKind(rr, resolvedSlash, base)
	if err != nil {
		return model.Root{}, err
	}

	headersOnly := kind == model.RootLibrary
	if rr.HeadersOnly != nil {
		if kind == model.RootWorkspace && *rr.HeadersOnly {
			return model.Root{}, errors.New("headers_only must be false for workspace root")
		}
		headersOnly = *rr.HeadersOnly
	}

	priority := DefaultLibraryPriority
	if kind == model.RootWorkspace {
		priority = DefaultWorkspacePriority
	}
	if rr.Priority != nil {
		if *rr.Priority <= 0 {
			return model.Root{}, fmt.Errorf("priority must be > 0, got %d", *rr.Priority)
		}
		priority = *rr.Priority
	}

	var includes []string
	for i, inc := range rr.Includes {
		norm := normalizeSlash(inc)
		if norm == "" {
			return model.Root{}, fmt.Errorf("includes[%d]: empty path", i)
		}
		if !doublestar.ValidatePattern(norm) {
			return model.Root{}, fmt.Errorf("includes[%d]: invalid glob %q", i, inc)
		}
		resolved, err := resolvePath(resolvedSlash, norm)
		if err != nil {
			return model.Root{}, fmt.Errorf("includes[%d]: %w", i, err)
		}
		includes = append(includes, resolved)
	}

	var defines []string
	for i, d := range rr.Defines {
		if strings.TrimSpace(d) == "" {
			return model.Root{}, fmt.Errorf("defines[%d]: empty define", i)
		}
		if strings.ContainsAny(d, " \t\r\n") {
			return model.Root{}, fmt.Errorf("defines[%d]: define %q contains whitespace", i, d)
		}
		defines = append(defines, d)
	}

	extensions, err := parseExtensions(rr.Extensions)
	if err != nil {
		return model.Root{}, err
	}

	enc := ""
	if rr.Encoding != "" {
		parsed, err := parseEncoding(rr.Encoding)
		if err != nil {
			return model.Root{}, fmt.Errorf("encoding: %w", err)
		}
		enc = string(parsed)
	}

	return model.Root{
		Name:        rr.Name,
		Path:        filepath.FromSlash(resolvedSlash),
		Kind:        kind,
		Priority:    priority,
		Includes:    includes,
		Defines:     defines,
		HeadersOnly: headersOnly,
		Extensions:  extensions,
		Encoding:    enc,
	}, nil
}

func parseRootKind(rr rawRoot, resolvedSlash, base string) (model.RootKind, error) {
	if rr.Kind != nil {
		switch *rr.Kind {
		case "workspace":
			return model.RootWorkspace, nil
		case "library":
			return model.RootLibrary, nil
		default:
			return model.RootLibrary, fmt.Errorf("invalid kind %q (want workspace or library)", *rr.Kind)
		}
	}
	if rr.Name == DefaultRootName || pathKey(resolvedSlash) == pathKey(base) {
		return model.RootWorkspace, nil
	}
	return model.RootLibrary, nil
}

func parseExtensions(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for i, orig := range in {
		if orig == "" || strings.TrimSpace(orig) != orig {
			return nil, fmt.Errorf("extensions[%d]: empty or padded extension %q", i, orig)
		}
		ext := strings.ToLower(orig)
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		if ext == "." || strings.ContainsAny(ext, "/\\ \t\r\n") {
			return nil, fmt.Errorf("extensions[%d]: invalid extension %q", i, orig)
		}
		if seen[ext] {
			continue
		}
		seen[ext] = true
		out = append(out, ext)
	}
	return out, nil
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneRoot(r model.Root) model.Root {
	r.Includes = cloneStrings(r.Includes)
	r.Defines = cloneStrings(r.Defines)
	r.Extensions = cloneStrings(r.Extensions)
	return r
}

func cloneConfig(cfg *Config) *Config {
	out := *cfg
	out.Index.Exclude = cloneStrings(cfg.Index.Exclude)
	out.MacroTable.Enable = cloneStrings(cfg.MacroTable.Enable)
	out.MacroTable.Disable = cloneStrings(cfg.MacroTable.Disable)
	out.ImplicitIncludes = cloneStrings(cfg.ImplicitIncludes)
	out.PlatformDefines = cloneStrings(cfg.PlatformDefines)
	out.LazyRoots = cloneStrings(cfg.LazyRoots)
	if cfg.Roots != nil {
		out.Roots = make([]model.Root, len(cfg.Roots))
		for i, r := range cfg.Roots {
			out.Roots[i] = cloneRoot(r)
		}
	}
	return &out
}
