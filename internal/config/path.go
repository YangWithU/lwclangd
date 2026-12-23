package config

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// Paths are normalized in a forward-slash form internally so that Windows-style
// configuration values behave the same on every host. Public fields and
// resolved paths use the host separator (filepath.FromSlash).

func isASCIIAlpha(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// normalizeSlash converts Windows separators to forward slashes without
// touching anything else.
func normalizeSlash(p string) string {
	return strings.ReplaceAll(p, `\`, "/")
}

// isDriveRelative reports whether s names a Windows drive-relative path such
// as "C:foo". Such paths depend on per-drive working directories and cannot be
// resolved without filesystem state, so the config layer rejects them.
func isDriveRelative(s string) bool {
	if len(s) < 2 || !isASCIIAlpha(s[0]) || s[1] != ':' {
		return false
	}
	return len(s) == 2 || s[2] != '/'
}

// isAbsSlash reports whether s (with forward slashes) is absolute on either
// Unix or Windows, including UNC paths ("//server/share").
func isAbsSlash(s string) bool {
	if strings.HasPrefix(s, "/") {
		return true
	}
	return len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && s[2] == '/'
}

// isWindowsSlashPath reports whether s looks like a Windows path: a drive
// path or a UNC path.
func isWindowsSlashPath(s string) bool {
	if strings.HasPrefix(s, "//") {
		return true
	}
	return len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && s[2] == '/'
}

// cleanSlash cleans a forward-slash path while preserving UNC prefixes and
// Windows drive roots. path.Clean alone collapses "//" and can escape a drive
// root, so those two forms are handled explicitly.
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

// cleanBaseDir normalizes a base directory. An empty base directory is treated
// as ".".
func cleanBaseDir(baseDir string) string {
	b := normalizeSlash(baseDir)
	if b == "" {
		return "."
	}
	return cleanSlash(b)
}

// resolveSlash resolves p against base and returns a cleaned forward-slash
// path. Absolute Unix, Windows drive, and UNC paths are kept as-is. Relative
// paths are joined to base. Drive-relative paths are rejected.
func resolveSlash(base, p string) (string, error) {
	ps := normalizeSlash(p)
	if ps == "" {
		return "", errors.New("empty path")
	}
	if isDriveRelative(ps) {
		return "", fmt.Errorf("drive-relative path %q is not supported", p)
	}
	if isAbsSlash(ps) {
		return cleanSlash(ps), nil
	}
	bs := cleanBaseDir(base)
	if isDriveRelative(bs) {
		return "", errors.New("drive-relative base directory is not supported")
	}
	if strings.HasSuffix(bs, "/") {
		return cleanSlash(bs + ps), nil
	}
	return cleanSlash(bs + "/" + ps), nil
}

// resolvePath resolves p against base and returns the result with the host
// path separator.
func resolvePath(base, p string) (string, error) {
	s, err := resolveSlash(base, p)
	if err != nil {
		return "", err
	}
	return filepath.FromSlash(s), nil
}

// pathKey returns the normalized lookup key for a path: forward slashes,
// cleaned, and lower-cased for Windows-style paths (or on Windows hosts).
func pathKey(p string) string {
	s := cleanSlash(normalizeSlash(p))
	if isWindowsSlashPath(s) || runtime.GOOS == "windows" {
		return strings.ToLower(s)
	}
	return s
}

// slashDir returns the parent directory of a cleaned forward-slash path while
// preserving UNC prefixes and drive roots.
func slashDir(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return "."
	}
	if i == 0 {
		return "/"
	}
	if i == 2 && len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' {
		return p[:3]
	}
	return p[:i]
}
