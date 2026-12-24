package lsp

import (
	"context"
	"errors"

	"go.lsp.dev/jsonrpc2"
)

// LSP error codes used by the transport in addition to the JSON-RPC codes.
const (
	codeRequestCancelled jsonrpc2.Code = -32800
	codeServerCancelled  jsonrpc2.Code = -32802
	codeRequestFailed    jsonrpc2.Code = -32803
)

// Cancellation causes distinguish client cancellation, shutdown cancellation,
// timeouts and server-side cancellation. They are attached to request contexts
// with context.WithCancelCause and context.WithDeadlineCause.
var (
	errClientCancel   = errors.New("lsp: request canceled by client")
	errShutdownQueued = errors.New("lsp: queued request canceled by shutdown")
	errRequestTimeout = errors.New("lsp: request timed out")
	errServerCancel   = errors.New("lsp: request canceled by server")
)

func errNotInitialized() *jsonrpc2.Error {
	return jsonrpc2.NewError(jsonrpc2.ServerNotInitialized, "server not initialized")
}

func errInvalidRequest(msg string) *jsonrpc2.Error {
	return jsonrpc2.NewError(jsonrpc2.InvalidRequest, msg)
}

func errMethodNotFound() *jsonrpc2.Error {
	return jsonrpc2.NewError(jsonrpc2.MethodNotFound, "method not found")
}

func errInvalidParams(msg string) *jsonrpc2.Error {
	return jsonrpc2.NewError(jsonrpc2.InvalidParams, msg)
}

func errInternal() *jsonrpc2.Error {
	return jsonrpc2.NewError(jsonrpc2.InternalError, "internal error")
}

func errInitializeFailed(err error) *jsonrpc2.Error {
	return jsonrpc2.NewError(jsonrpc2.InternalError, "lwclangd: initialize failed: "+err.Error())
}

func errParse() *jsonrpc2.Error {
	return jsonrpc2.NewError(jsonrpc2.ParseError, "parse error")
}

func mapContextError(ctx context.Context) *jsonrpc2.Error {
	cause := context.Cause(ctx)
	if cause == nil {
		cause = ctx.Err()
	}
	return mapCancelCause(cause)
}

func mapCancelCause(cause error) *jsonrpc2.Error {
	switch {
	case errors.Is(cause, errClientCancel), errors.Is(cause, errShutdownQueued):
		return jsonrpc2.NewError(codeRequestCancelled, "request cancelled")
	case errors.Is(cause, errRequestTimeout):
		return jsonrpc2.NewError(codeServerCancelled, "request timed out")
	default:
		return jsonrpc2.NewError(codeServerCancelled, "request cancelled by server")
	}
}
