package workspace

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"lwclangd/internal/config"
	"lwclangd/internal/model"
)

// TestImplicitIncludesAndPlatformDefinePrecedence verifies the workspace side
// of the sysroot contract: implicit include dirs participate in resolution for
// workspace files, platform defines reach IndexRequest.Defines, root/compile
// defines override same-name platform defines, and user defines are preserved.
func TestImplicitIncludesAndPlatformDefinePrecedence(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	sysInc := filepath.Join(dir, "sysinc")
	sysHeader := writeFile(t, filepath.Join(sysInc, "sys.h"), "typedef int sys_t;\n")
	src := writeFile(t, filepath.Join(dir, "main.c"), "#include <sys.h>\nint x;\n")

	cfg := testConfig(dir)
	cfg.Roots[0].Defines = []string{"__linux__=0", "USER_DEFINE=7"}
	cfg.PlatformDefines = []string{"__linux__=1", "__GLIBC__=2", "PLATFORM_ONLY=1"}
	cfg.ImplicitIncludes = []string{sysInc}
	cdb := fmt.Sprintf(`[{"directory":%q,"file":%q,"arguments":["cc","-DCC_DEFINE=9","-c","main.c"]}]`, dir, src)
	cc, err := config.ParseCompileCommands([]byte(cdb), dir)
	if err != nil {
		t.Fatalf("ParseCompileCommands: %v", err)
	}
	cfg = cfg.WithCompileCommands(cc)
	env := newTestEnv(t, cfg, false)
	if err := env.ws.UpdateConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	mustScan(t, env.ws)

	reqs := env.pipeline.submitsFor(fileIDForPath(src))
	if len(reqs) == 0 {
		t.Fatal("main.c was not submitted")
	}
	defs := make(map[string]bool, len(reqs[0].Defines))
	for _, d := range reqs[0].Defines {
		defs[d] = true
	}
	for _, want := range []string{"__linux__=0", "USER_DEFINE=7", "CC_DEFINE=9", "__GLIBC__=2", "PLATFORM_ONLY=1"} {
		if !defs[want] {
			t.Errorf("IndexRequest.Defines missing %q: %v", want, reqs[0].Defines)
		}
	}
	if defs["__linux__=1"] {
		t.Errorf("platform define overrode user define: %v", reqs[0].Defines)
	}

	facts := &model.FileFacts{
		File: fileIDForPath(src),
		Path: src,
		Includes: []model.IncludeEdge{{
			File:    fileIDForPath(src),
			Raw:     "<sys.h>",
			RawNorm: "sys.h",
			Angled:  true,
			Form:    model.IncludeAngled,
		}},
	}
	mustResolve(t, env.ws, facts)
	edge := facts.Includes[0]
	if edge.Resolved != fileIDForPath(sysHeader) || edge.Resolution != model.ResolutionIncludeRoot {
		t.Fatalf("implicit include resolution = %+v, want %s", edge, sysHeader)
	}
}
