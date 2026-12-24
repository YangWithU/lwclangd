package workspace

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"lwclangd/internal/config"
	"lwclangd/internal/model"
	"lwclangd/internal/text"
)

// effectiveFlags is the canonical set of flags that influence extraction and
// include resolution for one file.
type effectiveFlags struct {
	Includes    []string
	Defines     []string
	Undefines   []string
	Std         string
	Encoding    string
	Lang        model.Lang
	FlagsHash   [32]byte
	ExtractHash [32]byte
}

func hasGlobMeta(p string) bool {
	return strings.ContainsAny(p, "*?[{")
}

func expandIncludeSpecs(specs []string) []string {
	out := make([]string, 0, len(specs))
	seen := make(map[string]bool, len(specs))
	for _, spec := range specs {
		dirs := []string{spec}
		if hasGlobMeta(spec) {
			matches, err := doublestar.FilepathGlob(spec)
			if err != nil {
				continue
			}
			sort.Strings(matches)
			dirs = matches
		}
		for _, d := range dirs {
			info, err := os.Stat(d)
			if err != nil || !info.IsDir() {
				continue
			}
			clean := filepath.Clean(d)
			key := PathKey(clean)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, clean)
		}
	}
	return out
}

func (w *Workspace) expandedSpecs(specs []string) []string {
	if len(specs) == 0 {
		return nil
	}
	gen := w.fsGen.Load()
	w.cacheMu.Lock()
	defer w.cacheMu.Unlock()
	if w.dirCacheGen != gen || w.dirCache == nil {
		w.dirCache = make(map[string][]string)
		w.dirCacheGen = gen
	}
	key := strings.Join(specs, "\x00")
	if cached, ok := w.dirCache[key]; ok {
		return cached
	}
	expanded := expandIncludeSpecs(specs)
	w.dirCache[key] = expanded
	return expanded
}

// rootIncludeDirs returns the explicit include directories of a root. An empty
// includes list means the root path itself.
func (w *Workspace) rootIncludeDirs(roots []rootInfo, rootIdx int) []string {
	if rootIdx < 0 || rootIdx >= len(roots) {
		return nil
	}
	ri := roots[rootIdx]
	if len(ri.includeSpecs) == 0 {
		return []string{ri.path}
	}
	return w.expandedSpecs(ri.includeSpecs)
}

func appendUniquePath(dst []string, seen map[string]bool, p string) []string {
	key := PathKey(p)
	if seen[key] {
		return dst
	}
	seen[key] = true
	return append(dst, filepath.Clean(p))
}

// includeDirsForPath returns the ordered explicit include directories for
// path. Priority is compile_commands (per-file/directory) > Makefile scope >
// TOML root, deduplicated in order.
func (w *Workspace) includeDirsForPath(cfg *config.Config, roots []rootInfo, path string, rootIdx int) []string {
	var out []string
	seen := make(map[string]bool)
	if cfg != nil {
		if cf, ok := cfg.CompileFlagsFor(path); ok {
			for _, inc := range cf.Includes {
				out = appendUniquePath(out, seen, inc)
			}
			for _, inc := range cf.SystemIncludes {
				out = appendUniquePath(out, seen, inc)
			}
		}
		if mf, ok := cfg.MakefileFlagsFor(path); ok {
			for _, inc := range mf.Includes {
				out = appendUniquePath(out, seen, inc.Path)
			}
		}
	}
	for _, inc := range w.rootIncludeDirs(roots, rootIdx) {
		out = appendUniquePath(out, seen, inc)
	}
	if cfg != nil {
		for _, inc := range cfg.ImplicitIncludes {
			out = appendUniquePath(out, seen, inc)
		}
	}
	return out
}

// effectiveFlagsFor computes effective flags for path using the owning root's
// configuration, the matching Makefile scope, and optional compile database
// entries. Priority: compile_commands > Makefile scope > TOML root.
func (w *Workspace) effectiveFlagsFor(cfg *config.Config, roots []rootInfo, path string, lang model.Lang, rootIdx int) effectiveFlags {
	var f effectiveFlags
	f.Lang = lang
	f.Encoding = string(config.EncodingAuto)
	if cfg != nil {
		f.Encoding = string(cfg.Workspace.Encoding)
	}
	if rootIdx >= 0 && rootIdx < len(roots) && roots[rootIdx].encoding != "" {
		f.Encoding = roots[rootIdx].encoding
	}
	if f.Encoding == "" {
		f.Encoding = string(config.EncodingAuto)
	}

	f.Includes = w.includeDirsForPath(cfg, roots, path, rootIdx)
	if cfg != nil {
		if cf, ok := cfg.CompileFlagsFor(path); ok {
			f.Defines = append(f.Defines, cf.Defines...)
			f.Undefines = append(f.Undefines, cf.Undefines...)
			f.Std = cf.Std
		}
		if mf, ok := cfg.MakefileFlagsFor(path); ok {
			for _, d := range mf.Defines {
				f.Defines = append(f.Defines, d.Value)
			}
			if f.Std == "" {
				f.Std = mf.Std
			}
		}
	}
	if rootIdx >= 0 && rootIdx < len(roots) && len(roots[rootIdx].root.Defines) > 0 {
		f.Defines = append(f.Defines, roots[rootIdx].root.Defines...)
	}
	f.Defines = appendPlatformDefines(f.Defines, cfg)
	f.Defines = dedupeStrings(f.Defines)
	f.Undefines = dedupeStrings(f.Undefines)
	f.FlagsHash = computeFlagsHash(f, true)
	f.ExtractHash = computeFlagsHash(f, false)
	return f
}

// appendPlatformDefines appends target-profile defines whose macro name is not
// already defined by user/root/compile_commands configuration. User defines
// keep precedence and are never dropped.
func appendPlatformDefines(dst []string, cfg *config.Config) []string {
	if cfg == nil || len(cfg.PlatformDefines) == 0 {
		return dst
	}
	seen := make(map[string]bool, len(dst)+len(cfg.PlatformDefines))
	for _, d := range dst {
		seen[defineName(d)] = true
	}
	for _, d := range cfg.PlatformDefines {
		name := defineName(d)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		dst = append(dst, d)
	}
	return dst
}

func defineName(d string) string {
	s := strings.TrimSpace(d)
	s = strings.TrimPrefix(s, "-D")
	if i := strings.IndexByte(s, '='); i >= 0 {
		return s[:i]
	}
	return s
}

func dedupeStrings(in []string) []string {
	if len(in) < 2 {
		return in
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func computeFlagsHash(f effectiveFlags, includeIncludes bool) [32]byte {
	h := sha256.New()
	writeU32 := func(v uint32) {
		var buf [4]byte
		binary.BigEndian.PutUint32(buf[:], v)
		h.Write(buf[:])
	}
	writeString := func(s string) {
		writeU32(uint32(len(s)))
		h.Write([]byte(s))
	}
	writeList := func(tag string, xs []string) {
		writeString(tag)
		writeU32(uint32(len(xs)))
		for _, x := range xs {
			writeString(x)
		}
	}
	if includeIncludes {
		writeString("lw-flags-v1")
	} else {
		writeString("lw-extract-v1")
	}
	writeString(f.Encoding)
	writeU32(uint32(f.Lang))
	writeString(f.Std)
	writeList("defines", f.Defines)
	writeList("undefines", f.Undefines)
	if includeIncludes {
		writeList("includes", f.Includes)
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// decodeSource decodes raw source bytes to UTF-8. Invalid byte sequences are
// replaced best-effort, matching text.Decode's contract.
func decodeSource(raw []byte, enc string) ([]byte, error) {
	res, err := text.Decode(raw, text.Encoding(enc))
	if err == nil {
		if res.Text == nil {
			return []byte{}, nil
		}
		return res.Text, nil
	}
	if errors.Is(err, text.ErrInvalidBytes) && res.Text != nil {
		return res.Text, nil
	}
	return nil, fmt.Errorf("workspace: decode source: %w", err)
}

func hashContent(content []byte) [32]byte {
	return sha256.Sum256(content)
}

func buildIndexRequest(file model.FileID, path string, content []byte, lang model.Lang, flagsHash [32]byte, force bool) model.IndexRequest {
	return model.IndexRequest{
		File:      file,
		Path:      path,
		Content:   content,
		Lang:      lang,
		FlagsHash: flagsHash,
		Force:     force,
	}
}

// buildIndexRequestWithFlags is buildIndexRequest plus the per-file effective
// defines so extraction sees the same configuration that produced FlagsHash.
func buildIndexRequestWithFlags(file model.FileID, path string, content []byte, lang model.Lang, flags effectiveFlags, force bool) model.IndexRequest {
	req := buildIndexRequest(file, path, content, lang, flags.FlagsHash, force)
	req.Defines = append([]string(nil), flags.Defines...)
	return req
}
