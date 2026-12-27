package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"go.lsp.dev/jsonrpc2"
)

// Notifier sends one server-to-client JSON-RPC notification. It is valid only
// for the duration of the callback that received it.
type Notifier func(method string, params any) error

const noticeWriteTimeout = 2 * time.Second

// notify marshals params and writes one JSON-RPC notification to the stream.
func (sess *session) notify(method string, params any) error {
	var raw jsonrpc2.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("lsp: marshal notification %s: %w", method, err)
		}
		raw = jsonrpc2.RawMessage(b)
	}
	msg := jsonrpc2.NewNotification(method, raw)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(sess.ctx), noticeWriteTimeout)
	defer cancel()
	if _, err := sess.stream.Write(ctx, msg); err != nil {
		return fmt.Errorf("lsp: write notification %s: %w", method, err)
	}
	return nil
}
