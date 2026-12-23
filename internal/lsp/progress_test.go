package lsp_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
)

type wireProgress struct {
	Token json.RawMessage `json:"token"`
	Value struct {
		Kind        string  `json:"kind"`
		Title       string  `json:"title"`
		Cancellable *bool   `json:"cancellable"`
		Message     *string `json:"message"`
		Percentage  *uint32 `json:"percentage"`
	} `json:"value"`
}

func decodeProgress(t *testing.T, msg wireMessage) wireProgress {
	t.Helper()
	if msg.Method != protocol.MethodProgress {
		t.Fatalf("expected $/progress notification, got method=%q raw=%s", msg.Method, msg.Raw)
	}
	var p wireProgress
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		t.Fatalf("decode progress params %s: %v", msg.Params, err)
	}
	return p
}

func TestProgressLifecycle(t *testing.T) {
	reporters := make(chan lsp.ProgressReporter, 1)
	ctxs := make(chan context.Context, 1)
	h := newHarness(t, lsp.WithProgress(func(ctx context.Context, r lsp.ProgressReporter) {
		ctxs <- ctx
		reporters <- r
	}))
	r := <-reporters
	starterCtx := <-ctxs
	h.initialize()

	token := protocol.String("idx")
	r.Begin(token, "Indexing", true)
	pct := uint32(50)
	r.Report(token, "1/2 files", &pct)
	r.End(token, "done")

	begin := decodeProgress(t, h.nextFrame())
	if string(begin.Token) != `"idx"` || begin.Value.Kind != "begin" || begin.Value.Title != "Indexing" {
		t.Fatalf("begin = %+v", begin)
	}
	if begin.Value.Cancellable == nil || !*begin.Value.Cancellable {
		t.Fatalf("begin cancellable = %v", begin.Value.Cancellable)
	}
	report := decodeProgress(t, h.nextFrame())
	if report.Value.Kind != "report" || report.Value.Message == nil || *report.Value.Message != "1/2 files" ||
		report.Value.Percentage == nil || *report.Value.Percentage != 50 {
		t.Fatalf("report = %+v", report)
	}
	end := decodeProgress(t, h.nextFrame())
	if end.Value.Kind != "end" || end.Value.Message == nil || *end.Value.Message != "done" {
		t.Fatalf("end = %+v", end)
	}

	// Updates after end are ignored.
	r.Report(token, "late", nil)
	r.End(token, "again")
	if extra, ok := h.maybeFrame(20 * time.Millisecond); ok {
		t.Fatalf("unexpected progress frame after end: %s", extra.Raw)
	}

	// A token that was never begun is ignored.
	r.Report(protocol.String("unknown"), "x", nil)
	r.End(protocol.String("unknown"), "x")
	if extra, ok := h.maybeFrame(20 * time.Millisecond); ok {
		t.Fatalf("unexpected progress frame for unknown token: %s", extra.Raw)
	}

	h.sendNotification(protocol.MethodExit, nil)
	_ = h.waitServe()
	select {
	case <-starterCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("progress starter context was not canceled")
	}
}

func TestProgressEndOnExit(t *testing.T) {
	svc := &fakeService{}
	res := newFakeResolver()
	reporters := make(chan lsp.ProgressReporter, 1)
	h := newRawHarness(t, svc, res, lsp.WithProgress(func(ctx context.Context, r lsp.ProgressReporter) {
		reporters <- r
	}))
	r := <-reporters
	h.writeJSON(rpcRequest{JSONRPC: "2.0", ID: 1, Method: protocol.MethodInitialize, Params: json.RawMessage(`{"capabilities":{}}`)})
	resp := h.nextFrame()
	if resp.Error != nil {
		t.Fatalf("initialize: %+v", resp.Error)
	}
	token := protocol.String("job")
	r.Begin(token, "Indexing", false)
	begin := decodeProgress(t, h.nextFrame())
	if begin.Value.Kind != "begin" {
		t.Fatalf("begin = %+v", begin)
	}
	h.writeJSON(rpcNotification{JSONRPC: "2.0", Method: protocol.MethodExit})
	end := decodeProgress(t, h.nextFrame())
	if end.Value.Kind != "end" || string(end.Token) != `"job"` {
		t.Fatalf("end on exit = %+v", end)
	}
	res2 := h.waitServe()
	if res2.code != lsp.ExitNoShutdown {
		t.Fatalf("exit code = %d, want 1", res2.code)
	}
}

func TestProgressEndOnContextCancel(t *testing.T) {
	reporters := make(chan lsp.ProgressReporter, 1)
	h := newRawHarness(t, &fakeService{}, newFakeResolver(), lsp.WithProgress(func(ctx context.Context, r lsp.ProgressReporter) {
		reporters <- r
	}))
	r := <-reporters
	h.writeJSON(rpcRequest{JSONRPC: "2.0", ID: 1, Method: protocol.MethodInitialize, Params: json.RawMessage(`{"capabilities":{}}`)})
	if resp := h.nextFrame(); resp.Error != nil {
		t.Fatalf("initialize: %+v", resp.Error)
	}
	token := protocol.String("cancel-job")
	r.Begin(token, "Indexing", true)
	begin := decodeProgress(t, h.nextFrame())
	if begin.Value.Kind != "begin" {
		t.Fatalf("begin = %+v", begin)
	}
	h.cancel()
	end := decodeProgress(t, h.nextFrame())
	if end.Value.Kind != "end" || string(end.Token) != `"cancel-job"` {
		t.Fatalf("end on cancel = %+v", end)
	}
	res := h.waitServe()
	if res.code != lsp.ExitNoShutdown || res.err == nil {
		t.Fatalf("serve result = %+v, want code 1 context error", res)
	}
}
