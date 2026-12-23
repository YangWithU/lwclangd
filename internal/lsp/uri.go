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
// Windows path rules even when the host is POSIX. POSIX-style URIs keep POSIX
// rules regardless of the host OS, so "/tmp/a.c" round-trips as a POSIX path
// on Windows too (a URI without drive/authority is not a Windows path).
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
	if comps.Authority != "" {
		if driveAuthority(comps.Authority) {
			// Some clients emit "file://C:/..." with the drive in the
			// authority. Reassemble it as a drive path so the URI resolves to
			// the same file as its canonical "file:///C:/..." form.
			rebuilt, err := uri.From(uri.Components{
				Scheme: "file",
				Path:   "/" + comps.Authority + comps.Path,
			})
			if err != nil {
				return "", ErrInvalidURI
			}
			parsed = rebuilt
			comps = rebuilt.Components()
			platform = uri.PlatformWindows
		} else if strings.EqualFold(comps.Authority, "localhost") {
			// The localhost authority means the local machine; strip it so the
			// result is a plain local path instead of a UNC path.
			local, err := uri.From(uri.Components{Scheme: "file", Path: comps.Path})
			if err != nil {
				return "", ErrInvalidURI
			}
			parsed = local
			comps = local.Components()
		} else {
			// Any other authority is a UNC share.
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

// driveAuthority reports whether authority is a Windows drive letter with an
// optional trailing colon, as produced by "file://C:/..." URIs.
func driveAuthority(authority string) bool {
	return len(authority) == 1 && isASCIIAlpha(authority[0]) ||
		len(authority) == 2 && isASCIIAlpha(authority[0]) && authority[1] == ':'
}

func isASCIIAlpha(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}
