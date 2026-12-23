package lsp_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
)

// TestPrepareRenameMethodRoundTrip: textDocument/prepareRename parses the
// position, forwards the byte offset, and maps the placeholder (name + range)
// back to UTF-16 coordinates.
func TestPrepareRenameMethodRoundTrip(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int alpha;\n")
	fileID, err := h.res.EnsureFile("/w/a.c")
	if err != nil {
		t.Fatal(err)
	}

	var gotReq lsp.PrepareRenameRequest
	h.svc.prepareRename = func(_ context.Context, req lsp.PrepareRenameRequest) (*lsp.PrepareRenameResult, error) {
		gotReq = req
		return &lsp.PrepareRenameResult{OK: true, Placeholder: "alpha", Span: model.Span{Start: 4, End: 9}}, nil
	}

	resp := h.request(2, protocol.MethodTextDocumentPrepareRename, docPos("/w/a.c", 0, 5))
	if resp.Error != nil {
		t.Fatalf("prepareRename error: %+v", resp.Error)
	}
	if gotReq.File != fileID || gotReq.Offset != 5 {
		t.Fatalf("prepare request = %+v, want file %d offset 5", gotReq, fileID)
	}
	var placeholder protocol.PrepareRenamePlaceholder
	decodeResult(t, resp, &placeholder)
	if placeholder.Placeholder != "alpha" {
		t.Fatalf("placeholder = %q, want alpha", placeholder.Placeholder)
	}
	if placeholder.Range.Start.Line != 0 || placeholder.Range.Start.Character != 4 ||
		placeholder.Range.End.Line != 0 || placeholder.Range.End.Character != 9 {
		t.Fatalf("placeholder range = %+v, want 0:4..0:9", placeholder.Range)
	}
}

// TestRenameWorkspaceEditRoundTrip: textDocument/rename forwards the new name
// and maps per-file edits into a WorkspaceEdit. Edits within one file are
// emitted in descending span order (design A.5) so a client applying them
// sequentially never invalidates a later range.
func TestRenameWorkspaceEditRoundTrip(t *testing.T) {
	h := newHarness(t)
	aContent := "int alpha;\nint use_alpha(void) { return alpha; }\n"
	bContent := "#include \"a.c\"\nint beta = alpha;\n"
	aID := h.initializeAndOpen("/w/a.c", aContent)
	bID, err := h.res.EnsureFile("/w/b.c")
	if err != nil {
		t.Fatal(err)
	}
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
	if aDeclStart < 0 || aUseStart <= aDeclStart || bUseStart < 0 {
		t.Fatal("fixture names not found")
	}

	var gotReq lsp.RenameRequest
	h.svc.rename = func(_ context.Context, req lsp.RenameRequest) (*lsp.RenamePlan, error) {
		gotReq = req
		// Deliberately ascending within each file: the transport must order
		// them descending before replying.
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

	resp := h.request(2, protocol.MethodTextDocumentRename, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 5},
		"newName":      "omega",
	})
	if resp.Error != nil {
		t.Fatalf("rename error: %+v", resp.Error)
	}
	if gotReq.File != aID || gotReq.Offset != 5 || gotReq.NewName != "omega" {
		t.Fatalf("rename request = %+v, want file %d offset 5 newName omega", gotReq, aID)
	}

	var edit protocol.WorkspaceEdit
	decodeResult(t, resp, &edit)
	aEdits := edit.Changes[lsp.PathToURI("/w/a.c")]
	bEdits := edit.Changes[lsp.PathToURI("/w/b.c")]
	if len(aEdits) != 2 || len(bEdits) != 1 {
		t.Fatalf("workspace edit changes = %+v, want 2 edits in a.c and 1 in b.c", edit.Changes)
	}
	if aEdits[0].Range.Start.Line != 1 || aEdits[1].Range.Start.Line != 0 {
		t.Fatalf("a.c edits not in descending span order: %+v", aEdits)
	}
	for _, edits := range [][]protocol.TextEdit{aEdits, bEdits} {
		for _, edit := range edits {
			if edit.NewText != "omega" {
				t.Fatalf("edit text = %q, want omega", edit.NewText)
			}
		}
	}
}

// TestRenameInvalidParams: nil params, invalid URIs, and a missing newName are
// invalid-request errors and never reach the service.
func TestRenameInvalidParams(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	if _, err := h.res.EnsureFile("/w/a.c"); err != nil {
		t.Fatal(err)
	}
	h.svc.rename = func(context.Context, lsp.RenameRequest) (*lsp.RenamePlan, error) {
		return nil, nil
	}
	h.svc.prepareRename = func(context.Context, lsp.PrepareRenameRequest) (*lsp.PrepareRenameResult, error) {
		return nil, nil
	}

	bad := []struct {
		method string
		params any
	}{
		{protocol.MethodTextDocumentRename, nil},
		{protocol.MethodTextDocumentRename, map[string]any{
			"textDocument": map[string]any{"uri": "not-a-uri"},
			"position":     map[string]any{"line": 0, "character": 0},
			"newName":      "omega",
		}},
		{protocol.MethodTextDocumentRename, map[string]any{
			"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
			"position":     map[string]any{"line": 0, "character": 0},
		}},
		{protocol.MethodTextDocumentPrepareRename, nil},
		{protocol.MethodTextDocumentPrepareRename, map[string]any{
			"textDocument": map[string]any{"uri": "not-a-uri"},
			"position":     map[string]any{"line": 0, "character": 0},
		}},
	}
	for i, tc := range bad {
		h.sendRawRequest(20+i, tc.method, tc.params)
		resp := h.nextFrame()
		if resp.Error == nil {
			t.Fatalf("%s: malformed params accepted", tc.method)
		}
		if resp.Error.Code != -32602 {
			t.Fatalf("%s: error code = %d, want -32602", tc.method, resp.Error.Code)
		}
	}
	if h.svc.count("Rename") != 0 || h.svc.count("PrepareRename") != 0 {
		t.Fatalf("invalid params reached service: %v", h.svc.order())
	}
}

// TestRenameCancel: an in-flight rename canceled by the client fails with the
// cancel code and the service observes the canceled context.
func TestRenameCancel(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	if _, err := h.res.EnsureFile("/w/a.c"); err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	h.svc.rename = func(ctx context.Context, _ lsp.RenameRequest) (*lsp.RenamePlan, error) {
		entered <- struct{}{}
		<-ctx.Done()
		canceled <- struct{}{}
		return nil, ctx.Err()
	}

	h.sendRawRequest(7, protocol.MethodTextDocumentRename, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 0},
		"newName":      "omega",
	})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("rename did not enter service")
	}
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": 7})
	resp := h.nextFrame()
	if resp.idString() != "7" {
		t.Fatalf("response id = %s, want 7", resp.idString())
	}
	if resp.Error == nil || resp.Error.Code != -32800 {
		t.Fatalf("canceled rename = %+v, want -32800", resp.Error)
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("service context was not canceled")
	}
}

// TestRenameCapabilityAdvertised: initialize reports renameProvider with
// prepareProvider enabled.
func TestRenameCapabilityAdvertised(t *testing.T) {
	h := newHarness(t)
	resp := h.request(1, protocol.MethodInitialize, map[string]any{
		"rootUri":      nil,
		"capabilities": map[string]any{},
	})
	if resp.Error != nil {
		t.Fatalf("initialize: %+v", resp.Error)
	}
	var init protocol.InitializeResult
	if err := protocol.Unmarshal(resp.Result, &init); err != nil {
		t.Fatalf("decode initialize: %v", err)
	}
	opts, ok := init.Capabilities.RenameProvider.(*protocol.RenameOptions)
	if !ok || opts == nil {
		t.Fatalf("renameProvider = %#v, want RenameOptions", init.Capabilities.RenameProvider)
	}
	if opts.PrepareProvider == nil || !*opts.PrepareProvider {
		t.Fatalf("prepareProvider = %v, want true", opts.PrepareProvider)
	}
}

// TestRenameFailClosedRefusal: a fail-closed refusal surfaces the reason code
// to the client instead of an opaque internal error (design A.3).
func TestRenameFailClosedRefusal(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int alpha;\n")
	h.svc.rename = func(context.Context, lsp.RenameRequest) (*lsp.RenamePlan, error) {
		return nil, fmt.Errorf("rename refused [macro-paste]: /w/a.c (offset 4..9): macro-paste: %w", model.ErrInvalid)
	}
	h.svc.prepareRename = func(context.Context, lsp.PrepareRenameRequest) (*lsp.PrepareRenameResult, error) {
		return nil, fmt.Errorf("prepare rename refused [macro-paste]: target cannot be renamed: %w", model.ErrInvalid)
	}

	resp := h.request(2, protocol.MethodTextDocumentRename, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 1},
		"newName":      "omega",
	})
	if resp.Error == nil || resp.Error.Code != -32803 {
		t.Fatalf("rename refusal = %+v, want -32803", resp.Error)
	}
	if !strings.Contains(resp.Error.Message, "macro-paste") {
		t.Fatalf("refusal message missing reason code: %q", resp.Error.Message)
	}

	prep := h.request(3, protocol.MethodTextDocumentPrepareRename, docPos("/w/a.c", 0, 1))
	if prep.Error == nil || prep.Error.Code != -32803 {
		t.Fatalf("prepare refusal = %+v, want -32803", prep.Error)
	}
	if !strings.Contains(prep.Error.Message, "macro-paste") {
		t.Fatalf("prepare refusal message missing reason code: %q", prep.Error.Message)
	}
}
