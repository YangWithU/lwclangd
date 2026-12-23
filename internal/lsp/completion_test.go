package lsp_test

import (
	"context"
	"testing"
	"time"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
)

func TestCompletionMethodRoundTrip(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int foobar;\n")
	fileID, err := h.res.EnsureFile("/w/a.c")
	if err != nil {
		t.Fatal(err)
	}
	var gotReq lsp.CompletionRequest
	h.svc.completion = func(_ context.Context, req lsp.CompletionRequest) (*lsp.CompletionList, error) {
		gotReq = req
		return &lsp.CompletionList{
			IsIncomplete: true,
			Items: []lsp.CompletionItem{
				{Label: "foobar", Kind: model.SymbolVariable, Detail: "int foobar"},
				{Label: "foo", Kind: model.SymbolFunction, InsertText: "foo("},
				{Label: "foo.h", IsFile: true, Detail: "/w/foo.h"},
				{Label: "MACRO", Kind: model.SymbolMacro, IsMacro: true, InsertText: "MACRO("},
			},
		}, nil
	}

	resp := h.request(2, protocol.MethodTextDocumentCompletion, docPos("/w/a.c", 0, 3))
	if resp.Error != nil {
		t.Fatalf("completion error: %+v", resp.Error)
	}
	if gotReq.File != fileID || gotReq.Offset != 3 {
		t.Fatalf("request = %+v, want file %d offset 3", gotReq, fileID)
	}
	var list protocol.CompletionList
	decodeResult(t, resp, &list)
	if !list.IsIncomplete {
		t.Fatal("isIncomplete = false, want true")
	}
	if len(list.Items) != 4 {
		t.Fatalf("items = %d, want 4", len(list.Items))
	}
	if list.Items[0].Label != "foobar" || list.Items[0].Kind != protocol.CompletionItemKindVariable {
		t.Errorf("item 0 = %+v", list.Items[0])
	}
	if detail, ok := list.Items[0].Detail.Get(); !ok || detail != "int foobar" {
		t.Errorf("item 0 detail = %q, %v", detail, ok)
	}
	if list.Items[1].Kind != protocol.CompletionItemKindFunction {
		t.Errorf("item 1 kind = %d", list.Items[1].Kind)
	}
	if ins, ok := list.Items[1].InsertText.Get(); !ok || ins != "foo(" {
		t.Errorf("item 1 insertText = %q, %v", ins, ok)
	}
	if list.Items[2].Kind != protocol.CompletionItemKindFile {
		t.Errorf("item 2 kind = %d", list.Items[2].Kind)
	}
	if list.Items[3].Kind != protocol.CompletionItemKindFunction {
		t.Errorf("macro kind = %d, want function", list.Items[3].Kind)
	}
}

func TestSignatureHelpMethodRoundTrip(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "void f(int a, int b);\n")
	fileID, err := h.res.EnsureFile("/w/a.c")
	if err != nil {
		t.Fatal(err)
	}
	var gotReq lsp.SignatureHelpRequest
	h.svc.signatureHelp = func(_ context.Context, req lsp.SignatureHelpRequest) (*lsp.SignatureHelp, error) {
		gotReq = req
		return &lsp.SignatureHelp{
			Signatures: []lsp.SignatureInformation{
				{Label: "void f(int a, int b)", Parameters: []lsp.ParameterInformation{{Label: "int"}, {Label: "int"}}},
			},
			ActiveParameter: 1,
		}, nil
	}
	resp := h.request(2, protocol.MethodTextDocumentSignatureHelp, docPos("/w/a.c", 0, 10))
	if resp.Error != nil {
		t.Fatalf("signatureHelp error: %+v", resp.Error)
	}
	if gotReq.File != fileID {
		t.Fatalf("request file = %d, want %d", gotReq.File, fileID)
	}
	var sh protocol.SignatureHelp
	decodeResult(t, resp, &sh)
	if len(sh.Signatures) != 1 || sh.Signatures[0].Label != "void f(int a, int b)" {
		t.Fatalf("signatures = %+v", sh.Signatures)
	}
	if active, ok := sh.ActiveParameter.Get(); !ok || active != 1 {
		t.Errorf("activeParameter = %d, %v", active, ok)
	}
	if len(sh.Signatures[0].Parameters) != 2 {
		t.Errorf("parameters = %d, want 2", len(sh.Signatures[0].Parameters))
	}
}

func TestSignatureHelpEmptyResultIsNull(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;\n")
	h.svc.signatureHelp = func(context.Context, lsp.SignatureHelpRequest) (*lsp.SignatureHelp, error) {
		return &lsp.SignatureHelp{}, nil
	}
	resp := h.request(2, protocol.MethodTextDocumentSignatureHelp, docPos("/w/a.c", 0, 3))
	if resp.Error != nil {
		t.Fatalf("signatureHelp error: %+v", resp.Error)
	}
	if string(resp.Result) != "null" {
		t.Fatalf("empty signatureHelp result = %s, want null", resp.Result)
	}
}

func TestCompletionCancel(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	if _, err := h.res.EnsureFile("/w/a.c"); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	h.svc.completion = func(ctx context.Context, _ lsp.CompletionRequest) (*lsp.CompletionList, error) {
		entered <- struct{}{}
		<-ctx.Done()
		canceled <- struct{}{}
		return nil, ctx.Err()
	}
	h.sendRawRequest(7, protocol.MethodTextDocumentCompletion, docPos("/w/a.c", 0, 0))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("completion did not enter service")
	}
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": 7})
	resp := h.nextFrame()
	if resp.idString() != "7" {
		t.Fatalf("response id = %s, want 7", resp.idString())
	}
	if resp.Error == nil || resp.Error.Code != -32800 {
		t.Fatalf("canceled completion = %+v, want -32800", resp.Error)
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("service context was not canceled")
	}
}

func TestCompletionCapabilityAdvertised(t *testing.T) {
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
	if init.Capabilities.CompletionProvider == nil {
		t.Fatal("completionProvider missing from capabilities")
	}
	if len(init.Capabilities.CompletionProvider.TriggerCharacters) == 0 {
		t.Fatal("completion trigger characters missing")
	}
	if init.Capabilities.SignatureHelpProvider == nil {
		t.Fatal("signatureHelpProvider missing from capabilities")
	}
	if len(init.Capabilities.SignatureHelpProvider.TriggerCharacters) == 0 {
		t.Fatal("signature help trigger characters missing")
	}
}
