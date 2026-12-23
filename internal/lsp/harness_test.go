package lsp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
)

type callRecord struct {
	Method  string
	File    model.FileID
	Offset  uint32
	Text    string
	HasText bool
	Edits   []lsp.Edit
	Events  []lsp.FileEvent
	Query   string
	Limit   int
}

type fakeService struct {
	mu    sync.Mutex
	calls []callRecord

	definition       func(context.Context, lsp.DefinitionRequest) ([]lsp.Location, error)
	implementation   func(context.Context, lsp.DefinitionRequest) ([]lsp.Location, error)
	declaration      func(context.Context, lsp.DefinitionRequest) ([]lsp.Location, error)
	typeDefinition   func(context.Context, lsp.DefinitionRequest) ([]lsp.Location, error)
	hover            func(context.Context, lsp.HoverRequest) (*lsp.Hover, error)
	completion       func(context.Context, lsp.CompletionRequest) (*lsp.CompletionList, error)
	signatureHelp    func(context.Context, lsp.SignatureHelpRequest) (*lsp.SignatureHelp, error)
	documentSymbols  func(context.Context, model.FileID) ([]lsp.DocumentSymbol, error)
	semanticTokens   func(context.Context, model.FileID) ([]lsp.SemanticToken, error)
	workspaceSymbols func(context.Context, lsp.WorkspaceSymbolRequest) ([]lsp.WorkspaceSymbol, error)
	highlights       func(context.Context, lsp.HighlightRequest) ([]lsp.Highlight, error)
	references       func(context.Context, lsp.ReferencesRequest) ([]lsp.Location, error)
	prepareRename    func(context.Context, lsp.PrepareRenameRequest) (*lsp.PrepareRenameResult, error)
	prepareCalls     func(context.Context, lsp.CallHierarchyRequest) ([]lsp.CallHierarchyItem, error)
	incomingCalls    func(context.Context, lsp.CallHierarchyRequest) ([]lsp.CallHierarchyIncomingCall, error)
	outgoingCalls    func(context.Context, lsp.CallHierarchyRequest) ([]lsp.CallHierarchyOutgoingCall, error)
	rename           func(context.Context, lsp.RenameRequest) (*lsp.RenamePlan, error)
	didOpen          func(context.Context, model.FileID, []byte) error
	didChange        func(context.Context, model.FileID, []lsp.Edit) error
	didSave          func(context.Context, model.FileID, []byte) error
	didClose         func(context.Context, model.FileID) error
	watched          func(context.Context, []lsp.FileEvent) error
	status           func(context.Context) (lsp.Status, error)
}

func (f *fakeService) record(rec callRecord) {
	f.mu.Lock()
	f.calls = append(f.calls, rec)
	f.mu.Unlock()
}

func (f *fakeService) records() []callRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]callRecord, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *fakeService) order() []string {
	recs := f.records()
	out := make([]string, len(recs))
	for i := range recs {
		out[i] = recs[i].Method
	}
	return out
}

func (f *fakeService) count(method string) int {
	n := 0
	for _, rec := range f.records() {
		if rec.Method == method {
			n++
		}
	}
	return n
}

func (f *fakeService) Definition(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
	f.record(callRecord{Method: "Definition", File: req.File, Offset: req.Offset})
	if f.definition != nil {
		return f.definition(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) Implementation(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
	f.record(callRecord{Method: "Implementation", File: req.File, Offset: req.Offset})
	if f.implementation != nil {
		return f.implementation(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) Declaration(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
	f.record(callRecord{Method: "Declaration", File: req.File, Offset: req.Offset})
	if f.declaration != nil {
		return f.declaration(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) TypeDefinition(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
	f.record(callRecord{Method: "TypeDefinition", File: req.File, Offset: req.Offset})
	if f.typeDefinition != nil {
		return f.typeDefinition(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) Hover(ctx context.Context, req lsp.HoverRequest) (*lsp.Hover, error) {
	f.record(callRecord{Method: "Hover", File: req.File, Offset: req.Offset})
	if f.hover != nil {
		return f.hover(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) Completion(ctx context.Context, req lsp.CompletionRequest) (*lsp.CompletionList, error) {
	f.record(callRecord{Method: "Completion", File: req.File, Offset: req.Offset})
	if f.completion != nil {
		return f.completion(ctx, req)
	}
	return &lsp.CompletionList{}, nil
}

func (f *fakeService) SignatureHelp(ctx context.Context, req lsp.SignatureHelpRequest) (*lsp.SignatureHelp, error) {
	f.record(callRecord{Method: "SignatureHelp", File: req.File, Offset: req.Offset})
	if f.signatureHelp != nil {
		return f.signatureHelp(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) DocumentSymbols(ctx context.Context, file model.FileID) ([]lsp.DocumentSymbol, error) {
	f.record(callRecord{Method: "DocumentSymbols", File: file})
	if f.documentSymbols != nil {
		return f.documentSymbols(ctx, file)
	}
	return nil, nil
}

func (f *fakeService) SemanticTokens(ctx context.Context, file model.FileID) ([]lsp.SemanticToken, error) {
	f.record(callRecord{Method: "SemanticTokens", File: file})
	if f.semanticTokens != nil {
		return f.semanticTokens(ctx, file)
	}
	return nil, nil
}

func (f *fakeService) WorkspaceSymbols(ctx context.Context, req lsp.WorkspaceSymbolRequest) ([]lsp.WorkspaceSymbol, error) {
	f.record(callRecord{Method: "WorkspaceSymbols", Query: req.Query, Limit: req.Limit})
	if f.workspaceSymbols != nil {
		return f.workspaceSymbols(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) DocumentHighlights(ctx context.Context, req lsp.HighlightRequest) ([]lsp.Highlight, error) {
	f.record(callRecord{Method: "DocumentHighlights", File: req.File, Offset: req.Offset})
	if f.highlights != nil {
		return f.highlights(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) References(ctx context.Context, req lsp.ReferencesRequest) ([]lsp.Location, error) {
	f.record(callRecord{Method: "References", File: req.File, Offset: req.Offset})
	if f.references != nil {
		return f.references(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) PrepareCallHierarchy(ctx context.Context, req lsp.CallHierarchyRequest) ([]lsp.CallHierarchyItem, error) {
	f.record(callRecord{Method: "PrepareCallHierarchy", File: req.File, Offset: req.Offset})
	if f.prepareCalls != nil {
		return f.prepareCalls(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) IncomingCalls(ctx context.Context, req lsp.CallHierarchyRequest) ([]lsp.CallHierarchyIncomingCall, error) {
	f.record(callRecord{Method: "IncomingCalls", File: req.File, Offset: req.Offset})
	if f.incomingCalls != nil {
		return f.incomingCalls(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) OutgoingCalls(ctx context.Context, req lsp.CallHierarchyRequest) ([]lsp.CallHierarchyOutgoingCall, error) {
	f.record(callRecord{Method: "OutgoingCalls", File: req.File, Offset: req.Offset})
	if f.outgoingCalls != nil {
		return f.outgoingCalls(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) DidOpen(ctx context.Context, file model.FileID, text []byte) error {
	f.record(callRecord{Method: "DidOpen", File: file, Text: string(text), HasText: text != nil})
	if f.didOpen != nil {
		return f.didOpen(ctx, file, text)
	}
	return nil
}

func (f *fakeService) DidChange(ctx context.Context, file model.FileID, edits []lsp.Edit) error {
	cp := append([]lsp.Edit(nil), edits...)
	f.record(callRecord{Method: "DidChange", File: file, Edits: cp})
	if f.didChange != nil {
		return f.didChange(ctx, file, edits)
	}
	return nil
}

func (f *fakeService) DidSave(ctx context.Context, file model.FileID, text []byte) error {
	f.record(callRecord{Method: "DidSave", File: file, Text: string(text), HasText: text != nil})
	if f.didSave != nil {
		return f.didSave(ctx, file, text)
	}
	return nil
}

func (f *fakeService) DidClose(ctx context.Context, file model.FileID) error {
	f.record(callRecord{Method: "DidClose", File: file})
	if f.didClose != nil {
		return f.didClose(ctx, file)
	}
	return nil
}

func (f *fakeService) DidChangeWatchedFiles(ctx context.Context, events []lsp.FileEvent) error {
	cp := append([]lsp.FileEvent(nil), events...)
	f.record(callRecord{Method: "DidChangeWatchedFiles", Events: cp})
	if f.watched != nil {
		return f.watched(ctx, events)
	}
	return nil
}

func (f *fakeService) Status(ctx context.Context) (lsp.Status, error) {
	f.record(callRecord{Method: "Status"})
	if f.status != nil {
		return f.status(ctx)
	}
	return lsp.Status{}, nil
}

type fakeResolver struct {
	mu          sync.Mutex
	byPath      map[string]model.FileID
	byID        map[model.FileID]string
	next        model.FileID
	ensureCalls []string
	pathCalls   []model.FileID
}

func newFakeResolver() *fakeResolver {
	return &fakeResolver{
		byPath: make(map[string]model.FileID),
		byID:   make(map[model.FileID]string),
		next:   1,
	}
}

func (r *fakeResolver) FileID(path string) (model.FileID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.byPath[path]
	return id, ok
}

func (r *fakeResolver) EnsureFile(path string) (model.FileID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureCalls = append(r.ensureCalls, path)
	if id, ok := r.byPath[path]; ok {
		return id, nil
	}
	id := r.next
	r.next++
	r.byPath[path] = id
	r.byID[id] = path
	return id, nil
}

func (r *fakeResolver) Path(id model.FileID) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pathCalls = append(r.pathCalls, id)
	path, ok := r.byID[id]
	return path, ok
}

func (r *fakeResolver) ensureLog() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.ensureCalls))
	copy(out, r.ensureCalls)
	return out
}

type wireError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type wireMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *wireError      `json:"error"`
	Raw     []byte          `json:"-"`
}

func (m wireMessage) hasID() bool { return len(m.ID) > 0 }

func (m wireMessage) idString() string {
	return strings.TrimSpace(string(m.ID))
}

func (m wireMessage) isNotification() bool { return len(m.ID) == 0 && m.Method != "" }

type frameIO interface {
	ReadFrame(ctx context.Context) ([]byte, int64, error)
	WriteFrame(ctx context.Context, data []byte) (int64, error)
	Close() error
}

type serveResult struct {
	code lsp.ExitCode
	err  error
}

type harness struct {
	t        *testing.T
	svc      *fakeService
	res      *fakeResolver
	server   *lsp.Server
	ctx      context.Context
	cancel   context.CancelFunc
	client   frameIO
	frames   chan wireMessage
	readErr  chan error
	done     chan struct{}
	resMu    sync.Mutex
	serveRes serveResult
	once     sync.Once
}

func newHarness(t *testing.T, opts ...lsp.Option) *harness {
	t.Helper()
	svc := &fakeService{}
	res := newFakeResolver()
	h := newHarnessWith(t, svc, res, opts...)
	return h
}

func newHarnessWith(t *testing.T, svc *fakeService, res *fakeResolver, opts ...lsp.Option) *harness {
	t.Helper()
	clientStream, serverStream := jsonrpc2.NewChannelStreamPair(64)
	server := lsp.NewServer(svc, res, opts...)
	ctx, cancel := context.WithCancel(context.Background())
	h := &harness{
		t:       t,
		svc:     svc,
		res:     res,
		server:  server,
		ctx:     ctx,
		cancel:  cancel,
		client:  clientStream.(frameIO),
		frames:  make(chan wireMessage, 64),
		readErr: make(chan error, 1),
		done:    make(chan struct{}),
	}
	go func() {
		code, err := server.ServeStream(ctx, serverStream)
		h.setServeResult(serveResult{code: code, err: err})
	}()
	go h.readLoop(clientStream.(frameIO))
	t.Cleanup(func() {
		h.close()
	})
	return h
}

func (h *harness) readLoop(f frameIO) {
	for {
		raw, _, err := f.ReadFrame(context.Background())
		if err != nil {
			h.readErr <- err
			return
		}
		cp := make([]byte, len(raw))
		copy(cp, raw)
		var msg wireMessage
		if err := json.Unmarshal(cp, &msg); err != nil {
			h.readErr <- fmt.Errorf("decode server frame %q: %w", cp, err)
			return
		}
		msg.Raw = cp
		h.frames <- msg
	}
}

func (h *harness) setServeResult(res serveResult) {
	h.resMu.Lock()
	h.serveRes = res
	h.resMu.Unlock()
	close(h.done)
}

func (h *harness) close() {
	h.once.Do(func() {
		h.cancel()
		_ = h.client.Close()
		select {
		case <-h.done:
		case <-time.After(3 * time.Second):
			h.t.Errorf("server did not stop after cleanup")
		}
	})
}

func (h *harness) writeFrame(raw []byte) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := h.client.WriteFrame(ctx, raw); err != nil {
		h.t.Fatalf("write frame: %v", err)
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcNotification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func marshalParams(t *testing.T, params any) json.RawMessage {
	t.Helper()
	if params == nil {
		return nil
	}
	switch p := params.(type) {
	case json.RawMessage:
		return p
	case []byte:
		return json.RawMessage(p)
	case string:
		return json.RawMessage(p)
	}
	b, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return b
}

func (h *harness) sendRawRequest(id any, method string, params any) {
	h.t.Helper()
	req := rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: marshalParams(h.t, params)}
	b, err := json.Marshal(req)
	if err != nil {
		h.t.Fatalf("marshal request: %v", err)
	}
	h.writeFrame(b)
}

func (h *harness) sendNotification(method string, params any) {
	h.t.Helper()
	notif := rpcNotification{JSONRPC: "2.0", Method: method, Params: marshalParams(h.t, params)}
	b, err := json.Marshal(notif)
	if err != nil {
		h.t.Fatalf("marshal notification: %v", err)
	}
	h.writeFrame(b)
}

func (h *harness) nextFrame() wireMessage {
	h.t.Helper()
	for {
		select {
		case msg := <-h.frames:
			return msg
		default:
		}
		select {
		case msg := <-h.frames:
			return msg
		case err := <-h.readErr:
			select {
			case msg := <-h.frames:
				return msg
			default:
			}
			h.t.Fatalf("read server frame: %v", err)
		case <-time.After(3 * time.Second):
			h.t.Fatalf("timed out waiting for server frame")
		}
	}
}

func (h *harness) maybeFrame(timeout time.Duration) (wireMessage, bool) {
	select {
	case msg := <-h.frames:
		return msg, true
	case err := <-h.readErr:
		h.t.Fatalf("read server frame: %v", err)
	case <-time.After(timeout):
		return wireMessage{}, false
	}
	return wireMessage{}, false
}

func (h *harness) request(id any, method string, params any) wireMessage {
	h.t.Helper()
	h.sendRawRequest(id, method, params)
	wantID := normalizeID(id)
	for {
		msg := h.nextFrame()
		if msg.Method != "" {
			continue
		}
		if msg.idString() == wantID {
			return msg
		}
	}
}

func (h *harness) initialize() wireMessage {
	h.t.Helper()
	resp := h.request(1, protocol.MethodInitialize, map[string]any{
		"processId":    nil,
		"rootUri":      nil,
		"capabilities": map[string]any{},
	})
	if resp.Error != nil {
		h.t.Fatalf("initialize failed: %+v", resp.Error)
	}
	h.sendNotification(protocol.MethodInitialized, map[string]any{})
	return resp
}

func (h *harness) initializeAndOpen(path, text string) model.FileID {
	h.t.Helper()
	h.initialize()
	id, err := h.res.EnsureFile(path)
	if err != nil {
		h.t.Fatalf("ensure file: %v", err)
	}
	h.sendNotification(protocol.MethodTextDocumentDidOpen, map[string]any{
		"textDocument": map[string]any{
			"uri":        string(lsp.PathToURI(path)),
			"languageId": "c",
			"version":    1,
			"text":       text,
		},
	})
	return id
}

func normalizeID(id any) string {
	switch v := id.(type) {
	case int:
		return fmt.Sprintf("%d", v)
	case string:
		b, _ := json.Marshal(v)
		return string(b)
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func (h *harness) waitServe() serveResult {
	h.t.Helper()
	select {
	case <-h.done:
	case <-time.After(3 * time.Second):
		h.t.Fatalf("server did not return")
	}
	h.resMu.Lock()
	defer h.resMu.Unlock()
	return h.serveRes
}

func docPos(path string, line, char int) map[string]any {
	return map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI(path))},
		"position":     map[string]any{"line": line, "character": char},
	}
}

func decodeResult(t *testing.T, msg wireMessage, out any) {
	t.Helper()
	if msg.Error != nil {
		t.Fatalf("unexpected error response: %+v", msg.Error)
	}
	if msg.Result == nil {
		t.Fatalf("response has no result member: %s", msg.Raw)
	}
	// Protocol types carry union fields (for example ServerCapabilities.
	// TextDocumentSync) whose shape depends on the generated byte-walker
	// decoders. Standard encoding/json cannot fill those interfaces: Go 1.27
	// happens to absorb them via the v2-style UnmarshalJSONFrom hooks while
	// Go 1.26 does not, so the decode must go through protocol.Unmarshal to
	// behave identically on every toolchain.
	if err := protocol.Unmarshal(msg.Result, out); err != nil {
		t.Fatalf("decode result %s: %v", msg.Result, err)
	}
}

func uriForPath(path string) uri.URI { return lsp.PathToURI(path) }

func isClosedErr(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe)
}

// rawHarness drives a Server over net.Pipe with real Content-Length framing.
type rawHarness struct {
	t        *testing.T
	ctx      context.Context
	cancel   context.CancelFunc
	client   net.Conn
	server   net.Conn
	clientR  frameIO
	frames   chan wireMessage
	readErr  chan error
	done     chan struct{}
	resMu    sync.Mutex
	serveRes serveResult
	once     sync.Once
}

func newRawHarness(t *testing.T, svc *fakeService, res *fakeResolver, opts ...lsp.Option) *rawHarness {
	t.Helper()
	client, server := net.Pipe()
	srv := lsp.NewServer(svc, res, opts...)
	ctx, cancel := context.WithCancel(context.Background())
	h := &rawHarness{
		t:       t,
		ctx:     ctx,
		cancel:  cancel,
		client:  client,
		server:  server,
		frames:  make(chan wireMessage, 32),
		readErr: make(chan error, 1),
		done:    make(chan struct{}),
	}
	go func() {
		code, err := srv.Serve(ctx, server)
		h.setServeResult(serveResult{code: code, err: err})
	}()
	h.clientR = jsonrpc2.NewHeaderStream(client).(frameIO)
	go func() {
		for {
			raw, _, err := h.clientR.ReadFrame(context.Background())
			if err != nil {
				h.readErr <- err
				return
			}
			cp := make([]byte, len(raw))
			copy(cp, raw)
			var msg wireMessage
			if err := json.Unmarshal(cp, &msg); err != nil {
				h.readErr <- fmt.Errorf("decode frame %q: %w", cp, err)
				return
			}
			msg.Raw = cp
			h.frames <- msg
		}
	}()
	t.Cleanup(func() {
		h.once.Do(func() {
			h.cancel()
			_ = client.Close()
			_ = server.Close()
			select {
			case <-h.done:
			case <-time.After(3 * time.Second):
				t.Errorf("server did not stop after cleanup")
			}
		})
	})
	return h
}

func (h *rawHarness) writeRaw(p []byte) {
	h.t.Helper()
	if _, err := h.client.Write(p); err != nil {
		h.t.Fatalf("write raw: %v", err)
	}
}

func frameBytes(body []byte) []byte {
	return []byte(fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body))
}

func (h *rawHarness) writeFramed(body []byte) {
	h.t.Helper()
	h.writeRaw(frameBytes(body))
}

func (h *rawHarness) writeJSON(v any) {
	h.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		h.t.Fatalf("marshal raw json: %v", err)
	}
	h.writeFramed(b)
}

func (h *rawHarness) maybeFrame(timeout time.Duration) (wireMessage, bool) {
	select {
	case msg := <-h.frames:
		return msg, true
	case err := <-h.readErr:
		if isClosedErr(err) {
			return wireMessage{}, false
		}
		h.t.Fatalf("read frame: %v", err)
	case <-time.After(timeout):
		return wireMessage{}, false
	}
	return wireMessage{}, false
}

func (h *rawHarness) nextFrame() wireMessage {
	h.t.Helper()
	for {
		select {
		case msg := <-h.frames:
			return msg
		default:
		}
		select {
		case msg := <-h.frames:
			return msg
		case err := <-h.readErr:
			select {
			case msg := <-h.frames:
				return msg
			default:
			}
			h.t.Fatalf("read frame: %v", err)
		case <-time.After(3 * time.Second):
			h.t.Fatalf("timed out waiting for frame")
		}
	}
}

func (h *rawHarness) setServeResult(res serveResult) {
	h.resMu.Lock()
	h.serveRes = res
	h.resMu.Unlock()
	close(h.done)
}

func (h *rawHarness) waitServe() serveResult {
	h.t.Helper()
	select {
	case <-h.done:
	case <-time.After(3 * time.Second):
		h.t.Fatalf("server did not return")
	}
	h.resMu.Lock()
	defer h.resMu.Unlock()
	return h.serveRes
}

func (f *fakeService) PrepareRename(ctx context.Context, req lsp.PrepareRenameRequest) (*lsp.PrepareRenameResult, error) {
	f.record(callRecord{Method: "PrepareRename", File: req.File, Offset: req.Offset})
	if f.prepareRename != nil {
		return f.prepareRename(ctx, req)
	}
	return nil, nil
}

func (f *fakeService) Rename(ctx context.Context, req lsp.RenameRequest) (*lsp.RenamePlan, error) {
	f.record(callRecord{Method: "Rename", File: req.File, Offset: req.Offset, Text: req.NewName})
	if f.rename != nil {
		return f.rename(ctx, req)
	}
	return nil, nil
}
