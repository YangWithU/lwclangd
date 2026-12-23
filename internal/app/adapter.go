package app

import (
	"context"
	"errors"
	"fmt"
	"os"

	"lwclangd/internal/analysis"
	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
	"lwclangd/internal/text"
	"lwclangd/internal/workspace"
)

// queryAdapter bridges the transport's narrow Service/Resolver interfaces to
// the pure analysis engine and workspace overlays.
type queryAdapter struct {
	ws *workspace.Workspace
}

func newQueryAdapter(ws *workspace.Workspace) *queryAdapter {
	return &queryAdapter{ws: ws}
}

func (a *queryAdapter) engine() (*analysis.Engine, *workspace.Snapshot) {
	snap := a.ws.Snapshot()
	return analysis.New(snap, snap.Roots()), snap
}

func answerErr(ans analysis.Answer) error {
	if ans.Evidence.Status == model.StatusRefused || ans.Evidence.Status == model.StatusUnsupported {
		msg := ans.Message
		if msg == "" {
			msg = ans.Evidence.Status.String()
		}
		return fmt.Errorf("app: query %s: %w", msg, errors.ErrUnsupported)
	}
	return nil
}

func (a *queryAdapter) navigate(ctx context.Context, req lsp.DefinitionRequest, fn func(*analysis.Engine, context.Context, analysis.Query) analysis.Answer) ([]lsp.Location, error) {
	eng, _ := a.engine()
	ans := fn(eng, ctx, analysis.Query{File: req.File, Offset: req.Offset})
	if err := answerErr(ans); err != nil {
		return nil, err
	}
	out := make([]lsp.Location, 0, len(ans.Locations))
	for _, loc := range ans.Locations {
		out = append(out, lsp.Location{
			File:       loc.File,
			Span:       loc.Span,
			NameSpan:   loc.NameSpan,
			Kind:       loc.Kind,
			Confidence: loc.Confidence,
			Evidence:   loc.Evidence,
		})
	}
	return out, nil
}

func (a *queryAdapter) Definition(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
	return a.navigate(ctx, req, (*analysis.Engine).Definition)
}

func (a *queryAdapter) Implementation(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
	return a.navigate(ctx, req, (*analysis.Engine).Implementation)
}

func (a *queryAdapter) Declaration(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
	return a.navigate(ctx, req, (*analysis.Engine).Declaration)
}

func (a *queryAdapter) TypeDefinition(ctx context.Context, req lsp.DefinitionRequest) ([]lsp.Location, error) {
	return a.navigate(ctx, req, (*analysis.Engine).TypeDefinition)
}

func (a *queryAdapter) Hover(ctx context.Context, req lsp.HoverRequest) (*lsp.Hover, error) {
	eng, _ := a.engine()
	h, err := eng.Hover(ctx, analysis.Query{File: req.File, Offset: req.Offset})
	if err != nil {
		return nil, fmt.Errorf("app: hover: %w", err)
	}
	if h == nil {
		return nil, nil
	}
	return &lsp.Hover{
		Span:       h.Span,
		Markdown:   h.Markdown,
		Kind:       h.Kind,
		Confidence: h.Confidence,
		Evidence:   h.Evidence,
		UnknownWhy: h.UnknownWhy,
	}, nil
}

func convertDocumentSymbols(in []analysis.DocumentSymbol) []lsp.DocumentSymbol {
	if len(in) == 0 {
		return nil
	}
	out := make([]lsp.DocumentSymbol, 0, len(in))
	for _, s := range in {
		out = append(out, lsp.DocumentSymbol{
			Name:     s.Name,
			Detail:   s.Detail,
			Kind:     s.Kind,
			Span:     s.Span,
			NameSpan: s.NameSpan,
			Children: convertDocumentSymbols(s.Children),
			Guard:    s.Guard,
			Caveats:  s.Caveats,
		})
	}
	return out
}

func (a *queryAdapter) DocumentSymbols(ctx context.Context, file model.FileID) ([]lsp.DocumentSymbol, error) {
	eng, _ := a.engine()
	syms, err := eng.DocumentSymbols(ctx, file)
	if err != nil {
		return nil, fmt.Errorf("app: document symbols: %w", err)
	}
	return convertDocumentSymbols(syms), nil
}

func (a *queryAdapter) WorkspaceSymbols(ctx context.Context, req lsp.WorkspaceSymbolRequest) ([]lsp.WorkspaceSymbol, error) {
	eng, _ := a.engine()
	syms, err := eng.WorkspaceSymbols(ctx, analysis.WorkspaceSymbolRequest{Query: req.Query, Limit: req.Limit})
	if err != nil {
		return nil, fmt.Errorf("app: workspace symbols: %w", err)
	}
	out := make([]lsp.WorkspaceSymbol, 0, len(syms))
	for _, s := range syms {
		out = append(out, lsp.WorkspaceSymbol{
			Name:          s.Name,
			Kind:          s.Kind,
			File:          s.File,
			Span:          s.Span,
			NameSpan:      s.NameSpan,
			ContainerName: s.ContainerName,
			Confidence:    s.Confidence,
			Evidence:      s.Evidence,
		})
	}
	return out, nil
}

func (a *queryAdapter) DocumentHighlights(ctx context.Context, req lsp.HighlightRequest) ([]lsp.Highlight, error) {
	eng, _ := a.engine()
	hs, err := eng.Highlights(ctx, analysis.Query{File: req.File, Offset: req.Offset})
	if err != nil {
		return nil, fmt.Errorf("app: document highlights: %w", err)
	}
	out := make([]lsp.Highlight, 0, len(hs))
	for _, h := range hs {
		out = append(out, lsp.Highlight{
			Span: h.Span,
			Kind: lsp.HighlightKind(h.Kind),
		})
	}
	return out, nil
}

// References runs the references pipeline on a single snapshot. The snapshot
// is captured once so streaming pages, overlay facts and generation checks
// all observe the same index state.
func (a *queryAdapter) References(ctx context.Context, req lsp.ReferencesRequest) ([]lsp.Location, error) {
	eng, _ := a.engine()
	locs, err := eng.References(ctx, analysis.ReferencesRequest{
		File:               req.File,
		Offset:             req.Offset,
		IncludeDeclaration: req.IncludeDeclaration,
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("app: references: %w", err)
	}
	out := make([]lsp.Location, 0, len(locs))
	for _, loc := range locs {
		out = append(out, lsp.Location{
			File:       loc.File,
			Span:       loc.Span,
			NameSpan:   loc.NameSpan,
			Kind:       loc.Kind,
			Confidence: loc.Confidence,
			Evidence:   loc.Evidence,
		})
	}
	return out, nil
}

func (a *queryAdapter) pathFor(file model.FileID) (string, error) {
	path, ok := a.ws.Path(file)
	if !ok {
		return "", fmt.Errorf("app: unknown file id %d: %w", file, model.ErrNotFound)
	}
	return path, nil
}

func (a *queryAdapter) DidOpen(ctx context.Context, file model.FileID, textBytes []byte) error {
	path, err := a.pathFor(file)
	if err != nil {
		return err
	}
	return a.ws.DidOpen(ctx, path, textBytes, 1)
}

func (a *queryAdapter) DidChange(ctx context.Context, file model.FileID, edits []lsp.Edit) error {
	path, err := a.pathFor(file)
	if err != nil {
		return err
	}
	content, ok := a.ws.OverlayContent(file)
	if !ok {
		var found bool
		content, found = a.DocumentText(file)
		if !found {
			return fmt.Errorf("app: missing text for file %d: %w", file, model.ErrNotFound)
		}
	}
	cur := append([]byte(nil), content...)
	for _, e := range edits {
		start, end := int(e.Start), int(e.End)
		if start < 0 {
			start = 0
		}
		if end < start {
			end = start
		}
		if end > len(cur) {
			end = len(cur)
		}
		if start > len(cur) {
			start = len(cur)
		}
		next := make([]byte, 0, len(cur)-(end-start)+len(e.NewText))
		next = append(next, cur[:start]...)
		next = append(next, e.NewText...)
		next = append(next, cur[end:]...)
		cur = next
	}
	return a.ws.DidChange(ctx, path, cur, 2)
}

func (a *queryAdapter) DidSave(ctx context.Context, file model.FileID, textBytes []byte) error {
	path, err := a.pathFor(file)
	if err != nil {
		return err
	}
	return a.ws.DidSave(ctx, path, textBytes)
}

func (a *queryAdapter) DidClose(ctx context.Context, file model.FileID) error {
	path, err := a.pathFor(file)
	if err != nil {
		return err
	}
	return a.ws.DidClose(ctx, path)
}

func (a *queryAdapter) DidChangeWatchedFiles(ctx context.Context, events []lsp.FileEvent) error {
	out := make([]workspace.Event, 0, len(events))
	for _, ev := range events {
		kind, err := mapFileEventKind(ev.Kind)
		if err != nil {
			return err
		}
		out = append(out, workspace.Event{Path: ev.Path, Kind: kind})
	}
	return a.ws.DidChangeWatchedFiles(ctx, out)
}

func mapFileEventKind(k lsp.FileChangeKind) (workspace.EventKind, error) {
	switch k {
	case lsp.FileCreated:
		return workspace.EventCreate, nil
	case lsp.FileChanged:
		return workspace.EventWrite, nil
	case lsp.FileDeleted:
		return workspace.EventRemove, nil
	default:
		return 0, fmt.Errorf("app: unknown watched file event kind %d: %w", k, model.ErrInvalid)
	}
}

func (a *queryAdapter) Status(ctx context.Context) (lsp.Status, error) {
	if err := ctx.Err(); err != nil {
		return lsp.Status{}, err
	}
	st := a.ws.Status()
	return lsp.Status{
		Ready:        st.Ready,
		Indexing:     st.Scanning || st.Pipeline.Queued > 0 || st.Pipeline.InFlight > 0,
		IndexedFiles: st.Pipeline.Completed,
		TotalFiles:   st.Files,
		Generation:   st.Generation,
	}, nil
}

func (a *queryAdapter) FileID(path string) (model.FileID, bool)      { return a.ws.FileID(path) }
func (a *queryAdapter) EnsureFile(path string) (model.FileID, error) { return a.ws.EnsureFile(path) }
func (a *queryAdapter) Path(id model.FileID) (string, bool)          { return a.ws.Path(id) }

// DocumentText returns overlay bytes for an opened file, otherwise reads the
// file from disk and decodes it to UTF-8 (best effort) for UTF-16 range
// mapping of unopened files.
func (a *queryAdapter) DocumentText(file model.FileID) ([]byte, bool) {
	if content, ok := a.ws.OverlayContent(file); ok {
		return content, true
	}
	path, ok := a.ws.Path(file)
	if !ok {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	res, err := text.Decode(raw, text.EncodingAuto)
	if err != nil && !errors.Is(err, text.ErrInvalidBytes) {
		return nil, false
	}
	return res.Text, true
}
