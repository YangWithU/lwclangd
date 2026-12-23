package lsp_test

import (
	"context"
	"testing"
	"time"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
)

// TestReferencesMethodRoundTrip: the references method parses
// ReferenceParams (position + context.includeDeclaration), forwards the
// offset and flag to the service, and maps the result to Location[].
func TestReferencesMethodRoundTrip(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int alpha;\nint beta = alpha;\n")
	fileID, err := h.res.EnsureFile("/w/a.c")
	if err != nil {
		t.Fatal(err)
	}

	var gotReq lsp.ReferencesRequest
	h.svc.references = func(_ context.Context, req lsp.ReferencesRequest) ([]lsp.Location, error) {
		gotReq = req
		return []lsp.Location{
			{File: fileID, Span: model.Span{Start: 10, End: 16}},
			{File: fileID, Span: model.Span{Start: 40, End: 46}},
		}, nil
	}

	resp := h.request(2, protocol.MethodTextDocumentReferences, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 1, "character": 9},
		"context":      map[string]any{"includeDeclaration": true},
	})
	if resp.Error != nil {
		t.Fatalf("references error: %+v", resp.Error)
	}
	if gotReq.IncludeDeclaration != true {
		t.Fatalf("includeDeclaration = %v, want true", gotReq.IncludeDeclaration)
	}
	if gotReq.Offset != 20 { // line 1 starts at byte 11, +9 chars ("beta = al") = 20
		t.Fatalf("offset = %d, want 20", gotReq.Offset)
	}
	var locs protocol.LocationSlice
	decodeResult(t, resp, &locs)
	if len(locs) != 2 {
		t.Fatalf("locations = %+v, want 2", locs)
	}
	if locs[0].URI != lsp.PathToURI("/w/a.c") {
		t.Fatalf("uri = %s", locs[0].URI)
	}
	if locs[0].Range.Start.Line != 0 || locs[0].Range.Start.Character != 10 {
		t.Fatalf("range = %+v", locs[0].Range)
	}
}

// TestReferencesInvalidParams: nil params and invalid URIs are
// invalid-request errors. A missing context object is tolerated with
// includeDeclaration=false (the safe default), matching the server's
// lenient position-params parsing for every method.
func TestReferencesInvalidParams(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	if _, err := h.res.EnsureFile("/w/a.c"); err != nil {
		t.Fatal(err)
	}
	h.svc.references = func(context.Context, lsp.ReferencesRequest) ([]lsp.Location, error) {
		return nil, nil
	}

	h.sendRawRequest(2, protocol.MethodTextDocumentReferences, nil)
	resp := h.nextFrame()
	if resp.Error == nil {
		t.Fatal("nil params accepted")
	}

	h.sendRawRequest(3, protocol.MethodTextDocumentReferences, map[string]any{
		"textDocument": map[string]any{"uri": "not-a-uri"},
		"position":     map[string]any{"line": 0, "character": 0},
		"context":      map[string]any{"includeDeclaration": false},
	})
	resp = h.nextFrame()
	if resp.Error == nil {
		t.Fatal("invalid URI accepted")
	}

	// Missing context: tolerated, includeDeclaration defaults false.
	h.sendRawRequest(4, protocol.MethodTextDocumentReferences, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 0},
	})
	resp = h.nextFrame()
	if resp.Error != nil {
		t.Fatalf("missing context rejected: %+v", resp.Error)
	}
	for _, rec := range h.svc.records() {
		if rec.Method == "References" && rec.Offset == 0 {
			// ensure the tolerated request actually reached the service
			return
		}
	}
	t.Fatal("missing-context request never reached the service")
}

// TestReferencesCancelWhileStreaming: an in-flight references request that the
// client cancels during collection fails with the cancel code and the service
// sees the canceled context (the collection loop checks ctx per page).
func TestReferencesCancelWhileStreaming(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	if _, err := h.res.EnsureFile("/w/a.c"); err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{}, 1)
	ctxSeen := make(chan context.Context, 1)
	canceled := make(chan struct{}, 1)
	h.svc.references = func(ctx context.Context, _ lsp.ReferencesRequest) ([]lsp.Location, error) {
		entered <- struct{}{}
		ctxSeen <- ctx
		<-ctx.Done()
		canceled <- struct{}{}
		return nil, ctx.Err()
	}

	h.sendRawRequest(7, protocol.MethodTextDocumentReferences, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 0},
		"context":      map[string]any{"includeDeclaration": false},
	})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("references did not enter service")
	}
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": 7})
	resp := h.nextFrame()
	if resp.idString() != "7" {
		t.Fatalf("response id = %s, want 7", resp.idString())
	}
	if resp.Error == nil || resp.Error.Code != -32800 {
		t.Fatalf("canceled references = %+v, want -32800", resp.Error)
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("service context was not canceled")
	}
}

// TestReferencesCapabilityAdvertised: initialize reports referencesProvider.
func TestReferencesCapabilityAdvertised(t *testing.T) {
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
	if init.Capabilities.ReferencesProvider == nil {
		t.Fatal("referencesProvider missing from capabilities")
	}
}
