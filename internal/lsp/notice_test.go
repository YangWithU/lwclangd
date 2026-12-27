package lsp_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
)

func TestReadyNoticeNotification(t *testing.T) {
	ctxs := make(chan context.Context, 1)
	sent := make(chan error, 1)
	h := newHarness(t, lsp.WithReadyNotice(func(ctx context.Context, notify lsp.Notifier) {
		ctxs <- ctx
		sent <- notify("lwclangd/indexSummary", map[string]any{"files": 2})
	}))
	noticeCtx := <-ctxs

	msg := h.nextFrame()
	if !msg.isNotification() || msg.Method != "lwclangd/indexSummary" {
		t.Fatalf("frame = %+v, want lwclangd/indexSummary notification", msg)
	}
	var params map[string]any
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		t.Fatalf("decode params %s: %v", msg.Params, err)
	}
	if params["files"] != float64(2) {
		t.Fatalf("params = %v, want files=2", params)
	}
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("notify: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("notify did not return")
	}

	h.initialize()
	h.sendNotification(protocol.MethodExit, nil)
	_ = h.waitServe()
	select {
	case <-noticeCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("ready notice context was not canceled")
	}
}
