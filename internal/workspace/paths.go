package workspace

import (
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"lwclangd/internal/config"
	"lwclangd/internal/model"
)

// Source and header extensions recognized by discovery.
func isSourceExtension(ext string) bool {
	switch ext {
	case ".c", ".cc", ".cpp", ".cxx", ".c++":
		return true
	default:
		return false
	}
}

func isHeaderExtension(ext string) bool {
	switch ext {
	case ".h", ".hpp", ".hxx", ".h++", ".inl", ".ipp", ".cppm":
		return true
	default:
		return false
	}
}

// isFuzzySkipDir reports whether a directory name is skipped by fuzzy include
// scans, matched case-insensitively.
func isFuzzySkipDir(name string) bool {
	switch strings.ToLower(name) {
	case "build", "out", ".git", ".svn", "cmakefiles", "node_modules", "target", ".cache", "cmake-build-debug":
		return true
	default:
		return false
	}
}

func isASCIIAlpha(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

func normalizeSlash(p string) string {
	return strings.ReplaceAll(p, `\`, "/")
}

func isAbsSlash(s string) bool {
	if strings.HasPrefix(s, "/") {
		return true
	}
	return len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && s[2] == '/'
}

func isWindowsSlashPath(s string) bool {
	if strings.HasPrefix(s, "//") {
		return true
	}
	return len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && s[2] == '/'
}

// cleanSlash cleans a forward-slash path while preserving UNC prefixes and
// Windows drive roots.
func cleanSlash(s string) string {
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "//") {
		rest := strings.TrimLeft(s[2:], "/")
		if rest == "" {
			return "//"
		}
		return "//" + strings.TrimPrefix(path.Clean("/"+rest), "/")
	}
	if len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && s[2] == '/' {
		return s[:2] + path.Clean(s[2:])
	}
	return path.Clean(s)
}

// PathKey returns the normalized lookup key for a path: forward slashes,
// cleaned, and lower-cased for Windows-style paths (or on Windows hosts).
// Linux paths keep their case.
func PathKey(p string) string {
	s := cleanSlash(normalizeSlash(p))
	if isWindowsSlashPath(s) || runtime.GOOS == "windows" {
		return strings.ToLower(s)
	}
	return s
}

// canonicalPath returns an absolute, cleaned host path for p. Paths that look
// like Windows paths are kept in slash form and converted to the host
// separator without resolving against the current directory.
func canonicalPath(p string) string {
	s := cleanSlash(normalizeSlash(p))
	if isWindowsSlashPath(s) {
		return filepath.FromSlash(s)
	}
	if s == "" {
		return "."
	}
	host := filepath.FromSlash(s)
	if !filepath.IsAbs(host) {
		if abs, err := filepath.Abs(host); err == nil {
			return filepath.Clean(abs)
		}
	}
	return filepath.Clean(host)
}

// fileIDForPath derives the deterministic FileID for a host path.
func fileIDForPath(p string) model.FileID {
	return model.ComputeFileID(PathKey(p))
}

// slashPath returns the forward-slash form of a host path.
func slashPath(p string) string {
	return normalizeSlash(filepath.Clean(p))
}

// hasPathPrefix reports whether p equals prefix or is inside prefix.
func hasPathPrefix(p, prefix string) bool {
	if prefix == "" {
		return false
	}
	if p == prefix {
		return true
	}
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(p, prefix)
	}
	return strings.HasPrefix(p, prefix+"/")
}

// relativeTo returns the slash path of p relative to base and whether p is
// inside base.
func relativeTo(p, base string) (string, bool) {
	ps := slashPath(p)
	bs := slashPath(base)
	if bs == "/" {
		if strings.HasPrefix(ps, "/") {
			return strings.TrimPrefix(ps, "/"), true
		}
		return "", false
	}
	if !hasPathPrefix(ps, bs) {
		return "", false
	}
	rel := strings.TrimPrefix(ps, bs)
	rel = strings.TrimPrefix(rel, "/")
	return rel, true
}

// rootInfo is the resolved runtime form of a configured root.
type rootInfo struct {
	root         model.Root
	index        int
	path         string
	pathKey      string
	includeSpecs []string
	headersOnly  bool
	encoding     string
	priority     int
	kind         model.RootKind
	lazy         bool
}

func buildRootInfos(cfg *config.Config) []rootInfo {
	if cfg == nil {
		return nil
	}
	infos := make([]rootInfo, 0, len(cfg.Roots))
	lazy := make(map[string]bool, len(cfg.LazyRoots))
	for _, p := range cfg.LazyRoots {
		lazy[PathKey(canonicalPath(p))] = true
	}
	for i, r := range cfg.Roots {
		ri := rootInfo{
			root:        r,
			index:       i,
			path:        canonicalPath(r.Path),
			headersOnly: r.HeadersOnly,
			encoding:    r.Encoding,
			priority:    r.Priority,
			kind:        r.Kind,
		}
		ri.pathKey = PathKey(ri.path)
		ri.lazy = lazy[ri.pathKey]
		for _, inc := range r.Includes {
			ri.includeSpecs = append(ri.includeSpecs, canonicalPath(inc))
		}
		infos = append(infos, ri)
	}
	return infos
}

// rootForPath returns the most specific root containing p. Ties prefer the
// lower priority value, then configuration order.
func rootForPath(roots []rootInfo, p string) (int, bool) {
	ps := slashPath(p)
	best := -1
	bestLen := -1
	for i := range roots {
		rs := slashPath(roots[i].path)
		if !hasPathPrefix(ps, rs) {
			continue
		}
		l := len(rs)
		if l > bestLen || (l == bestLen && best >= 0 && roots[i].priority < roots[best].priority) {
			best = i
			bestLen = l
		}
	}
	if best < 0 {
		return -1, false
	}
	return best, true
}

// extensionClass classifies a file name. It returns the lower-cased extension,
// whether it is a header, and whether it is supported at all for the root.
func extensionClass(name string, extra []string) (ext string, isHeader bool, ok bool) {
	ext = strings.ToLower(filepath.Ext(name))
	if ext == "" {
		return "", false, false
	}
	if isHeaderExtension(ext) {
		return ext, true, true
	}
	if isSourceExtension(ext) {
		return ext, false, true
	}
	for _, e := range extra {
		if strings.EqualFold(e, ext) {
			if isHeaderExtension(strings.ToLower(e)) {
				return ext, true, true
			}
			return ext, false, true
		}
	}
	return ext, false, false
}

// languageFor determines the parse language hint for a discovered file.
// Header language follows workspace.header_language; under "auto" only .h is
// left unknown so extract can choose between grammars.
func languageFor(ext string, isHeader bool, headerLang config.HeaderLanguage) model.Lang {
	if !isHeader {
		if ext == ".c" {
			return model.LangC
		}
		return model.LangCPP
	}
	switch headerLang {
	case config.HeaderLanguageC:
		return model.LangC
	case config.HeaderLanguageCPP:
		return model.LangCPP
	default:
		if ext == ".h" {
			return model.LangUnknown
		}
		return model.LangCPP
	}
}

// excludeMatcher evaluates index.exclude globs against workspace-relative
// forward-slash paths. A directory matching a glob excludes its subtree.
type excludeMatcher struct {
	patterns []string
}

func newExcludeMatcher(cfg *config.Config) excludeMatcher {
	if cfg == nil {
		return excludeMatcher{}
	}
	out := make([]string, 0, len(cfg.Index.Exclude))
	for _, p := range cfg.Index.Exclude {
		if p != "" {
			out = append(out, normalizeSlash(p))
		}
	}
	return excludeMatcher{patterns: out}
}

func (m excludeMatcher) matches(rel string) bool {
	if rel == "" || len(m.patterns) == 0 {
		return false
	}
	rel = normalizeSlash(rel)
	candidates := []string{rel}
	for i := 0; i < len(rel); i++ {
		if rel[i] == '/' {
			candidates = append(candidates, rel[:i])
		}
	}
	for _, pat := range m.patterns {
		for _, c := range candidates {
			if ok, err := doublestar.Match(pat, c); err == nil && ok {
				return true
			}
		}
	}
	return false
}

// excludedForPath applies exclude globs when p is under a workspace root.
func excludedForPath(roots []rootInfo, m excludeMatcher, p string) bool {
	if len(m.patterns) == 0 {
		return false
	}
	for i := range roots {
		if roots[i].kind != model.RootWorkspace {
			continue
		}
		if rel, ok := relativeTo(p, roots[i].path); ok {
			if m.matches(rel) {
				return true
			}
		}
	}
	return false
}
