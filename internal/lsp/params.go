package lsp

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"lwclangd/internal/model"
)

func isJSONNull(raw []byte) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func validateRawDocumentURI(params jsonrpc2.RawMessage) *jsonrpc2.Error {
	if len(params) == 0 || isJSONNull(params) {
		return errInvalidParams("missing params")
	}
	var probe struct {
		TextDocument *struct {
			URI *string `json:"uri"`
		} `json:"textDocument"`
	}
	if err := json.Unmarshal(params, &probe); err != nil {
		return errInvalidParams("invalid params")
	}
	if probe.TextDocument == nil || probe.TextDocument.URI == nil {
		return errInvalidParams("missing textDocument.uri")
	}
	if err := validateURIString(*probe.TextDocument.URI); err != nil {
		return errInvalidParams("invalid URI")
	}
	return nil
}

func validateURIString(s string) error {
	if s == "" {
		return ErrInvalidURI
	}
	u, err := url.Parse(s)
	if err != nil {
		return ErrInvalidURI
	}
	if !strings.EqualFold(u.Scheme, "file") {
		return ErrInvalidURI
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return ErrInvalidURI
	}
	return nil
}

func (sess *session) resolveURI(u uri.URI) (model.FileID, string, *jsonrpc2.Error) {
	path, err := URIToPath(u)
	if err != nil {
		return 0, "", errInvalidParams("invalid URI")
	}
	if sess.srv.resolver == nil {
		return 0, "", errInternal()
	}
	sess.resolverMu.Lock()
	if id, ok := sess.srv.resolver.FileID(path); ok && id != 0 {
		sess.resolverMu.Unlock()
		return id, path, nil
	}
	id, err := sess.srv.resolver.EnsureFile(path)
	sess.resolverMu.Unlock()
	if err != nil {
		sess.logger.Warn("ensure file failed", "error", err)
		return 0, "", errInternal()
	}
	if id == 0 {
		return 0, "", errInternal()
	}
	return id, path, nil
}

func (sess *session) ensureURI(u uri.URI) (model.FileID, string, *jsonrpc2.Error) {
	path, err := URIToPath(u)
	if err != nil {
		return 0, "", errInvalidParams("invalid URI")
	}
	if sess.srv.resolver == nil {
		return 0, "", errInternal()
	}
	sess.resolverMu.Lock()
	id, err := sess.srv.resolver.EnsureFile(path)
	sess.resolverMu.Unlock()
	if err != nil {
		sess.logger.Warn("ensure file failed", "error", err)
		return 0, "", errInternal()
	}
	if id == 0 {
		return 0, "", errInternal()
	}
	return id, path, nil
}

func (sess *session) pathFor(file model.FileID) (string, bool) {
	if sess.srv.resolver == nil {
		return "", false
	}
	sess.resolverMu.Lock()
	path, ok := sess.srv.resolver.Path(file)
	sess.resolverMu.Unlock()
	return path, ok
}

func (sess *session) parseQuery(spec methodSpec, params jsonrpc2.RawMessage) (queryRequest, *jsonrpc2.Error) {
	switch spec.kind {
	case queryStatus:
		return queryRequest{kind: queryStatus}, nil
	case queryWorkspaceSymbol:
		return sess.parseWorkspaceSymbolQuery(params)
	case queryDocumentSymbol:
		return sess.parseDocumentSymbolQuery(params)
	case querySemanticTokens:
		return sess.parseSemanticTokensQuery(params)
	case queryRename:
		return sess.parseRenameQuery(params)
	case queryIncomingCalls, queryOutgoingCalls:
		return sess.parseCallHierarchyCallQuery(spec.kind, params)
	default:
		return sess.parsePositionQuery(spec.kind, params)
	}
}

// parseRenameQuery parses textDocument/rename params: a position plus the new
// identifier name (missing newName is an invalid request).
func (sess *session) parseRenameQuery(params jsonrpc2.RawMessage) (queryRequest, *jsonrpc2.Error) {
	if rpcErr := validateRawDocumentURI(params); rpcErr != nil {
		return queryRequest{}, rpcErr
	}
	var p protocol.RenameParams
	if err := protocol.Unmarshal(params, &p); err != nil {
		return queryRequest{}, errInvalidParams("invalid params")
	}
	if p.NewName == "" {
		return queryRequest{}, errInvalidParams("missing newName")
	}
	file, _, rpcErr := sess.resolveURI(p.TextDocument.URI)
	if rpcErr != nil {
		return queryRequest{}, rpcErr
	}
	idx := sess.lineIndex(file)
	off := idx.ByteOffsetAt(clampInt(p.Position.Line), clampInt(p.Position.Character))
	return queryRequest{
		kind:    queryRename,
		file:    file,
		offset:  clampOffset(off),
		newName: p.NewName,
	}, nil
}

func (sess *session) parsePositionQuery(kind queryKind, params jsonrpc2.RawMessage) (queryRequest, *jsonrpc2.Error) {
	if rpcErr := validateRawDocumentURI(params); rpcErr != nil {
		return queryRequest{}, rpcErr
	}
	var doc protocol.TextDocumentIdentifier
	var pos protocol.Position
	switch kind {
	case queryDefinition:
		var p protocol.DefinitionParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		doc, pos = p.TextDocument, p.Position
	case queryImplementation:
		var p protocol.ImplementationParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		doc, pos = p.TextDocument, p.Position
	case queryDeclaration:
		var p protocol.DeclarationParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		doc, pos = p.TextDocument, p.Position
	case queryTypeDefinition:
		var p protocol.TypeDefinitionParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		doc, pos = p.TextDocument, p.Position
	case queryHover:
		var p protocol.HoverParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		doc, pos = p.TextDocument, p.Position
	case queryCompletion:
		var p protocol.CompletionParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		doc, pos = p.TextDocument, p.Position
	case querySignatureHelp:
		var p protocol.SignatureHelpParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		doc, pos = p.TextDocument, p.Position
	case queryDocumentHighlight:
		var p protocol.DocumentHighlightParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		doc, pos = p.TextDocument, p.Position
	case queryReferences:
		var p protocol.ReferenceParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		doc, pos = p.TextDocument, p.Position
		req := queryRequest{kind: kind, includeDeclaration: p.Context.IncludeDeclaration}
		file, _, rpcErr := sess.resolveURI(doc.URI)
		if rpcErr != nil {
			return req, rpcErr
		}
		idx := sess.lineIndex(file)
		off := idx.ByteOffsetAt(clampInt(pos.Line), clampInt(pos.Character))
		req.file = file
		req.offset = clampOffset(off)
		return req, nil
	case queryPrepareRename:
		var p protocol.PrepareRenameParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		doc, pos = p.TextDocument, p.Position
	case queryPrepareCallHierarchy:
		var p protocol.CallHierarchyPrepareParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		doc, pos = p.TextDocument, p.Position
	default:
		return queryRequest{}, errInvalidParams("invalid params")
	}
	file, _, rpcErr := sess.resolveURI(doc.URI)
	if rpcErr != nil {
		return queryRequest{}, rpcErr
	}
	idx := sess.lineIndex(file)
	off := idx.ByteOffsetAt(clampInt(pos.Line), clampInt(pos.Character))
	return queryRequest{
		kind:   kind,
		file:   file,
		offset: clampOffset(off),
	}, nil
}

func (sess *session) parseDocumentSymbolQuery(params jsonrpc2.RawMessage) (queryRequest, *jsonrpc2.Error) {
	if rpcErr := validateRawDocumentURI(params); rpcErr != nil {
		return queryRequest{}, rpcErr
	}
	var p protocol.DocumentSymbolParams
	if err := protocol.Unmarshal(params, &p); err != nil {
		return queryRequest{}, errInvalidParams("invalid params")
	}
	file, _, rpcErr := sess.resolveURI(p.TextDocument.URI)
	if rpcErr != nil {
		return queryRequest{}, rpcErr
	}
	return queryRequest{kind: queryDocumentSymbol, file: file}, nil
}

func (sess *session) parseSemanticTokensQuery(params jsonrpc2.RawMessage) (queryRequest, *jsonrpc2.Error) {
	if rpcErr := validateRawDocumentURI(params); rpcErr != nil {
		return queryRequest{}, rpcErr
	}
	var p protocol.SemanticTokensParams
	if err := protocol.Unmarshal(params, &p); err != nil {
		return queryRequest{}, errInvalidParams("invalid params")
	}
	file, _, rpcErr := sess.resolveURI(p.TextDocument.URI)
	if rpcErr != nil {
		return queryRequest{}, rpcErr
	}
	return queryRequest{kind: querySemanticTokens, file: file}, nil
}

func (sess *session) parseWorkspaceSymbolQuery(params jsonrpc2.RawMessage) (queryRequest, *jsonrpc2.Error) {
	if len(params) == 0 || isJSONNull(params) {
		return queryRequest{}, errInvalidParams("missing params")
	}
	var p protocol.WorkspaceSymbolParams
	if err := protocol.Unmarshal(params, &p); err != nil {
		return queryRequest{}, errInvalidParams("invalid params")
	}
	return queryRequest{kind: queryWorkspaceSymbol, query: p.Query}, nil
}

func clampInt(v uint32) int {
	const maxInt = int(^uint(0) >> 1)
	if uint64(v) > uint64(maxInt) {
		return maxInt
	}
	return int(v)
}

func clampOffset(off int) uint32 {
	if off < 0 {
		return 0
	}
	if uint64(off) > uint64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(off)
}

// parseCallHierarchyCallQuery parses callHierarchy/incomingCalls and
// callHierarchy/outgoingCalls params. The item is identified by its URI and
// the start of its selectionRange (the symbol's name token); the server
// deliberately keeps no cross-request state, so the item is re-resolved from
// those two coordinates (D37/D74).
// validateRawCallItemURI probes the raw item.uri before protocol.Unmarshal,
// which normalizes a relative string into an absolute file URI and would
// otherwise hide a malformed client request.
func validateRawCallItemURI(params jsonrpc2.RawMessage) *jsonrpc2.Error {
	var probe struct {
		Item *struct {
			URI *string `json:"uri"`
		} `json:"item"`
	}
	if err := json.Unmarshal(params, &probe); err != nil {
		return errInvalidParams("invalid params")
	}
	if probe.Item == nil || probe.Item.URI == nil {
		return errInvalidParams("missing item.uri")
	}
	if err := validateURIString(*probe.Item.URI); err != nil {
		return errInvalidParams("invalid URI")
	}
	return nil
}

func (sess *session) parseCallHierarchyCallQuery(kind queryKind, params jsonrpc2.RawMessage) (queryRequest, *jsonrpc2.Error) {
	if len(params) == 0 || isJSONNull(params) {
		return queryRequest{}, errInvalidParams("missing params")
	}
	if rpcErr := validateRawCallItemURI(params); rpcErr != nil {
		return queryRequest{}, rpcErr
	}
	var (
		uriStr string
		start  protocol.Position
	)
	switch kind {
	case queryIncomingCalls:
		var p protocol.CallHierarchyIncomingCallsParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		uriStr = string(p.Item.URI)
		start = p.Item.SelectionRange.Start
	case queryOutgoingCalls:
		var p protocol.CallHierarchyOutgoingCallsParams
		if err := protocol.Unmarshal(params, &p); err != nil {
			return queryRequest{}, errInvalidParams("invalid params")
		}
		uriStr = string(p.Item.URI)
		start = p.Item.SelectionRange.Start
	default:
		return queryRequest{}, errInvalidParams("invalid params")
	}
	if strings.TrimSpace(uriStr) == "" {
		return queryRequest{}, errInvalidParams("missing item.uri")
	}
	if err := validateURIString(uriStr); err != nil {
		return queryRequest{}, errInvalidParams("invalid URI")
	}
	file, _, rpcErr := sess.resolveURI(uri.URI(uriStr))
	if rpcErr != nil {
		return queryRequest{}, rpcErr
	}
	idx := sess.lineIndex(file)
	off := idx.ByteOffsetAt(clampInt(start.Line), clampInt(start.Character))
	return queryRequest{
		kind:   kind,
		file:   file,
		offset: clampOffset(off),
	}, nil
}
