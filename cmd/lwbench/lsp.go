package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// rpcError is the JSON-RPC error object returned in a response.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// rpcMessage is one JSON-RPC message on the LSP stream.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// limitedBuffer is a concurrency-safe buffer that keeps only the last limit
// bytes written to it. It is used to capture child stderr without unbounded
// memory use.
type limitedBuffer struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func newLimitedBuffer(limit int) *limitedBuffer {
	return &limitedBuffer{limit: limit}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.limit {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.limit:]...)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// frameBytes encodes one JSON-RPC payload with a Content-Length header.
func frameBytes(payload []byte) []byte {
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload))
	out := make([]byte, 0, len(header)+len(payload))
	out = append(out, header...)
	out = append(out, payload...)
	return out
}

// readFrame reads one Content-Length framed message from r.
func readFrame(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if length < 0 {
				continue
			}
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 0 {
				return nil, fmt.Errorf("invalid Content-Length %q", value)
			}
			length = n
		}
	}
	if length < 0 {
		return nil, errors.New("missing Content-Length header")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// lspClient is a minimal LSP stdio client: it sends requests/notifications and
// dispatches responses, notifications and server requests.
type lspClient struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr *limitedBuffer

	writeMu sync.Mutex

	mu        sync.Mutex
	nextID    int64
	pending   map[int64]chan rpcMessage
	summaryCh chan json.RawMessage
	readErr   error
	exitErr   error

	procDone chan struct{}
}

// startLSP launches `<lwclangd> serve --stdio` with the configured corpus,
// cache root and CPU constraints, then starts the reader loop.
func startLSP(opts options, extraEnv map[string]string) (*lspClient, error) {
	name, args, err := wrapCommand(opts.lwclangd, []string{"serve", "--stdio"}, opts.cpus)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = opts.corpus
	cmd.Env = childEnv(opts.cacheRoot, opts.gomaxprocs, extraEnv)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr := newLimitedBuffer(64 << 10)
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s serve --stdio: %w", opts.lwclangd, err)
	}
	c := &lspClient{
		cmd:       cmd,
		stdin:     stdin,
		stderr:    stderr,
		pending:   make(map[int64]chan rpcMessage),
		summaryCh: make(chan json.RawMessage, 1),
		procDone:  make(chan struct{}),
	}
	go c.readLoop(stdout)
	return c, nil
}

func (c *lspClient) readLoop(stdout io.Reader) {
	reader := bufio.NewReader(stdout)
	for {
		body, err := readFrame(reader)
		if err != nil {
			if !errors.Is(err, io.EOF) && c.cmd.Process != nil {
				_ = c.cmd.Process.Kill()
			}
			c.mu.Lock()
			c.readErr = err
			c.mu.Unlock()
			break
		}
		c.handleMessage(body)
	}
	waitErr := c.cmd.Wait()
	c.mu.Lock()
	c.exitErr = waitErr
	c.mu.Unlock()
	close(c.procDone)
}

func (c *lspClient) handleMessage(body []byte) {
	var msg rpcMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		return
	}
	hasID := len(msg.ID) > 0 && string(bytes.TrimSpace(msg.ID)) != "null"
	if msg.Method == "" {
		if !hasID {
			return
		}
		var id int64
		if err := json.Unmarshal(msg.ID, &id); err != nil {
			return
		}
		c.mu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ch != nil {
			select {
			case ch <- msg:
			default:
			}
		}
		return
	}
	if !hasID {
		if msg.Method == "lwclangd/indexSummary" {
			select {
			case c.summaryCh <- msg.Params:
			default:
			}
		}
		return
	}
	// Server-to-client request: reply with a null result so the server never
	// blocks on a client capability we did not advertise.
	c.respondNull(msg.ID)
}

func (c *lspClient) respondNull(id json.RawMessage) {
	payload, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{JSONRPC: "2.0", ID: id, Result: nil})
	if err != nil {
		return
	}
	_ = c.writeFrame(payload)
}

func (c *lspClient) writeFrame(payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err := c.stdin.Write(frameBytes(payload))
	return err
}

func (c *lspClient) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan rpcMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	remove := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	payload, err := json.Marshal(rpcMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage(strconv.FormatInt(id, 10)),
		Method:  method,
		Params:  raw,
	})
	if err != nil {
		remove()
		return nil, err
	}
	if err := c.writeFrame(payload); err != nil {
		remove()
		return nil, fmt.Errorf("%s: write: %w", method, err)
	}
	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, fmt.Errorf("%s: rpc error %d: %s", method, resp.Error.Code, resp.Error.Message)
		}
		if len(resp.Result) == 0 {
			return json.RawMessage("null"), nil
		}
		return resp.Result, nil
	case <-c.procDone:
		remove()
		return nil, fmt.Errorf("%s: server exited: %s", method, c.exitSummary())
	case <-ctx.Done():
		remove()
		return nil, fmt.Errorf("%s: %w", method, ctx.Err())
	}
}

func (c *lspClient) notify(method string, params any) error {
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		raw = b
	}
	payload, err := json.Marshal(rpcMessage{JSONRPC: "2.0", Method: method, Params: raw})
	if err != nil {
		return err
	}
	return c.writeFrame(payload)
}

// waitSummary waits for the lwclangd/indexSummary notification.
func (c *lspClient) waitSummary(ctx context.Context) error {
	select {
	case <-c.summaryCh:
		return nil
	case <-c.procDone:
		return fmt.Errorf("server exited before lwclangd/indexSummary: %s", c.exitSummary())
	case <-ctx.Done():
		return fmt.Errorf("waiting for lwclangd/indexSummary: %w", ctx.Err())
	}
}

// startServe launches serve, performs initialize/initialized and waits for the
// indexSummary notification. On failure the process is killed.
func startServe(ctx context.Context, opts options, extraEnv map[string]string) (*lspClient, error) {
	c, err := startLSP(opts, extraEnv)
	if err != nil {
		return nil, err
	}
	rootURI := fileURI(opts.corpus)
	params := map[string]any{
		"processId":    os.Getpid(),
		"rootUri":      rootURI,
		"capabilities": map[string]any{},
		"workspaceFolders": []map[string]any{{
			"uri":  rootURI,
			"name": filepath.Base(opts.corpus),
		}},
	}
	if _, err := c.request(ctx, "initialize", params); err != nil {
		c.forceKill()
		return nil, fmt.Errorf("initialize: %w", err)
	}
	if err := c.notify("initialized", map[string]any{}); err != nil {
		c.forceKill()
		return nil, fmt.Errorf("initialized: %w", err)
	}
	if err := c.waitSummary(ctx); err != nil {
		c.forceKill()
		return nil, err
	}
	return c, nil
}

// shutdown performs the LSP shutdown/exit handshake, killing the process if
// it does not exit within timeout.
func (c *lspClient) shutdown(timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, _ = c.request(ctx, "shutdown", nil)
	_ = c.notify("exit", nil)
	select {
	case <-c.procDone:
	case <-time.After(timeout):
		_ = c.cmd.Process.Kill()
		<-c.procDone
	}
	_ = c.stdin.Close()
}

// forceKill kills the child if it is still running and waits for reaping.
func (c *lspClient) forceKill() {
	select {
	case <-c.procDone:
		_ = c.stdin.Close()
		return
	default:
	}
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	<-c.procDone
	_ = c.stdin.Close()
}

func (c *lspClient) exitSummary() string {
	c.mu.Lock()
	readErr := c.readErr
	exitErr := c.exitErr
	c.mu.Unlock()
	stderr := stderrSummary(c.stderr.String())
	if exitErr != nil {
		return fmt.Sprintf("exit error: %v (read: %v; %s)", exitErr, readErr, stderr)
	}
	return fmt.Sprintf("read: %v; %s", readErr, stderr)
}

// childEnv builds the child environment with overrides applied last and any
// pre-existing definitions of the same keys removed.
func childEnv(cacheRoot string, gomaxprocs int, extra map[string]string) []string {
	overrides := make(map[string]string, len(extra)+2)
	if cacheRoot != "" {
		overrides["XDG_CACHE_HOME"] = cacheRoot
	}
	if gomaxprocs > 0 {
		overrides["GOMAXPROCS"] = strconv.Itoa(gomaxprocs)
	}
	for k, v := range extra {
		overrides[k] = v
	}
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if _, ok := overrides[key]; ok {
			continue
		}
		env = append(env, kv)
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+overrides[k])
	}
	return env
}
