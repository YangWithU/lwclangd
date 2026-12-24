package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"lwclangd/internal/analysis"
	"lwclangd/internal/model"
	"lwclangd/internal/workspace"
)

func writeIncludeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return dir
}

func writeIncludeConfig(t *testing.T, dir, extra string) {
	t.Helper()
	body := "[index]\ncache_dir = " + strconv.Quote(filepath.Join(dir, ".lwcache")) + "\n" + extra
	if err := os.WriteFile(filepath.Join(dir, ".lwclangd.toml"), []byte(body), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

func startIncludeEnv(t *testing.T, dir string) *indexEnv {
	t.Helper()
	var stderr bytes.Buffer
	env, err := newIndexEnv(context.Background(), Args{CWD: dir, Stderr: &stderr})
	if err != nil {
		t.Fatalf("newIndexEnv: %v (stderr=%s)", err, stderr.String())
	}
	t.Cleanup(env.close)
	return env
}

func waitIncludeIndexIdle(t *testing.T, ws *workspace.Workspace) {
	t.Helper()
	deadline := time.Now().Add(120 * time.Second)
	for {
		st := ws.Status()
		if st.Ready && st.Pipeline.Queued == 0 && st.Pipeline.InFlight == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("index not ready: %+v", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func includeFileID(t *testing.T, snap *workspace.Snapshot, dir, rel string) model.FileID {
	t.Helper()
	id, ok := snap.FileByPath(filepath.Join(dir, filepath.FromSlash(rel)))
	if !ok {
		t.Fatalf("file %s not indexed", rel)
	}
	return id
}

func includeEdge(edges []model.IncludeEdge, rawNorm string) *model.IncludeEdge {
	for i := range edges {
		if edges[i].RawNorm == rawNorm {
			return &edges[i]
		}
	}
	return nil
}

func requireResolvedInclude(t *testing.T, snap *workspace.Snapshot, dir, rel, rawNorm, targetRel string) model.IncludeEdge {
	t.Helper()
	id := includeFileID(t, snap, dir, rel)
	targetID := includeFileID(t, snap, dir, targetRel)
	edge := includeEdge(snap.Includes(id), rawNorm)
	if edge == nil {
		t.Fatalf("%s has no include %q: %+v", rel, rawNorm, snap.Includes(id))
	}
	if edge.Resolved != targetID || edge.Resolution == model.ResolutionUnresolved {
		t.Fatalf("%s include %q resolved=%d resolution=%v, want %d", rel, rawNorm, edge.Resolved, edge.Resolution, targetID)
	}
	return *edge
}

func requireDefinitionIn(t *testing.T, snap *workspace.Snapshot, dir, fromRel, needle, wantRel string) {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(fromRel)))
	if err != nil {
		t.Fatalf("read %s: %v", fromRel, err)
	}
	idx := strings.Index(string(src), needle)
	if idx < 0 {
		t.Fatalf("%q not found in %s", needle, fromRel)
	}
	fromID := includeFileID(t, snap, dir, fromRel)
	wantID := includeFileID(t, snap, dir, wantRel)
	eng := analysis.New(snap, nil)
	ans := eng.Definition(context.Background(), analysis.Query{File: fromID, Offset: uint32(idx)})
	for _, loc := range ans.Locations {
		if loc.File == wantID {
			return
		}
	}
	t.Fatalf("definition of %q in %s = %+v, want %s", needle, fromRel, ans.Locations, wantRel)
}

// TestInitialScanIncludeResolutionOrderIndependent indexes a tree without
// overlays where an includer sorts before the header it includes, and the
// reverse ordering, then asserts the stored edges and the include closure are
// resolved once indexing reaches idle.
func TestInitialScanIncludeResolutionOrderIndependent(t *testing.T) {
	cases := []struct {
		name string
		main string
		util string
		deep string
	}{
		{name: "includer before headers", main: "src/a_main.c", util: "src/b_util.h", deep: "src/c_deep.h"},
		{name: "headers before includer", main: "src/z_main.c", util: "src/b_util.h", deep: "src/a_deep.h"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeIncludeTree(t, map[string]string{
				tc.main: "#include \"" + filepath.Base(tc.util) + "\"\nint main(void) { return deep_fn(); }\n",
				tc.util: "#include \"" + filepath.Base(tc.deep) + "\"\nint util(void);\n",
				tc.deep: "int deep_fn(void);\n",
			})
			writeIncludeConfig(t, dir, "")
			env := startIncludeEnv(t, dir)
			ctx := context.Background()
			if err := env.ws.Scan(ctx); err != nil {
				t.Fatalf("scan: %v", err)
			}
			waitIncludeIndexIdle(t, env.ws)
			snap := env.ws.Snapshot()
			requireResolvedInclude(t, snap, dir, tc.main, filepath.Base(tc.util), tc.util)
			requireResolvedInclude(t, snap, dir, tc.util, filepath.Base(tc.deep), tc.deep)
			requireDefinitionIn(t, snap, dir, tc.main, "deep_fn", tc.deep)
		})
	}
}

// TestIncludeResolutionWhenHeaderAddedLater starts with an unresolved include
// and asserts it resolves after the header is created and reported through the
// watcher path.
func TestIncludeResolutionWhenHeaderAddedLater(t *testing.T) {
	dir := writeIncludeTree(t, map[string]string{
		"src/main.c": "#include \"later.h\"\nint main(void) { return later_fn(); }\n",
	})
	writeIncludeConfig(t, dir, "")
	env := startIncludeEnv(t, dir)
	ctx := context.Background()
	if err := env.ws.Scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}
	waitIncludeIndexIdle(t, env.ws)
	snap := env.ws.Snapshot()
	mainID := includeFileID(t, snap, dir, "src/main.c")
	edges := snap.Includes(mainID)
	if len(edges) != 1 || edges[0].Resolved != 0 || edges[0].Resolution != model.ResolutionUnresolved {
		t.Fatalf("initial edge = %+v, want unresolved", edges)
	}

	hdr := filepath.Join(dir, "src", "later.h")
	if err := os.WriteFile(hdr, []byte("int later_fn(void);\n"), 0o644); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if err := env.ws.DidChangeWatchedFiles(ctx, []workspace.Event{{Path: hdr, Kind: workspace.EventCreate}}); err != nil {
		t.Fatalf("watched files: %v", err)
	}
	if err := env.ws.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	waitIncludeIndexIdle(t, env.ws)
	snap = env.ws.Snapshot()
	requireResolvedInclude(t, snap, dir, "src/main.c", "later.h", "src/later.h")
	requireDefinitionIn(t, snap, dir, "src/main.c", "later_fn", "src/later.h")
}

// TestOverlayIncludeChangesReResolve asserts overlay include edits replace the
// previous edges and that an overlay include of a not-yet-existing header
// resolves after the header is created.
func TestOverlayIncludeChangesReResolve(t *testing.T) {
	dir := writeIncludeTree(t, map[string]string{
		"src/main.c": "int main(void) { return 0; }\n",
		"src/a.h":    "int a_fn(void);\n",
		"src/b.h":    "int b_fn(void);\n",
	})
	writeIncludeConfig(t, dir, "")
	env := startIncludeEnv(t, dir)
	ctx := context.Background()
	if err := env.ws.Scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}
	waitIncludeIndexIdle(t, env.ws)
	mainPath := filepath.Join(dir, "src", "main.c")
	mainID := includeFileID(t, env.ws.Snapshot(), dir, "src/main.c")

	if err := env.ws.DidOpen(ctx, mainPath, []byte("#include \"a.h\"\nint main(void) { return a_fn(); }\n"), 1); err != nil {
		t.Fatalf("didOpen: %v", err)
	}
	snap := env.ws.Snapshot()
	requireResolvedInclude(t, snap, dir, "src/main.c", "a.h", "src/a.h")

	if err := env.ws.DidChange(ctx, mainPath, []byte("#include \"b.h\"\nint main(void) { return b_fn(); }\n"), 2); err != nil {
		t.Fatalf("didChange: %v", err)
	}
	if err := env.ws.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	snap = env.ws.Snapshot()
	requireResolvedInclude(t, snap, dir, "src/main.c", "b.h", "src/b.h")
	if edge := includeEdge(snap.Includes(mainID), "a.h"); edge != nil {
		t.Fatalf("stale overlay include a.h still present: %+v", *edge)
	}

	if err := env.ws.DidChange(ctx, mainPath, []byte("#include \"later.h\"\nint main(void) { return later_fn(); }\n"), 3); err != nil {
		t.Fatalf("didChange later: %v", err)
	}
	if err := env.ws.Flush(ctx); err != nil {
		t.Fatalf("flush later: %v", err)
	}
	snap = env.ws.Snapshot()
	edge := includeEdge(snap.Includes(mainID), "later.h")
	if edge == nil || edge.Resolved != 0 || edge.Resolution != model.ResolutionUnresolved {
		t.Fatalf("overlay later.h before create = %+v, want unresolved", edge)
	}
	hdr := filepath.Join(dir, "src", "later.h")
	if err := os.WriteFile(hdr, []byte("int later_fn(void);\n"), 0o644); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if err := env.ws.DidChangeWatchedFiles(ctx, []workspace.Event{{Path: hdr, Kind: workspace.EventCreate}}); err != nil {
		t.Fatalf("watched files: %v", err)
	}
	if err := env.ws.Flush(ctx); err != nil {
		t.Fatalf("flush create: %v", err)
	}
	waitIncludeIndexIdle(t, env.ws)
	snap = env.ws.Snapshot()
	requireResolvedInclude(t, snap, dir, "src/main.c", "later.h", "src/later.h")
}

// TestIncludeResolutionWithCompileCommandsAndMakefileDirs covers include
// directories supplied by compile_commands.json and a Makefile scope, with the
// includer still sorted before its target header.
func TestIncludeResolutionWithCompileCommandsAndMakefileDirs(t *testing.T) {
	t.Run("compile_commands", func(t *testing.T) {
		dir := writeIncludeTree(t, map[string]string{
			"src/main.c": "#include \"x.h\"\nint main(void) { return x_val; }\n",
			"zinc/x.h":   "int x_val;\n",
		})
		writeIncludeConfig(t, dir, "")
		cdb := []map[string]string{{
			"directory": dir,
			"file":      filepath.Join(dir, "src", "main.c"),
			"command":   "cc -Izinc -c src/main.c",
		}}
		data, err := json.Marshal(cdb)
		if err != nil {
			t.Fatalf("marshal compile_commands: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), data, 0o644); err != nil {
			t.Fatalf("write compile_commands: %v", err)
		}
		env := startIncludeEnv(t, dir)
		ctx := context.Background()
		if err := env.ws.Scan(ctx); err != nil {
			t.Fatalf("scan: %v", err)
		}
		waitIncludeIndexIdle(t, env.ws)
		snap := env.ws.Snapshot()
		edge := requireResolvedInclude(t, snap, dir, "src/main.c", "x.h", "zinc/x.h")
		if edge.Resolution != model.ResolutionIncludeRoot {
			t.Fatalf("compile_commands include resolution = %v, want include-root", edge.Resolution)
		}
		requireDefinitionIn(t, snap, dir, "src/main.c", "x_val", "zinc/x.h")
	})

	t.Run("makefile", func(t *testing.T) {
		dir := writeIncludeTree(t, map[string]string{
			"src/main.c": "#include \"x.h\"\nint main(void) { return x_val; }\n",
			"zinc/x.h":   "int x_val;\n",
			"Makefile":   "ROOT := .\nINCLUDES = -I$(ROOT)/zinc\nall:\n\t@true\n",
		})
		writeIncludeConfig(t, dir, "")
		env := startIncludeEnv(t, dir)
		ctx := context.Background()
		if err := env.ws.Scan(ctx); err != nil {
			t.Fatalf("scan: %v", err)
		}
		waitIncludeIndexIdle(t, env.ws)
		snap := env.ws.Snapshot()
		edge := requireResolvedInclude(t, snap, dir, "src/main.c", "x.h", "zinc/x.h")
		if edge.Resolution != model.ResolutionIncludeRoot {
			t.Fatalf("makefile include resolution = %v, want include-root", edge.Resolution)
		}
		requireDefinitionIn(t, snap, dir, "src/main.c", "x_val", "zinc/x.h")
	})
}

// TestIncludeResolutionAcrossRootsOrderIndependent covers a workspace root
// including a header owned by a library root, with the includer sorted first.
func TestIncludeResolutionAcrossRootsOrderIndependent(t *testing.T) {
	dir := writeIncludeTree(t, map[string]string{
		"a_ws/main.c": "#include \"x.h\"\nint main(void) { return lib_fn(); }\n",
		"z_lib/x.h":   "int lib_fn(void);\n",
	})
	writeIncludeConfig(t, dir, `[[root]]
name = "workspace"
path = "a_ws"
kind = "workspace"
includes = ["../z_lib"]

[[root]]
name = "lib"
path = "z_lib"
kind = "library"
`)
	env := startIncludeEnv(t, dir)
	ctx := context.Background()
	if err := env.ws.Scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}
	waitIncludeIndexIdle(t, env.ws)
	snap := env.ws.Snapshot()
	edge := requireResolvedInclude(t, snap, dir, "a_ws/main.c", "x.h", "z_lib/x.h")
	if edge.Resolution != model.ResolutionIncludeRoot {
		t.Fatalf("cross-root include resolution = %v, want include-root", edge.Resolution)
	}
	requireDefinitionIn(t, snap, dir, "a_ws/main.c", "lib_fn", "z_lib/x.h")
}
