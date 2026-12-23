package lsp_test

import (
	"context"
	"strings"
	"testing"

	"go.lsp.dev/uri"

	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
	"lwclangd/internal/text"
)

func parseURI(raw string) (uri.URI, error) { return uri.Parse(raw) }

func modelSpanAt(start, end int) model.Span {
	return model.Span{Start: uint32(start), End: uint32(end)}
}

func modelFileID(t *testing.T, res *fakeResolver, path string) model.FileID {
	t.Helper()
	id, ok := res.FileID(path)
	if !ok {
		t.Fatalf("no file id for %s", path)
	}
	return id
}

func TestPathURIRoundTrip(t *testing.T) {
	cases := []struct {
		path string
		uri  string
		back string
	}{
		{"/tmp/a.c", "file:///tmp/a.c", "/tmp/a.c"},
		{"/tmp/a b#c%?d+e&f.c", "file:///tmp/a%20b%23c%25%3Fd%2Be%26f.c", "/tmp/a b#c%?d+e&f.c"},
		{"/tmp/中文.c", "file:///tmp/%E4%B8%AD%E6%96%87.c", "/tmp/中文.c"},
		{`C:\work\a.c`, "file:///c%3A/work/a.c", `c:\work\a.c`},
		{`C:\work\a b#c.c`, "file:///c%3A/work/a%20b%23c.c", `c:\work\a b#c.c`},
		{`\\server\share\dir\x.c`, "file://server/share/dir/x.c", `\\server\share\dir\x.c`},
		{`\\server\share\a b.c`, "file://server/share/a%20b.c", `\\server\share\a b.c`},
	}
	for _, tc := range cases {
		got := lsp.PathToURI(tc.path)
		if got.String() != tc.uri {
			t.Errorf("PathToURI(%q) = %q, want %q", tc.path, got, tc.uri)
		}
		back, err := lsp.URIToPath(got)
		if err != nil {
			t.Errorf("URIToPath(%q): %v", got, err)
			continue
		}
		if back != tc.back {
			t.Errorf("URIToPath(%q) = %q, want %q", got, back, tc.back)
		}
	}
}

func TestURIToPathVariants(t *testing.T) {
	cases := []struct {
		uri  string
		want string
	}{
		{"file:///tmp/a.c", "/tmp/a.c"},
		{"file:///c%3A/work/a.c", `c:\work\a.c`},
		{"file:///C:/work/a.c", `c:\work\a.c`},
		{"file://server/share/dir/x.c", `\\server\share\dir\x.c`},
		{"file://localhost/tmp/x.c", "/tmp/x.c"},
		{"file:///tmp/a%20b%23c%25%3Fd%2Be%26f.c", "/tmp/a b#c%?d+e&f.c"},
	}
	for _, tc := range cases {
		u := lsp.PathToURI("/placeholder") // ensure package usable
		_ = u
		parsed, err := parseURI(tc.uri)
		if err != nil {
			t.Fatalf("parse %q: %v", tc.uri, err)
		}
		got, err := lsp.URIToPath(parsed)
		if err != nil {
			t.Errorf("URIToPath(%q): %v", tc.uri, err)
			continue
		}
		if got != tc.want {
			t.Errorf("URIToPath(%q) = %q, want %q", tc.uri, got, tc.want)
		}
	}
}

func TestURIToPathRejectsInvalid(t *testing.T) {
	if got, err := lsp.URIToPath(uri.URI("")); err == nil {
		t.Errorf("URIToPath(empty) = %q, want error", got)
	}
	for _, raw := range []string{"untitled:Untitled-1", "git:/tmp/a.c", "file:///tmp/a.c?x=1", "file:///tmp/a.c#frag"} {
		u, err := parseURI(raw)
		if err != nil {
			continue
		}
		if got, err := lsp.URIToPath(u); err == nil {
			t.Errorf("URIToPath(%q) = %q, want error", raw, got)
		}
	}
}

func TestUTF16PositionMapping(t *testing.T) {
	h := newHarness(t)
	content := "int α = 1;\nconst char *s = \"😀\"; int foo;\r\nint bar;\r\nint baz;"
	h.initializeAndOpen("/w/u.c", content)
	idx := text.NewLineIndex([]byte(content))
	fooOff := strings.Index(content, "foo")
	emojiOff := strings.Index(content, "😀")
	barOff := strings.Index(content, "bar")
	bazOff := strings.Index(content, "baz")

	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		return nil, nil
	}

	positions := []struct {
		name string
		line int
		char int
		want int
	}{
		{"ascii line start", 0, 0, 0},
		{"after bmp rune", 0, 5, 6},
		{"inside surrogate pair clamps", idx.PositionAt(emojiOff).Line, idx.PositionAt(emojiOff).Column + 1, emojiOff},
		{"non-bmp symbol", idx.PositionAt(fooOff).Line, idx.PositionAt(fooOff).Column, fooOff},
		{"crlf content", idx.PositionAt(barOff).Line, idx.PositionAt(barOff).Column, barOff},
		{"crlf past end clamps", idx.PositionAt(barOff).Line, 99, idx.LineEnd(idx.PositionAt(barOff).Line)},
		{"eof line", idx.PositionAt(bazOff).Line, idx.PositionAt(bazOff).Column, bazOff},
		{"line past end clamps to eof", 100, 0, len(content)},
	}
	for i, tc := range positions {
		resp := h.request(10+i, "textDocument/definition", map[string]any{
			"textDocument": map[string]any{"uri": string(lsp.PathToURI("/w/u.c"))},
			"position":     map[string]any{"line": tc.line, "character": tc.char},
		})
		if resp.Error != nil {
			t.Fatalf("%s: %+v", tc.name, resp.Error)
		}
		recs := h.svc.records()
		got := int(recs[len(recs)-1].Offset)
		if got != tc.want {
			t.Errorf("%s: byte offset = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestResultRangesUseUTF16(t *testing.T) {
	h := newHarness(t)
	content := "const char *s = \"😀\"; int foo;\r\nint bar;"
	h.initializeAndOpen("/w/r.c", content)
	fooOff := strings.Index(content, "foo")
	barOff := strings.Index(content, "bar")
	fileID := modelFileID(t, h.res, "/w/r.c")
	h.svc.definition = func(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
		return []lsp.Location{
			{File: fileID, Span: modelSpanAt(fooOff, fooOff+3)},
			{File: fileID, Span: modelSpanAt(barOff, barOff+3)},
		}, nil
	}
	resp := h.request(2, "textDocument/definition", docPos("/w/r.c", 0, 0))
	if resp.Error != nil {
		t.Fatalf("definition: %+v", resp.Error)
	}
	var locs []struct {
		URI   string `json:"uri"`
		Range struct {
			Start struct {
				Line      int `json:"line"`
				Character int `json:"character"`
			} `json:"start"`
			End struct {
				Line      int `json:"line"`
				Character int `json:"character"`
			} `json:"end"`
		} `json:"range"`
	}
	decodeResult(t, resp, &locs)
	if len(locs) != 2 {
		t.Fatalf("locations = %d, want 2", len(locs))
	}
	idx := text.NewLineIndex([]byte(content))
	wantStart := idx.PositionAt(fooOff)
	wantEnd := idx.PositionAt(fooOff + 3)
	if locs[0].URI != string(lsp.PathToURI("/w/r.c")) {
		t.Errorf("uri = %q", locs[0].URI)
	}
	if locs[0].Range.Start.Line != wantStart.Line || locs[0].Range.Start.Character != wantStart.Column {
		t.Errorf("start = %+v, want %+v", locs[0].Range.Start, wantStart)
	}
	if locs[0].Range.End.Line != wantEnd.Line || locs[0].Range.End.Character != wantEnd.Column {
		t.Errorf("end = %+v, want %+v", locs[0].Range.End, wantEnd)
	}
	if locs[1].Range.Start.Line != 1 || locs[1].Range.Start.Character != 4 {
		t.Errorf("second start = %+v, want line 1 char 4", locs[1].Range.Start)
	}
}
