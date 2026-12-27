package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lwclangd/internal/app"
	"lwclangd/internal/testkit"
)

type testClient struct {
	t       *testing.T
	cwd     string
	in      io.WriteCloser
	out     io.Reader
	stderr  *bytes.Buffer
	done    chan int
	closed  chan struct{}
	nextID  int
	frames  chan map[string]any
	readErr chan error

	// progress records every received $/progress notification (parsed params).
	progressMu   sync.Mutex
	progressRecs []map[string]any
}

func startServe(t *testing.T, cwd string, configPath string) *testClient {
	t.Helper()
	testkit.IsolateCache(t)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var stderr bytes.Buffer
	// Large synthetic workspaces are materially slower under -race; keep the
	// serve context generous enough that the race job does not kill the server
	// while TestProgressNotificationsE2E is still waiting for indexing.
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)
	done := make(chan int, 1)
	c := &testClient{
		t: t, cwd: cwd, in: inW, out: outR, stderr: &stderr, done: done,
		frames: make(chan map[string]any, 256), readErr: make(chan error, 1),
		closed: make(chan struct{}),
	}
	go func() {
		code, _ := app.Run(ctx, app.Args{
			Subcommand: app.SubcommandServe,
			ConfigPath: configPath,
			Stdio:      true,
			Stdin:      inR,
			Stdout:     outW,
			Stderr:     &stderr,
			CWD:        cwd,
		})
		done <- code
		close(c.closed)
	}()
	go c.readLoop()
	t.Cleanup(func() {
		_ = inW.Close()
		select {
		case <-c.closed:
		case <-time.After(5 * time.Second):
			t.Error("serve did not exit on cleanup")
		}
	})
	return c
}

type frameReader struct{ r io.Reader }

func (c *testClient) readLoop() {
	fr := &frameReader{r: c.out}
	for {
		msg, err := fr.nextErrWithClient(c)
		if err != nil {
			c.readErr <- err
			return
		}
		c.frames <- msg
	}
}

func (f *frameReader) nextErrWithClient(c *testClient) (map[string]any, error) {
	headers := make(map[string]string)
	for {
		line, err := readLineErr(f.r)
		if err != nil {
			return nil, err
		}
		if line == "" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("bad header %q", line)
		}
		headers[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	var n int
	if _, err := fmt.Sscanf(headers["content-length"], "%d", &n); err != nil || n <= 0 {
		return nil, fmt.Errorf("bad content-length %q", headers["content-length"])
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(f.r, body); err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	var msg map[string]any
	if err := json.Unmarshal(body, &msg); err != nil {
		return nil, fmt.Errorf("decode json: %w", err)
	}
	if m, ok := msg["method"].(string); ok && m == "$/progress" {
		params, _ := msg["params"].(map[string]any)
		c.progressMu.Lock()
		c.progressRecs = append(c.progressRecs, params)
		c.progressMu.Unlock()
	}
	return msg, nil
}

func readLineErr(r io.Reader) (string, error) {
	var out []byte
	one := make([]byte, 1)
	for {
		if _, err := io.ReadFull(r, one); err != nil {
			return "", err
		}
		if one[0] == '\n' {
			return strings.TrimSuffix(string(out), "\r"), nil
		}
		out = append(out, one[0])
	}
}

func (f *frameReader) next(t *testing.T) map[string]any {
	t.Helper()
	msg, err := f.nextErrWithClient(nil)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return msg
}

func writeFrame(t *testing.T, w io.Writer, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(w, "Content-Length: %d\r\n\r\n", len(b)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
}

func (c *testClient) send(v any) {
	c.t.Helper()
	writeFrame(c.t, c.in, v)
}

func (c *testClient) notify(method string, params any) {
	c.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *testClient) request(method string, params any) int {
	c.t.Helper()
	c.nextID++
	id := c.nextID
	c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return id
}

func (c *testClient) nextFrame(deadline time.Duration) map[string]any {
	c.t.Helper()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case msg := <-c.frames:
		return msg
	case err := <-c.readErr:
		c.t.Fatalf("read frame: %v", err)
		return nil
	case <-timer.C:
		c.t.Fatal("timed out waiting for LSP frame")
		return nil
	}
}

func (c *testClient) response(id int, deadline time.Duration) map[string]any {
	c.t.Helper()
	want := fmt.Sprint(id)
	for {
		msg := c.nextFrame(deadline)
		if fmt.Sprint(msg["id"]) == want {
			return msg
		}
	}
}

func (c *testClient) waitReady(deadline time.Duration) {
	c.t.Helper()
	limit := time.Now().Add(deadline)
	for time.Now().Before(limit) {
		msg := c.response(c.request("textDocument/documentSymbol", map[string]any{
			"textDocument": map[string]any{"uri": c.mainURI()},
		}), time.Until(limit))
		if res, ok := msg["result"].([]any); ok && len(res) > 0 {
			return
		}
	}
	c.t.Fatal("index never became ready")
}

// waitHeaderReady polls until the header file has indexed symbols. Cross-file
// navigation (declaration lookups into included headers) requires the header
// facts to be present, and background indexing reaches it after the main
// source file.
func (c *testClient) waitHeaderReady(deadline time.Duration) {
	c.t.Helper()
	limit := time.Now().Add(deadline)
	sawError := false
	lastErr := any(nil)
	for time.Now().Before(limit) {
		msg := c.response(c.request("textDocument/documentSymbol", map[string]any{
			"textDocument": map[string]any{"uri": c.headerURI()},
		}), time.Until(limit))
		if res, ok := msg["result"].([]any); ok && len(res) > 0 {
			return
		}
		if e, ok := msg["error"]; ok && e != nil {
			sawError = true
			lastErr = e
		}
	}
	// Diagnostics for the Windows CI timeout: report whether the server
	// answered with JSON-RPC errors (URI/params problem) or only empty
	// results (index never produced header facts).
	status := c.response(c.request("lwclangd/status", nil), 5*time.Second)
	c.t.Logf("header index diagnostics: uri=%s sawErrors=%v lastError=%v status=%v stderr=%s",
		c.headerURI(), sawError, lastErr, status, c.stderr.String())
	c.t.Fatal("header index never became ready")
}

func (c *testClient) mainURI() string {
	return fileURIFromPath(filepath.Join(c.cwd, "src", "main.c"))
}

// progressNotifications returns a copy of every recorded $/progress params.
func (c *testClient) progressNotifications() []map[string]any {
	c.progressMu.Lock()
	defer c.progressMu.Unlock()
	out := make([]map[string]any, len(c.progressRecs))
	copy(out, c.progressRecs)
	return out
}

func (c *testClient) headerURI() string {
	return fileURIFromPath(filepath.Join(c.cwd, "include", "api.h"))
}

// fileURIFromPath builds a canonical file URI for a host path. On Windows the
// naive "file://" + ToSlash(join) form puts the drive letter in the URI
// authority ("file://C:/..."), which is not the canonical form clients emit
// ("file:///C:/..."); produce the canonical form on every platform.
func fileURIFromPath(path string) string {
	slash := filepath.ToSlash(path)
	if len(slash) >= 2 && slash[1] == ':' {
		return "file:///" + slash
	}
	return "file://" + slash
}
