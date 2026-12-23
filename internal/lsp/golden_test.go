package lsp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
	"lwclangd/internal/testkit"
)

var update = flag.Bool("update", false, "update golden files")

func normalizeValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if k == "id" {
				out[k] = "<ID>"
				continue
			}
			if k == "version" {
				if _, ok := val.(string); ok {
					out[k] = "<VERSION>"
					continue
				}
			}
			out[k] = normalizeValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = normalizeValue(x[i])
		}
		return out
	case string:
		s := strings.ReplaceAll(x, "file:///w/", "file://<ROOT>/")
		s = strings.ReplaceAll(s, "/w/", "<ROOT>/")
		return s
	default:
		return v
	}
}

func marshalIndentNoEscape(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		t.Fatalf("marshal normalized value: %v", err)
	}
	return buf.Bytes()
}

func normalizeFrame(t *testing.T, raw []byte) []byte {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("normalize frame %s: %v", raw, err)
	}
	return marshalIndentNoEscape(t, normalizeValue(v))
}

func TestGoldenCapabilities(t *testing.T) {
	h := newHarness(t, lsp.WithServerInfo("lwclangd", "test-version"))
	resp := h.request(1, protocol.MethodInitialize, map[string]any{
		"rootUri":      nil,
		"capabilities": map[string]any{},
	})
	if resp.Error != nil {
		t.Fatalf("initialize: %+v", resp.Error)
	}
	var v any
	if err := json.Unmarshal(resp.Result, &v); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	got := marshalIndentNoEscape(t, normalizeValue(v))
	testkit.CompareGolden(t, filepath.Join("testdata", "capabilities.golden"), got, *update)
}

func TestGoldenTranscript(t *testing.T) {
	h := newHarness(t, lsp.WithServerInfo("lwclangd", "test-version"))
	content := "const char *s = \"😀\";\nint foo;\n"
	fileID, err := h.res.EnsureFile("/w/a.c")
	if err != nil {
		t.Fatal(err)
	}
	fooOff := strings.Index(content, "foo")

	var frames [][]byte
	initResp := h.request(1, protocol.MethodInitialize, map[string]any{
		"rootUri":      nil,
		"capabilities": map[string]any{},
	})
	if initResp.Error != nil {
		t.Fatalf("initialize: %+v", initResp.Error)
	}
	frames = append(frames, initResp.Raw)

	h.sendNotification(protocol.MethodInitialized, map[string]any{})
	h.sendNotification(protocol.MethodTextDocumentDidOpen, map[string]any{
		"textDocument": map[string]any{
			"uri":        string(lsp.PathToURI("/w/a.c")),
			"languageId": "c",
			"version":    1,
			"text":       content,
		},
	})
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		return []lsp.Location{{File: fileID, Span: model.Span{Start: uint32(fooOff), End: uint32(fooOff + 3)}}}, nil
	}
	h.svc.hover = func(ctx context.Context, req lsp.HoverRequest) (*lsp.Hover, error) {
		return &lsp.Hover{
			Span:       model.Span{Start: uint32(fooOff), End: uint32(fooOff + 3)},
			Markdown:   "```c\nint foo;\n```",
			Kind:       model.SymbolVariable,
			Confidence: model.ConfidenceStrong,
			Evidence: model.Evidence{
				Fidelity:     model.FidelityIndexed,
				Completeness: model.CompletenessScopePartial,
				Status:       model.StatusOK,
			},
		}, nil
	}
	definitionResp := h.request(2, protocol.MethodTextDocumentDefinition, docPos("/w/a.c", 1, 4))
	frames = append(frames, definitionResp.Raw)
	hoverResp := h.request(3, protocol.MethodTextDocumentHover, docPos("/w/a.c", 1, 4))
	frames = append(frames, hoverResp.Raw)
	unknownResp := h.request(4, "textDocument/completion", map[string]any{})
	frames = append(frames, unknownResp.Raw)
	shutdownResp := h.request(5, protocol.MethodShutdown, nil)
	frames = append(frames, shutdownResp.Raw)

	h.sendNotification(protocol.MethodExit, nil)
	res := h.waitServe()
	if res.code != lsp.ExitSuccess || res.err != nil {
		t.Fatalf("serve result = %+v", res)
	}

	var b strings.Builder
	for i, raw := range frames {
		if i > 0 {
			b.WriteString("\n")
		}
		b.Write(normalizeFrame(t, raw))
	}
	testkit.CompareGolden(t, filepath.Join("testdata", "transcript.golden"), []byte(b.String()), *update)
}
