package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"

	"lwclangd/internal/model"
)

const (
	defaultHeavySlots     = 4
	defaultFastSlots      = 2
	defaultRequestTimeout = 15 * time.Second
	defaultServerName     = "lwclangd"
)

// ExitCode is the process exit status implied by the LSP session.
type ExitCode int

const (
	// ExitSuccess is returned after shutdown followed by exit.
	ExitSuccess ExitCode = 0
	// ExitNoShutdown is returned for exit without shutdown and for EOF.
	ExitNoShutdown ExitCode = 1
)

type config struct {
	logger            *slog.Logger
	timeout           time.Duration
	heavySlots        int
	fastSlots         int
	serverName        string
	serverVersion     string
	progress          ProgressStarter
	readyNotice       func(ctx context.Context, notify Notifier)
	documentText      func(model.FileID) ([]byte, bool)
	initializeHandler InitializeHandler
}

// InitializeHandler is called after initialize params are parsed and before
// the server reports a successful initialize. It lets the composition root
// build root-dependent state (for example the workspace and index) from the
// client's workspace folders.
type InitializeHandler func(ctx context.Context, params protocol.InitializeParams) error

// Option configures a Server.
type Option func(*config)

// WithLogger sets the logger used for diagnostics. Logs never go to the
// protocol stream.
func WithLogger(logger *slog.Logger) Option {
	return func(c *config) {
		if logger != nil {
			c.logger = logger
		}
	}
}

// WithRequestTimeout sets the per-request timeout measured from receipt,
// including queue time. The default is 15 seconds.
func WithRequestTimeout(d time.Duration) Option {
	return func(c *config) {
		if d > 0 {
			c.timeout = d
		}
	}
}

// WithHeavySlots sets the number of concurrent heavy query slots. The default
// is 4.
func WithHeavySlots(n int) Option {
	return func(c *config) {
		if n > 0 {
			c.heavySlots = n
		}
	}
}

// WithFastSlots sets the number of concurrent fast query slots. The default is
// 2.
func WithFastSlots(n int) Option {
	return func(c *config) {
		if n > 0 {
			c.fastSlots = n
		}
	}
}

// WithServerInfo sets the serverInfo name and version returned by initialize.
func WithServerInfo(name, version string) Option {
	return func(c *config) {
		if name != "" {
			c.serverName = name
		}
		c.serverVersion = version
	}
}

// WithProgress installs a callback that receives the connection's
// ProgressReporter when Serve starts.
func WithProgress(starter ProgressStarter) Option {
	return func(c *config) {
		c.progress = starter
	}
}

// WithReadyNotice installs a callback invoked once when a connection starts,
// alongside WithProgress. ctx is canceled when the connection ends. The
// callback may send server-to-client notifications through notify without
// depending on client capabilities.
func WithReadyNotice(fn func(ctx context.Context, notify Notifier)) Option {
	return func(c *config) {
		c.readyNotice = fn
	}
}

// WithInitializeHandler installs a hook that runs during initialize. A
// returned error fails the initialize request and leaves the server
// uninitialized, so the client can retry with corrected workspace folders.
func WithInitializeHandler(handler InitializeHandler) Option {
	return func(c *config) {
		c.initializeHandler = handler
	}
}

// WithDocumentText supplies decoded UTF-8 text for files that are not open in
// the editor. The transport uses it only to map byte spans to UTF-16 ranges.
func WithDocumentText(fn func(model.FileID) ([]byte, bool)) Option {
	return func(c *config) {
		c.documentText = fn
	}
}

// DocumentTextProvider is an optional interface implemented by a Resolver or
// Service adapter to provide decoded UTF-8 text for files that are not open in
// the editor.
type DocumentTextProvider interface {
	DocumentText(file model.FileID) ([]byte, bool)
}

// Server is the LSP transport and adaptation layer. It is safe to use for one
// Serve call at a time; create a new Server per connection.
type Server struct {
	svc      Service
	resolver Resolver
	cfg      config
}

// NewServer constructs a Server over svc and resolver.
func NewServer(svc Service, resolver Resolver, opts ...Option) *Server {
	cfg := config{
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		timeout:    defaultRequestTimeout,
		heavySlots: defaultHeavySlots,
		fastSlots:  defaultFastSlots,
		serverName: defaultServerName,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Server{svc: svc, resolver: resolver, cfg: cfg}
}

// Serve runs the server over conn until exit, EOF, or context cancellation.
// The returned ExitCode is ExitSuccess only when exit follows shutdown.
func (s *Server) Serve(ctx context.Context, conn io.ReadWriteCloser) (ExitCode, error) {
	if conn == nil {
		return ExitNoShutdown, errors.New("lsp: nil connection")
	}
	return s.serveStream(ctx, jsonrpc2.NewHeaderStream(conn))
}

// Run runs the server over separate input and output streams (for example
// stdin and stdout).
func (s *Server) Run(ctx context.Context, in io.Reader, out io.Writer) (ExitCode, error) {
	if in == nil || out == nil {
		return ExitNoShutdown, errors.New("lsp: nil input or output")
	}
	return s.Serve(ctx, &readWriteCloser{in: in, out: out})
}

// ServeStream runs the server over an already framed jsonrpc2 stream.
func (s *Server) ServeStream(ctx context.Context, stream jsonrpc2.Stream) (ExitCode, error) {
	if stream == nil {
		return ExitNoShutdown, errors.New("lsp: nil stream")
	}
	return s.serveStream(ctx, stream)
}

func (s *Server) serveStream(ctx context.Context, stream jsonrpc2.Stream) (ExitCode, error) {
	sess := newSession(s, stream, ctx)
	return sess.serveStream()
}

type readWriteCloser struct {
	in  io.Reader
	out io.Writer
}

func (rw *readWriteCloser) Read(p []byte) (int, error)  { return rw.in.Read(p) }
func (rw *readWriteCloser) Write(p []byte) (int, error) { return rw.out.Write(p) }

func (rw *readWriteCloser) Close() error {
	var first error
	if c, ok := rw.in.(io.Closer); ok {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	if c, ok := rw.out.(io.Closer); ok {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

type lifecycleState uint8

const (
	stateUninitialized lifecycleState = iota
	stateInitialized
	stateShuttingDown
)

type reqPhase uint8

const (
	phaseQueued reqPhase = iota
	phaseInFlight
)

type reqEntry struct {
	id     jsonrpc2.ID
	cancel context.CancelCauseFunc
	phase  reqPhase
}

type queryKind uint8

const (
	queryDefinition queryKind = iota
	queryImplementation
	queryDeclaration
	queryTypeDefinition
	queryHover
	queryCompletion
	querySignatureHelp
	queryDocumentSymbol
	querySemanticTokens
	queryWorkspaceSymbol
	queryDocumentHighlight
	queryReferences
	queryPrepareRename
	queryRename
	queryPrepareCallHierarchy
	queryIncomingCalls
	queryOutgoingCalls
	queryStatus
)

type methodSpec struct {
	kind  queryKind
	heavy bool
}

type queryRequest struct {
	kind               queryKind
	file               model.FileID
	offset             uint32
	query              string
	newName            string
	includeDeclaration bool
}

func lookupMethod(method string) (methodSpec, bool) {
	switch method {
	case protocol.MethodTextDocumentDefinition:
		return methodSpec{kind: queryDefinition, heavy: true}, true
	case protocol.MethodTextDocumentImplementation:
		return methodSpec{kind: queryImplementation, heavy: true}, true
	case protocol.MethodTextDocumentDeclaration:
		return methodSpec{kind: queryDeclaration, heavy: true}, true
	case protocol.MethodTextDocumentTypeDefinition:
		return methodSpec{kind: queryTypeDefinition, heavy: true}, true
	case protocol.MethodTextDocumentDocumentSymbol:
		return methodSpec{kind: queryDocumentSymbol, heavy: true}, true
	case protocol.MethodTextDocumentSemanticTokensFull:
		return methodSpec{kind: querySemanticTokens, heavy: true}, true
	case protocol.MethodWorkspaceSymbol:
		return methodSpec{kind: queryWorkspaceSymbol, heavy: true}, true
	case protocol.MethodTextDocumentHover:
		return methodSpec{kind: queryHover, heavy: false}, true
	case protocol.MethodTextDocumentCompletion:
		return methodSpec{kind: queryCompletion, heavy: false}, true
	case protocol.MethodTextDocumentSignatureHelp:
		return methodSpec{kind: querySignatureHelp, heavy: false}, true
	case protocol.MethodTextDocumentDocumentHighlight:
		return methodSpec{kind: queryDocumentHighlight, heavy: false}, true
	case protocol.MethodTextDocumentReferences:
		return methodSpec{kind: queryReferences, heavy: true}, true
	case protocol.MethodTextDocumentPrepareRename:
		return methodSpec{kind: queryPrepareRename, heavy: true}, true
	case protocol.MethodTextDocumentRename:
		return methodSpec{kind: queryRename, heavy: true}, true
	case protocol.MethodTextDocumentPrepareCallHierarchy:
		return methodSpec{kind: queryPrepareCallHierarchy, heavy: true}, true
	case protocol.MethodCallHierarchyIncomingCalls:
		return methodSpec{kind: queryIncomingCalls, heavy: true}, true
	case protocol.MethodCallHierarchyOutgoingCalls:
		return methodSpec{kind: queryOutgoingCalls, heavy: true}, true
	case MethodStatus:
		return methodSpec{kind: queryStatus, heavy: false}, true
	default:
		return methodSpec{}, false
	}
}

type session struct {
	srv    *Server
	stream jsonrpc2.Stream
	ctx    context.Context
	cancel context.CancelFunc
	logger *slog.Logger

	timeout  time.Duration
	heavySem chan struct{}
	fastSem  chan struct{}
	progress *progressReporter

	mu         sync.Mutex
	state      lifecycleState
	entries    map[jsonrpc2.ID]*reqEntry
	exited     bool
	exitCode   ExitCode
	reqWG      sync.WaitGroup
	handlerWG  sync.WaitGroup
	resolverMu sync.Mutex

	docsMu sync.RWMutex
	docs   map[model.FileID]*document
}

func newSession(s *Server, stream jsonrpc2.Stream, parent context.Context) *session {
	ctx, cancel := context.WithCancel(parent)
	sess := &session{
		srv:      s,
		stream:   stream,
		ctx:      ctx,
		cancel:   cancel,
		logger:   s.cfg.logger,
		timeout:  s.cfg.timeout,
		heavySem: make(chan struct{}, s.cfg.heavySlots),
		fastSem:  make(chan struct{}, s.cfg.fastSlots),
		entries:  make(map[jsonrpc2.ID]*reqEntry),
		docs:     make(map[model.FileID]*document),
	}
	sess.progress = newProgressReporter(sess)
	return sess
}

func (sess *session) serveStream() (ExitCode, error) {
	defer sess.cancel()
	if sess.srv.cfg.progress != nil {
		sess.srv.cfg.progress(sess.ctx, sess.progress)
	}
	if sess.srv.cfg.readyNotice != nil {
		sess.srv.cfg.readyNotice(sess.ctx, sess.notify)
	}
	readErrCh := make(chan error, 1)
	go func() {
		readErrCh <- sess.readLoop()
	}()

	var (
		code     ExitCode
		readErr  error
		readDone bool
	)
	select {
	case readErr = <-readErrCh:
		readDone = true
	case <-sess.ctx.Done():
		readErr = sess.ctx.Err()
	}

	if readDone && sess.isExited() {
		code = sess.exitCodeSnapshot()
		readErr = nil
	} else if readDone && errors.Is(readErr, io.EOF) {
		code = ExitNoShutdown
		readErr = nil
	} else {
		code = ExitNoShutdown
	}

	sess.cancelAll(errServerCancel)
	sess.progress.closeAll("server exiting")
	_ = sess.stream.Close()
	if !readDone {
		<-readErrCh
	}
	sess.handlerWG.Wait()
	if sess.isExited() {
		code = sess.exitCodeSnapshot()
		if readErr != nil && errors.Is(readErr, context.Canceled) {
			readErr = nil
		}
	}
	return code, readErr
}

func (sess *session) readLoop() error {
	for {
		if sess.isExited() {
			return nil
		}
		frame, _, err := sess.readFrame()
		if err != nil {
			return err
		}
		msg, derr := jsonrpc2.DecodeMessage(frame)
		if derr != nil {
			sess.writeDecodeError(derr)
			continue
		}
		switch m := msg.(type) {
		case *jsonrpc2.Call:
			id := m.ID()
			method := strings.Clone(m.Method())
			params := cloneRaw(m.Params())
			sess.handleCall(id, method, params)
		case *jsonrpc2.Notification:
			method := strings.Clone(m.Method())
			params := cloneRaw(m.Params())
			sess.handleNotification(method, params)
		case *jsonrpc2.Response:
			// The server does not issue client requests, so responses are ignored.
		}
		if sess.isExited() {
			return nil
		}
	}
}

type frameStream interface {
	ReadFrame(ctx context.Context) ([]byte, int64, error)
}

func (sess *session) readFrame() ([]byte, int64, error) {
	fs, ok := sess.stream.(frameStream)
	if !ok {
		return nil, 0, errors.New("lsp: stream does not support raw frames")
	}
	return fs.ReadFrame(sess.ctx)
}

func cloneRaw(raw jsonrpc2.RawMessage) jsonrpc2.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	out := make(jsonrpc2.RawMessage, len(raw))
	copy(out, raw)
	return out
}

func (sess *session) writeDecodeError(err error) {
	switch {
	case errors.Is(err, jsonrpc2.ErrInvalidRequest):
		sess.writeError(jsonrpc2.ID{}, errInvalidRequest("invalid request"))
	default:
		sess.writeError(jsonrpc2.ID{}, errParse())
	}
}

func (sess *session) writeResult(id jsonrpc2.ID, result any) {
	if sess.isExited() {
		return
	}
	var raw jsonrpc2.RawMessage
	if result != nil {
		b, err := protocol.Marshal(result)
		if err != nil {
			sess.logger.Error("marshal response result failed", "error", err)
			sess.writeError(id, errInternal())
			return
		}
		raw = jsonrpc2.RawMessage(b)
	}
	if _, err := sess.stream.Write(sess.ctx, jsonrpc2.NewResponse(id, raw, nil)); err != nil {
		sess.logger.Debug("write response failed", "error", err)
	}
}

func (sess *session) writeError(id jsonrpc2.ID, rpcErr *jsonrpc2.Error) {
	if sess.isExited() {
		return
	}
	if _, err := sess.stream.Write(sess.ctx, jsonrpc2.NewResponse(id, nil, rpcErr)); err != nil {
		sess.logger.Debug("write error response failed", "error", err)
	}
}

func (sess *session) stateSnapshot() lifecycleState {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.state
}

func (sess *session) setState(state lifecycleState) {
	sess.mu.Lock()
	sess.state = state
	sess.mu.Unlock()
}

func (sess *session) isExited() bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.exited
}

func (sess *session) exitCodeSnapshot() ExitCode {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.exitCode
}

func (sess *session) handleCall(id jsonrpc2.ID, method string, params jsonrpc2.RawMessage) {
	receipt := time.Now()
	switch method {
	case protocol.MethodInitialize:
		sess.handleInitialize(id, params)
		return
	case protocol.MethodShutdown:
		sess.handleShutdown(id)
		return
	}

	switch sess.stateSnapshot() {
	case stateUninitialized:
		sess.writeError(id, errNotInitialized())
		return
	case stateShuttingDown:
		sess.writeError(id, errInvalidRequest("server is shutting down"))
		return
	}

	spec, ok := lookupMethod(method)
	if !ok {
		sess.writeError(id, errMethodNotFound())
		return
	}
	req, rpcErr := sess.parseQuery(spec, params)
	if rpcErr != nil {
		sess.writeError(id, rpcErr)
		return
	}
	sess.startQuery(id, receipt, spec, req)
}

func (sess *session) handleInitialize(id jsonrpc2.ID, params jsonrpc2.RawMessage) {
	if sess.stateSnapshot() != stateUninitialized {
		sess.writeError(id, errInvalidRequest("server already initialized or shutting down"))
		return
	}
	if len(params) == 0 || isJSONNull(params) {
		sess.writeError(id, errInvalidParams("missing initialize params"))
		return
	}
	var p protocol.InitializeParams
	if err := protocol.Unmarshal(params, &p); err != nil {
		sess.writeError(id, errInvalidParams("invalid initialize params"))
		return
	}
	if sess.srv.cfg.initializeHandler != nil {
		if err := sess.srv.cfg.initializeHandler(sess.ctx, p); err != nil {
			sess.writeError(id, errInitializeFailed(err))
			return
		}
	}
	sess.setState(stateInitialized)
	result := initializeResult(sess.srv.cfg)
	sess.writeResult(id, result)
}

func (sess *session) handleShutdown(id jsonrpc2.ID) {
	switch sess.stateSnapshot() {
	case stateUninitialized:
		sess.writeError(id, errNotInitialized())
		return
	case stateShuttingDown:
		sess.writeError(id, errInvalidRequest("server is shutting down"))
		return
	}
	sess.setState(stateShuttingDown)
	sess.cancelQueued(errShutdownQueued)
	sess.handlerWG.Add(1)
	go func() {
		defer sess.handlerWG.Done()
		sess.reqWG.Wait()
		if sess.isExited() {
			return
		}
		sess.writeResult(id, nil)
	}()
}

func (sess *session) handleNotification(method string, params jsonrpc2.RawMessage) {
	switch method {
	case protocol.MethodExit:
		sess.handleExit()
		return
	case protocol.MethodCancelRequest:
		sess.handleCancel(params)
		return
	}
	if sess.stateSnapshot() != stateInitialized {
		return
	}
	switch method {
	case protocol.MethodInitialized:
		return
	case protocol.MethodTextDocumentDidOpen:
		sess.handleDidOpen(params)
	case protocol.MethodTextDocumentDidChange:
		sess.handleDidChange(params)
	case protocol.MethodTextDocumentDidClose:
		sess.handleDidClose(params)
	case protocol.MethodTextDocumentDidSave:
		sess.handleDidSave(params)
	case protocol.MethodWorkspaceDidChangeWatchedFiles:
		sess.handleDidChangeWatchedFiles(params)
	default:
		// Unknown notifications are ignored.
	}
}

func (sess *session) handleExit() {
	code := ExitNoShutdown
	if sess.stateSnapshot() == stateShuttingDown {
		code = ExitSuccess
	}
	sess.progress.closeAll("server exiting")
	sess.mu.Lock()
	sess.exited = true
	sess.exitCode = code
	sess.mu.Unlock()
	sess.cancelAll(errServerCancel)
}

func (sess *session) handleCancel(params jsonrpc2.RawMessage) {
	if len(params) == 0 || isJSONNull(params) {
		return
	}
	var raw struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(params, &raw); err != nil {
		sess.logger.Debug("ignoring malformed cancel notification", "error", err)
		return
	}
	idRaw := bytes.TrimSpace(raw.ID)
	if len(idRaw) == 0 || bytes.Equal(idRaw, []byte("null")) {
		return
	}
	var id jsonrpc2.ID
	if idRaw[0] == '"' {
		var s string
		if err := json.Unmarshal(idRaw, &s); err != nil {
			return
		}
		id = jsonrpc2.NewStringID(s)
	} else {
		var n int64
		if err := json.Unmarshal(idRaw, &n); err != nil {
			return
		}
		id = jsonrpc2.NewNumberID(n)
	}
	sess.cancelByID(id, errClientCancel)
}

func (sess *session) registerEntry(entry *reqEntry) {
	sess.mu.Lock()
	sess.entries[entry.id] = entry
	sess.mu.Unlock()
}

func (sess *session) removeEntry(entry *reqEntry) {
	sess.mu.Lock()
	if cur, ok := sess.entries[entry.id]; ok && cur == entry {
		delete(sess.entries, entry.id)
	}
	sess.mu.Unlock()
}

func (sess *session) cancelByID(id jsonrpc2.ID, cause error) {
	sess.mu.Lock()
	entry := sess.entries[id]
	sess.mu.Unlock()
	if entry != nil {
		entry.cancel(cause)
	}
}

func (sess *session) cancelQueued(cause error) {
	sess.mu.Lock()
	queued := make([]*reqEntry, 0, len(sess.entries))
	for _, entry := range sess.entries {
		if entry.phase == phaseQueued {
			queued = append(queued, entry)
		}
	}
	sess.mu.Unlock()
	for _, entry := range queued {
		entry.cancel(cause)
	}
}

func (sess *session) cancelAll(cause error) {
	sess.mu.Lock()
	entries := make([]*reqEntry, 0, len(sess.entries))
	for _, entry := range sess.entries {
		entries = append(entries, entry)
	}
	sess.mu.Unlock()
	for _, entry := range entries {
		entry.cancel(cause)
	}
}

func (sess *session) markInFlight(entry *reqEntry) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if entry.phase != phaseQueued || sess.state != stateInitialized {
		return false
	}
	entry.phase = phaseInFlight
	return true
}

func (sess *session) startQuery(id jsonrpc2.ID, receipt time.Time, spec methodSpec, req queryRequest) {
	deadline := receipt.Add(sess.timeout)
	deadlineCtx, cancelDeadline := context.WithDeadlineCause(sess.ctx, deadline, errRequestTimeout)
	reqCtx, cancelCause := context.WithCancelCause(deadlineCtx)
	entry := &reqEntry{id: id, cancel: cancelCause, phase: phaseQueued}
	sess.registerEntry(entry)
	sess.reqWG.Add(1)
	sess.handlerWG.Add(1)
	go func() {
		defer sess.handlerWG.Done()
		defer sess.reqWG.Done()
		defer cancelCause(nil)
		defer cancelDeadline()
		defer sess.removeEntry(entry)

		result, rpcErr := sess.executeQuery(reqCtx, entry, spec, req)
		if sess.isExited() {
			return
		}
		if rpcErr != nil {
			sess.writeError(id, rpcErr)
			return
		}
		sess.writeResult(id, result)
	}()
}

type serviceResult struct {
	value any
	err   error
}

func (sess *session) executeQuery(ctx context.Context, entry *reqEntry, spec methodSpec, req queryRequest) (any, *jsonrpc2.Error) {
	sem := sess.fastSem
	if spec.heavy {
		sem = sess.heavySem
	}
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return nil, mapContextError(ctx)
	}
	if context.Cause(ctx) != nil {
		return nil, mapContextError(ctx)
	}
	if !sess.markInFlight(entry) {
		if context.Cause(ctx) != nil {
			return nil, mapContextError(ctx)
		}
		return nil, jsonrpc2.NewError(codeRequestCancelled, "request cancelled")
	}
	ch := make(chan serviceResult, 1)
	go func() {
		value, err := sess.callService(ctx, spec.kind, req)
		ch <- serviceResult{value: value, err: err}
	}()
	select {
	case res := <-ch:
		if cause := context.Cause(ctx); cause != nil {
			return nil, mapCancelCause(cause)
		}
		if res.err != nil {
			return nil, sess.mapServiceError(ctx, res.err)
		}
		return res.value, nil
	case <-ctx.Done():
		return nil, mapContextError(ctx)
	}
}

func (sess *session) mapServiceError(ctx context.Context, err error) *jsonrpc2.Error {
	if ctx.Err() != nil {
		return mapContextError(ctx)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return jsonrpc2.NewError(codeServerCancelled, "request timed out")
	}
	if errors.Is(err, context.Canceled) {
		return jsonrpc2.NewError(codeServerCancelled, "request cancelled by server")
	}
	// Domain refusals (fail-closed rename, invalid harness state) are
	// deliberate user-facing outcomes: surface the reason code and position
	// instead of collapsing them into an opaque internal error (D73).
	if errors.Is(err, model.ErrInvalid) {
		return jsonrpc2.NewError(codeRequestFailed, err.Error())
	}
	sess.logger.Error("service call failed", "error", err)
	return errInternal()
}

func (sess *session) callService(ctx context.Context, kind queryKind, req queryRequest) (any, error) {
	svc := sess.srv.svc
	if svc == nil {
		return nil, errors.New("lsp: nil service")
	}
	switch kind {
	case queryDefinition:
		locs, err := svc.Definition(ctx, DefinitionRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		return sess.mapLocations(locs)
	case queryImplementation:
		locs, err := svc.Implementation(ctx, DefinitionRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		return sess.mapLocations(locs)
	case queryDeclaration:
		locs, err := svc.Declaration(ctx, DefinitionRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		return sess.mapLocations(locs)
	case queryTypeDefinition:
		locs, err := svc.TypeDefinition(ctx, DefinitionRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		return sess.mapLocations(locs)
	case queryHover:
		h, err := svc.Hover(ctx, HoverRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		return sess.mapHover(req.file, h), nil
	case queryCompletion:
		list, err := svc.Completion(ctx, CompletionRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		if list == nil {
			return protocol.CompletionList{Items: []protocol.CompletionItem{}}, nil
		}
		return sess.mapCompletionList(list), nil
	case querySignatureHelp:
		sh, err := svc.SignatureHelp(ctx, SignatureHelpRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		if sh == nil || len(sh.Signatures) == 0 {
			return nil, nil
		}
		return mapSignatureHelp(sh), nil
	case queryDocumentSymbol:
		syms, err := svc.DocumentSymbols(ctx, req.file)
		if err != nil {
			return nil, err
		}
		return sess.mapDocumentSymbols(req.file, syms), nil
	case querySemanticTokens:
		tokens, err := svc.SemanticTokens(ctx, req.file)
		if err != nil {
			return nil, err
		}
		return sess.mapSemanticTokens(req.file, tokens), nil
	case queryWorkspaceSymbol:
		syms, err := svc.WorkspaceSymbols(ctx, WorkspaceSymbolRequest{Query: req.query, Limit: 0})
		if err != nil {
			return nil, err
		}
		return sess.mapWorkspaceSymbols(syms)
	case queryDocumentHighlight:
		hs, err := svc.DocumentHighlights(ctx, HighlightRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		return sess.mapHighlights(req.file, hs), nil
	case queryReferences:
		locs, err := svc.References(ctx, ReferencesRequest{File: req.file, Offset: req.offset, IncludeDeclaration: req.includeDeclaration})
		if err != nil {
			return nil, err
		}
		return sess.mapLocations(locs)
	case queryPrepareRename:
		res, err := svc.PrepareRename(ctx, PrepareRenameRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		if res == nil || !res.OK {
			return nil, nil
		}
		return sess.mapPrepareRename(req.file, res), nil
	case queryRename:
		plan, err := svc.Rename(ctx, RenameRequest{File: req.file, Offset: req.offset, NewName: req.newName})
		if err != nil {
			return nil, err
		}
		if plan == nil {
			return nil, nil
		}
		return sess.mapRenamePlan(plan)
	case queryPrepareCallHierarchy:
		items, err := svc.PrepareCallHierarchy(ctx, CallHierarchyRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return nil, nil
		}
		out := make([]protocol.CallHierarchyItem, 0, len(items))
		for _, item := range items {
			mapped, err := sess.mapCallHierarchyItem(item)
			if err != nil {
				return nil, err
			}
			out = append(out, mapped)
		}
		return out, nil
	case queryIncomingCalls:
		calls, err := svc.IncomingCalls(ctx, CallHierarchyRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		return sess.mapIncomingCalls(calls)
	case queryOutgoingCalls:
		calls, err := svc.OutgoingCalls(ctx, CallHierarchyRequest{File: req.file, Offset: req.offset})
		if err != nil {
			return nil, err
		}
		return sess.mapOutgoingCalls(calls)
	case queryStatus:
		st, err := svc.Status(ctx)
		if err != nil {
			return nil, err
		}
		return st, nil
	default:
		return nil, errors.New("lsp: unknown query kind")
	}
}
