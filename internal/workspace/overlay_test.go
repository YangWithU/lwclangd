package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lwclangd/internal/model"
)

func seedDiskFacts(t *testing.T, store *fakeStore, path, content string, symbols ...model.Symbol) model.FileID {
	t.Helper()
	id := model.ComputeFileID(PathKey(path))
	for i := range symbols {
		symbols[i].File = id
		if symbols[i].ID == 0 {
			symbols[i].ID = model.ComputeSymbolID(id, symbols[i].Kind, symbols[i].QualifiedName, symbols[i].Signature, symbols[i].Span, symbols[i].Span)
		}
	}
	facts := model.FileFacts{
		File:        id,
		Path:        path,
		Lang:        model.LangC,
		ContentHash: hashContent([]byte(content)),
		Symbols:     symbols,
	}
	store.putFacts(t, facts)
	return id
}

func TestOverlayOpenChangeCloseAndIsolation(t *testing.T) {
	root := t.TempDir()
	path := writeFile(t, filepath.Join(root, "main.c"), "int main;\n")
	env := newTestEnv(t, testConfig(root), true)
	ctx := context.Background()
	mustScan(t, env.ws)
	diskSym := model.Symbol{
		Name: "disk_fn", QualifiedName: "disk_fn", Kind: model.SymbolFunction,
		NS: model.NameSpaceOrdinary, Guard: model.NoGuard,
		Flags: model.FlagDefinition,
	}
	id := seedDiskFacts(t, env.store, path, "int main;\n", diskSym)
	snap0 := env.ws.Snapshot()
	gen0 := snap0.Generation()

	if err := env.ws.DidOpen(ctx, path, []byte("int x;\n"), 1); err != nil {
		t.Fatal(err)
	}
	if got := env.ws.Status().Updates.Extracted; got != 1 {
		t.Fatalf("Extracted = %d, want 1", got)
	}
	snap1 := env.ws.Snapshot()
	ov, ok := snap1.Overlay(id)
	if !ok {
		t.Fatal("Overlay() missing after DidOpen")
	}
	if ov.ContentHash != hashContent([]byte("int x;\n")) {
		t.Fatal("overlay content hash mismatch")
	}
	if _, ok := snap1.File(id); !ok {
		t.Fatal("disk File() missing while overlay active")
	}
	content, ok := snap1.OverlayContent(id)
	if !ok || string(content) != "int x;\n" {
		t.Fatalf("OverlayContent = %q, %v", content, ok)
	}
	syms := snap1.SymbolsByName(model.NameSpaceOrdinary, "overlay_local")
	if len(syms) != 1 || !syms[0].Flags.Has(model.FlagLocal) {
		t.Fatalf("overlay local symbol = %+v", syms)
	}
	if disk, ok := snap1.File(id); !ok || len(disk.Symbols) != 1 || disk.Symbols[0].Name != "disk_fn" {
		t.Fatalf("disk facts changed by overlay: %+v", disk)
	}
	if syms := snap1.SymbolsByName(model.NameSpaceOrdinary, "disk_fn"); len(syms) != 0 {
		t.Fatalf("disk symbol should be hidden by overlay facts: %+v", syms)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "int main;\n" {
		t.Fatalf("disk file modified by overlay: %q, %v", data, err)
	}

	// DidChange updates content immediately but facts only after debounce.
	if err := env.ws.DidChange(ctx, path, []byte("int y;\n"), 2); err != nil {
		t.Fatal(err)
	}
	snapPending := env.ws.Snapshot()
	if c, _ := snapPending.OverlayContent(id); string(c) != "int y;\n" {
		t.Fatalf("content not updated immediately: %q", c)
	}
	ovPending, _ := snapPending.Overlay(id)
	if ovPending.ContentHash != hashContent([]byte("int x;\n")) {
		t.Fatal("facts changed before debounce")
	}
	if err := env.ws.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := env.ws.Status().Updates.Extracted; got != 1 {
		t.Fatalf("extraction ran before debounce: %d", got)
	}
	env.clock.Advance(50 * time.Millisecond)
	if err := env.ws.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := env.ws.Status().Updates.Extracted; got != 2 {
		t.Fatalf("Extracted after debounce = %d, want 2", got)
	}
	snap2 := env.ws.Snapshot()
	ov2, _ := snap2.Overlay(id)
	if ov2.ContentHash != hashContent([]byte("int y;\n")) {
		t.Fatal("overlay facts not refreshed after debounce")
	}

	// Old snapshots remain isolated.
	ovOld, ok := snap1.Overlay(id)
	if !ok || ovOld.ContentHash != hashContent([]byte("int x;\n")) {
		t.Fatalf("old snapshot overlay changed: %+v", ovOld)
	}
	if snap1.Generation() != gen0 {
		t.Fatalf("old snapshot generation changed: %d != %d", snap1.Generation(), gen0)
	}
	if _, ok := snap0.Overlay(id); ok {
		t.Fatal("pre-open snapshot saw overlay")
	}

	if err := env.ws.DidClose(ctx, path); err != nil {
		t.Fatal(err)
	}
	snap3 := env.ws.Snapshot()
	if _, ok := snap3.Overlay(id); ok {
		t.Fatal("overlay still present after close")
	}
	if _, ok := snap3.OverlayContent(id); ok {
		t.Fatal("overlay content still present after close")
	}
	if syms := snap3.SymbolsByName(model.NameSpaceOrdinary, "overlay_local"); len(syms) != 0 {
		t.Fatalf("overlay symbol leaked after close: %+v", syms)
	}
	if syms := snap3.SymbolsByName(model.NameSpaceOrdinary, "disk_fn"); len(syms) != 1 {
		t.Fatalf("disk symbol not restored after close: %+v", syms)
	}
	if data, _ := os.ReadFile(path); string(data) != "int main;\n" {
		t.Fatalf("disk file changed by overlay lifecycle: %q", data)
	}
}

func TestOverlayDebounceCap(t *testing.T) {
	root := t.TempDir()
	path := writeFile(t, filepath.Join(root, "main.c"), "int main;\n")
	env := newTestEnv(t, testConfig(root), true)
	ctx := context.Background()
	mustScan(t, env.ws)
	if err := env.ws.DidOpen(ctx, path, []byte("v0\n"), 1); err != nil {
		t.Fatal(err)
	}
	base := env.ws.Status().Updates.Extracted
	if base != 1 {
		t.Fatalf("open Extracted = %d", base)
	}
	// Change every 30ms; debounce is 40ms but the cap is 200ms from first change.
	for i := 1; i <= 6; i++ {
		if err := env.ws.DidChange(ctx, path, []byte("v"+string(rune('0'+i))+"\n"), i+1); err != nil {
			t.Fatal(err)
		}
		env.clock.Advance(30 * time.Millisecond)
		if err := env.ws.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		if got := env.ws.Status().Updates.Extracted; got != base {
			t.Fatalf("extracted at iteration %d before cap/debounce: %d", i, got)
		}
	}
	// The seventh change lands at 180ms; advancing to 210ms crosses the cap
	// even though the latest change is only 30ms old.
	if err := env.ws.DidChange(ctx, path, []byte("v7\n"), 8); err != nil {
		t.Fatal(err)
	}
	env.clock.Advance(30 * time.Millisecond)
	if err := env.ws.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := env.ws.Status().Updates.Extracted; got != base+1 {
		t.Fatalf("Extracted after cap = %d, want %d", got, base+1)
	}
	snap := env.ws.Snapshot()
	id := model.ComputeFileID(PathKey(path))
	ov, ok := snap.Overlay(id)
	if !ok || ov.ContentHash != hashContent([]byte("v7\n")) {
		t.Fatalf("overlay facts not for latest content: %+v", ov)
	}
}

func TestOverlayNoProviderFallsBack(t *testing.T) {
	root := t.TempDir()
	path := writeFile(t, filepath.Join(root, "main.c"), "int main;\n")
	env := newTestEnv(t, testConfig(root), false)
	ctx := context.Background()
	mustScan(t, env.ws)
	id := seedDiskFacts(t, env.store, path, "int main;\n", model.Symbol{
		Name: "disk_fn", QualifiedName: "disk_fn", Kind: model.SymbolFunction, NS: model.NameSpaceOrdinary, Guard: model.NoGuard,
	})
	if err := env.ws.DidOpen(ctx, path, []byte("int x;\n"), 1); err != nil {
		t.Fatal(err)
	}
	snap := env.ws.Snapshot()
	if _, ok := snap.Overlay(id); ok {
		t.Fatal("overlay facts present without provider")
	}
	if c, ok := snap.OverlayContent(id); !ok || string(c) != "int x;\n" {
		t.Fatalf("overlay content = %q, %v", c, ok)
	}
	if _, ok := snap.File(id); !ok {
		t.Fatal("disk facts fallback missing")
	}
	if syms := snap.SymbolsByName(model.NameSpaceOrdinary, "disk_fn"); len(syms) != 1 {
		t.Fatalf("disk symbols not visible: %+v", syms)
	}
	if env.ws.Status().Updates.Extracted != 0 {
		t.Fatal("Extracted counted without provider")
	}
}

func TestOverlayDidSaveWritesIndexAndNoDiskWrite(t *testing.T) {
	root := t.TempDir()
	path := writeFile(t, filepath.Join(root, "main.c"), "int main;\n")
	env := newTestEnv(t, testConfig(root), true)
	ctx := context.Background()
	mustScan(t, env.ws)
	env.pipeline.resetCounts()
	if err := env.ws.DidOpen(ctx, path, []byte("int draft;\n"), 1); err != nil {
		t.Fatal(err)
	}
	if err := env.ws.DidSave(ctx, path, []byte("int saved;\n")); err != nil {
		t.Fatal(err)
	}
	if env.pipeline.submitCount() != 1 {
		t.Fatalf("DidSave submits = %d, want 1", env.pipeline.submitCount())
	}
	req := env.pipeline.submits[0]
	if !req.Force || string(req.Content) != "int saved;\n" {
		t.Fatalf("save request = %+v", req)
	}
	if data, _ := os.ReadFile(path); string(data) != "int main;\n" {
		t.Fatalf("DidSave wrote to disk: %q", data)
	}
	id := model.ComputeFileID(PathKey(path))
	snap := env.ws.Snapshot()
	ov, ok := snap.Overlay(id)
	if !ok || ov.ContentHash != hashContent([]byte("int saved;\n")) {
		t.Fatalf("overlay facts after save = %+v", ov)
	}

	// Nil content falls back to the current overlay content.
	if err := env.ws.DidChange(ctx, path, []byte("int z;\n"), 2); err != nil {
		t.Fatal(err)
	}
	if err := env.ws.DidSave(ctx, path, nil); err != nil {
		t.Fatal(err)
	}
	if env.pipeline.submitCount() != 2 {
		t.Fatalf("nil-content save submits = %d, want 2", env.pipeline.submitCount())
	}
	if string(env.pipeline.submits[1].Content) != "int z;\n" {
		t.Fatalf("nil-content save content = %q", env.pipeline.submits[1].Content)
	}
}

func TestOverlayStaleVersionIgnored(t *testing.T) {
	root := t.TempDir()
	path := writeFile(t, filepath.Join(root, "main.c"), "int main;\n")
	env := newTestEnv(t, testConfig(root), true)
	ctx := context.Background()
	mustScan(t, env.ws)
	if err := env.ws.DidOpen(ctx, path, []byte("v5\n"), 5); err != nil {
		t.Fatal(err)
	}
	if err := env.ws.DidChange(ctx, path, []byte("v4\n"), 4); err != nil {
		t.Fatal(err)
	}
	id := model.ComputeFileID(PathKey(path))
	if c, _ := env.ws.Snapshot().OverlayContent(id); string(c) != "v5\n" {
		t.Fatalf("stale version applied: %q", c)
	}
	if err := env.ws.DidChange(ctx, path, []byte("v6\n"), 6); err != nil {
		t.Fatal(err)
	}
	if c, _ := env.ws.Snapshot().OverlayContent(id); string(c) != "v6\n" {
		t.Fatalf("newer version not applied: %q", c)
	}
}
