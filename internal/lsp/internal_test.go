package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"

	"lwclangd/internal/model"
)

func TestDefaultConfig(t *testing.T) {
	srv := NewServer(nil, nil)
	if srv.cfg.timeout != 15*time.Second {
		t.Errorf("timeout = %v, want 15s", srv.cfg.timeout)
	}
	if srv.cfg.heavySlots != 4 {
		t.Errorf("heavySlots = %d, want 4", srv.cfg.heavySlots)
	}
	if srv.cfg.fastSlots != 2 {
		t.Errorf("fastSlots = %d, want 2", srv.cfg.fastSlots)
	}
	if srv.cfg.serverName != "lwclangd" {
		t.Errorf("serverName = %q", srv.cfg.serverName)
	}
}

func TestErrorCodes(t *testing.T) {
	cases := []struct {
		err  *jsonrpc2.Error
		code jsonrpc2.Code
	}{
		{errParse(), -32700},
		{errInvalidRequest("x"), -32600},
		{errMethodNotFound(), -32601},
		{errInvalidParams("x"), -32602},
		{errInternal(), -32603},
		{errNotInitialized(), -32002},
		{mapCancelCause(errClientCancel), -32800},
		{mapCancelCause(errShutdownQueued), -32800},
		{mapCancelCause(errRequestTimeout), -32802},
		{mapCancelCause(errServerCancel), -32802},
		{mapCancelCause(errors.New("other")), -32802},
	}
	for _, tc := range cases {
		if tc.err.Code != tc.code {
			t.Errorf("error %q code = %d, want %d", tc.err.Message, tc.err.Code, tc.code)
		}
	}
}

func TestMapContextErrorUsesCause(t *testing.T) {
	parent, cancelParent := context.WithCancelCause(context.Background())
	ctx, cancel := context.WithCancelCause(parent)
	cancel(errClientCancel)
	if got := mapContextError(ctx); got.Code != -32800 {
		t.Errorf("client cancel code = %d, want -32800", got.Code)
	}
	cancelParent(errServerCancel)
	if got := mapContextError(ctx); got.Code != -32800 {
		t.Errorf("client cancel must take precedence, got %d", got.Code)
	}

	dctx, cancelDeadline := context.WithDeadlineCause(context.Background(), time.Now().Add(-time.Second), errRequestTimeout)
	defer cancelDeadline()
	if got := mapContextError(dctx); got.Code != -32802 {
		t.Errorf("timeout code = %d, want -32802", got.Code)
	}
}

func TestCancelEntryVersioning(t *testing.T) {
	sess := &session{entries: make(map[jsonrpc2.ID]*reqEntry)}
	id := jsonrpc2.NewNumberID(7)
	_, cancelOld := context.WithCancelCause(context.Background())
	old := &reqEntry{id: id, cancel: cancelOld, phase: phaseInFlight}
	sess.registerEntry(old)

	ctxNew, cancelNew := context.WithCancelCause(context.Background())
	newEntry := &reqEntry{id: id, cancel: cancelNew, phase: phaseQueued}
	sess.registerEntry(newEntry)
	// Cleanup of the old request must not remove the new request's entry.
	sess.removeEntry(old)
	sess.cancelByID(id, errClientCancel)
	select {
	case <-ctxNew.Done():
	case <-time.After(time.Second):
		t.Fatal("cancel did not reach the new entry with the same id")
	}
	if cause := context.Cause(ctxNew); !errors.Is(cause, errClientCancel) {
		t.Fatalf("cause = %v, want errClientCancel", cause)
	}
	sess.removeEntry(newEntry)
	if len(sess.entries) != 0 {
		t.Fatalf("entries left after cleanup: %d", len(sess.entries))
	}
}

func TestSymbolKindMapping(t *testing.T) {
	cases := map[model.SymbolKind]protocol.SymbolKind{
		model.SymbolUnknown:    protocol.SymbolKindObject,
		model.SymbolFunction:   protocol.SymbolKindFunction,
		model.SymbolVariable:   protocol.SymbolKindVariable,
		model.SymbolParameter:  protocol.SymbolKindVariable,
		model.SymbolField:      protocol.SymbolKindField,
		model.SymbolStruct:     protocol.SymbolKindStruct,
		model.SymbolUnion:      protocol.SymbolKindStruct,
		model.SymbolClass:      protocol.SymbolKindClass,
		model.SymbolEnum:       protocol.SymbolKindEnum,
		model.SymbolEnumerator: protocol.SymbolKindEnumMember,
		model.SymbolTypedef:    protocol.SymbolKindTypeParameter,
		model.SymbolTypeAlias:  protocol.SymbolKindTypeParameter,
		model.SymbolNamespace:  protocol.SymbolKindNamespace,
		model.SymbolMacro:      protocol.SymbolKindConstant,
		model.SymbolLabel:      protocol.SymbolKindKey,
	}
	for in, want := range cases {
		if got := symbolKind(in); got != want {
			t.Errorf("symbolKind(%v) = %d, want %d", in, got, want)
		}
	}
}

func TestProgressTokenKey(t *testing.T) {
	if k, ok := progressTokenKey(protocol.Integer(7)); !ok || k != "i:7" {
		t.Errorf("integer key = %q ok=%v", k, ok)
	}
	if k, ok := progressTokenKey(protocol.String("7")); !ok || k != "s:7" {
		t.Errorf("string key = %q ok=%v", k, ok)
	}
	if _, ok := progressTokenKey(nil); ok {
		t.Errorf("nil token accepted")
	}
}

type stubResolver struct{}

func (stubResolver) FileID(path string) (model.FileID, bool)      { return 1, path == "/w/a.c" }
func (stubResolver) EnsureFile(path string) (model.FileID, error) { return 1, nil }
func (stubResolver) Path(id model.FileID) (string, bool)          { return "/w/a.c", id == 1 }

type frameStreamTest interface {
	ReadFrame(ctx context.Context) ([]byte, int64, error)
	WriteFrame(ctx context.Context, data []byte) (int64, error)
	Close() error
}

func TestQueuedTimeoutWithPrefilledSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clientStream, serverStream := jsonrpc2.NewChannelStreamPair(16)
		client := clientStream.(frameStreamTest)
		srv := NewServer(nil, stubResolver{}, WithRequestTimeout(50*time.Millisecond))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		sess := newSession(srv, serverStream, ctx)
		for i := 0; i < 4; i++ {
			sess.heavySem <- struct{}{}
		}
		done := make(chan struct{})
		go func() {
			_, _ = sess.serveStream()
			close(done)
		}()
		readFrame := func() map[string]any {
			t.Helper()
			raw, _, err := client.ReadFrame(context.Background())
			if err != nil {
				t.Fatalf("read frame: %v", err)
			}
			var msg map[string]any
			if err := json.Unmarshal(raw, &msg); err != nil {
				t.Fatalf("decode frame: %v", err)
			}
			return msg
		}
		writeFrame := func(body string) {
			t.Helper()
			if _, err := client.WriteFrame(context.Background(), []byte(body)); err != nil {
				t.Fatalf("write frame: %v", err)
			}
		}
		writeFrame(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`)
		initResp := readFrame()
		if _, ok := initResp["result"]; !ok {
			t.Fatalf("initialize response: %v", initResp)
		}
		writeFrame(`{"jsonrpc":"2.0","id":2,"method":"textDocument/definition","params":{"textDocument":{"uri":"file:///w/a.c"},"position":{"line":0,"character":0}}}`)
		resp := readFrame()
		errObj, ok := resp["error"].(map[string]any)
		if !ok {
			t.Fatalf("queued request unexpectedly succeeded: %v", resp)
		}
		if code, _ := errObj["code"].(float64); int(code) != -32802 {
			t.Fatalf("queued timeout code = %v, want -32802", errObj["code"])
		}
		if len(sess.heavySem) != 4 {
			t.Fatalf("heavy slots leaked: %d tokens, want 4", len(sess.heavySem))
		}
		cancel()
		_ = client.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("session did not stop")
		}
	})
}
