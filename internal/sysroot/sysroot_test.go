package sysroot_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"lwclangd/internal/sysroot"
	assets "lwclangd/sysroot"
)

func TestEmbeddedRepresentativeHeaders(t *testing.T) {
	required := []string{
		"linux-x86_64/VERSIONS",
		"linux-x86_64/include/linux/if_ether.h",
		"linux-x86_64/include/linux/wireless.h",
		"linux-x86_64/include/linux/errqueue.h",
		"linux-x86_64/include/linux/types.h",
		"linux-x86_64/include/asm/types.h",
		"linux-x86_64/include/asm-generic/int-ll64.h",
		"linux-x86_64/include/sys/epoll.h",
		"linux-x86_64/include/arpa/inet.h",
		"linux-x86_64/include/netinet/in.h",
		"linux-x86_64/include/bits/types.h",
		"linux-x86_64/include/bits/types/__FILE.h",
		"linux-x86_64/include/features.h",
		"linux-x86_64/include/sys/socket.h",
		"linux-x86_64/gcc-include/stddef.h",
		"linux-x86_64/gcc-include/stdarg.h",
		"linux-x86_64/gcc-include/stdbool.h",
		"linux-x86_64/gcc-include/stdatomic.h",
		"linux-x86_64/gcc-include/stdalign.h",
		"linux-x86_64/gcc-include/stdnoreturn.h",
		"linux-x86_64/gcc-include/limits.h",
		"linux-x86_64/gcc-include/float.h",
		"linux-x86_64/gcc-include/stdint.h",
	}
	for _, name := range required {
		info, err := fs.Stat(assets.Embedded, name)
		if err != nil {
			t.Errorf("embedded file %s: %v", name, err)
			continue
		}
		if info.IsDir() {
			t.Errorf("embedded path %s is a directory", name)
		}
		if info.Size() == 0 {
			t.Errorf("embedded file %s is empty", name)
		}
	}
}

func TestEmbeddedHasNoBinariesOrLibraries(t *testing.T) {
	root, err := fs.Sub(assets.Embedded, "linux-x86_64")
	if err != nil {
		t.Fatal(err)
	}
	err = fs.WalkDir(root, ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			t.Errorf("embedded path %s is not a regular file", path)
		}
		if strings.HasPrefix(path, "include/") || strings.HasPrefix(path, "gcc-include/") {
			if !strings.HasSuffix(path, ".h") && !strings.HasSuffix(path, ".def") {
				t.Errorf("unexpected non-header embedded file %s", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMaterialize(t *testing.T) {
	ctx := context.Background()
	cache := t.TempDir()

	version, err := sysroot.EmbeddedVersion(ctx)
	if err != nil {
		t.Fatalf("EmbeddedVersion: %v", err)
	}
	if version == "" {
		t.Fatal("EmbeddedVersion returned an empty version")
	}

	first, err := sysroot.Materialize(ctx, cache)
	if err != nil {
		t.Fatalf("Materialize first: %v", err)
	}
	wantRoot := filepath.Join(cache, "sysroot", sysroot.Profile+"-"+version)
	if first.Root != wantRoot {
		t.Fatalf("Root = %q, want %q", first.Root, wantRoot)
	}
	if first.IncludeDir != filepath.Join(first.Root, "include") {
		t.Errorf("IncludeDir = %q", first.IncludeDir)
	}
	if first.GCCIncludeDir != filepath.Join(first.Root, "gcc-include") {
		t.Errorf("GCCIncludeDir = %q", first.GCCIncludeDir)
	}
	if first.VersionsFile != filepath.Join(first.Root, "VERSIONS") {
		t.Errorf("VersionsFile = %q", first.VersionsFile)
	}
	wantDirs := []string{first.GCCIncludeDir, first.IncludeDir}
	if got := first.IncludeDirs(); !reflect.DeepEqual(got, wantDirs) {
		t.Errorf("IncludeDirs() = %v, want %v", got, wantDirs)
	}

	files := []string{
		"VERSIONS",
		"include/linux/if_ether.h",
		"include/linux/wireless.h",
		"include/linux/errqueue.h",
		"include/sys/epoll.h",
		"include/arpa/inet.h",
		"include/bits/types.h",
		"include/bits/types/__FILE.h",
		"gcc-include/stddef.h",
		"gcc-include/stdarg.h",
		"gcc-include/stdint.h",
	}
	for _, rel := range files {
		info, err := os.Stat(filepath.Join(first.Root, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("materialized %s: %v", rel, err)
			continue
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			t.Errorf("materialized %s is not a non-empty regular file", rel)
		}
	}

	versions, err := os.ReadFile(first.VersionsFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"profile=linux-x86_64", "target=linux-glibc-x86_64", "glibc_package=", "linux_api_headers_package=", "gcc_package=", "extracted_utc=", "host_arch="} {
		if !strings.Contains(string(versions), want) {
			t.Errorf("VERSIONS missing %q", want)
		}
	}

	// Make the completion marker visibly old; a second call must reuse the
	// existing tree instead of re-extracting it.
	marker := filepath.Join(first.Root, ".complete")
	old := time.Unix(1234567890, 0)
	if err := os.Chtimes(marker, old, old); err != nil {
		t.Fatalf("Chtimes marker: %v", err)
	}

	second, err := sysroot.Materialize(ctx, cache)
	if err != nil {
		t.Fatalf("Materialize second: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("second Materialize = %+v, want %+v", second, first)
	}
	info, err := os.Stat(marker)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Errorf("second Materialize rewrote the completed cache (mtime %v, want %v)", info.ModTime(), old)
	}

	entries, err := os.ReadDir(filepath.Join(cache, "sysroot"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("leftover staging entry %q", e.Name())
		}
	}
}

func TestMaterializeRecoversFromIncompleteCache(t *testing.T) {
	ctx := context.Background()
	cache := t.TempDir()
	version, err := sysroot.EmbeddedVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(cache, "sysroot", sysroot.Profile+"-"+version)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "stale"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	inst, err := sysroot.Materialize(ctx, cache)
	if err != nil {
		t.Fatalf("Materialize over incomplete cache: %v", err)
	}
	if _, err := os.Stat(filepath.Join(inst.Root, "stale")); !os.IsNotExist(err) {
		t.Errorf("stale file survived replacement: %v", err)
	}
	if _, err := os.Stat(filepath.Join(inst.Root, "include", "sys", "epoll.h")); err != nil {
		t.Errorf("fresh extraction missing header: %v", err)
	}
}

func TestMaterializeErrorsAndCancellation(t *testing.T) {
	if _, err := sysroot.Materialize(context.Background(), ""); err == nil {
		t.Error("Materialize with empty cache root succeeded")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sysroot.Materialize(ctx, t.TempDir()); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled Materialize error = %v, want context.Canceled", err)
	}
	if _, err := sysroot.EmbeddedVersion(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled EmbeddedVersion error = %v, want context.Canceled", err)
	}
}

func TestEmbeddedVersionDeterministic(t *testing.T) {
	ctx := context.Background()
	a, err := sysroot.EmbeddedVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, err := sysroot.EmbeddedVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Errorf("EmbeddedVersion not deterministic: %q != %q", a, b)
	}
	if len(a) != 16 {
		t.Errorf("EmbeddedVersion length = %d, want 16", len(a))
	}
}
