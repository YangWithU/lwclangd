package lsp_test

import (
	"context"
	"strings"
	"testing"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
)

func TestSemanticTokensCapabilityAdvertised(t *testing.T) {
	h := newHarness(t)
	resp := h.request(1, protocol.MethodInitialize, map[string]any{
		"rootUri":      nil,
		"capabilities": map[string]any{},
	})
	if resp.Error != nil {
		t.Fatalf("initialize: %+v", resp.Error)
	}
	var init protocol.InitializeResult
	if err := protocol.Unmarshal(resp.Result, &init); err != nil {
		t.Fatalf("decode initialize: %v", err)
	}
	provider, ok := init.Capabilities.SemanticTokensProvider.(*protocol.SemanticTokensOptions)
	if !ok || provider == nil {
		t.Fatalf("semanticTokensProvider = %#v, want SemanticTokensOptions", init.Capabilities.SemanticTokensProvider)
	}
	want := []string{
		"macro", "function", "method", "variable", "parameter", "type",
		"struct", "enum", "enumMember", "namespace", "property", "keyword",
	}
	if len(provider.Legend.TokenTypes) != len(want) {
		t.Fatalf("tokenTypes = %v, want %v", provider.Legend.TokenTypes, want)
	}
	for i := range want {
		if provider.Legend.TokenTypes[i] != want[i] {
			t.Fatalf("tokenTypes = %v, want %v", provider.Legend.TokenTypes, want)
		}
	}
	if len(provider.Legend.TokenModifiers) != 0 {
		t.Fatalf("tokenModifiers = %v, want empty", provider.Legend.TokenModifiers)
	}
	if provider.Full != protocol.Boolean(true) {
		t.Fatalf("full = %#v, want true", provider.Full)
	}
}

func TestSemanticTokensMethodRoundTrip(t *testing.T) {
	h := newHarness(t)
	content := "int alpha;\nint beta = alpha;\n"
	h.initializeAndOpen("/w/a.c", content)
	fileID, err := h.res.EnsureFile("/w/a.c")
	if err != nil {
		t.Fatal(err)
	}
	alpha := strings.Index(content, "alpha")
	alphaUse := strings.Index(content[alpha+1:], "alpha") + alpha + 1
	h.svc.semanticTokens = func(_ context.Context, file model.FileID) ([]lsp.SemanticToken, error) {
		if file != fileID {
			t.Fatalf("file = %d, want %d", file, fileID)
		}
		return []lsp.SemanticToken{
			{Span: model.Span{Start: uint32(alpha), End: uint32(alpha + 5)}, Type: lsp.SemanticTokenVariable},
			{Span: model.Span{Start: uint32(alphaUse), End: uint32(alphaUse + 5)}, Type: lsp.SemanticTokenVariable},
		}, nil
	}
	resp := h.request(2, protocol.MethodTextDocumentSemanticTokensFull, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
	})
	if resp.Error != nil {
		t.Fatalf("semantic tokens error: %+v", resp.Error)
	}
	var tokens protocol.SemanticTokens
	decodeResult(t, resp, &tokens)
	want := []uint32{0, 4, 5, 3, 0, 1, 11, 5, 3, 0}
	if len(tokens.Data) != len(want) {
		t.Fatalf("data = %v, want %v", tokens.Data, want)
	}
	for i := range want {
		if tokens.Data[i] != want[i] {
			t.Fatalf("data = %v, want %v", tokens.Data, want)
		}
	}
	if got := h.svc.count("SemanticTokens"); got != 1 {
		t.Fatalf("service semantic token calls = %d, want 1", got)
	}
}
