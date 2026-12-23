package lsp_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
)

func TestStatusReturnsFakeValues(t *testing.T) {
	h := newHarness(t)
	h.svc.status = func(ctx context.Context) (lsp.Status, error) {
		return lsp.Status{
			Ready:        true,
			Indexing:     false,
			IndexedFiles: 7,
			TotalFiles:   10,
			Generation:   42,
		}, nil
	}
	h.initializeAndOpen("/w/a.c", "int x;")
	resp := h.request(2, lsp.MethodStatus, nil)
	if resp.Error != nil {
		t.Fatalf("status error: %+v", resp.Error)
	}
	var st lsp.Status
	if err := json.Unmarshal(resp.Result, &st); err != nil {
		t.Fatalf("decode status result %s: %v", resp.Result, err)
	}
	want := lsp.Status{Ready: true, IndexedFiles: 7, TotalFiles: 10, Generation: 42}
	if st != want {
		t.Fatalf("status = %+v, want %+v", st, want)
	}
	if h.svc.count("Status") != 1 {
		t.Fatalf("status service calls = %d, want 1", h.svc.count("Status"))
	}
}

func TestStatusBeforeInitialize(t *testing.T) {
	h := newHarness(t)
	resp := h.request(1, lsp.MethodStatus, nil)
	if resp.Error == nil || resp.Error.Code != -32002 {
		t.Fatalf("status before initialize: %+v, want -32002", resp.Error)
	}
	if got := h.svc.count("Status"); got != 0 {
		t.Fatalf("service called %d times before initialize, want 0", got)
	}
}

func TestStatusAfterShutdown(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	h.sendRawRequest(2, protocol.MethodShutdown, nil)
	shutdown := h.nextFrame()
	if shutdown.idString() != "2" || shutdown.Error != nil {
		t.Fatalf("shutdown: %+v", shutdown)
	}
	resp := h.request(3, lsp.MethodStatus, nil)
	if resp.Error == nil || resp.Error.Code != -32600 {
		t.Fatalf("status after shutdown: %+v, want -32600", resp.Error)
	}
}

// TestStatusUsesFastSlot verifies that status is dispatched on the fast pool:
// with all four heavy slots blocked, a status request still completes.
func TestStatusUsesFastSlot(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	entered := make(chan struct{}, 8)
	releases := []chan struct{}{
		make(chan struct{}), make(chan struct{}),
		make(chan struct{}), make(chan struct{}),
	}
	var seq atomic.Int32
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		idx := int(seq.Add(1))
		entered <- struct{}{}
		select {
		case <-releases[idx-1]:
			return []lsp.Location{}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	for i := 0; i < 4; i++ {
		h.sendRawRequest(10+i, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	}
	for i := 0; i < 4; i++ {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for service entry")
		}
	}
	resp := h.request(20, lsp.MethodStatus, nil)
	if resp.Error != nil {
		t.Fatalf("status while heavy slots saturated: %+v", resp.Error)
	}
	var st lsp.Status
	if err := json.Unmarshal(resp.Result, &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	for _, ch := range releases {
		close(ch)
	}
	collectResponses(t, h, 4)
}
