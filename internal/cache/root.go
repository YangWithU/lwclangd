package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// LayoutVersion is the current cache layout version stored in meta.json.
const LayoutVersion = 1

// Root is a resolved cache root. Dir is absolute and cleaned.
type Root struct {
	Dir string
}

type rootEnv struct {
	getenv   func(string) string
	args0    string
	goos     string
	userHome func() (string, error)
}

// ResolveRoot resolves the cache root: explicit cache_dir first, then
// $XDG_CACHE_HOME/lwclangd, then the platform default. Under a test binary
// without explicit cache_dir or XDG_CACHE_HOME it fails to protect the real
// user cache directory.
func ResolveRoot(explicit string) (Root, error) {
	return resolveRoot(explicit, rootEnv{
		getenv:   os.Getenv,
		args0:    os.Args[0],
		goos:     runtime.GOOS,
		userHome: os.UserHomeDir,
	})
}

func resolveRoot(explicit string, env rootEnv) (Root, error) {
	var dir string
	switch {
	case explicit != "":
		dir = explicit
	default:
		if xdg := env.getenv("XDG_CACHE_HOME"); xdg != "" {
			dir = filepath.Join(xdg, "lwclangd")
			break
		}
		if isTestBinary(env.args0) {
			return Root{}, errors.New("cache root is not isolated in tests: set [index] cache_dir or XDG_CACHE_HOME to a temporary directory")
		}
		var err error
		dir, err = platformDefaultDir(env)
		if err != nil {
			return Root{}, err
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Root{}, fmt.Errorf("cache: resolve root %q: %w", dir, err)
	}
	return Root{Dir: filepath.Clean(abs)}, nil
}

func isTestBinary(args0 string) bool {
	lower := strings.ToLower(args0)
	return strings.HasSuffix(lower, ".test") || strings.HasSuffix(lower, ".test.exe")
}

func platformDefaultDir(env rootEnv) (string, error) {
	if env.goos == "windows" {
		if local := env.getenv("LOCALAPPDATA"); local != "" {
			return filepath.Join(local, "lwclangd"), nil
		}
		if profile := env.getenv("USERPROFILE"); profile != "" {
			return filepath.Join(profile, "AppData", "Local", "lwclangd"), nil
		}
		return "", errors.New("cache: cannot resolve cache root: LOCALAPPDATA and USERPROFILE are empty")
	}
	home := env.getenv("HOME")
	if home == "" && env.userHome != nil {
		h, err := env.userHome()
		if err == nil {
			home = h
		}
	}
	if home == "" {
		return "", errors.New("cache: cannot resolve cache root: HOME is empty")
	}
	return filepath.Join(home, ".cache", "lwclangd"), nil
}

// WorkspaceKey returns the directory name for a workspace: the lowercase hex
// SHA-256 of pathKey (computed by workspace.PathKey).
func WorkspaceKey(pathKey string) string {
	sum := sha256.Sum256([]byte(pathKey))
	return hex.EncodeToString(sum[:])
}

func (r Root) WorkspacesDir() string { return filepath.Join(r.Dir, "workspaces") }
func (r Root) SharedDir() string     { return filepath.Join(r.Dir, "shared") }
func (r Root) SysrootDir() string    { return filepath.Join(r.SharedDir(), "sysroot") }

func (r Root) WorkspaceDir(key string) string {
	return filepath.Join(r.WorkspacesDir(), key)
}
