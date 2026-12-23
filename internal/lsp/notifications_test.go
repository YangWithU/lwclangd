package lsp_test

import (
	"context"
	"testing"
	"time"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
)

func TestNotificationOrderingDidOpenBeforeRequest(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	h.sendNotification(protocol.MethodTextDocumentDidOpen, map[string]any{
		"textDocument": map[string]any{
			"uri":        string(lsp.PathToURI("/w/n.c")),
			"languageId": "c",
			"version":    1,
			"text":       "int x;",
		},
	})
	resp := h.request(2, protocol.MethodTextDocumentDefinition, docPos("/w/n.c", 0, 4))
	if resp.Error != nil {
		t.Fatalf("definition: %+v", resp.Error)
	}
	order := h.svc.order()
	if len(order) != 2 || order[0] != "DidOpen" || order[1] != "Definition" {
		t.Fatalf("call order = %v, want [DidOpen Definition]", order)
	}
	recs := h.svc.records()
	if recs[0].Text != "int x;" || !recs[0].HasText {
		t.Fatalf("DidOpen text = %q has=%v", recs[0].Text, recs[0].HasText)
	}
	if recs[1].Offset != 4 {
		t.Fatalf("definition offset = %d, want 4", recs[1].Offset)
	}
}

func TestDidChangeFullSyncUpdatesText(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/c.c", "int a;")
	h.sendNotification(protocol.MethodTextDocumentDidChange, map[string]any{
		"textDocument":   map[string]any{"uri": string(lsp.PathToURI("/w/c.c")), "version": 2},
		"contentChanges": []any{map[string]any{"text": "int éé;"}},
	})
	resp := h.request(2, protocol.MethodTextDocumentDefinition, docPos("/w/c.c", 0, 5))
	if resp.Error != nil {
		t.Fatalf("definition: %+v", resp.Error)
	}
	recs := h.svc.records()
	if len(recs) != 3 || recs[0].Method != "DidOpen" || recs[1].Method != "DidChange" || recs[2].Method != "Definition" {
		t.Fatalf("order = %v", h.svc.order())
	}
	edits := recs[1].Edits
	if len(edits) != 1 || edits[0].Start != 0 || edits[0].End != 6 || edits[0].NewText != "int éé;" {
		t.Fatalf("edits = %+v", edits)
	}
	if recs[2].Offset != 6 {
		t.Fatalf("offset after change = %d, want 6", recs[2].Offset)
	}
}

func TestDidChangeMultipleAndPartialAndEmpty(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/m.c", "abc")
	// Empty changes are ignored.
	h.sendNotification(protocol.MethodTextDocumentDidChange, map[string]any{
		"textDocument":   map[string]any{"uri": string(lsp.PathToURI("/w/m.c")), "version": 2},
		"contentChanges": []any{},
	})
	// Two whole-document changes apply in order; the last wins.
	h.sendNotification(protocol.MethodTextDocumentDidChange, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/m.c")), "version": 3},
		"contentChanges": []any{
			map[string]any{"text": "abcd"},
			map[string]any{"text": "abcde"},
		},
	})
	// A partial range change is converted to a byte Edit.
	h.sendNotification(protocol.MethodTextDocumentDidChange, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/m.c")), "version": 4},
		"contentChanges": []any{
			map[string]any{
				"range": map[string]any{
					"start": map[string]any{"line": 0, "character": 1},
					"end":   map[string]any{"line": 0, "character": 2},
				},
				"text": "XY",
			},
		},
	})
	// Resulting document is "aXYcde"; position 4 is byte 4.
	resp := h.request(2, protocol.MethodTextDocumentDefinition, docPos("/w/m.c", 0, 4))
	if resp.Error != nil {
		t.Fatalf("definition: %+v", resp.Error)
	}
	recs := h.svc.records()
	var changes [][]lsp.Edit
	for _, rec := range recs {
		if rec.Method == "DidChange" {
			changes = append(changes, rec.Edits)
		}
	}
	if len(changes) != 2 {
		t.Fatalf("DidChange calls = %d, want 2", len(changes))
	}
	if len(changes[0]) != 2 || changes[0][0].Start != 0 || changes[0][0].End != 3 || changes[0][0].NewText != "abcd" ||
		changes[0][1].Start != 0 || changes[0][1].End != 4 || changes[0][1].NewText != "abcde" {
		t.Fatalf("multi whole edits = %+v", changes[0])
	}
	if len(changes[1]) != 1 || changes[1][0].Start != 1 || changes[1][0].End != 2 || changes[1][0].NewText != "XY" {
		t.Fatalf("partial edit = %+v", changes[1])
	}
	if recs[len(recs)-1].Offset != 4 {
		t.Fatalf("definition offset = %d, want 4", recs[len(recs)-1].Offset)
	}
}

func TestDidSaveOptionalTextAndDidClose(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/s.c", "int x;")
	h.sendNotification(protocol.MethodTextDocumentDidSave, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/s.c"))},
	})
	h.sendNotification(protocol.MethodTextDocumentDidSave, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/s.c"))},
		"text":         "int yy;",
	})
	// After didSave text, the line index reflects the saved text.
	resp := h.request(2, protocol.MethodTextDocumentDefinition, docPos("/w/s.c", 0, 6))
	if resp.Error != nil {
		t.Fatalf("definition: %+v", resp.Error)
	}
	h.sendNotification(protocol.MethodTextDocumentDidClose, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/s.c"))},
	})
	// Duplicate didClose and didChange after close are ignored.
	h.sendNotification(protocol.MethodTextDocumentDidClose, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/s.c"))},
	})
	h.sendNotification(protocol.MethodTextDocumentDidChange, map[string]any{
		"textDocument":   map[string]any{"uri": string(lsp.PathToURI("/w/s.c")), "version": 3},
		"contentChanges": []any{map[string]any{"text": "int z;"}},
	})
	if barrier := h.request(3, protocol.MethodWorkspaceSymbol, map[string]any{"query": ""}); barrier.Error != nil {
		t.Fatalf("barrier: %+v", barrier.Error)
	}
	recs := h.svc.records()
	var saves []callRecord
	closes := 0
	changes := 0
	for _, rec := range recs {
		switch rec.Method {
		case "DidSave":
			saves = append(saves, rec)
		case "DidClose":
			closes++
		case "DidChange":
			changes++
		}
	}
	if len(saves) != 2 || saves[0].HasText || !saves[1].HasText || saves[1].Text != "int yy;" {
		t.Fatalf("saves = %+v", saves)
	}
	if closes != 1 {
		t.Fatalf("DidClose calls = %d, want 1", closes)
	}
	if changes != 0 {
		t.Fatalf("DidChange after close reached service")
	}
	// Definition saw offset 6 from the saved text.
	for _, rec := range recs {
		if rec.Method == "Definition" && rec.Offset != 6 {
			t.Fatalf("definition offset = %d, want 6", rec.Offset)
		}
	}
}

func TestDidChangeAndCloseWithoutOpenIgnored(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	h.sendNotification(protocol.MethodTextDocumentDidChange, map[string]any{
		"textDocument":   map[string]any{"uri": string(lsp.PathToURI("/w/x.c")), "version": 2},
		"contentChanges": []any{map[string]any{"text": "int x;"}},
	})
	h.sendNotification(protocol.MethodTextDocumentDidClose, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/x.c"))},
	})
	if got := len(h.svc.records()); got != 0 {
		t.Fatalf("service records = %+v, want none", h.svc.records())
	}
}

func TestDidChangeWatchedFilesMapping(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	h.sendNotification(protocol.MethodWorkspaceDidChangeWatchedFiles, map[string]any{
		"changes": []any{
			map[string]any{"uri": string(lsp.PathToURI("/w/new.c")), "type": 1},
			map[string]any{"uri": string(lsp.PathToURI("/w/chg é.c")), "type": 2},
			map[string]any{"uri": string(lsp.PathToURI("/w/old.c")), "type": 3},
			map[string]any{"uri": "untitled:x", "type": 2},
			map[string]any{"uri": "file:///w/bad%zz.c", "type": 2},
		},
	})
	if barrier := h.request(2, protocol.MethodWorkspaceSymbol, map[string]any{"query": ""}); barrier.Error != nil {
		t.Fatalf("barrier: %+v", barrier.Error)
	}
	var watched []callRecord
	for _, rec := range h.svc.records() {
		if rec.Method == "DidChangeWatchedFiles" {
			watched = append(watched, rec)
		}
	}
	if len(watched) != 1 {
		t.Fatalf("watched calls = %+v, want 1", watched)
	}
	want := []lsp.FileEvent{
		{Path: "/w/new.c", Kind: lsp.FileCreated},
		{Path: "/w/chg é.c", Kind: lsp.FileChanged},
		{Path: "/w/old.c", Kind: lsp.FileDeleted},
	}
	if len(watched[0].Events) != len(want) {
		t.Fatalf("events = %+v, want %+v", watched[0].Events, want)
	}
	for i := range want {
		if watched[0].Events[i] != want[i] {
			t.Fatalf("event %d = %+v, want %+v", i, watched[0].Events[i], want[i])
		}
	}
	ensured := h.res.ensureLog()
	seen := map[string]bool{}
	for _, p := range ensured {
		seen[p] = true
	}
	if !seen["/w/new.c"] || !seen["/w/chg é.c"] {
		t.Fatalf("EnsureFile calls = %v", ensured)
	}
	if seen["/w/old.c"] {
		t.Fatalf("deleted file must not be registered: %v", ensured)
	}
}

func TestNotificationsProduceNoResponses(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	h.sendNotification(protocol.MethodTextDocumentDidOpen, map[string]any{
		"textDocument": map[string]any{
			"uri":        string(lsp.PathToURI("/w/q.c")),
			"languageId": "c",
			"version":    1,
			"text":       "int q;",
		},
	})
	h.sendNotification(protocol.MethodInitialized, map[string]any{})
	h.sendNotification(protocol.MethodTextDocumentDidSave, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/q.c"))},
	})
	h.sendNotification(protocol.MethodTextDocumentDidClose, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/q.c"))},
	})
	// A request after all notifications yields exactly one frame.
	resp := h.request(2, protocol.MethodWorkspaceSymbol, map[string]any{"query": ""})
	if resp.Error != nil {
		t.Fatalf("workspace/symbol: %+v", resp.Error)
	}
	if extra, ok := h.maybeFrame(20 * time.Millisecond); ok {
		t.Fatalf("unexpected notification response: %s", extra.Raw)
	}
}

func TestDefinitionServiceErrorDoesNotBreakNotifications(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/e.c", "int x;")
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		return nil, context.Canceled
	}
	resp := h.request(2, protocol.MethodTextDocumentDefinition, docPos("/w/e.c", 0, 4))
	if resp.Error == nil || resp.Error.Code != -32802 {
		t.Fatalf("service context.Canceled: got %+v, want -32802", resp.Error)
	}
}
