package lsp_test

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
)

func modelSpan(start, end uint32) model.Span { return model.Span{Start: start, End: end} }

func waitEntered(t *testing.T, ch <-chan int) int {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for service entry")
	}
	return 0
}

func collectResponses(t *testing.T, h *harness, want int) map[string]wireMessage {
	t.Helper()
	out := make(map[string]wireMessage, want)
	for len(out) < want {
		msg := h.nextFrame()
		if msg.Method != "" {
			continue
		}
		out[msg.idString()] = msg
	}
	return out
}

func TestHeavySlotsQueueAndFastIsolation(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	var enteredCount atomic.Int32
	entered := make(chan int, 8)
	releases := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})}
	var seq atomic.Int32
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		idx := int(seq.Add(1))
		enteredCount.Add(1)
		entered <- idx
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
		waitEntered(t, entered)
	}
	if got := enteredCount.Load(); got != 4 {
		t.Fatalf("entered = %d, want 4", got)
	}

	// The fifth heavy request queues behind the four occupied slots.
	h.sendRawRequest(14, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	// A fast query uses the independent fast pool and answers immediately.
	hoverResp := h.request(20, protocol.MethodTextDocumentHover, docPos("/w/a.c", 0, 4))
	if hoverResp.Error != nil {
		t.Fatalf("hover while heavy slots busy: %+v", hoverResp.Error)
	}
	if got := enteredCount.Load(); got != 4 {
		t.Fatalf("fifth heavy request entered while slots full: entered=%d", got)
	}

	// Release one slot; the queued request must now enter.
	close(releases[0])
	first := waitEntered(t, entered)
	if first != 5 {
		t.Fatalf("queued request entry index = %d, want 5", first)
	}
	close(releases[4])
	close(releases[1])
	close(releases[2])
	close(releases[3])

	responses := collectResponses(t, h, 5)
	for _, id := range []string{"10", "11", "12", "13", "14"} {
		resp, ok := responses[id]
		if !ok {
			t.Fatalf("missing response for id %s", id)
		}
		if resp.Error != nil {
			t.Fatalf("response %s error: %+v", id, resp.Error)
		}
		if string(resp.Result) != "[]" {
			t.Fatalf("response %s result = %s, want []", id, resp.Result)
		}
	}
}

func TestQueuedCancelBeforeService(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	entered := make(chan int, 8)
	releases := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})}
	var seq atomic.Int32
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		idx := int(seq.Add(1))
		entered <- idx
		select {
		case <-releases[idx-1]:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	for i := 0; i < 4; i++ {
		h.sendRawRequest(10+i, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	}
	for i := 0; i < 4; i++ {
		waitEntered(t, entered)
	}
	// Request and cancel are sent back-to-back; the cancel must find the entry
	// even though the request goroutine has not necessarily run yet.
	h.sendRawRequest(14, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": 14})
	resp := h.nextFrame()
	if resp.idString() != "14" {
		t.Fatalf("first response id = %s, want 14", resp.idString())
	}
	if resp.Error == nil || resp.Error.Code != -32800 {
		t.Fatalf("queued cancel: got %+v, want -32800", resp.Error)
	}
	if got := seq.Load(); got != 4 {
		t.Fatalf("queued canceled request entered service: seq=%d", got)
	}
	for _, ch := range releases {
		close(ch)
	}
	collectResponses(t, h, 4)

	// Slots must be fully available again.
	h.svc.definition = func(context.Context, lsp.DefinitionRequest) ([]lsp.Location, error) {
		return nil, nil
	}
	for i := 0; i < 4; i++ {
		h.sendRawRequest(30+i, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	}
	responses := collectResponses(t, h, 4)
	if len(responses) != 4 {
		t.Fatalf("got %d responses after slot reuse, want 4", len(responses))
	}
}

func TestInFlightCancel(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	entered := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		entered <- struct{}{}
		<-ctx.Done()
		canceled <- struct{}{}
		return nil, ctx.Err()
	}
	h.sendRawRequest(2, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("definition did not enter service")
	}
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": 2})
	resp := h.nextFrame()
	if resp.idString() != "2" || resp.Error == nil || resp.Error.Code != -32800 {
		t.Fatalf("in-flight cancel: id=%s error=%+v, want -32800", resp.idString(), resp.Error)
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("service context was not canceled")
	}

	h.svc.definition = func(context.Context, lsp.DefinitionRequest) ([]lsp.Location, error) {
		return nil, nil
	}
	next := h.request(3, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	if next.Error != nil || string(next.Result) != "[]" {
		t.Fatalf("follow-up request: error=%+v result=%s", next.Error, next.Result)
	}
	// No duplicate response for the canceled request.
	extra, ok := h.maybeFrame(20 * time.Millisecond)
	if ok {
		t.Fatalf("unexpected extra frame after cancel: %s", extra.Raw)
	}
}

func TestUnknownCancelIgnored(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": 99})
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": "99"})
	resp := h.request(2, protocol.MethodWorkspaceSymbol, map[string]any{"query": ""})
	if resp.Error != nil {
		t.Fatalf("request after unknown cancels: %+v", resp.Error)
	}
}

func TestCancelIDTypeMatching(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	entered := make(chan struct{}, 1)
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	h.sendRawRequest(7, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("definition did not enter service")
	}
	// A string id "7" must not cancel numeric id 7.
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": "7"})
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": 7})
	resp := h.nextFrame()
	if resp.idString() != "7" || resp.Error == nil || resp.Error.Code != -32800 {
		t.Fatalf("numeric id cancel: id=%s error=%+v", resp.idString(), resp.Error)
	}
}

func TestTimeoutInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, lsp.WithRequestTimeout(50*time.Millisecond))
		h.initializeAndOpen("/w/a.c", "int x;")
		type observedDeadline struct {
			deadline time.Time
			ok       bool
		}
		observed := make(chan observedDeadline, 1)
		h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
			deadline, ok := ctx.Deadline()
			<-ctx.Done()
			observed <- observedDeadline{deadline: deadline, ok: ok}
			return nil, ctx.Err()
		}
		start := time.Now()
		h.sendRawRequest(2, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
		resp := h.nextFrame()
		if resp.idString() != "2" || resp.Error == nil || resp.Error.Code != -32802 {
			t.Fatalf("timeout response: id=%s error=%+v, want -32802", resp.idString(), resp.Error)
		}
		obs := <-observed
		if !obs.ok {
			t.Fatal("service context has no deadline")
		}
		if got := obs.deadline.Sub(start); got != 50*time.Millisecond {
			t.Fatalf("deadline = start + %v, want +50ms", got)
		}
		h.close()
	})
}

func TestIgnoredContextTimeoutNoDuplicateFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, lsp.WithRequestTimeout(50*time.Millisecond))
		h.initializeAndOpen("/w/a.c", "int x;")
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
			entered <- struct{}{}
			<-release
			return []lsp.Location{{File: req.File, Span: modelSpan(0, 1)}}, nil
		}
		h.sendRawRequest(2, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
		<-entered
		resp := h.nextFrame()
		if resp.idString() != "2" || resp.Error == nil || resp.Error.Code != -32802 {
			t.Fatalf("ignored ctx timeout: id=%s error=%+v, want -32802", resp.idString(), resp.Error)
		}
		// Let the late service result arrive; it must be discarded.
		close(release)
		h.svc.definition = func(context.Context, lsp.DefinitionRequest) ([]lsp.Location, error) {
			return nil, nil
		}
		next := h.request(3, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
		if next.idString() != "3" {
			t.Fatalf("next response id = %s, want 3", next.idString())
		}
		extra, ok := h.maybeFrame(10 * time.Millisecond)
		if ok {
			t.Fatalf("late result produced an extra frame: %s", extra.Raw)
		}
		h.close()
	})
}

func TestShutdownWaitsForInFlight(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	h.sendRawRequest(2, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("definition did not enter service")
	}
	h.sendRawRequest(3, protocol.MethodShutdown, nil)
	// New request during shutdown is rejected immediately.
	rejected := h.request(4, protocol.MethodWorkspaceSymbol, map[string]any{"query": ""})
	if rejected.Error == nil || rejected.Error.Code != -32600 {
		t.Fatalf("request during shutdown: %+v, want -32600", rejected.Error)
	}
	// Cancel the in-flight request; both responses arrive, in-flight first.
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": 2})
	frames := collectResponses(t, h, 2)
	if frames["2"].Error == nil || frames["2"].Error.Code != -32800 {
		t.Fatalf("in-flight cancel during shutdown: %+v", frames["2"].Error)
	}
	if frames["3"].Error != nil || string(frames["3"].Result) != "null" {
		t.Fatalf("shutdown response: error=%+v result=%s", frames["3"].Error, frames["3"].Result)
	}
	h.sendNotification(protocol.MethodExit, nil)
	res := h.waitServe()
	if res.code != lsp.ExitSuccess || res.err != nil {
		t.Fatalf("serve result = %+v", res)
	}
}

func TestShutdownCancelsQueued(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	entered := make(chan int, 8)
	releases := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})}
	var seq atomic.Int32
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		idx := int(seq.Add(1))
		entered <- idx
		select {
		case <-releases[idx-1]:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	for i := 0; i < 4; i++ {
		h.sendRawRequest(10+i, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	}
	for i := 0; i < 4; i++ {
		waitEntered(t, entered)
	}
	h.sendRawRequest(14, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	h.sendRawRequest(3, protocol.MethodShutdown, nil)
	// Queued request is canceled with -32800.
	var queuedResp wireMessage
	for {
		msg := h.nextFrame()
		if msg.idString() == "14" {
			queuedResp = msg
			break
		}
		if msg.idString() == "3" {
			t.Fatalf("shutdown responded before queued request was canceled")
		}
	}
	if queuedResp.Error == nil || queuedResp.Error.Code != -32800 {
		t.Fatalf("queued shutdown cancel: %+v, want -32800", queuedResp.Error)
	}
	if got := seq.Load(); got != 4 {
		t.Fatalf("queued request entered service: seq=%d", got)
	}
	// Shutdown must not respond until in-flight requests finish.
	if extra, ok := h.maybeFrame(20 * time.Millisecond); ok {
		t.Fatalf("unexpected frame while in-flight requests remain: %s", extra.Raw)
	}
	for _, ch := range releases {
		close(ch)
	}
	frames := collectResponses(t, h, 5)
	if frames["3"].Error != nil || string(frames["3"].Result) != "null" {
		t.Fatalf("shutdown response: error=%+v result=%s", frames["3"].Error, frames["3"].Result)
	}
	for _, id := range []string{"10", "11", "12", "13"} {
		if _, ok := frames[id]; !ok {
			t.Fatalf("missing in-flight response %s", id)
		}
	}
}

func TestExitDuringShutdown(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/a.c", "int x;")
	entered := make(chan struct{}, 1)
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	h.sendRawRequest(2, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("definition did not enter service")
	}
	h.sendRawRequest(3, protocol.MethodShutdown, nil)
	h.sendNotification(protocol.MethodExit, nil)
	res := h.waitServe()
	if res.code != lsp.ExitSuccess || res.err != nil {
		t.Fatalf("exit during shutdown: %+v, want code 0", res)
	}
}

func TestShutdownIgnoredContextTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, lsp.WithRequestTimeout(100*time.Millisecond))
		h.initializeAndOpen("/w/a.c", "int x;")
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
			entered <- struct{}{}
			<-release
			return nil, nil
		}
		h.sendRawRequest(2, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 0, 4))
		<-entered
		h.sendRawRequest(3, protocol.MethodShutdown, nil)
		frames := collectResponses(t, h, 2)
		if frames["2"].Error == nil || frames["2"].Error.Code != -32802 {
			t.Fatalf("ignored ctx request: %+v, want -32802", frames["2"].Error)
		}
		if frames["3"].Error != nil || string(frames["3"].Result) != "null" {
			t.Fatalf("shutdown response: error=%+v result=%s", frames["3"].Error, frames["3"].Result)
		}
		close(release)
		h.close()
	})
}
