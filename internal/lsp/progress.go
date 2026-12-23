package lsp

import (
	"context"
	"strconv"
	"sync"
	"time"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

// ProgressReporter emits LSP window/workDoneProgress progress notifications
// ($/progress). Every token passed to Begin is closed by exactly one End,
// including when the connection ends or the operation is abandoned. Report and
// End calls for a token that is not open are ignored.
type ProgressReporter interface {
	Begin(token protocol.ProgressToken, title string, cancellable bool)
	Report(token protocol.ProgressToken, message string, percentage *uint32)
	End(token protocol.ProgressToken, message string)
}

// ProgressStarter receives the connection's ProgressReporter when Serve
// starts. ctx is canceled when the connection ends. The starter must not block.
type ProgressStarter func(ctx context.Context, reporter ProgressReporter)

const progressWriteTimeout = 2 * time.Second

type progressReporter struct {
	sess *session

	mu     sync.Mutex
	closed bool
	open   map[string]protocol.ProgressToken
}

func newProgressReporter(sess *session) *progressReporter {
	return &progressReporter{sess: sess, open: make(map[string]protocol.ProgressToken)}
}

func progressTokenKey(token protocol.ProgressToken) (string, bool) {
	switch v := token.(type) {
	case protocol.Integer:
		return "i:" + strconv.FormatInt(int64(v), 10), true
	case protocol.String:
		return "s:" + string(v), true
	default:
		return "", false
	}
}

// Begin implements ProgressReporter.
func (p *progressReporter) Begin(token protocol.ProgressToken, title string, cancellable bool) {
	key, ok := progressTokenKey(token)
	if !ok {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if _, exists := p.open[key]; exists {
		p.sendEnd(token, "restarted")
	}
	p.open[key] = token
	c := cancellable
	p.send(protocol.WorkDoneProgressBegin{
		Kind:        "begin",
		Title:       title,
		Cancellable: &c,
	}, token)
}

// Report implements ProgressReporter.
func (p *progressReporter) Report(token protocol.ProgressToken, message string, percentage *uint32) {
	key, ok := progressTokenKey(token)
	if !ok {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if _, exists := p.open[key]; !exists {
		return
	}
	report := protocol.WorkDoneProgressReport{Kind: "report", Percentage: percentage}
	if message != "" {
		msg := message
		report.Message = &msg
	}
	p.send(report, token)
}

// End implements ProgressReporter.
func (p *progressReporter) End(token protocol.ProgressToken, message string) {
	key, ok := progressTokenKey(token)
	if !ok {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if _, exists := p.open[key]; !exists {
		return
	}
	delete(p.open, key)
	p.sendEnd(token, message)
}

// closeAll ends every open progress token and rejects later updates.
func (p *progressReporter) closeAll(message string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	for key, token := range p.open {
		delete(p.open, key)
		p.sendEnd(token, message)
	}
}

func (p *progressReporter) sendEnd(token protocol.ProgressToken, message string) {
	end := protocol.WorkDoneProgressEnd{Kind: "end"}
	if message != "" {
		msg := message
		end.Message = &msg
	}
	p.send(end, token)
}

// send marshals and writes one $/progress notification. The caller holds p.mu.
func (p *progressReporter) send(value any, token protocol.ProgressToken) {
	rawValue, err := protocol.Marshal(value)
	if err != nil {
		return
	}
	rawParams, err := protocol.Marshal(protocol.ProgressParams{
		Token: token,
		Value: protocol.LSPAny(rawValue),
	})
	if err != nil {
		return
	}
	msg := jsonrpc2.NewNotification(protocol.MethodProgress, jsonrpc2.RawMessage(rawParams))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(p.sess.ctx), progressWriteTimeout)
	defer cancel()
	if _, err := p.sess.stream.Write(ctx, msg); err != nil {
		p.sess.logger.Debug("progress notification write failed", "error", err)
	}
}
