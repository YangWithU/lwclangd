package app_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInitializeUsesWorkspaceFolders(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	dirC := t.TempDir()
	writeSource(t, dirB, "src/only_b.c", "int symbol_from_folder_b(void) { return 1; }\n")
	writeSource(t, dirC, "src/only_c.c", "int symbol_from_folder_c(void) { return 2; }\n")

	c := startServe(t, dirA, "")
	resp := c.response(c.request("initialize", map[string]any{
		"workspaceFolders": []map[string]any{
			{"uri": fileURIFromPath(dirB), "name": "b"},
			{"uri": fileURIFromPath(dirC), "name": "c"},
		},
		"capabilities": map[string]any{},
	}), 10*time.Second)
	if resp["error"] != nil {
		t.Fatalf("initialize failed: %v", resp["error"])
	}
	c.notify("initialized", map[string]any{})
	waitReady(t, c)
	for _, symbol := range []string{"symbol_from_folder_b", "symbol_from_folder_c"} {
		requireWorkspaceSymbol(t, c, symbol)
	}
}

func TestInitializeUsesRootURI(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	writeSource(t, dirB, "src/root_b.c", "int symbol_from_root_uri(void) { return 1; }\n")

	c := startServe(t, dirA, "")
	resp := c.response(c.request("initialize", map[string]any{
		"rootUri":      fileURIFromPath(dirB),
		"capabilities": map[string]any{},
	}), 10*time.Second)
	if resp["error"] != nil {
		t.Fatalf("initialize failed: %v", resp["error"])
	}
	c.notify("initialized", map[string]any{})
	waitReady(t, c)
	requireWorkspaceSymbol(t, c, "symbol_from_root_uri")
}

func writeSource(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitReady(t *testing.T, c *testClient) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		resp := c.response(c.request("lwclangd/status", nil), 10*time.Second)
		if result, ok := resp["result"].(map[string]any); ok && result["ready"] == true {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("server never became ready; last response: %v", resp)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func requireWorkspaceSymbol(t *testing.T, c *testClient, name string) {
	t.Helper()
	resp := c.response(c.request("workspace/symbol", map[string]any{"query": name}), 10*time.Second)
	if resp["error"] != nil {
		t.Fatalf("workspace/symbol %q failed: %v", name, resp["error"])
	}
	items, ok := resp["result"].([]any)
	if !ok || len(items) == 0 {
		t.Fatalf("workspace/symbol %q = %v, want at least one result", name, resp["result"])
	}
}
