package lsp_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
)

func rawRequest(t *testing.T, id any, method string, params any) []byte {
	t.Helper()
	b, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: marshalParams(t, params)})
	if err != nil {
		t.Fatalf("marshal raw request: %v", err)
	}
	return b
}

func rawNotification(t *testing.T, method string, params any) []byte {
	t.Helper()
	b, err := json.Marshal(rpcNotification{JSONRPC: "2.0", Method: method, Params: marshalParams(t, params)})
	if err != nil {
		t.Fatalf("marshal raw notification: %v", err)
	}
	return b
}

func TestFramingSplitReadsAndMultipleFrames(t *testing.T) {
	svc := &fakeService{}
	res := newFakeResolver()
	h := newRawHarness(t, svc, res)

	initBody := rawRequest(t, 1, protocol.MethodInitialize, map[string]any{"capabilities": map[string]any{}})
	frame := frameBytes(initBody)
	// Header partial: nothing is dispatched before the whole frame arrives.
	h.writeRaw(frame[:10])
	if msg, ok := h.maybeFrame(20 * time.Millisecond); ok {
		t.Fatalf("server dispatched incomplete frame: %s", msg.Raw)
	}
	for i := 10; i < len(frame); i += 3 {
		end := i + 3
		if end > len(frame) {
			end = len(frame)
		}
		h.writeRaw(frame[i:end])
	}
	resp := h.nextFrame()
	if resp.Error != nil || resp.idString() != "1" {
		t.Fatalf("initialize after split writes: %+v", resp)
	}

	// Several frames in one write: notification, request, request, exit.
	var batch []byte
	batch = append(batch, frameBytes(rawNotification(t, protocol.MethodInitialized, map[string]any{}))...)
	batch = append(batch, frameBytes(rawNotification(t, protocol.MethodTextDocumentDidOpen, map[string]any{
		"textDocument": map[string]any{
			"uri":        string(lsp.PathToURI("/w/f.c")),
			"languageId": "c",
			"version":    1,
			"text":       "int x;",
		},
	}))...)
	batch = append(batch, frameBytes(rawRequest(t, 2, protocol.MethodTextDocumentDefinition, docPos("/w/f.c", 0, 4)))...)
	h.writeRaw(batch)

	first := h.nextFrame()
	if first.idString() != "2" || first.Error != nil || strings.TrimSpace(string(first.Result)) != "[]" {
		t.Fatalf("definition response: %s", first.Raw)
	}
	h.writeFramed(rawRequest(t, 3, protocol.MethodShutdown, nil))
	second := h.nextFrame()
	if second.idString() != "3" || second.Error != nil || string(second.Result) != "null" {
		t.Fatalf("shutdown response: %s", second.Raw)
	}
	h.writeFramed(rawNotification(t, protocol.MethodExit, nil))
	sr := h.waitServe()
	if sr.code != lsp.ExitSuccess || sr.err != nil {
		t.Fatalf("serve result = %+v", sr)
	}
	if svc.count("DidOpen") != 1 || svc.count("Definition") != 1 {
		t.Fatalf("service calls: %+v", svc.order())
	}
}

func TestFramingInvalidJSONRecovers(t *testing.T) {
	h := newRawHarness(t, &fakeService{}, newFakeResolver())
	h.writeFramed([]byte(`{not json`))
	resp := h.nextFrame()
	if resp.Error == nil || resp.Error.Code != -32700 {
		t.Fatalf("invalid JSON response: %s", resp.Raw)
	}
	if string(resp.ID) != "null" {
		t.Fatalf("parse error id = %s, want null", resp.ID)
	}
	h.writeFramed(rawRequest(t, 1, protocol.MethodInitialize, map[string]any{"capabilities": map[string]any{}}))
	ok := h.nextFrame()
	if ok.Error != nil || ok.idString() != "1" {
		t.Fatalf("initialize after parse error: %s", ok.Raw)
	}
}

func TestFramingInvalidHeadersCloseConnection(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"non-numeric length", "Content-Length: abc\r\n\r\n"},
		{"negative length", "Content-Length: -1\r\n\r\n"},
		{"zero length", "Content-Length: 0\r\n\r\n"},
		{"missing length", "Content-Type: application/json\r\n\r\n{}"},
		{"header without colon", "garbage\r\n\r\n"},
		{"oversized length", "Content-Length: 2147483648\r\n\r\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newRawHarness(t, &fakeService{}, newFakeResolver())
			h.writeRaw([]byte(tc.raw))
			res := h.waitServe()
			if res.code != lsp.ExitNoShutdown {
				t.Fatalf("exit code = %d, want 1", res.code)
			}
			if res.err == nil {
				t.Fatalf("expected framing error for %q", tc.raw)
			}
		})
	}
}

func TestFramingEOFVariants(t *testing.T) {
	t.Run("clean EOF between frames", func(t *testing.T) {
		h := newRawHarness(t, &fakeService{}, newFakeResolver())
		h.writeFramed(rawRequest(t, 1, protocol.MethodInitialize, map[string]any{"capabilities": map[string]any{}}))
		if resp := h.nextFrame(); resp.Error != nil {
			t.Fatalf("initialize: %s", resp.Raw)
		}
		_ = h.client.Close()
		res := h.waitServe()
		if res.code != lsp.ExitNoShutdown || res.err != nil {
			t.Fatalf("serve result = %+v, want code 1 nil error", res)
		}
	})
	t.Run("EOF mid header", func(t *testing.T) {
		h := newRawHarness(t, &fakeService{}, newFakeResolver())
		h.writeRaw([]byte("Content-Length: 10\r\n"))
		_ = h.client.Close()
		res := h.waitServe()
		if res.code != lsp.ExitNoShutdown || res.err == nil {
			t.Fatalf("serve result = %+v, want code 1 error", res)
		}
	})
	t.Run("EOF mid body", func(t *testing.T) {
		h := newRawHarness(t, &fakeService{}, newFakeResolver())
		h.writeRaw([]byte("Content-Length: 100\r\n\r\n{\"a\""))
		_ = h.client.Close()
		res := h.waitServe()
		if res.code != lsp.ExitNoShutdown || res.err == nil {
			t.Fatalf("serve result = %+v, want code 1 error", res)
		}
	})
}

func TestFramingUTF8ByteLength(t *testing.T) {
	h := newRawHarness(t, &fakeService{}, newFakeResolver())
	body := rawRequest(t, 1, protocol.MethodInitialize, map[string]any{
		"capabilities": map[string]any{},
		"clientInfo":   map[string]any{"name": "中文😀"},
	})
	if strings.Contains(string(body), "\\u") {
		t.Fatalf("test body unexpectedly escaped: %s", body)
	}
	h.writeFramed(body)
	resp := h.nextFrame()
	if resp.Error != nil || resp.idString() != "1" {
		t.Fatalf("initialize with UTF-8 params: %s", resp.Raw)
	}

	// Declaring the rune count instead of the byte count truncates the body.
	h2 := newRawHarness(t, &fakeService{}, newFakeResolver())
	wrong := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", utf8.RuneCount(body), body)
	h2.writeRaw([]byte(wrong))
	// The leftover bytes are not a valid header; closing the peer lets the
	// server terminate instead of waiting for more input.
	_ = h2.client.Close()
	res := h2.waitServe()
	if res.code != lsp.ExitNoShutdown {
		t.Fatalf("wrong length exit code = %d, want 1", res.code)
	}
	if res.err == nil {
		t.Fatalf("wrong length frame should end with a transport error")
	}
}

func TestFramingLargeFrameWithinLimit(t *testing.T) {
	h := newRawHarness(t, &fakeService{}, newFakeResolver())
	body := rawRequest(t, 1, protocol.MethodInitialize, map[string]any{
		"capabilities": map[string]any{},
		"clientInfo":   map[string]any{"name": strings.Repeat("a", 200000)},
	})
	h.writeFramed(body)
	resp := h.nextFrame()
	if resp.Error != nil || resp.idString() != "1" {
		t.Fatalf("large frame initialize failed: %s", resp.Raw)
	}
}
