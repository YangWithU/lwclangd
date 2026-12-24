package config

import (
	"path/filepath"
	"reflect"
	"testing"

	"lwclangd/internal/model"
)

func TestWithSysrootAttachesImplicitRootAndDefines(t *testing.T) {
	base := Default()
	base.Roots[0].Path = "/ws"
	rootPath := filepath.Join("/cache", "sysroot", "linux-x86_64")
	gccDir := filepath.Join(rootPath, "gcc-include")
	incDir := filepath.Join(rootPath, "include")
	root := model.Root{
		Name:        DefaultSysrootRootName,
		Path:        rootPath,
		Kind:        model.RootLibrary,
		Priority:    DefaultLibraryPriority,
		HeadersOnly: true,
		Includes:    []string{gccDir, incDir},
	}
	got := base.WithSysroot(root, []string{gccDir, incDir, gccDir}, []string{"__linux__=1", "__x86_64__=1"})

	if len(base.Roots) != 1 {
		t.Fatalf("WithSysroot mutated original config roots: %v", base.Roots)
	}
	if len(base.ImplicitIncludes) != 0 || len(base.PlatformDefines) != 0 || len(base.LazyRoots) != 0 {
		t.Fatalf("WithSysroot mutated original implicit fields: %+v", base)
	}
	if len(got.Roots) != 2 {
		t.Fatalf("roots = %d, want 2", len(got.Roots))
	}
	added := got.Roots[1]
	if added.Kind != model.RootLibrary || !added.HeadersOnly || added.Priority != DefaultLibraryPriority {
		t.Fatalf("implicit sysroot root = %+v", added)
	}
	if added.Name != DefaultSysrootRootName || added.Path != rootPath {
		t.Fatalf("implicit sysroot identity = %q %q", added.Name, added.Path)
	}
	if want := []string{gccDir, incDir}; !reflect.DeepEqual(added.Includes, want) {
		t.Fatalf("root includes = %v, want %v", added.Includes, want)
	}
	if want := []string{gccDir, incDir}; !reflect.DeepEqual(got.ImplicitIncludes, want) {
		t.Fatalf("implicit includes = %v, want %v", got.ImplicitIncludes, want)
	}
	if want := []string{"__linux__=1", "__x86_64__=1"}; !reflect.DeepEqual(got.PlatformDefines, want) {
		t.Fatalf("platform defines = %v, want %v", got.PlatformDefines, want)
	}
	if want := []string{filepath.ToSlash(rootPath)}; !reflect.DeepEqual(got.LazyRoots, want) {
		t.Fatalf("lazy roots = %v, want %v", got.LazyRoots, want)
	}
}
