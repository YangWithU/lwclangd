package lsp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// TestGoldenReferencesTranscript records the wire transcript of a references
// session: initialize, didOpen two files, references with and without
// includeDeclaration, an overlay edit followed by references, a canceled
// in-flight references request, and shutdown/exit.
func TestGoldenReferencesTranscript(t *testing.T) {
	h := newHarness(t, lsp.WithServerInfo("lwclangd", "test-version"))
	aID, err := h.res.EnsureFile("/w/a.c")
	if err != nil {
		t.Fatal(err)
	}
	bID, err := h.res.EnsureFile("/w/b.c")
	if err != nil {
		t.Fatal(err)
	}
	aContent := "int counter;\nvoid bump(void) { counter++; }\n"
	bContent := "#include \"a.c\"\nint read(void) { return counter; }\n"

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
			"text":       aContent,
		},
	})
	h.sendNotification(protocol.MethodTextDocumentDidOpen, map[string]any{
		"textDocument": map[string]any{
			"uri":        string(lsp.PathToURI("/w/b.c")),
			"languageId": "c",
			"version":    1,
			"text":       bContent,
		},
	})

	counterInA := strings.Index(aContent, "counter")
	counterInB := strings.Index(bContent, "counter")
	h.svc.references = func(ctx context.Context, req lsp.ReferencesRequest) ([]lsp.Location, error) {
		switch req.File {
		case aID:
			return []lsp.Location{
				{File: aID, Span: model.Span{Start: uint32(counterInA), End: uint32(counterInA + 7)}},
				{File: bID, Span: model.Span{Start: uint32(counterInB), End: uint32(counterInB + 7)}},
			}, nil
		case bID:
			return []lsp.Location{{File: bID, Span: model.Span{Start: uint32(counterInB), End: uint32(counterInB + 7)}}}, nil
		}
		return nil, nil
	}

	withDecl := h.request(2, protocol.MethodTextDocumentReferences, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 4},
		"context":      map[string]any{"includeDeclaration": true},
	})
	frames = append(frames, withDecl.Raw)
	withoutDecl := h.request(3, protocol.MethodTextDocumentReferences, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 4},
		"context":      map[string]any{"includeDeclaration": false},
	})
	frames = append(frames, withoutDecl.Raw)

	// Overlay edit on b.c then references immediately: the transport forwards
	// the request; the service is expected to observe the overlay facts.
	h.sendNotification(protocol.MethodTextDocumentDidChange, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/b.c")), "version": 2},
		"contentChanges": []map[string]any{
			{"text": bContent + "int also_read(void) { return counter; }\n"},
		},
	})
	overlayResp := h.request(4, protocol.MethodTextDocumentReferences, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/b.c"))},
		"position":     map[string]any{"line": 1, "character": 22},
		"context":      map[string]any{"includeDeclaration": false},
	})
	frames = append(frames, overlayResp.Raw)

	// Canceled in-flight request (service blocks until the cancel lands).
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	h.svc.references = func(ctx context.Context, _ lsp.ReferencesRequest) ([]lsp.Location, error) {
		entered <- struct{}{}
		<-ctx.Done()
		close(release)
		return nil, ctx.Err()
	}
	h.sendRawRequest(5, protocol.MethodTextDocumentReferences, map[string]any{
		"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/a.c"))},
		"position":     map[string]any{"line": 0, "character": 4},
		"context":      map[string]any{"includeDeclaration": false},
	})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("references did not enter service")
	}
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": 5})
	cancelResp := h.nextFrame()
	frames = append(frames, cancelResp.Raw)
	<-release

	shutdownResp := h.request(6, protocol.MethodShutdown, nil)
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
	testkit.CompareGolden(t, filepath.Join("testdata", "references_transcript.golden"), []byte(b.String()), *update)
}

// TestGoldenCallHierarchyTranscript records the wire transcript of a call
// hierarchy session: initialize, didOpen, prepareCallHierarchy,
// callHierarchy/incomingCalls, callHierarchy/outgoingCalls, an invalid
// params request, a canceled in-flight request, and shutdown/exit.
func TestGoldenCallHierarchyTranscript(t *testing.T) {
	h := newHarness(t, lsp.WithServerInfo("lwclangd", "test-version"))
	aID, err := h.res.EnsureFile("/w/a.c")
	if err != nil {
		t.Fatal(err)
	}
	content := "int foo(void) { bar(); return 0; }\n"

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

	h.svc.prepareCalls = func(context.Context, lsp.CallHierarchyRequest) ([]lsp.CallHierarchyItem, error) {
		return []lsp.CallHierarchyItem{{
			Name:          "foo",
			Kind:          model.SymbolFunction,
			File:          aID,
			Span:          model.Span{Start: 0, End: 24},
			SelectionSpan: model.Span{Start: 4, End: 7},
			Detail:        "a.c::foo",
		}}, nil
	}
	h.svc.incomingCalls = func(context.Context, lsp.CallHierarchyRequest) ([]lsp.CallHierarchyIncomingCall, error) {
		return []lsp.CallHierarchyIncomingCall{{
			From: lsp.CallHierarchyItem{
				Name:          "caller",
				Kind:          model.SymbolFunction,
				File:          aID,
				Span:          model.Span{Start: 0, End: 24},
				SelectionSpan: model.Span{Start: 4, End: 7},
				Detail:        "a.c::caller · recursive",
			},
			FromFile:   aID,
			FromRanges: []model.Span{{Start: 4, End: 7}},
		}}, nil
	}
	h.svc.outgoingCalls = func(context.Context, lsp.CallHierarchyRequest) ([]lsp.CallHierarchyOutgoingCall, error) {
		return []lsp.CallHierarchyOutgoingCall{{
			To: lsp.CallHierarchyItem{
				Name:          "bar",
				Kind:          model.SymbolFunction,
				File:          aID,
				Span:          model.Span{Start: 16, End: 19},
				SelectionSpan: model.Span{Start: 16, End: 19},
				Detail:        "a.c::bar · via macro WRAP",
			},
			FromFile:   aID,
			FromRanges: []model.Span{{Start: 16, End: 21}},
		}}, nil
	}

	prepareResp := h.request(2, protocol.MethodTextDocumentPrepareCallHierarchy, docPos("/w/a.c", 0, 5))
	frames = append(frames, prepareResp.Raw)
	item := callItem(lsp.PathToURI("/w/a.c"), 0, 4)
	incomingResp := h.request(3, protocol.MethodCallHierarchyIncomingCalls, map[string]any{"item": item})
	frames = append(frames, incomingResp.Raw)
	outgoingResp := h.request(4, protocol.MethodCallHierarchyOutgoingCalls, map[string]any{"item": item})
	frames = append(frames, outgoingResp.Raw)
	invalidResp := h.request(5, protocol.MethodCallHierarchyOutgoingCalls, map[string]any{})
	frames = append(frames, invalidResp.Raw)

	// Canceled in-flight prepare request (service blocks until cancel lands).
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	h.svc.prepareCalls = func(ctx context.Context, _ lsp.CallHierarchyRequest) ([]lsp.CallHierarchyItem, error) {
		entered <- struct{}{}
		<-ctx.Done()
		close(release)
		return nil, ctx.Err()
	}
	h.sendRawRequest(6, protocol.MethodTextDocumentPrepareCallHierarchy, docPos("/w/a.c", 0, 5))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("prepareCallHierarchy did not enter service")
	}
	h.sendNotification(protocol.MethodCancelRequest, map[string]any{"id": 6})
	cancelResp := h.nextFrame()
	frames = append(frames, cancelResp.Raw)
	<-release

	shutdownResp := h.request(7, protocol.MethodShutdown, nil)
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
	testkit.CompareGolden(t, filepath.Join("testdata", "callhierarchy_transcript.golden"), []byte(b.String()), *update)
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
	unknownResp := h.request(4, "textDocument/notARealMethod", map[string]any{})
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

// TestGoldenCompletionTranscript records the wire transcript of a completion +
// signatureHelp session: initialize, didOpen, a completion response with
// function/macro/file items, a signatureHelp response, and shutdown/exit.
func TestGoldenCompletionTranscript(t *testing.T) {
	h := newHarness(t, lsp.WithServerInfo("lwclangd", "test-version"))
	content := "void f(int a, int b);\n"
	if _, err := h.res.EnsureFile("/w/a.c"); err != nil {
		t.Fatal(err)
	}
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

	h.svc.completion = func(context.Context, lsp.CompletionRequest) (*lsp.CompletionList, error) {
		return &lsp.CompletionList{
			IsIncomplete: true,
			Items: []lsp.CompletionItem{
				{Label: "f", Kind: model.SymbolFunction, Detail: "void f(int, int)", InsertText: "f("},
				{Label: "MACRO", Kind: model.SymbolMacro, IsMacro: true, Detail: "42", InsertText: "MACRO("},
				{Label: "foo.h", IsFile: true, Detail: "/w/foo.h"},
			},
		}, nil
	}
	h.svc.signatureHelp = func(context.Context, lsp.SignatureHelpRequest) (*lsp.SignatureHelp, error) {
		return &lsp.SignatureHelp{
			Signatures: []lsp.SignatureInformation{{
				Label:      "void f(int a, int b)",
				Parameters: []lsp.ParameterInformation{{Label: "int"}, {Label: "int"}},
			}},
			ActiveParameter: 1,
		}, nil
	}
	completionResp := h.request(2, protocol.MethodTextDocumentCompletion, docPos("/w/a.c", 0, 3))
	frames = append(frames, completionResp.Raw)
	signatureResp := h.request(3, protocol.MethodTextDocumentSignatureHelp, docPos("/w/a.c", 0, 10))
	frames = append(frames, signatureResp.Raw)
	shutdownResp := h.request(4, protocol.MethodShutdown, nil)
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
	testkit.CompareGolden(t, filepath.Join("testdata", "completion_transcript.golden"), []byte(b.String()), *update)
}
