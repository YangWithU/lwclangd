package workspace

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"lwclangd/internal/model"
)

func TestStatusScanLimitHits(t *testing.T) {
	root := t.TempDir()
	lib := t.TempDir()
	writeFile(t, filepath.Join(root, "src", "main.c"), "int main(void){return 0;}\n")
	for i := 0; i < 4; i++ {
		writeFile(t, filepath.Join(lib, "h"+string(rune('a'+i))+".h"), "int h;\n")
	}
	cfg := testConfig(root)
	cfg.Roots = append(cfg.Roots, model.Root{
		Name:     "lib",
		Path:     lib,
		Kind:     model.RootLibrary,
		Priority: 10,
	})
	env := newTestEnv(t, cfg, false)
	env.ws.libMaxFiles = 2
	mustScan(t, env.ws)

	st := env.ws.Status()
	if len(st.ScanLimitHits) != 1 {
		t.Fatalf("ScanLimitHits = %+v, want 1 hit", st.ScanLimitHits)
	}
	hit := st.ScanLimitHits[0]
	if hit.Root != "lib" || hit.Path != canonicalPath(lib) || hit.Limit != 2 {
		t.Fatalf("hit = %+v, want root=lib path=%s limit=2", hit, canonicalPath(lib))
	}

	// Mutating the returned slice must not affect workspace state.
	st.ScanLimitHits[0].Root = "mutated"
	if again := env.ws.Status(); again.ScanLimitHits[0].Root != "lib" {
		t.Fatalf("Status returned aliased slice: %+v", again.ScanLimitHits)
	}
}

func TestStatusLastError(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.c"), "int a;\n")
	env := newTestEnv(t, testConfig(root), false)

	env.clock.Advance(5 * time.Second)
	env.ws.recordError(errors.New("disk boom"))

	st := env.ws.Status()
	if st.LastError != "disk boom" || st.Errors != 1 {
		t.Fatalf("LastError=%q Errors=%d, want disk boom/1", st.LastError, st.Errors)
	}
	if !st.LastErrorAt.Equal(env.clock.Now()) || st.LastErrorAt.IsZero() {
		t.Fatalf("LastErrorAt = %v, want %v", st.LastErrorAt, env.clock.Now())
	}
}
