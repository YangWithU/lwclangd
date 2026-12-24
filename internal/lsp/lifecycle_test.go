package lsp_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
)

func TestRequestsBeforeInitialize(t *testing.T) {
	h := newHarness(t)
	for i, method := range []string{
		protocol.MethodTextDocumentDefinition,
		protocol.MethodTextDocumentHover,
		protocol.MethodTextDocumentDocumentSymbol,
		protocol.MethodWorkspaceSymbol,
		protocol.MethodShutdown,
		"foo/bar",
	} {
		params := map[string]any{}
		if method == protocol.MethodWorkspaceSymbol {
			params = map[string]any{"query": "x"}
		}
		resp := h.request(10+i, method, params)
		if resp.Error == nil || resp.Error.Code != -32002 {
			t.Fatalf("%s before initialize: got %+v, want -32002", method, resp.Error)
		}
	}
	if got := len(h.svc.records()); got != 0 {
		t.Fatalf("service called %d times before initialize", got)
	}
}

func TestInitializeOnceAndCapabilities(t *testing.T) {
	h := newHarness(t)
	resp := h.request(1, protocol.MethodInitialize, map[string]any{
		"rootUri":      nil,
		"capabilities": map[string]any{},
	})
	if resp.Error != nil {
		t.Fatalf("initialize: %+v", resp.Error)
	}
	var result protocol.InitializeResult
	decodeResult(t, resp, &result)
	if result.ServerInfo.Name != "lwclangd" {
		t.Fatalf("serverInfo.name = %q", result.ServerInfo.Name)
	}
	if result.Capabilities.PositionEncoding != protocol.PositionEncodingKindUTF16 {
		t.Fatalf("positionEncoding = %q", result.Capabilities.PositionEncoding)
	}
	second := h.request(2, protocol.MethodInitialize, map[string]any{
		"capabilities": map[string]any{},
	})
	if second.Error == nil || second.Error.Code != -32600 {
		t.Fatalf("second initialize: got %+v, want -32600", second.Error)
	}
}

func TestInitializeInvalidParamsThenRetry(t *testing.T) {
	h := newHarness(t)
	bad := h.request(1, protocol.MethodInitialize, nil)
	if bad.Error == nil || bad.Error.Code != -32602 {
		t.Fatalf("missing initialize params: got %+v, want -32602", bad.Error)
	}
	null := h.request(2, protocol.MethodInitialize, json.RawMessage("null"))
	if null.Error == nil || null.Error.Code != -32602 {
		t.Fatalf("null initialize params: got %+v, want -32602", null.Error)
	}
	ok := h.request(3, protocol.MethodInitialize, map[string]any{"capabilities": map[string]any{}})
	if ok.Error != nil {
		t.Fatalf("initialize after failed attempt: %+v", ok.Error)
	}
}

func TestUnknownMethodAfterInitialize(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	resp := h.request(2, "textDocument/notARealMethod", map[string]any{})
	if resp.Error == nil || resp.Error.Code != -32601 {
		t.Fatalf("unknown method: got %+v, want -32601", resp.Error)
	}
	resp = h.request(3, "foo/bar", map[string]any{})
	if resp.Error == nil || resp.Error.Code != -32601 {
		t.Fatalf("unknown method foo/bar: got %+v, want -32601", resp.Error)
	}
	if got := h.svc.count("Definition"); got != 0 {
		t.Fatalf("service called for unknown method")
	}
}

func TestShutdownThenExit(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	shutdown := h.request(2, protocol.MethodShutdown, nil)
	if shutdown.Error != nil {
		t.Fatalf("shutdown: %+v", shutdown.Error)
	}
	if string(shutdown.Result) != "null" {
		t.Fatalf("shutdown result = %s, want null", shutdown.Result)
	}
	after := h.request(3, protocol.MethodTextDocumentDefinition, map[string]any{})
	if after.Error == nil || after.Error.Code != -32600 {
		t.Fatalf("request after shutdown: got %+v, want -32600", after.Error)
	}
	repeat := h.request(4, protocol.MethodShutdown, nil)
	if repeat.Error == nil || repeat.Error.Code != -32600 {
		t.Fatalf("repeated shutdown: got %+v, want -32600", repeat.Error)
	}
	h.sendNotification(protocol.MethodExit, nil)
	res := h.waitServe()
	if res.code != lsp.ExitSuccess || res.err != nil {
		t.Fatalf("serve result = %+v, want code 0 nil error", res)
	}
}

func TestExitWithoutShutdown(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	h.sendNotification(protocol.MethodExit, nil)
	res := h.waitServe()
	if res.code != lsp.ExitNoShutdown || res.err != nil {
		t.Fatalf("serve result = %+v, want code 1 nil error", res)
	}
}

func TestExitBeforeInitialize(t *testing.T) {
	h := newHarness(t)
	h.sendNotification(protocol.MethodExit, nil)
	res := h.waitServe()
	if res.code != lsp.ExitNoShutdown || res.err != nil {
		t.Fatalf("serve result = %+v, want code 1 nil error", res)
	}
}

func TestEOFWithoutShutdown(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	_ = h.client.Close()
	res := h.waitServe()
	if res.code != lsp.ExitNoShutdown || res.err != nil {
		t.Fatalf("serve result = %+v, want code 1 nil error", res)
	}
}

func TestNotificationsBeforeInitializeIgnored(t *testing.T) {
	h := newHarness(t)
	h.sendNotification(protocol.MethodInitialized, map[string]any{})
	h.sendNotification(protocol.MethodTextDocumentDidOpen, map[string]any{
		"textDocument": map[string]any{
			"uri":        "file:///w/a.c",
			"languageId": "c",
			"version":    1,
			"text":       "int x;",
		},
	})
	h.sendNotification(protocol.MethodTextDocumentDidChange, map[string]any{
		"textDocument":   map[string]any{"uri": "file:///w/a.c", "version": 2},
		"contentChanges": []any{map[string]any{"text": "int y;"}},
	})
	h.sendNotification(protocol.MethodTextDocumentDidClose, map[string]any{
		"textDocument": map[string]any{"uri": "file:///w/a.c"},
	})
	h.sendNotification(protocol.MethodWorkspaceDidChangeWatchedFiles, map[string]any{
		"changes": []any{map[string]any{"uri": "file:///w/a.c", "type": 2}},
	})
	h.initialize()
	if got := len(h.svc.records()); got != 0 {
		t.Fatalf("notifications before initialize reached service: %+v", h.svc.records())
	}
}

func TestMalformedNotificationsIgnored(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	h.writeFrame([]byte(`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":[]}`))
	h.writeFrame([]byte(`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"untitled:x"}}}`))
	h.writeFrame([]byte(`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":{}}}`))
	h.writeFrame([]byte(`{"jsonrpc":"2.0","method":"unknown/notification","params":{}}`))
	// A following request proves the read loop survived and no error frames were sent.
	resp := h.request(2, protocol.MethodWorkspaceSymbol, map[string]any{"query": ""})
	if resp.Error != nil {
		t.Fatalf("workspace/symbol after malformed notifications: %+v", resp.Error)
	}
	if h.svc.count("DidOpen") != 0 {
		t.Fatalf("malformed didOpen reached service")
	}
}

func TestInvalidParamsAndURI(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	cases := []struct {
		name   string
		method string
		params any
	}{
		{"definition null params", protocol.MethodTextDocumentDefinition, json.RawMessage("null")},
		{"definition array params", protocol.MethodTextDocumentDefinition, json.RawMessage("[]")},
		{"definition missing textDocument", protocol.MethodTextDocumentDefinition, map[string]any{"position": map[string]any{"line": 0, "character": 0}}},
		{"definition non-file URI", protocol.MethodTextDocumentDefinition, map[string]any{"textDocument": map[string]any{"uri": "untitled:Untitled-1"}, "position": map[string]any{"line": 0, "character": 0}}},
		{"definition empty URI", protocol.MethodTextDocumentDefinition, map[string]any{"textDocument": map[string]any{"uri": ""}, "position": map[string]any{"line": 0, "character": 0}}},
		{"definition bad percent URI", protocol.MethodTextDocumentDefinition, map[string]any{"textDocument": map[string]any{"uri": "file:///tmp/a%zz.c"}, "position": map[string]any{"line": 0, "character": 0}}},
		{"hover bad position type", protocol.MethodTextDocumentHover, map[string]any{"textDocument": map[string]any{"uri": "file:///w/a.c"}, "position": map[string]any{"line": "x", "character": 0}}},
		{"documentSymbol null", protocol.MethodTextDocumentDocumentSymbol, json.RawMessage("null")},
		{"workspaceSymbol null", protocol.MethodWorkspaceSymbol, json.RawMessage("null")},
		{"workspaceSymbol string", protocol.MethodWorkspaceSymbol, json.RawMessage(`"x"`)},
	}
	for i, tc := range cases {
		resp := h.request(100+i, tc.method, tc.params)
		if resp.Error == nil || resp.Error.Code != -32602 {
			t.Fatalf("%s: got %+v, want -32602", tc.name, resp.Error)
		}
	}
	if got := len(h.svc.records()); got != 0 {
		t.Fatalf("service called for invalid params: %+v", h.svc.records())
	}
}

func TestInvalidJSONAndInvalidRequestErrors(t *testing.T) {
	h := newHarness(t)
	h.writeFrame([]byte(`{not json`))
	parseResp := h.nextFrame()
	if parseResp.Error == nil || parseResp.Error.Code != -32700 {
		t.Fatalf("invalid JSON: got %+v, want -32700", parseResp.Error)
	}
	if string(parseResp.ID) != "null" {
		t.Fatalf("parse error id = %s, want null", parseResp.ID)
	}
	h.writeFrame([]byte(`{"jsonrpc":"1.0","id":7,"method":"initialize","params":{}}`))
	inv := h.nextFrame()
	if inv.Error == nil || inv.Error.Code != -32600 {
		t.Fatalf("invalid version: got %+v, want -32600", inv.Error)
	}
	h.writeFrame([]byte(`[]`))
	batch := h.nextFrame()
	if batch.Error == nil || batch.Error.Code != -32600 {
		t.Fatalf("batch array: got %+v, want -32600", batch.Error)
	}
	// Server still works after protocol errors.
	h.initialize()
}

func TestServiceInternalError(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	h.svc.definition = func(context.Context, lsp.DefinitionRequest) ([]lsp.Location, error) {
		return nil, errors.New("boom /secret/path")
	}
	resp := h.request(2, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	if resp.Error == nil || resp.Error.Code != -32603 {
		t.Fatalf("service error: got %+v, want -32603", resp.Error)
	}
	if resp.Error.Message != "internal error" {
		t.Fatalf("internal error leaked details: %q", resp.Error.Message)
	}
}

func TestServeContextCancel(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	entered := make(chan struct{})
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	h.sendRawRequest(2, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("definition did not enter service")
	}
	h.cancel()
	res := h.waitServe()
	if res.code != lsp.ExitNoShutdown {
		t.Fatalf("cancel exit code = %d, want 1", res.code)
	}
	if res.err == nil {
		t.Fatalf("expected context error from Serve")
	}
}

func TestPositionEncodingStaysUTF16(t *testing.T) {
	h := newHarness(t)
	resp := h.request(1, protocol.MethodInitialize, map[string]any{
		"capabilities": map[string]any{
			"general": map[string]any{"positionEncodings": []string{"utf-8"}},
		},
	})
	if resp.Error != nil {
		t.Fatalf("initialize: %+v", resp.Error)
	}
	var result protocol.InitializeResult
	decodeResult(t, resp, &result)
	if result.Capabilities.PositionEncoding != protocol.PositionEncodingKindUTF16 {
		t.Fatalf("positionEncoding = %q, want utf-16", result.Capabilities.PositionEncoding)
	}
}

func TestEOFAfterShutdownIsNoShutdown(t *testing.T) {
	h := newHarness(t)
	h.initialize()
	shutdown := h.request(2, protocol.MethodShutdown, nil)
	if shutdown.Error != nil {
		t.Fatalf("shutdown: %+v", shutdown.Error)
	}
	_ = h.client.Close()
	res := h.waitServe()
	if res.code != lsp.ExitNoShutdown || res.err != nil {
		t.Fatalf("serve result = %+v, want code 1 nil error", res)
	}
}

func TestShutdownAsNotificationIgnored(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	h.sendNotification(protocol.MethodShutdown, nil)
	// State must still be initialized, so a request is served normally.
	resp := h.request(2, protocol.MethodWorkspaceSymbol, map[string]any{"query": ""})
	if resp.Error != nil {
		t.Fatalf("request after shutdown notification: %+v", resp.Error)
	}
	h.sendNotification(protocol.MethodExit, nil)
	res := h.waitServe()
	if res.code != lsp.ExitNoShutdown {
		t.Fatalf("exit code = %d, want 1", res.code)
	}
}

func TestCancelTakesPrecedenceOverServiceError(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	entered := make(chan struct{}, 1)
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, errors.New("boom")
	}
	h.sendRawRequest(2, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("definition did not enter service")
	}
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": 2})
	resp := h.nextFrame()
	if resp.Error == nil || resp.Error.Code != -32800 {
		t.Fatalf("cancel precedence: got %+v, want -32800", resp.Error)
	}
}

func TestInitializeHandlerReceivesWorkspaceRoots(t *testing.T) {
	var got protocol.InitializeParams
	calls := 0
	h := newHarness(t, lsp.WithInitializeHandler(func(ctx context.Context, params protocol.InitializeParams) error {
		calls++
		got = params
		return nil
	}))
	resp := h.request(1, protocol.MethodInitialize, map[string]any{
		"rootUri": "file:///root-uri",
		"workspaceFolders": []map[string]any{
			{"uri": "file:///folder-a", "name": "a"},
			{"uri": "file:///folder-b", "name": "b"},
		},
		"capabilities": map[string]any{},
	})
	if resp.Error != nil {
		t.Fatalf("initialize failed: %+v", resp.Error)
	}
	if calls != 1 {
		t.Fatalf("initialize handler calls = %d, want 1", calls)
	}
	folders, ok := got.WorkspaceFolders.Get()
	if !ok || len(folders) != 2 {
		t.Fatalf("workspaceFolders = %v, %v", folders, ok)
	}
	if string(folders[0].URI) != "file:///folder-a" || string(folders[1].URI) != "file:///folder-b" {
		t.Fatalf("workspaceFolders = %+v", folders)
	}
	var result protocol.InitializeResult
	decodeResult(t, resp, &result)
	if result.Capabilities.Workspace == nil || result.Capabilities.Workspace.WorkspaceFolders == nil ||
		result.Capabilities.Workspace.WorkspaceFolders.Supported == nil ||
		!*result.Capabilities.Workspace.WorkspaceFolders.Supported {
		t.Fatalf("workspaceFolders capability = %+v", result.Capabilities.Workspace)
	}
}

func TestInitializeHandlerFailureLeavesServerRetryable(t *testing.T) {
	attempts := 0
	h := newHarness(t, lsp.WithInitializeHandler(func(ctx context.Context, params protocol.InitializeParams) error {
		attempts++
		if attempts == 1 {
			return errors.New("bad workspace root")
		}
		return nil
	}))
	first := h.request(1, protocol.MethodInitialize, map[string]any{"capabilities": map[string]any{}})
	if first.Error == nil || first.Error.Code != -32603 {
		t.Fatalf("first initialize error = %+v, want -32603", first.Error)
	}
	if !strings.Contains(first.Error.Message, "bad workspace root") {
		t.Fatalf("initialize error message = %q", first.Error.Message)
	}
	second := h.request(2, protocol.MethodInitialize, map[string]any{"capabilities": map[string]any{}})
	if second.Error != nil {
		t.Fatalf("retry initialize failed: %+v", second.Error)
	}
	if attempts != 2 {
		t.Fatalf("initialize handler calls = %d, want 2", attempts)
	}
}
