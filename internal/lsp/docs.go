package lsp

import (
	"encoding/json"
	"os"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"lwclangd/internal/model"
	"lwclangd/internal/text"
)

type document struct {
	text []byte
	idx  text.LineIndex
	open bool
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func (sess *session) lineIndex(file model.FileID) text.LineIndex {
	sess.docsMu.RLock()
	doc := sess.docs[file]
	if doc != nil {
		idx := doc.idx
		sess.docsMu.RUnlock()
		return idx
	}
	sess.docsMu.RUnlock()

	textBytes := sess.loadDocumentText(file)
	idx := text.NewLineIndex(textBytes)
	sess.docsMu.Lock()
	if existing := sess.docs[file]; existing != nil {
		idx = existing.idx
	} else {
		sess.docs[file] = &document{text: textBytes, idx: idx}
	}
	sess.docsMu.Unlock()
	return idx
}

func (sess *session) loadDocumentText(file model.FileID) []byte {
	if fn := sess.srv.cfg.documentText; fn != nil {
		if b, ok := fn(file); ok {
			return cloneBytes(b)
		}
	}
	if p, ok := sess.srv.resolver.(DocumentTextProvider); ok {
		if b, ok := p.DocumentText(file); ok {
			return cloneBytes(b)
		}
	}
	if p, ok := sess.srv.svc.(DocumentTextProvider); ok {
		if b, ok := p.DocumentText(file); ok {
			return cloneBytes(b)
		}
	}
	path, ok := sess.pathFor(file)
	if !ok {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return b
}

func (sess *session) openDocument(file model.FileID, textBytes []byte) {
	idx := text.NewLineIndex(textBytes)
	sess.docsMu.Lock()
	sess.docs[file] = &document{text: textBytes, idx: idx, open: true}
	sess.docsMu.Unlock()
}

func (sess *session) updateDocumentText(file model.FileID, textBytes []byte) {
	idx := text.NewLineIndex(textBytes)
	sess.docsMu.Lock()
	if doc := sess.docs[file]; doc != nil {
		doc.text = textBytes
		doc.idx = idx
	} else {
		sess.docs[file] = &document{text: textBytes, idx: idx}
	}
	sess.docsMu.Unlock()
}

func (sess *session) handleDidOpen(params jsonrpc2.RawMessage) {
	if rpcErr := validateRawDocumentURI(params); rpcErr != nil {
		sess.logger.Debug("ignoring didOpen with invalid params", "error", rpcErr.Message)
		return
	}
	var p protocol.DidOpenTextDocumentParams
	if err := protocol.Unmarshal(params, &p); err != nil {
		sess.logger.Debug("ignoring malformed didOpen", "error", err)
		return
	}
	file, _, rpcErr := sess.ensureURI(p.TextDocument.URI)
	if rpcErr != nil {
		sess.logger.Debug("ignoring didOpen with invalid URI", "error", rpcErr.Message)
		return
	}
	textBytes := []byte(p.TextDocument.Text)
	sess.openDocument(file, textBytes)
	if sess.srv.svc == nil {
		return
	}
	if err := sess.srv.svc.DidOpen(sess.ctx, file, cloneBytes(textBytes)); err != nil {
		sess.logger.Warn("service DidOpen failed", "error", err)
	}
}

func (sess *session) handleDidChange(params jsonrpc2.RawMessage) {
	if rpcErr := validateRawDocumentURI(params); rpcErr != nil {
		sess.logger.Debug("ignoring didChange with invalid params", "error", rpcErr.Message)
		return
	}
	var p protocol.DidChangeTextDocumentParams
	if err := protocol.Unmarshal(params, &p); err != nil {
		sess.logger.Debug("ignoring malformed didChange", "error", err)
		return
	}
	file, _, rpcErr := sess.resolveURI(p.TextDocument.URI)
	if rpcErr != nil {
		sess.logger.Debug("ignoring didChange with invalid URI", "error", rpcErr.Message)
		return
	}
	edits, ok := sess.applyContentChanges(file, p.ContentChanges)
	if !ok {
		return
	}
	if sess.srv.svc == nil {
		return
	}
	if err := sess.srv.svc.DidChange(sess.ctx, file, edits); err != nil {
		sess.logger.Warn("service DidChange failed", "error", err)
	}
}

func (sess *session) applyContentChanges(file model.FileID, changes []protocol.TextDocumentContentChangeEvent) ([]Edit, bool) {
	sess.docsMu.Lock()
	defer sess.docsMu.Unlock()
	doc := sess.docs[file]
	if doc == nil || !doc.open || len(changes) == 0 {
		return nil, false
	}
	cur := doc.text
	edits := make([]Edit, 0, len(changes))
	for _, change := range changes {
		switch ev := change.(type) {
		case *protocol.TextDocumentContentChangeWholeDocument:
			if ev == nil {
				continue
			}
			edits = append(edits, Edit{Start: 0, End: uint32(len(cur)), NewText: ev.Text})
			cur = []byte(ev.Text)
		case *protocol.TextDocumentContentChangePartial:
			if ev == nil {
				continue
			}
			idx := text.NewLineIndex(cur)
			start := idx.ByteOffsetAt(clampInt(ev.Range.Start.Line), clampInt(ev.Range.Start.Character))
			end := idx.ByteOffsetAt(clampInt(ev.Range.End.Line), clampInt(ev.Range.End.Character))
			if start < 0 {
				start = 0
			}
			if end < start {
				end = start
			}
			if end > len(cur) {
				end = len(cur)
			}
			edits = append(edits, Edit{Start: uint32(start), End: uint32(end), NewText: ev.Text})
			next := make([]byte, 0, len(cur)-(end-start)+len(ev.Text))
			next = append(next, cur[:start]...)
			next = append(next, ev.Text...)
			next = append(next, cur[end:]...)
			cur = next
		default:
			continue
		}
	}
	if len(edits) == 0 {
		return nil, false
	}
	doc.text = cur
	doc.idx = text.NewLineIndex(cur)
	return edits, true
}

func (sess *session) handleDidClose(params jsonrpc2.RawMessage) {
	if rpcErr := validateRawDocumentURI(params); rpcErr != nil {
		sess.logger.Debug("ignoring didClose with invalid params", "error", rpcErr.Message)
		return
	}
	var p protocol.DidCloseTextDocumentParams
	if err := protocol.Unmarshal(params, &p); err != nil {
		sess.logger.Debug("ignoring malformed didClose", "error", err)
		return
	}
	file, _, rpcErr := sess.resolveURI(p.TextDocument.URI)
	if rpcErr != nil {
		sess.logger.Debug("ignoring didClose with invalid URI", "error", rpcErr.Message)
		return
	}
	sess.docsMu.Lock()
	doc := sess.docs[file]
	if doc == nil || !doc.open {
		sess.docsMu.Unlock()
		return
	}
	doc.open = false
	sess.docsMu.Unlock()
	if sess.srv.svc == nil {
		return
	}
	if err := sess.srv.svc.DidClose(sess.ctx, file); err != nil {
		sess.logger.Warn("service DidClose failed", "error", err)
	}
}

func (sess *session) handleDidSave(params jsonrpc2.RawMessage) {
	if rpcErr := validateRawDocumentURI(params); rpcErr != nil {
		sess.logger.Debug("ignoring didSave with invalid params", "error", rpcErr.Message)
		return
	}
	var p protocol.DidSaveTextDocumentParams
	if err := protocol.Unmarshal(params, &p); err != nil {
		sess.logger.Debug("ignoring malformed didSave", "error", err)
		return
	}
	file, _, rpcErr := sess.resolveURI(p.TextDocument.URI)
	if rpcErr != nil {
		sess.logger.Debug("ignoring didSave with invalid URI", "error", rpcErr.Message)
		return
	}
	var textBytes []byte
	if p.Text != nil {
		textBytes = []byte(*p.Text)
		sess.updateDocumentText(file, textBytes)
	}
	if sess.srv.svc == nil {
		return
	}
	if err := sess.srv.svc.DidSave(sess.ctx, file, cloneBytes(textBytes)); err != nil {
		sess.logger.Warn("service DidSave failed", "error", err)
	}
}

func (sess *session) handleDidChangeWatchedFiles(params jsonrpc2.RawMessage) {
	if len(params) == 0 || isJSONNull(params) {
		return
	}
	var raw struct {
		Changes []struct {
			URI  string `json:"uri"`
			Type uint32 `json:"type"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(params, &raw); err != nil {
		sess.logger.Debug("ignoring malformed didChangeWatchedFiles", "error", err)
		return
	}
	events := make([]FileEvent, 0, len(raw.Changes))
	for _, change := range raw.Changes {
		if err := validateURIString(change.URI); err != nil {
			sess.logger.Debug("ignoring watched file event with invalid URI")
			continue
		}
		u, err := uri.Parse(change.URI)
		if err != nil {
			continue
		}
		path, err := URIToPath(u)
		if err != nil {
			continue
		}
		var kind FileChangeKind
		switch protocol.FileChangeType(change.Type) {
		case protocol.FileChangeTypeCreated:
			kind = FileCreated
		case protocol.FileChangeTypeChanged:
			kind = FileChanged
		case protocol.FileChangeTypeDeleted:
			kind = FileDeleted
		default:
			continue
		}
		if kind != FileDeleted && sess.srv.resolver != nil {
			sess.resolverMu.Lock()
			_, err := sess.srv.resolver.EnsureFile(path)
			sess.resolverMu.Unlock()
			if err != nil {
				sess.logger.Warn("ensure watched file failed", "error", err)
			}
		}
		events = append(events, FileEvent{Path: path, Kind: kind})
	}
	if sess.srv.svc == nil {
		return
	}
	if err := sess.srv.svc.DidChangeWatchedFiles(sess.ctx, events); err != nil {
		sess.logger.Warn("service DidChangeWatchedFiles failed", "error", err)
	}
}
