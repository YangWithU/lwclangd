package lsp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"go.lsp.dev/protocol"

	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
	"lwclangd/internal/text"
)

type wirePos struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type wireRange struct {
	Start wirePos `json:"start"`
	End   wirePos `json:"end"`
}

func TestEmptyResultShapes(t *testing.T) {
	h := newHarness(t)
	h.initializeAndOpen("/w/e.c", "int x;")
	cases := []struct {
		method string
		params any
		want   string
	}{
		{protocol.MethodTextDocumentDefinition, docPos("/w/e.c", 0, 4), "[]"},
		{protocol.MethodTextDocumentImplementation, docPos("/w/e.c", 0, 4), "[]"},
		{protocol.MethodTextDocumentDeclaration, docPos("/w/e.c", 0, 4), "[]"},
		{protocol.MethodTextDocumentTypeDefinition, docPos("/w/e.c", 0, 4), "[]"},
		{protocol.MethodTextDocumentDocumentSymbol, map[string]any{"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/e.c"))}}, "[]"},
		{protocol.MethodWorkspaceSymbol, map[string]any{"query": "x"}, "[]"},
		{protocol.MethodTextDocumentDocumentHighlight, docPos("/w/e.c", 0, 4), "[]"},
		{protocol.MethodTextDocumentHover, docPos("/w/e.c", 0, 4), "null"},
	}
	for i, tc := range cases {
		resp := h.request(10+i, tc.method, tc.params)
		if resp.Error != nil {
			t.Fatalf("%s: %+v", tc.method, resp.Error)
		}
		if got := strings.TrimSpace(string(resp.Result)); got != tc.want {
			t.Errorf("%s result = %q, want %q", tc.method, got, tc.want)
		}
	}
}

func TestHoverMarkdownMapping(t *testing.T) {
	h := newHarness(t)
	content := "const char *s = \"😀\";\nint foo(int a);\n"
	h.initializeAndOpen("/w/h.c", content)
	fileID := modelFileID(t, h.res, "/w/h.c")
	idx := text.NewLineIndex([]byte(content))
	off := strings.Index(content, "foo")
	span := modelSpanAt(off, off+3)
	h.svc.hover = func(ctx context.Context, req lsp.HoverRequest) (*lsp.Hover, error) {
		return &lsp.Hover{
			Span:       span,
			Markdown:   "```c\nint foo(int a);\n```",
			Kind:       model.SymbolFunction,
			Confidence: model.ConfidenceWeak,
			Debug:      true,
			Evidence: model.Evidence{
				Fidelity:     model.FidelitySyntactic,
				Completeness: model.CompletenessScopePartial,
				Status:       model.StatusDegraded,
				Caveats:      []model.Caveat{model.CaveatGuardUnknown},
				Answered:     true,
			},
			UnknownWhy: model.UnknownParseError,
		}, nil
	}
	resp := h.request(2, protocol.MethodTextDocumentHover, docPos("/w/h.c", 1, 4))
	if resp.Error != nil {
		t.Fatalf("hover: %+v", resp.Error)
	}
	var got struct {
		Contents struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		} `json:"contents"`
		Range *wireRange `json:"range"`
	}
	decodeResult(t, resp, &got)
	if got.Contents.Kind != "markdown" {
		t.Fatalf("markup kind = %q", got.Contents.Kind)
	}
	for _, want := range []string{"int foo(int a);", "function", "parse-error", "fidelity=syntactic", "completeness=scope-partial", "status=degraded", "confidence=weak", "guard-unknown"} {
		if !strings.Contains(got.Contents.Value, want) {
			t.Errorf("hover markdown missing %q:\n%s", want, got.Contents.Value)
		}
	}
	if got.Range == nil {
		t.Fatal("hover range missing")
	}
	wantStart := idx.PositionAt(off)
	wantEnd := idx.PositionAt(off + 3)
	if got.Range.Start.Line != wantStart.Line || got.Range.Start.Character != wantStart.Column ||
		got.Range.End.Line != wantEnd.Line || got.Range.End.Character != wantEnd.Column {
		t.Fatalf("hover range = %+v, want %+v..%+v", got.Range, wantStart, wantEnd)
	}
	_ = fileID
}

func TestHoverMarkdownDefaultConcise(t *testing.T) {
	h := newHarness(t)
	content := "int foo(int a);\n"
	h.initializeAndOpen("/w/h.c", content)
	off := strings.Index(content, "foo")
	span := modelSpanAt(off, off+3)
	markdown := "```c\nint foo(int a);\n```"
	h.svc.hover = func(ctx context.Context, req lsp.HoverRequest) (*lsp.Hover, error) {
		return &lsp.Hover{
			Span:       span,
			Markdown:   markdown,
			Kind:       model.SymbolFunction,
			Confidence: model.ConfidenceWeak,
			Evidence: model.Evidence{
				Fidelity:     model.FidelitySyntactic,
				Completeness: model.CompletenessScopePartial,
				Status:       model.StatusDegraded,
				Caveats:      []model.Caveat{model.CaveatGuardUnknown},
				Answered:     true,
			},
			UnknownWhy: model.UnknownParseError,
		}, nil
	}
	resp := h.request(2, protocol.MethodTextDocumentHover, docPos("/w/h.c", 0, 4))
	if resp.Error != nil {
		t.Fatalf("hover: %+v", resp.Error)
	}
	var got struct {
		Contents struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		} `json:"contents"`
	}
	decodeResult(t, resp, &got)
	if got.Contents.Kind != "markdown" {
		t.Fatalf("markup kind = %q", got.Contents.Kind)
	}
	if got.Contents.Value != markdown {
		t.Fatalf("concise hover = %q, want %q", got.Contents.Value, markdown)
	}
	for _, forbidden := range []string{"**Kind:**", "**Unknown:**", "**Evidence:**", "**Caveats:**", "parse-error", "confidence="} {
		if strings.Contains(got.Contents.Value, forbidden) {
			t.Errorf("concise hover contains %q:\n%s", forbidden, got.Contents.Value)
		}
	}
}

func TestHoverMarkdownMacroExpansionConcise(t *testing.T) {
	h := newHarness(t)
	content := "#define A B\nint x = A;\n"
	h.initializeAndOpen("/w/h.c", content)
	off := strings.LastIndex(content, "A")
	span := modelSpanAt(off, off+1)
	markdown := "```c\n#define A B\n```\n\nExpands to:\n```c\n42\n```"
	h.svc.hover = func(ctx context.Context, req lsp.HoverRequest) (*lsp.Hover, error) {
		return &lsp.Hover{
			Span:     span,
			Markdown: markdown,
			Kind:     model.SymbolMacro,
			Evidence: model.Evidence{
				Fidelity:     model.FidelitySyntactic,
				Completeness: model.CompletenessScopePartial,
				Status:       model.StatusDegraded,
				Caveats:      []model.Caveat{model.CaveatGuardUnknown},
				Answered:     true,
			},
			UnknownWhy: model.UnknownParseError,
		}, nil
	}
	resp := h.request(2, protocol.MethodTextDocumentHover, docPos("/w/h.c", 1, 8))
	if resp.Error != nil {
		t.Fatalf("hover: %+v", resp.Error)
	}
	var got struct {
		Contents struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		} `json:"contents"`
		Range *wireRange `json:"range"`
	}
	decodeResult(t, resp, &got)
	if got.Contents.Kind != "markdown" {
		t.Fatalf("markup kind = %q", got.Contents.Kind)
	}
	if got.Contents.Value != markdown {
		t.Fatalf("concise macro hover = %q, want %q", got.Contents.Value, markdown)
	}
	for _, forbidden := range []string{"**Kind:**", "**Unknown:**", "**Evidence:**", "**Caveats:**", "parse-error", "confidence="} {
		if strings.Contains(got.Contents.Value, forbidden) {
			t.Errorf("concise macro hover contains %q:\n%s", forbidden, got.Contents.Value)
		}
	}
	if got.Range == nil {
		t.Fatal("hover range missing")
	}
}

func TestDocumentSymbolMapping(t *testing.T) {
	h := newHarness(t)
	content := "int foo;\nstruct S {\n  int field;\n};\n"
	h.initializeAndOpen("/w/d.c", content)
	idx := text.NewLineIndex([]byte(content))
	fooOff := strings.Index(content, "foo")
	fieldOff := strings.Index(content, "field")
	h.svc.documentSymbols = func(ctx context.Context, file model.FileID) ([]lsp.DocumentSymbol, error) {
		return []lsp.DocumentSymbol{
			{
				Name:     "S",
				Detail:   "struct S",
				Kind:     model.SymbolStruct,
				Span:     modelSpanAt(strings.Index(content, "struct S"), len(content)),
				NameSpan: modelSpanAt(strings.Index(content, "struct S")+7, strings.Index(content, "struct S")+8),
				Guard:    model.GuardUnknown,
				Caveats:  []model.Caveat{model.CaveatParseError},
				Children: []lsp.DocumentSymbol{
					{
						Name:     "field",
						Kind:     model.SymbolField,
						Span:     modelSpanAt(fieldOff, fieldOff+5),
						NameSpan: modelSpanAt(fieldOff, fieldOff+5),
					},
				},
			},
			{
				Name:     "foo",
				Kind:     model.SymbolFunction,
				Span:     modelSpanAt(fooOff, fooOff+3),
				NameSpan: modelSpanAt(fooOff, fooOff+3),
			},
		}, nil
	}
	resp := h.request(2, protocol.MethodTextDocumentDocumentSymbol, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/d.c"))},
	})
	if resp.Error != nil {
		t.Fatalf("documentSymbol: %+v", resp.Error)
	}
	var got []struct {
		Name           string    `json:"name"`
		Detail         string    `json:"detail"`
		Kind           int       `json:"kind"`
		Range          wireRange `json:"range"`
		SelectionRange wireRange `json:"selectionRange"`
		Children       []struct {
			Name  string    `json:"name"`
			Kind  int       `json:"kind"`
			Range wireRange `json:"range"`
		} `json:"children"`
	}
	decodeResult(t, resp, &got)
	if len(got) != 2 {
		t.Fatalf("symbols = %d, want 2", len(got))
	}
	if got[0].Name != "S" || got[0].Kind != int(protocol.SymbolKindStruct) {
		t.Fatalf("first symbol = %+v", got[0])
	}
	if !strings.Contains(got[0].Detail, "guard=unknown") || !strings.Contains(got[0].Detail, "caveats=parse-error") {
		t.Fatalf("detail annotations missing: %q", got[0].Detail)
	}
	if len(got[0].Children) != 1 || got[0].Children[0].Name != "field" || got[0].Children[0].Kind != int(protocol.SymbolKindField) {
		t.Fatalf("children = %+v", got[0].Children)
	}
	wantSelStart := idx.PositionAt(strings.Index(content, "struct S") + 7)
	if got[0].SelectionRange.Start.Line != wantSelStart.Line || got[0].SelectionRange.Start.Character != wantSelStart.Column {
		t.Fatalf("selection range = %+v, want start %+v", got[0].SelectionRange, wantSelStart)
	}
	if got[1].Kind != int(protocol.SymbolKindFunction) {
		t.Fatalf("second kind = %d", got[1].Kind)
	}
}

func TestWorkspaceSymbolMappingAndEvidenceData(t *testing.T) {
	h := newHarness(t)
	content := "int alpha;\n"
	h.initializeAndOpen("/w/a.c", content)
	fileID := modelFileID(t, h.res, "/w/a.c")
	off := strings.Index(content, "alpha")
	h.svc.workspaceSymbols = func(ctx context.Context, req lsp.WorkspaceSymbolRequest) ([]lsp.WorkspaceSymbol, error) {
		return []lsp.WorkspaceSymbol{
			{
				Name:          "alpha",
				Kind:          model.SymbolVariable,
				File:          fileID,
				Span:          modelSpanAt(off, off+5),
				NameSpan:      modelSpanAt(off, off+5),
				ContainerName: "ns",
				Confidence:    model.ConfidenceWeak,
				Evidence: model.Evidence{
					Fidelity:     model.FidelityIndexed,
					Completeness: model.CompletenessScopePartial,
					Status:       model.StatusPartial,
					Caveats:      []model.Caveat{model.CaveatIndexIncomplete},
				},
			},
		}, nil
	}
	resp := h.request(2, protocol.MethodWorkspaceSymbol, map[string]any{"query": "alp"})
	if resp.Error != nil {
		t.Fatalf("workspace/symbol: %+v", resp.Error)
	}
	var got []struct {
		Name          string `json:"name"`
		Kind          int    `json:"kind"`
		ContainerName string `json:"containerName"`
		Location      struct {
			URI   string    `json:"uri"`
			Range wireRange `json:"range"`
		} `json:"location"`
		Data struct {
			Confidence string `json:"confidence"`
			Evidence   struct {
				Fidelity     string   `json:"fidelity"`
				Completeness string   `json:"completeness"`
				Status       string   `json:"status"`
				Caveats      []string `json:"caveats"`
			} `json:"evidence"`
		} `json:"data"`
	}
	decodeResult(t, resp, &got)
	if len(got) != 1 {
		t.Fatalf("symbols = %d, want 1", len(got))
	}
	item := got[0]
	if item.Name != "alpha" || item.Kind != int(protocol.SymbolKindVariable) || item.ContainerName != "ns" {
		t.Fatalf("item = %+v", item)
	}
	if item.Location.URI != string(lsp.PathToURI("/w/a.c")) {
		t.Fatalf("location uri = %q", item.Location.URI)
	}
	if item.Location.Range.Start.Character != 4 || item.Location.Range.End.Character != 9 {
		t.Fatalf("location range = %+v", item.Location.Range)
	}
	if item.Data.Confidence != "weak" || item.Data.Evidence.Fidelity != "indexed" ||
		item.Data.Evidence.Completeness != "scope-partial" || item.Data.Evidence.Status != "partial" ||
		len(item.Data.Evidence.Caveats) != 1 || item.Data.Evidence.Caveats[0] != "index-incomplete" {
		t.Fatalf("evidence data = %+v", item.Data)
	}
	recs := h.svc.records()
	if recs[0].Limit != 0 {
		t.Fatalf("workspace symbol limit = %d, want 0", recs[0].Limit)
	}
}

func TestDocumentTextProviderFallback(t *testing.T) {
	content := "int unopened;\n"
	h := newHarness(t, lsp.WithDocumentText(func(file model.FileID) ([]byte, bool) {
		return []byte(content), true
	}))
	h.initialize()
	// Register the file without opening it.
	id, err := h.res.EnsureFile("/w/unopened.c")
	if err != nil {
		t.Fatal(err)
	}
	off := strings.Index(content, "unopened")
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		return []lsp.Location{{File: id, Span: modelSpanAt(off, off+8)}}, nil
	}
	// The request file is also unopened; position clamps to offset 0 because the
	// provider returns content for any file, so line 0 char 4 maps to byte 4.
	resp := h.request(2, protocol.MethodTextDocumentDefinition, docPos("/w/unopened.c", 0, 4))
	if resp.Error != nil {
		t.Fatalf("definition: %+v", resp.Error)
	}
	var locs []struct {
		URI   string    `json:"uri"`
		Range wireRange `json:"range"`
	}
	decodeResult(t, resp, &locs)
	if len(locs) != 1 || locs[0].Range.Start.Character != 4 || locs[0].Range.End.Character != 12 {
		t.Fatalf("locations = %+v", locs)
	}
	recs := h.svc.records()
	if recs[0].Offset != 4 {
		t.Fatalf("definition offset = %d, want 4", recs[0].Offset)
	}
}

func TestDocumentHighlightMapping(t *testing.T) {
	h := newHarness(t)
	content := "int r;\nint f(){ return r + r; }\n"
	h.initializeAndOpen("/w/hl.c", content)
	r1 := strings.Index(content, "r;")
	r2 := strings.LastIndex(content, "r +")
	r3 := strings.LastIndex(content, "r;")
	h.svc.highlights = func(ctx context.Context, req lsp.HighlightRequest) ([]lsp.Highlight, error) {
		return []lsp.Highlight{
			{Span: modelSpanAt(r1, r1+1), Kind: lsp.HighlightWrite},
			{Span: modelSpanAt(r2, r2+1), Kind: lsp.HighlightRead},
			{Span: modelSpanAt(r3, r3+1), Kind: lsp.HighlightText},
		}, nil
	}
	resp := h.request(2, protocol.MethodTextDocumentDocumentHighlight, docPos("/w/hl.c", 0, 4))
	if resp.Error != nil {
		t.Fatalf("highlight: %+v", resp.Error)
	}
	var got []struct {
		Range wireRange `json:"range"`
		Kind  int       `json:"kind"`
	}
	decodeResult(t, resp, &got)
	if len(got) != 3 {
		t.Fatalf("highlights = %d, want 3", len(got))
	}
	wantKinds := []int{int(protocol.DocumentHighlightKindWrite), int(protocol.DocumentHighlightKindRead), int(protocol.DocumentHighlightKindText)}
	for i, k := range wantKinds {
		if got[i].Kind != k {
			t.Errorf("highlight %d kind = %d, want %d", i, got[i].Kind, k)
		}
	}
}

func TestUnmarshalResultWithProtocolTypes(t *testing.T) {
	// Sanity check that protocol types decode the same wire shape.
	var hov protocol.Hover
	if err := protocol.Unmarshal([]byte(`{"contents":{"kind":"markdown","value":"x"}}`), &hov); err != nil {
		t.Fatalf("protocol.Unmarshal: %v", err)
	}
	b, err := json.Marshal(hov)
	if err != nil || len(b) == 0 {
		t.Fatalf("json.Marshal hover: %v", err)
	}
}
