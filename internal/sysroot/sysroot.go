// Package sysroot materializes the embedded Linux/glibc/x86_64 sysroot and
// provides the matching platform predefined-macro profile.
//
// It is a pure-Go package with no init or package-level mutable state, and no
// runtime dependency on the host OS or architecture: the target profile is
// always Linux/glibc/x86_64 regardless of whether lwclangd runs on Windows or
// Linux.
package sysroot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	assets "lwclangd/sysroot"
)

const (
	// Profile is the directory name of the bundled sysroot tree.
	Profile = "linux-x86_64"
	// Target names the semantic target of the bundled sysroot and macros.
	Target = "linux-glibc-x86_64"

	embeddedRoot   = "linux-x86_64"
	cacheDirName   = "sysroot"
	completeMarker = ".complete"
	// hashScheme invalidates cached extractions when the materialization
	// layout or marker semantics change.
	hashScheme = "sysroot-v1"
)

// Installation describes a materialized sysroot on disk.
//
// Root contains include/, gcc-include/ and VERSIONS. It is suitable for use as
// a headers-only library root: every header lives below Root and no binaries
// or libraries are present. IncludeDirs returns the two include directories in
// GCC search order (GCC builtin headers first, then glibc + Linux UAPI).
type Installation struct {
	Root          string
	IncludeDir    string
	GCCIncludeDir string
	VersionsFile  string
}

// IncludeDirs returns the sysroot include search directories in GCC order:
// GCC builtin headers first, then the glibc + Linux UAPI include directory.
func (i Installation) IncludeDirs() []string {
	return []string{i.GCCIncludeDir, i.IncludeDir}
}

// Materialize extracts the embedded sysroot into a content-addressed
// directory under cacheRoot/sysroot/ and returns its paths.
//
// The version suffix is a digest of the embedded tree, so a different sysroot
// never reuses an older extraction. Extraction happens in a temporary sibling
// directory and is moved into place with a rename; when the destination is
// already complete and matches the digest, nothing is rewritten. Concurrent
// callers race safely: the loser observes the completed directory after its
// rename fails.
func Materialize(ctx context.Context, cacheRoot string) (Installation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Installation{}, err
	}
	if cacheRoot == "" {
		return Installation{}, errors.New("sysroot: cache root is empty")
	}

	version, err := EmbeddedVersion(ctx)
	if err != nil {
		return Installation{}, err
	}

	parent := filepath.Join(cacheRoot, cacheDirName)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return Installation{}, fmt.Errorf("sysroot: create cache root: %w", err)
	}

	root := filepath.Join(parent, Profile+"-"+version)
	inst := installationAt(root)

	if validInstallation(root, version) {
		return inst, nil
	}
	if err := ctx.Err(); err != nil {
		return Installation{}, err
	}

	tmp, err := os.MkdirTemp(parent, "."+Profile+"-tmp-")
	if err != nil {
		return Installation{}, fmt.Errorf("sysroot: create staging dir: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmp)
		}
	}()

	if err := extractTree(ctx, tmp); err != nil {
		return Installation{}, err
	}
	if err := writeMarker(ctx, tmp, version); err != nil {
		return Installation{}, err
	}
	if err := ctx.Err(); err != nil {
		return Installation{}, err
	}

	if err := os.Rename(tmp, root); err != nil {
		// Another process may have completed the same tree, or an incomplete
		// directory from an interrupted run may occupy the path.
		if validInstallation(root, version) {
			return inst, nil
		}
		if removeErr := os.RemoveAll(root); removeErr != nil {
			return Installation{}, fmt.Errorf("sysroot: replace incomplete cache dir: %w (rename error: %v)", removeErr, err)
		}
		if retryErr := os.Rename(tmp, root); retryErr != nil {
			if validInstallation(root, version) {
				return inst, nil
			}
			return Installation{}, fmt.Errorf("sysroot: install cache dir: %w", retryErr)
		}
	}
	cleanup = false
	return inst, nil
}

// EmbeddedVersion returns a short content digest identifying the embedded
// sysroot tree. It is deterministic across runs and host platforms.
func EmbeddedVersion(ctx context.Context) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sub, err := fs.Sub(assets.Embedded, embeddedRoot)
	if err != nil {
		return "", fmt.Errorf("sysroot: open embedded tree: %w", err)
	}
	h := sha256.New()
	_, _ = io.WriteString(h, hashScheme)
	_, _ = h.Write([]byte{0})

	err = fs.WalkDir(sub, ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		_, _ = io.WriteString(h, path)
		_, _ = h.Write([]byte{0})
		f, err := sub.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := copyWithContext(ctx, h, f); err != nil {
			return err
		}
		_, _ = h.Write([]byte{0})
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("sysroot: hash embedded tree: %w", err)
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:8]), nil
}

func installationAt(root string) Installation {
	return Installation{
		Root:          root,
		IncludeDir:    filepath.Join(root, "include"),
		GCCIncludeDir: filepath.Join(root, "gcc-include"),
		VersionsFile:  filepath.Join(root, "VERSIONS"),
	}
}

func validInstallation(root, version string) bool {
	marker, err := os.ReadFile(filepath.Join(root, completeMarker))
	if err != nil {
		return false
	}
	if strings.TrimSpace(string(marker)) != version {
		return false
	}
	required := []string{
		"VERSIONS",
		"include/features.h",
		"include/bits/types.h",
		"include/sys/epoll.h",
		"include/arpa/inet.h",
		"include/netinet/in.h",
		"include/linux/if_ether.h",
		"include/linux/wireless.h",
		"include/linux/errqueue.h",
		"include/asm/types.h",
		"include/asm-generic/int-ll64.h",
		"include/bits/types/__FILE.h",
		"gcc-include/stddef.h",
		"gcc-include/stdarg.h",
		"gcc-include/stdint.h",
		"gcc-include/limits.h",
	}
	for _, rel := range required {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func extractTree(ctx context.Context, dest string) error {
	sub, err := fs.Sub(assets.Embedded, embeddedRoot)
	if err != nil {
		return fmt.Errorf("sysroot: open embedded tree: %w", err)
	}
	return fs.WalkDir(sub, ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		clean := filepath.Clean(filepath.FromSlash(path))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("sysroot: refusing unsafe embedded path %q", path)
		}
		target := filepath.Join(dest, clean)
		if d.IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("sysroot: create dir %s: %w", target, err)
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("sysroot: unsupported embedded file %q", path)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("sysroot: create parent of %s: %w", target, err)
		}
		src, err := sub.Open(path)
		if err != nil {
			return fmt.Errorf("sysroot: open embedded %s: %w", path, err)
		}
		defer src.Close()

		dst, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			return fmt.Errorf("sysroot: create %s: %w", target, err)
		}
		copyErr := copyWithContext(ctx, dst, src)
		closeErr := dst.Close()
		if copyErr != nil {
			return fmt.Errorf("sysroot: extract %s: %w", path, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("sysroot: close %s: %w", target, closeErr)
		}
		return nil
	})
}

func writeMarker(ctx context.Context, dest, version string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path := filepath.Join(dest, completeMarker)
	if err := os.WriteFile(path, []byte(version+"\n"), 0o644); err != nil {
		return fmt.Errorf("sysroot: write completion marker: %w", err)
	}
	return nil
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader) error {
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
