//go:build !race

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lwclangd/internal/analysis"
	"lwclangd/internal/model"
)

// TestCallArgumentQueryOffsets verifies end to end that symbols inside call
// arguments (nested macro calls, member expressions and plain identifiers)
// can be hovered and navigated to, rather than falling back to the enclosing
// call expression.
func TestCallArgumentQueryOffsets(t *testing.T) {
	dst, snap, eng := newSynthTestEnv(t)
	ctx := context.Background()
	fileID := func(rel string) model.FileID {
		id, ok := snap.FileByPath(filepath.Join(dst, filepath.FromSlash(rel)))
		if !ok {
			t.Fatalf("file %s not indexed", rel)
		}
		return id
	}
	offsetOf := func(rel, needle string, delta int) uint32 {
		b, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		idx := strings.Index(string(b), needle)
		if idx < 0 {
			t.Fatalf("%s: %q not found", rel, needle)
		}
		return uint32(idx + delta)
	}

	// Hover and definition on the inner macro of a nested call argument.
	authRel := "src/auth/auth_stage1.c"
	authID := fileID(authRel)
	catOff := offsetOf(authRel, "AC_CAT(auth_, local)", 0)
	h, err := eng.Hover(ctx, analysis.Query{File: authID, Offset: catOff})
	if err != nil || h == nil {
		t.Fatalf("hover AC_CAT: %v", err)
	}
	if !strings.Contains(h.Markdown, "auth_local") {
		t.Fatalf("hover AC_CAT = %q, want expansion auth_local", h.Markdown)
	}
	ans := eng.Definition(ctx, analysis.Query{File: authID, Offset: catOff})
	if len(ans.Locations) == 0 {
		t.Fatalf("definition AC_CAT: no locations (%s)", ans.Message)
	}
	if got := filepath.Base(ans.Locations[0].Path); got != "ac_log.h" {
		t.Fatalf("definition AC_CAT path = %q, want ac_log.h", ans.Locations[0].Path)
	}

	// A plain identifier and a member expression inside call arguments.
	rpcRel := "src/rpc/rpc_client.c"
	rpcID := fileID(rpcRel)
	cbOff := offsetOf(rpcRel, "uv_pipe_connect(connect, pipe, AC_RPC_SOCKET_PATH, rpc_client_on_connect", len("uv_pipe_connect(connect, pipe, AC_RPC_SOCKET_PATH, "))
	h, err = eng.Hover(ctx, analysis.Query{File: rpcID, Offset: cbOff})
	if err != nil || h == nil {
		t.Fatalf("hover callback arg: %v", err)
	}
	if !strings.Contains(h.Markdown, "rpc_client_on_connect") {
		t.Fatalf("hover callback arg = %q, want rpc_client_on_connect", h.Markdown)
	}
	ans = eng.Definition(ctx, analysis.Query{File: rpcID, Offset: cbOff})
	if len(ans.Locations) == 0 {
		t.Fatalf("definition callback arg: no locations (%s)", ans.Message)
	}

	memberOff := offsetOf(authRel, "session->mode)(session", len("session->"))
	h, err = eng.Hover(ctx, analysis.Query{File: authID, Offset: memberOff})
	if err != nil || h == nil {
		t.Fatalf("hover member arg: %v", err)
	}
	if !strings.Contains(h.Markdown, "mode") {
		t.Fatalf("hover member arg = %q, want mode", h.Markdown)
	}
}
