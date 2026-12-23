package lsp_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
	"lwclangd/internal/testkit"
)

// TestGoldenRenameTranscript records the wire transcript of a rename session:
// initialize, didOpen two files, a successful prepareRename, a multi-file
// rename WorkspaceEdit (descending edits per file), a fail-closed refusal,
// and shutdown/exit.
func TestGoldenRenameTranscript(t *testing.T) {
	h := newHarness(t, lsp.WithServerInfo("lwclangd", "test-version"))
	aID, err := h.res.EnsureFile("/w/a.c")
	if err != nil {
		t.Fatal(err)
	}
	bID, err := h.res.EnsureFile("/w/b.c")
	if err != nil {
		t.Fatal(err)
	}
	aContent := "int alpha;\nint use_alpha(void) { return alpha; }\n"
	bContent := "#include \"a.c\"\nint beta = alpha;\n"

	var frames [][]byte
	initResp := h.request(1, protocol.MethodInitialize, map[string]any{
		"rootUri":      nil,
		"capabilities": map[string]any{},
	})
	if initResp.Error != nil {
		t.Fatalf("initialize: %+v", initResp.Error)
	}
	frames = append(frames, initResp.Raw)
	h.sendNotification(protocol.MethodInitialized, map[string]any{})
	h.sendNotification(protocol.MethodTextDocumentDidOpen, map[string]any{
		"textDocument": map[string]any{
			"uri":        string(lsp.PathToURI("/w/a.c")),
			"languageId": "c",
			"version":    1,
			"text":       aContent,
		},
	})
	h.sendNotification(protocol.MethodTextDocumentDidOpen, map[string]any{
		"textDocument": map[string]any{
			"uri":        string(lsp.PathToURI("/w/b.c")),
			"languageId": "c",
			"version":    1,
			"text":       bContent,
		},
	})

	aDeclStart := strings.Index(aContent, "alpha")
	aUseStart := strings.LastIndex(aContent, "alpha")
	bUseStart := strings.Index(bContent, "alpha")
	h.svc.prepareRename = func(context.Context, lsp.PrepareRenameRequest) (*lsp.PrepareRenameResult, error) {
		return &lsp.PrepareRenameResult{OK: true, Placeholder: "alpha", Span: model.Span{Start: 4, End: 9}}, nil
	}
	h.svc.rename = func(_ context.Context, req lsp.RenameRequest) (*lsp.RenamePlan, error) {
		if req.NewName == "bad" {
			return nil, fmt.Errorf("rename refused [macro-paste]: /w/a.c (offset 4..9): macro-paste: %w", model.ErrInvalid)
		}
		return &lsp.RenamePlan{
			Placeholder: "alpha",
			Files: []lsp.DocumentEdits{
				{File: aID, Open: true, Version: 1, Edits: []lsp.TextEdit{
					{Span: modelSpanAt(aDeclStart, aDeclStart+5), NewText: "omega"},
					{Span: modelSpanAt(aUseStart, aUseStart+5), NewText: "omega"},
				}},
				{File: bID, Open: true, Version: 1, Edits: []lsp.TextEdit{
					{Span: modelSpanAt(bUseStart, bUseStart+5), NewText: "omega"},
				}},
			},
		}, nil
	}

	prepareResp := h.request(2, protocol.MethodTextDocumentPrepareRename, docPos("/w/a.c", 0, 5))
	frames = append(frames, prepareResp.Raw)
	renameResp := h.request(3, protocol.MethodTextDocumentRename, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 5},
		"newName":      "omega",
	})
	frames = append(frames, renameResp.Raw)
	refusalResp := h.request(4, protocol.MethodTextDocumentRename, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 5},
		"newName":      "bad",
	})
	frames = append(frames, refusalResp.Raw)

	shutdownResp := h.request(5, protocol.MethodShutdown, nil)
	frames = append(frames, shutdownResp.Raw)
	h.sendNotification(protocol.MethodExit, nil)
	res := h.waitServe()
	if res.code != lsp.ExitSuccess || res.err != nil {
		t.Fatalf("serve result = %+v", res)
	}

	var b strings.Builder
	for i, raw := range frames {
		if i > 0 {
			b.WriteString("\n")
		}
		b.Write(normalizeFrame(t, raw))
	}
	testkit.CompareGolden(t, filepath.Join("testdata", "rename_transcript.golden"), []byte(b.String()), *update)
}
