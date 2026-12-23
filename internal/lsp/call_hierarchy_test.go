package lsp_test

import (
	"context"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
)

func callItem(path uri.URI, line, selChar uint32) protocol.CallHierarchyItem {
	return protocol.CallHierarchyItem{
		Name: "foo",
		Kind: protocol.SymbolKindFunction,
		URI:  path,
		Range: protocol.Range{
			Start: protocol.Position{Line: line, Character: 0},
			End:   protocol.Position{Line: line + 1, Character: 0},
		},
		SelectionRange: protocol.Range{
			Start: protocol.Position{Line: line, Character: selChar},
			End:   protocol.Position{Line: line, Character: selChar + 3},
		},
	}
}

// TestCallHierarchyPrepareRoundTrip: prepareCallHierarchy parses the position,
// forwards the byte offset to the service, and maps the item (URI, range,
// selectionRange, detail, kind) back to the protocol shape.
func TestCallHierarchyPrepareRoundTrip(t *testing.T) {
	h := newHarness(t)
	fileID := h.initializeAndOpen("/w/a.c", "int foo(void) { return 0; }\n")

	var gotReq lsp.CallHierarchyRequest
	h.svc.prepareCalls = func(_ context.Context, req lsp.CallHierarchyRequest) ([]lsp.CallHierarchyItem, error) {
		gotReq = req
		return []lsp.CallHierarchyItem{{
			Name:          "foo",
			Kind:          model.SymbolFunction,
			File:          fileID,
			Span:          model.Span{Start: 0, End: 24},
			SelectionSpan: model.Span{Start: 4, End: 7},
			Detail:        "a.c::foo · recursive",
		}}, nil
	}

	resp := h.request(2, protocol.MethodTextDocumentPrepareCallHierarchy, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 5},
	})
	if resp.Error != nil {
		t.Fatalf("prepareCallHierarchy error: %+v", resp.Error)
	}
	if gotReq.File != fileID || gotReq.Offset != 5 {
		t.Fatalf("service request = %+v, want file %d offset 5", gotReq, fileID)
	}
	var items []protocol.CallHierarchyItem
	decodeResult(t, resp, &items)
	if len(items) != 1 {
		t.Fatalf("items = %+v, want 1", items)
	}
	item := items[0]
	if item.Name != "foo" || item.Kind != protocol.SymbolKindFunction {
		t.Fatalf("item = %+v", item)
	}
	if item.URI != lsp.PathToURI("/w/a.c") {
		t.Fatalf("uri = %s", item.URI)
	}
	if item.Detail == nil || *item.Detail != "a.c::foo · recursive" {
		t.Fatalf("detail = %v", item.Detail)
	}
	if item.Range.Start.Line != 0 || item.Range.Start.Character != 0 {
		t.Fatalf("range = %+v", item.Range)
	}
	if item.SelectionRange.Start.Character != 4 || item.SelectionRange.End.Character != 7 {
		t.Fatalf("selectionRange = %+v", item.SelectionRange)
	}
}

// TestCallHierarchyPrepareNullResult: no item at the cursor is LSP null, not
// an empty or fabricated item.
func TestCallHierarchyPrepareNullResult(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int foo(void) { return 0; }\n")
	h.svc.prepareCalls = func(context.Context, lsp.CallHierarchyRequest) ([]lsp.CallHierarchyItem, error) {
		return nil, nil
	}
	resp := h.request(2, protocol.MethodTextDocumentPrepareCallHierarchy, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 0},
	})
	if resp.Error != nil {
		t.Fatalf("prepare error: %+v", resp.Error)
	}
	if string(resp.Result) != "null" {
		t.Fatalf("result = %s, want null", resp.Result)
	}
}

// TestCallHierarchyOutgoingRoundTrip: the item is re-resolved from its URI
// and selectionRange start, and the service's call spans map to ranges
// relative to the queried caller.
func TestCallHierarchyOutgoingRoundTrip(t *testing.T) {
	h := newHarness(t)
	fileID := h.initializeAndOpen("/w/a.c", "int foo(void) { bar(); return 0; }\n")

	var gotReq lsp.CallHierarchyRequest
	h.svc.outgoingCalls = func(_ context.Context, req lsp.CallHierarchyRequest) ([]lsp.CallHierarchyOutgoingCall, error) {
		gotReq = req
		return []lsp.CallHierarchyOutgoingCall{{
			To: lsp.CallHierarchyItem{
				Name:          "bar",
				Kind:          model.SymbolFunction,
				File:          fileID,
				Span:          model.Span{Start: 25, End: 28},
				SelectionSpan: model.Span{Start: 25, End: 28},
				Detail:        "a.c::bar",
			},
			FromFile:   fileID,
			FromRanges: []model.Span{{Start: 25, End: 30}},
		}}, nil
	}

	item := callItem(lsp.PathToURI("/w/a.c"), 0, 4)
	resp := h.request(2, protocol.MethodCallHierarchyOutgoingCalls, map[string]any{"item": item})
	if resp.Error != nil {
		t.Fatalf("outgoingCalls error: %+v", resp.Error)
	}
	if gotReq.File != fileID || gotReq.Offset != 4 {
		t.Fatalf("service request = %+v, want file %d offset 4", gotReq, fileID)
	}
	var calls []protocol.CallHierarchyOutgoingCall
	decodeResult(t, resp, &calls)
	if len(calls) != 1 {
		t.Fatalf("outgoing calls = %+v, want 1", calls)
	}
	if calls[0].To.Name != "bar" {
		t.Fatalf("to item = %+v", calls[0].To)
	}
	if len(calls[0].FromRanges) != 1 {
		t.Fatalf("from ranges = %+v", calls[0].FromRanges)
	}
	rng := calls[0].FromRanges[0]
	if rng.Start.Line != 0 || rng.Start.Character != 25 || rng.End.Character != 30 {
		t.Fatalf("from range = %+v", rng)
	}
}

// TestCallHierarchyInvalidParams: nil params, malformed URIs and call items
// without a URI are invalid-request errors.
func TestCallHierarchyInvalidParams(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int foo(void) { return 0; }\n")

	h.sendRawRequest(2, protocol.MethodTextDocumentPrepareCallHierarchy, nil)
	if resp := h.nextFrame(); resp.Error == nil {
		t.Fatal("nil prepare params accepted")
	}

	h.sendRawRequest(3, protocol.MethodTextDocumentPrepareCallHierarchy, map[string]any{
		"textDocument": map[string]any{"uri": "not-a-uri"},
		"position":     map[string]any{"line": 0, "character": 0},
	})
	if resp := h.nextFrame(); resp.Error == nil {
		t.Fatal("invalid prepare URI accepted")
	}

	h.sendRawRequest(4, protocol.MethodCallHierarchyOutgoingCalls, nil)
	if resp := h.nextFrame(); resp.Error == nil {
		t.Fatal("nil outgoing params accepted")
	}

	h.sendRawRequest(5, protocol.MethodCallHierarchyIncomingCalls, map[string]any{})
	if resp := h.nextFrame(); resp.Error == nil {
		t.Fatal("incoming params missing item accepted")
	}

	bad := callItem(lsp.PathToURI("/w/a.c"), 0, 4)
	bad.URI = "not-a-uri"
	h.sendRawRequest(6, protocol.MethodCallHierarchyOutgoingCalls, map[string]any{"item": bad})
	if resp := h.nextFrame(); resp.Error == nil {
		t.Fatal("invalid item URI accepted")
	}
}

// TestCallHierarchyCapabilityAdvertised: initialize reports
// callHierarchyProvider.
func TestCallHierarchyCapabilityAdvertised(t *testing.T) {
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
	if init.Capabilities.CallHierarchyProvider == nil {
		t.Fatal("callHierarchyProvider missing from capabilities")
	}
}
