//go:build !race

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lwclangd/internal/analysis"
	"lwclangd/internal/model"
	"lwclangd/internal/workspace"
)

type synthQuery struct {
	ID         string         `json:"id"`
	File       string         `json:"file"`
	Anchor     string         `json:"anchor"`
	Occurrence int            `json:"occurrence"`
	Offset     int            `json:"offset"`
	Line       int            `json:"line"`
	Column     int            `json:"column"`
	Method     string         `json:"method"`
	Tier       string         `json:"tier"`
	Expected   map[string]any `json:"expected"`
}

const synthConfig = `[index]
cache_dir = ".lwcache"

[[root]]
name = "workspace"
path = "."
kind = "workspace"
includes = [".", "include", "src", "proto", "third_party", "third_party/libuv/include"]
defines = ["__linux__", "__GLIBC__", "AC_ENABLE_RPC", "AC_ENABLE_RADIUS"]
`

func synthFixtureDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "testdata", "corpus", "synth-ac"))
	if err != nil {
		t.Fatalf("resolve fixture dir: %v", err)
	}
	if st, err := os.Stat(filepath.Join(dir, "tests", "queries.json")); err != nil || st.IsDir() {
		t.Fatalf("fixture queries.json missing under %s: %v", dir, err)
	}
	return dir
}

func copySynthFixture(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		out := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, b, info.Mode().Perm())
	})
	if err != nil {
		t.Fatalf("copy fixture: %v", err)
	}
	return dst
}

// newSynthTestEnv copies the checked-in fixture to a temporary directory,
// indexes it with a workspace config that provides the include roots, and
// opens every C/H file as an editor would. Opening overlays supplies the text
// used by macro hover and re-resolves include edges once all files exist.
func newSynthTestEnv(t *testing.T) (string, *workspace.Snapshot, *analysis.Engine) {
	t.Helper()
	dst := copySynthFixture(t, synthFixtureDir(t))
	if err := os.WriteFile(filepath.Join(dst, ".lwclangd.toml"), []byte(synthConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	env, err := newIndexEnv(context.Background(), Args{CWD: dst, Stderr: &stderr})
	if err != nil {
		t.Fatalf("newIndexEnv: %v (stderr=%s)", err, stderr.String())
	}
	t.Cleanup(env.close)

	ctx := context.Background()
	if err := env.ws.Scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}
	deadline := time.Now().Add(180 * time.Second)
	for {
		st := env.ws.Status()
		if st.Ready && st.Pipeline.Queued == 0 && st.Pipeline.InFlight == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("index not ready: %+v stderr=%s", st, stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}

	err = filepath.WalkDir(dst, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".c") && !strings.HasSuffix(path, ".h") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := env.ws.DidOpen(ctx, path, b, 1); err != nil {
			return fmt.Errorf("didOpen %s: %w", path, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	snap := env.ws.Snapshot()
	return dst, snap, analysis.New(snap, nil)
}

func synthFileID(t *testing.T, dst string, snap *workspace.Snapshot, rel string) model.FileID {
	t.Helper()
	id, ok := snap.FileByPath(filepath.Join(dst, filepath.FromSlash(rel)))
	if !ok {
		t.Fatalf("file %s not indexed", rel)
	}
	return id
}

func synthPathIs(t *testing.T, dst string, snap *workspace.Snapshot, id model.FileID, rel string) bool {
	t.Helper()
	ff, ok := snap.File(id)
	if !ok {
		return false
	}
	got, err := filepath.Rel(dst, ff.Path)
	if err != nil {
		return false
	}
	return filepath.ToSlash(got) == rel
}

func synthOffset(t *testing.T, dst, rel, anchor string, occurrence int, target string) (model.FileID, uint32) {
	t.Helper()
	path := filepath.Join(dst, filepath.FromSlash(rel))
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	src := string(b)
	pos := -1
	search := 0
	for i := 0; i < occurrence; i++ {
		idx := strings.Index(src[search:], anchor)
		if idx < 0 {
			t.Fatalf("anchor %q occurrence %d not found in %s", anchor, occurrence, rel)
		}
		pos = search + idx
		search = pos + len(anchor)
	}
	relTarget := strings.Index(anchor, target)
	if relTarget < 0 {
		t.Fatalf("target %q not inside anchor %q in %s", target, anchor, rel)
	}
	return 0, uint32(pos + relTarget)
}

func requireSynthSymbol(t *testing.T, dst string, snap *workspace.Snapshot, ns model.NameSpace, name string, kind model.SymbolKind, rel string) model.Symbol {
	t.Helper()
	for _, sym := range snap.SymbolsByName(ns, name) {
		if sym.Kind == kind && synthPathIs(t, dst, snap, sym.File, rel) {
			return sym
		}
	}
	t.Fatalf("symbol %q (kind %s, ns %s) not found in %s", name, kind, ns, rel)
	return model.Symbol{}
}

func synthEdge(edges []model.IncludeEdge, rawNorm string) *model.IncludeEdge {
	for i := range edges {
		if edges[i].RawNorm == rawNorm {
			return &edges[i]
		}
	}
	return nil
}

func TestSynthCorpusQueriesJSON(t *testing.T) {
	dir := synthFixtureDir(t)
	data, err := os.ReadFile(filepath.Join(dir, "tests", "queries.json"))
	if err != nil {
		t.Fatalf("read queries.json: %v", err)
	}
	var queries []synthQuery
	if err := json.Unmarshal(data, &queries); err != nil {
		t.Fatalf("parse queries.json: %v", err)
	}
	if len(queries) != 50 {
		t.Fatalf("queries.json has %d entries, want 50", len(queries))
	}
	wantTiers := map[string]int{
		"definition": 16, "typeDefinition": 8, "hover": 7,
		"macro-hover": 9, "include": 8, "negative": 2,
	}
	gotTiers := make(map[string]int)
	seenIDs := make(map[string]bool)
	for _, q := range queries {
		if q.ID == "" || q.File == "" || q.Anchor == "" || q.Method == "" || q.Tier == "" {
			t.Fatalf("incomplete query entry: %+v", q)
		}
		if seenIDs[q.ID] {
			t.Fatalf("duplicate query id %q", q.ID)
		}
		seenIDs[q.ID] = true
		gotTiers[q.Tier]++
		if q.Occurrence < 1 || q.Offset < 0 || q.Line < 1 || q.Column < 1 {
			t.Fatalf("%s: invalid anchor coordinates: %+v", q.ID, q)
		}
		if len(q.Expected) == 0 {
			t.Fatalf("%s: missing expected result", q.ID)
		}
		path := filepath.Join(dir, filepath.FromSlash(q.File))
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: read %s: %v", q.ID, q.File, err)
		}
		src := string(b)
		pos := -1
		search := 0
		for i := 0; i < q.Occurrence; i++ {
			idx := strings.Index(src[search:], q.Anchor)
			if idx < 0 {
				t.Fatalf("%s: anchor %q occurrence %d missing in %s", q.ID, q.Anchor, q.Occurrence, q.File)
			}
			pos = search + idx
			search = pos + len(q.Anchor)
		}
		if q.Offset < pos || q.Offset >= pos+len(q.Anchor) {
			t.Fatalf("%s: offset %d outside anchor %q at [%d,%d)", q.ID, q.Offset, q.Anchor, pos, pos+len(q.Anchor))
		}
		line := bytes.Count(b[:q.Offset], []byte("\n")) + 1
		lastNL := bytes.LastIndexByte(b[:q.Offset], '\n')
		col := q.Offset - (lastNL + 1) + 1
		if line != q.Line || col != q.Column {
			t.Fatalf("%s: line/column = %d:%d, want %d:%d", q.ID, q.Line, q.Column, line, col)
		}
	}
	for tier, want := range wantTiers {
		if gotTiers[tier] != want {
			t.Errorf("tier %q count = %d, want %d", tier, gotTiers[tier], want)
		}
	}
	for tier := range gotTiers {
		if _, ok := wantTiers[tier]; !ok {
			t.Errorf("unexpected tier %q", tier)
		}
	}
}

func TestSynthCorpusProtobufCIndexing(t *testing.T) {
	dst, snap, eng := newSynthTestEnv(t)
	ctx := context.Background()
	const (
		pbHeader       = "proto/auth.pb-c.h"
		protobufHeader = "third_party/protobuf-c/protobuf-c.h"
		authStage1     = "src/auth/auth_stage1.c"
	)

	// Generated headers are ordinary C headers: message structs, typedefs,
	// fields, enums, enumerators, function declarations and macros index.
	requireSynthSymbol(t, dst, snap, model.NameSpaceTag, "Auth__Stage1Request", model.SymbolStruct, pbHeader)
	requireSynthSymbol(t, dst, snap, model.NameSpaceOrdinary, "Auth__Stage1Request", model.SymbolTypedef, pbHeader)
	field := requireSynthSymbol(t, dst, snap, model.NameSpaceMember, "username", model.SymbolField, pbHeader)
	if !strings.Contains(field.Signature, "char *username") {
		t.Fatalf("username field signature = %q", field.Signature)
	}
	requireSynthSymbol(t, dst, snap, model.NameSpaceTag, "Auth__AuthStage", model.SymbolEnum, pbHeader)
	requireSynthSymbol(t, dst, snap, model.NameSpaceOrdinary, "AUTH__AUTH_STAGE__STAGE1", model.SymbolEnumerator, pbHeader)
	requireSynthSymbol(t, dst, snap, model.NameSpaceOrdinary, "auth__stage1_request__unpack", model.SymbolFunction, pbHeader)
	requireSynthSymbol(t, dst, snap, model.NameSpaceTag, "ProtobufCMessage", model.SymbolStruct, protobufHeader)
	requireSynthSymbol(t, dst, snap, model.NameSpaceMacro, "PROTOBUF_C_MESSAGE_INIT", model.SymbolMacro, protobufHeader)

	// Workspace symbol search finds generated message types and functions.
	ws, err := eng.WorkspaceSymbols(ctx, analysis.WorkspaceSymbolRequest{Query: "Auth__Stage1Request"})
	if err != nil {
		t.Fatalf("workspace/symbol Auth__Stage1Request: %v", err)
	}
	foundType := false
	for _, sym := range ws {
		if sym.Name == "Auth__Stage1Request" && synthPathIs(t, dst, snap, sym.File, pbHeader) {
			foundType = true
			break
		}
	}
	if !foundType {
		t.Fatalf("workspace/symbol did not find Auth__Stage1Request in %s: %+v", pbHeader, ws)
	}
	ws, err = eng.WorkspaceSymbols(ctx, analysis.WorkspaceSymbolRequest{Query: "auth__stage1_request__unpack"})
	if err != nil {
		t.Fatalf("workspace/symbol unpack: %v", err)
	}
	foundFunc := false
	for _, sym := range ws {
		if sym.Name == "auth__stage1_request__unpack" && sym.Kind == model.SymbolFunction &&
			synthPathIs(t, dst, snap, sym.File, pbHeader) {
			foundFunc = true
			break
		}
	}
	if !foundFunc {
		t.Fatalf("workspace/symbol did not find auth__stage1_request__unpack in %s: %+v", pbHeader, ws)
	}

	// Definition from a workspace file resolves into the generated header.
	stage1ID := synthFileID(t, dst, snap, authStage1)
	_, off := synthOffset(t, dst, authStage1, "Auth__RpcRequest rpc", 1, "Auth__RpcRequest")
	ans := eng.Definition(ctx, analysis.Query{File: stage1ID, Offset: off})
	foundDef := false
	for _, loc := range ans.Locations {
		if synthPathIs(t, dst, snap, loc.File, pbHeader) {
			foundDef = true
			break
		}
	}
	if !foundDef {
		t.Fatalf("definition of Auth__RpcRequest did not resolve into %s: %+v", pbHeader, ans)
	}

	// Concise hover on a generated field and type.
	pbID := synthFileID(t, dst, snap, pbHeader)
	_, off = synthOffset(t, dst, pbHeader, "char *username;", 1, "username")
	h, err := eng.Hover(ctx, analysis.Query{File: pbID, Offset: off})
	if err != nil || h == nil {
		t.Fatalf("hover on generated field: h=%v err=%v", h, err)
	}
	if !strings.Contains(h.Markdown, "char *username") {
		t.Fatalf("field hover markdown = %q", h.Markdown)
	}
	for _, forbidden := range []string{"- kind:", "- declared in:", "- guard:", "**Kind:**"} {
		if strings.Contains(h.Markdown, forbidden) {
			t.Fatalf("default hover contains metadata %q: %q", forbidden, h.Markdown)
		}
	}
	_, off = synthOffset(t, dst, pbHeader, "typedef struct Auth__Stage1Request Auth__Stage1Request;", 1, "Auth__Stage1Request;")
	h, err = eng.Hover(ctx, analysis.Query{File: pbID, Offset: off})
	if err != nil || h == nil {
		t.Fatalf("hover on generated type: h=%v err=%v", h, err)
	}
	if !strings.Contains(h.Markdown, "Auth__Stage1Request") || strings.Contains(h.Markdown, "- kind:") {
		t.Fatalf("type hover markdown = %q", h.Markdown)
	}

	// Include resolution: main.c includes proto/auth.pb-c.h through the
	// configured root/includes, and generated headers see protobuf-c.h.
	mainID := synthFileID(t, dst, snap, "src/main/main.c")
	edge := synthEdge(snap.Includes(mainID), "proto/auth.pb-c.h")
	if edge == nil {
		t.Fatalf("main.c include of proto/auth.pb-c.h missing: %+v", snap.Includes(mainID))
	}
	if edge.Resolution != model.ResolutionIncludeRoot || edge.Resolved == 0 ||
		!synthPathIs(t, dst, snap, edge.Resolved, pbHeader) {
		t.Fatalf("main.c include proto/auth.pb-c.h resolution = %+v", *edge)
	}
	rpcHID := synthFileID(t, dst, snap, "src/rpc/rpc.h")
	for _, want := range []struct {
		rawNorm string
		target  string
	}{
		{"auth.pb-c.h", pbHeader},
		{"uv.h", "third_party/libuv/include/uv.h"},
	} {
		e := synthEdge(snap.Includes(rpcHID), want.rawNorm)
		if e == nil || e.Resolved == 0 || !synthPathIs(t, dst, snap, e.Resolved, want.target) {
			t.Fatalf("rpc.h include %s resolution = %+v", want.rawNorm, e)
		}
	}
	e := synthEdge(snap.Includes(pbID), "protobuf-c/protobuf-c.h")
	if e == nil || e.Resolved == 0 || !synthPathIs(t, dst, snap, e.Resolved, protobufHeader) {
		t.Fatalf("auth.pb-c.h include protobuf-c.h resolution = %+v", e)
	}

	// M1 macro hover expands the generated INIT macro, including the nested
	// PROTOBUF_C_MESSAGE_INIT expansion from protobuf-c.h.
	_, off = synthOffset(t, dst, authStage1, "Auth__Stage1Request req = AUTH__STAGE1_REQUEST__INIT;", 1, "AUTH__STAGE1_REQUEST__INIT")
	h, err = eng.Hover(ctx, analysis.Query{File: stage1ID, Offset: off})
	if err != nil || h == nil {
		t.Fatalf("hover on INIT macro: h=%v err=%v", h, err)
	}
	for _, want := range []string{
		"Expands to:",
		"(&auth__stage1_request__descriptor), 0, NULL",
		"NULL, NULL, 0",
	} {
		if !strings.Contains(h.Markdown, want) {
			t.Fatalf("INIT macro hover missing %q:\n%s", want, h.Markdown)
		}
	}
	if strings.Contains(h.Markdown, "- kind:") {
		t.Fatalf("default macro hover contains metadata:\n%s", h.Markdown)
	}
	// The protobuf-c runtime macro itself also expands when protobuf-c.h is
	// reachable through the generated header's include edge.
	_, off = synthOffset(t, dst, pbHeader, "PROTOBUF_C_MESSAGE_INIT (&auth__stage1_request__descriptor)", 1, "PROTOBUF_C_MESSAGE_INIT")
	h, err = eng.Hover(ctx, analysis.Query{File: pbID, Offset: off})
	if err != nil || h == nil {
		t.Fatalf("hover on PROTOBUF_C_MESSAGE_INIT: h=%v err=%v", h, err)
	}
	if !strings.Contains(h.Markdown, "Expands to:") ||
		!strings.Contains(h.Markdown, "{ (&auth__stage1_request__descriptor), 0, NULL }") {
		t.Fatalf("PROTOBUF_C_MESSAGE_INIT hover did not expand:\n%s", h.Markdown)
	}

	// Negative N-001: code inside #if 0 is marked inactive, not active.
	_, off = synthOffset(t, dst, authStage1, "dead_legacy_auth", 1, "dead_legacy_auth")
	h, err = eng.Hover(ctx, analysis.Query{File: stage1ID, Offset: off, Debug: true})
	if err != nil || h == nil {
		t.Fatalf("debug hover on dead_legacy_auth: h=%v err=%v", h, err)
	}
	if !strings.Contains(h.Markdown, "guard: inactive") {
		t.Fatalf("dead_legacy_auth hover is not marked inactive:\n%s", h.Markdown)
	}
	inactiveCaveat := false
	for _, c := range h.Evidence.Caveats {
		if c == model.CaveatGuardInactive {
			inactiveCaveat = true
			break
		}
	}
	if !inactiveCaveat {
		t.Fatalf("dead_legacy_auth evidence caveats = %v, want guard-inactive", h.Evidence.Caveats)
	}

	// Negative N-002: indirect call through session->handler must not be
	// guessed as a single active target.
	sessionID := synthFileID(t, dst, snap, "src/ac/session.c")
	_, off = synthOffset(t, dst, "src/ac/session.c", "session->handler(session", 1, "handler")
	ans = eng.Implementation(ctx, analysis.Query{File: sessionID, Offset: off})
	if len(ans.Locations) == 1 {
		t.Fatalf("indirect call returned a single guessed target: %+v", ans.Locations)
	}
	if len(ans.Locations) > 1 {
		for _, loc := range ans.Locations {
			if !synthPathIs(t, dst, snap, loc.File, authStage1) {
				t.Fatalf("indirect call candidate outside auth handlers: %+v", loc)
			}
		}
	}
	if len(ans.Locations) == 0 && ans.Evidence.Status == model.StatusOK {
		t.Fatalf("empty indirect call result should be degraded/unknown: %+v", ans)
	}

	// The fixture includes Linux UAPI and glibc headers as designed. Their
	// resolution depends on sysroot integration and is intentionally not
	// asserted here; only the raw include edges are checked.
	if e := synthEdge(snap.Includes(synthFileID(t, dst, snap, "src/auth/auth_policy.c")), "linux/if_ether.h"); e == nil {
		t.Fatal("auth_policy.c is missing <linux/if_ether.h>")
	}
	if e := synthEdge(snap.Includes(synthFileID(t, dst, snap, "src/radius/radius_packet.c")), "arpa/inet.h"); e == nil {
		t.Fatal("radius_packet.c is missing <arpa/inet.h>")
	}
}
