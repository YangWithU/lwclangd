package lsp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
)

func FuzzServerInput(f *testing.F) {
	f.Add([]byte(""))
	f.Add(frameBytes([]byte(`{bad`)))
	f.Add(frameBytes([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`)))
	f.Add([]byte("Content-Length: abc\r\n\r\n"))
	f.Add([]byte("Content-Length: 999999999999\r\n\r\n"))
	f.Add(append(frameBytes([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`)),
		frameBytes([]byte(`{"jsonrpc":"2.0","method":"exit"}`))...))
	f.Fuzz(func(t *testing.T, data []byte) {
		svc := &fakeService{}
		res := newFakeResolver()
		srv := lsp.NewServer(svc, res, lsp.WithRequestTimeout(time.Second))
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = srv.Run(ctx, bytes.NewReader(data), io.Discard)
	})
}

func FuzzRequestParams(f *testing.F) {
	f.Add([]byte(`{"textDocument":{"uri":"file:///w/a.c"},"position":{"line":0,"character":0}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`[]`))
	f.Add([]byte(`{"textDocument":{"uri":"file:///w/a b#c%?d.c"},"position":{"line":100,"character":999}}`))
	f.Add([]byte(`{"textDocument":{"uri":"file:///C:/x.c"},"position":{"line":0,"character":0}}`))
	f.Add([]byte(`{"textDocument":{"uri":"untitled:x"},"position":{"line":0,"character":0}}`))
	f.Fuzz(func(t *testing.T, params []byte) {
		svc := &fakeService{}
		res := newFakeResolver()
		srv := lsp.NewServer(svc, res, lsp.WithRequestTimeout(time.Second))
		var in bytes.Buffer
		initBody, _ := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: 1, Method: protocol.MethodInitialize, Params: json.RawMessage(`{"capabilities":{}}`)})
		in.Write(frameBytes(initBody))
		openBody, _ := json.Marshal(rpcNotification{JSONRPC: "2.0", Method: protocol.MethodTextDocumentDidOpen, Params: json.RawMessage(`{"textDocument":{"uri":"file:///w/a.c","languageId":"c","version":1,"text":"int x;"}}`)})
		in.Write(frameBytes(openBody))
		reqBody, _ := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: 2, Method: protocol.MethodTextDocumentDefinition, Params: json.RawMessage(params)})
		in.Write(frameBytes(reqBody))
		shutdownBody, _ := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: 3, Method: protocol.MethodShutdown})
		in.Write(frameBytes(shutdownBody))
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = srv.Run(ctx, bytes.NewReader(in.Bytes()), io.Discard)
	})
}
