package analysis

import (
	"context"
	"crypto/sha256"
	"strings"
	"testing"

	"lwclangd/internal/extract"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
)

// Guard-exclusive definitions must resolve to the active branch after
// extraction, so hover on the use site shows that branch's body and expansion
// instead of "Expands to: unavailable (zero-parameter opaque ...)".
func TestHoverGuardExclusiveMacroUsesActiveDefinition(t *testing.T) {
	const src = `#ifdef __linux__
#define AC_RPC_SOCKET_PATH "/run/acd/rpc.sock"
#else
#define AC_RPC_SOCKET_PATH "/tmp/acd-rpc.sock"
#endif
const char *sock = AC_RPC_SOCKET_PATH;
`
	rt := gotree.New(parse.Config{})
	defer rt.Close()
	tree, err := rt.Parse(context.Background(), model.LangC, []byte(src))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	file := model.ComputeFileID("guard_macro.c")
	facts, err := extract.New(rt, extract.WithDefines([]extract.CondDefine{
		{Name: "__linux__", Body: "1"},
	})).Extract(context.Background(), tree, extract.Meta{
		File:        file,
		Path:        "guard_macro.c",
		Lang:        model.LangC,
		ContentHash: sha256.Sum256([]byte(src)),
	})
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	f := newTestFacts().addFile(facts).addContent(file, src)
	for i := range facts.Occurrences {
		occ := facts.Occurrences[i]
		if occ.Kind == model.OccurrenceCall {
			continue
		}
		expr := Expr{Kind: ExprIdent, Name: occ.Name, Span: occ.Span}
		if occ.Kind == model.OccurrenceType {
			expr.Kind = ExprType
		}
		f.addExpr(file, occ.Span.Start, expr)
		kind := OccurrenceIdent
		switch occ.Kind {
		case model.OccurrenceType:
			kind = OccurrenceType
		case model.OccurrenceMacro:
			kind = OccurrenceMacro
		case model.OccurrenceMember:
			kind = OccurrenceMember
		}
		f.addOcc(file, Occurrence{
			Span: occ.Span, Name: occ.Name, Kind: kind, NS: occ.NS, Write: occ.Write,
		})
	}
	off := strings.LastIndex(src, "AC_RPC_SOCKET_PATH")
	if off < 0 {
		t.Fatal("missing AC_RPC_SOCKET_PATH use")
	}
	e := newEngine(f)
	md := hoverMarkdown(t, e, file, uint32(off), false)
	if !strings.Contains(md, `#define AC_RPC_SOCKET_PATH "/run/acd/rpc.sock"`) {
		t.Fatalf("hover missing active definition:\n%s", md)
	}
	if !strings.Contains(md, "Expands to:\n```c\n\"/run/acd/rpc.sock\"\n```\n") {
		t.Fatalf("hover missing active expansion:\n%s", md)
	}
	if strings.Contains(md, "unavailable") || strings.Contains(md, "/tmp/acd-rpc.sock") {
		t.Fatalf("hover picked inactive/opaque branch:\n%s", md)
	}
}
