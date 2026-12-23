package lsp

import (
	"errors"
	"runtime"
	"strings"

	"go.lsp.dev/uri"
)

// ErrInvalidURI reports a URI that is not a valid file URI.
var ErrInvalidURI = errors.New("lsp: invalid file URI")

// PathToURI converts an OS filesystem path to a file URI. Windows drive and
// UNC paths are recognized even when the host is POSIX so that conversions are
// deterministic across platforms.
func PathToURI(path string) uri.URI {
	if isWindowsFSPath(path) || runtime.GOOS == "windows" {
		return uri.FileFor(uri.PlatformWindows, path)
	}
	return uri.FileFor(uri.PlatformPOSIX, path)
}

// URIToPath converts a file URI to an OS filesystem path. Only the file scheme
// is accepted. The localhost authority is treated as the local machine; other
// authorities are UNC shares. Windows drive and UNC URIs are converted with
// Windows path rules even when the host is POSIX.
func URIToPath(u uri.URI) (string, error) {
	if u == "" {
		return "", ErrInvalidURI
	}
	parsed, err := uri.Parse(string(u))
	if err != nil {
		return "", ErrInvalidURI
	}
	if !parsed.IsFile() {
		return "", ErrInvalidURI
	}
	comps := parsed.Components()
	if comps.Query != "" || comps.Fragment != "" {
		return "", ErrInvalidURI
	}
	platform := uri.PlatformPOSIX
	if runtime.GOOS == "windows" {
		platform = uri.PlatformWindows
	}
	if comps.Authority != "" {
		if strings.EqualFold(comps.Authority, "localhost") {
			local, err := uri.From(uri.Components{Scheme: "file", Path: comps.Path})
			if err != nil {
				return "", ErrInvalidURI
			}
			parsed = local
		} else {
			platform = uri.PlatformWindows
		}
	}
	if isWindowsURIPath(comps.Path) {
		platform = uri.PlatformWindows
	}
	path := uri.FsPathFor(parsed, platform, false)
	if path == "" {
		return "", ErrInvalidURI
	}
	return path, nil
}

func isWindowsFSPath(path string) bool {
	if len(path) >= 2 && isASCIIAlpha(path[0]) && path[1] == ':' {
		return true
	}
	return strings.HasPrefix(path, `\\`)
}

func isWindowsURIPath(path string) bool {
	return len(path) >= 3 && path[0] == '/' && isASCIIAlpha(path[1]) && path[2] == ':'
}

func isASCIIAlpha(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}
