package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync/atomic"

	"lwclangd/internal/analysis"
	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
	"lwclangd/internal/text"
	"lwclangd/internal/workspace"
)

// queryAdapter bridges the transport's narrow Service/Resolver interfaces to
// the pure analysis engine and workspace overlays.
type queryAdapter struct {
	// ws is installed during LSP initialize so the workspace can be built
	// from workspaceFolders instead of the process cwd. Requests only run
	// after initialize, so the pointer is stable by the time it is used.
	ws atomic.Pointer[workspace.Workspace]
	// callCache is shared across requests (one snapshot per request) and
	// keyed by index generation inside analysis; overlay files bypass it.
	callCache *analysis.CallHierarchyCache
}

func newQueryAdapter(ws *workspace.Workspace) *queryAdapter {
	a := &queryAdapter{callCache: analysis.NewCallHierarchyCache()}
	if ws != nil {
		a.ws.Store(ws)
	}
	return a
}

func (a *queryAdapter) setWorkspace(ws *workspace.Workspace) {
	a.ws.Store(ws)
}

func (a *queryAdapter) workspace() *workspace.Workspace {
	return a.ws.Load()
}

func (a *queryAdapter) engine() (*analysis.Engine, *workspace.Snapshot) {
	snap := a.workspace().Snapshot()
	eng := analysis.New(snap, snap.Roots())
	eng.SetCallHierarchyCache(a.callCache)
	return eng, snap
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
	eng, snap := a.engine()
	debug := snap.HoverDebug()
	h, err := eng.Hover(ctx, analysis.Query{File: req.File, Offset: req.Offset, Debug: debug})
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
		Debug:      debug,
	}, nil
}

// Completion runs on one snapshot so the overlay content, overlay facts and
// indexed symbols all belong to the same generation.
func (a *queryAdapter) Completion(ctx context.Context, req lsp.CompletionRequest) (*lsp.CompletionList, error) {
	eng, _ := a.engine()
	list := eng.Completion(ctx, analysis.Query{File: req.File, Offset: req.Offset})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := &lsp.CompletionList{
		Items:        make([]lsp.CompletionItem, 0, len(list.Items)),
		IsIncomplete: list.IsIncomplete,
	}
	for _, it := range list.Items {
		out.Items = append(out.Items, lsp.CompletionItem{
			Label:         it.Label,
			Kind:          it.Kind,
			IsFile:        it.IsFile,
			IsMacro:       it.IsMacro,
			Detail:        it.Detail,
			Documentation: it.Documentation,
			InsertText:    it.InsertText,
		})
	}
	return out, nil
}

// SignatureHelp runs on one snapshot and forwards the active call position.
func (a *queryAdapter) SignatureHelp(ctx context.Context, req lsp.SignatureHelpRequest) (*lsp.SignatureHelp, error) {
	eng, _ := a.engine()
	sh, err := eng.SignatureHelp(ctx, analysis.Query{File: req.File, Offset: req.Offset})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("app: signature help: %w", err)
	}
	if sh == nil {
		return nil, nil
	}
	out := &lsp.SignatureHelp{
		Signatures:      make([]lsp.SignatureInformation, 0, len(sh.Signatures)),
		ActiveSignature: sh.ActiveSignature,
		ActiveParameter: sh.ActiveParameter,
	}
	for _, sig := range sh.Signatures {
		info := lsp.SignatureInformation{Label: sig.Label}
		for _, p := range sig.Parameters {
			info.Parameters = append(info.Parameters, lsp.ParameterInformation{Label: p.Label})
		}
		out.Signatures = append(out.Signatures, info)
	}
	return out, nil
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

func (a *queryAdapter) SemanticTokens(ctx context.Context, file model.FileID) ([]lsp.SemanticToken, error) {
	eng, _ := a.engine()
	tokens, err := eng.SemanticTokens(ctx, file)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("app: semantic tokens: %w", err)
	}
	out := make([]lsp.SemanticToken, 0, len(tokens))
	for _, tok := range tokens {
		out = append(out, lsp.SemanticToken{
			Span: tok.Span,
			Type: convertSemanticTokenType(tok.Type),
		})
	}
	return out, nil
}

func convertSemanticTokenType(t analysis.SemanticTokenType) lsp.SemanticTokenType {
	switch t {
	case analysis.SemanticTokenMacro:
		return lsp.SemanticTokenMacro
	case analysis.SemanticTokenFunction:
		return lsp.SemanticTokenFunction
	case analysis.SemanticTokenMethod:
		return lsp.SemanticTokenMethod
	case analysis.SemanticTokenVariable:
		return lsp.SemanticTokenVariable
	case analysis.SemanticTokenParameter:
		return lsp.SemanticTokenParameter
	case analysis.SemanticTokenTypeName:
		return lsp.SemanticTokenTypeName
	case analysis.SemanticTokenStruct:
		return lsp.SemanticTokenStruct
	case analysis.SemanticTokenEnum:
		return lsp.SemanticTokenEnum
	case analysis.SemanticTokenEnumMember:
		return lsp.SemanticTokenEnumMember
	case analysis.SemanticTokenNamespace:
		return lsp.SemanticTokenNamespace
	case analysis.SemanticTokenProperty:
		return lsp.SemanticTokenProperty
	case analysis.SemanticTokenKeyword:
		return lsp.SemanticTokenKeyword
	default:
		return lsp.SemanticTokenVariable
	}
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

// convertCallHierarchyItems maps analysis call hierarchy items to the LSP
// domain shape.
func convertCallHierarchyItems(in []analysis.CallHierarchyItem) []lsp.CallHierarchyItem {
	out := make([]lsp.CallHierarchyItem, 0, len(in))
	for _, item := range in {
		out = append(out, lsp.CallHierarchyItem{
			Name:          item.Name,
			Kind:          item.Kind,
			File:          item.File,
			Span:          item.Span,
			SelectionSpan: item.SelectionSpan,
			Detail:        item.Detail,
		})
	}
	return out
}

// PrepareCallHierarchy resolves the function or macro at the cursor on a
// single snapshot.
func (a *queryAdapter) PrepareCallHierarchy(ctx context.Context, req lsp.CallHierarchyRequest) ([]lsp.CallHierarchyItem, error) {
	eng, _ := a.engine()
	items, err := eng.PrepareCallHierarchy(ctx, analysis.Query{File: req.File, Offset: req.Offset})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("app: prepare call hierarchy: %w", err)
	}
	return convertCallHierarchyItems(items), nil
}

// IncomingCalls returns one layer of callers of the function at the cursor.
func (a *queryAdapter) IncomingCalls(ctx context.Context, req lsp.CallHierarchyRequest) ([]lsp.CallHierarchyIncomingCall, error) {
	eng, _ := a.engine()
	calls, err := eng.IncomingCalls(ctx, analysis.Query{File: req.File, Offset: req.Offset})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("app: incoming calls: %w", err)
	}
	out := make([]lsp.CallHierarchyIncomingCall, 0, len(calls))
	for _, call := range calls {
		out = append(out, lsp.CallHierarchyIncomingCall{
			From:       convertCallHierarchyItems([]analysis.CallHierarchyItem{call.Item})[0],
			FromFile:   call.FromFile,
			FromRanges: call.FromRanges,
		})
	}
	return out, nil
}

// OutgoingCalls returns one layer of callees of the function at the cursor.
func (a *queryAdapter) OutgoingCalls(ctx context.Context, req lsp.CallHierarchyRequest) ([]lsp.CallHierarchyOutgoingCall, error) {
	eng, _ := a.engine()
	calls, err := eng.OutgoingCalls(ctx, analysis.Query{File: req.File, Offset: req.Offset})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("app: outgoing calls: %w", err)
	}
	out := make([]lsp.CallHierarchyOutgoingCall, 0, len(calls))
	for _, call := range calls {
		out = append(out, lsp.CallHierarchyOutgoingCall{
			To:         convertCallHierarchyItems([]analysis.CallHierarchyItem{call.Item})[0],
			FromFile:   call.FromFile,
			FromRanges: call.FromRanges,
		})
	}
	return out, nil
}

func (a *queryAdapter) pathFor(file model.FileID) (string, error) {
	path, ok := a.workspace().Path(file)
	if !ok {
		return "", fmt.Errorf("app: unknown file id %d: %w", file, model.ErrNotFound)
	}
	return path, nil
}

// PrepareRename resolves the symbol at the cursor through the analysis
// rename pre-check. OK=false maps to a nil result (LSP null).
func (a *queryAdapter) PrepareRename(ctx context.Context, req lsp.PrepareRenameRequest) (*lsp.PrepareRenameResult, error) {
	eng, _ := a.engine()
	plan, reason, ok, err := eng.PrepareRename(ctx, analysis.Query{File: req.File, Offset: req.Offset})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("app: prepareRename: %w", err)
	}
	if reason != "" {
		return nil, renameRefusalError(reason, "target cannot be renamed", req.File)
	}
	if !ok {
		return nil, nil
	}
	return &lsp.PrepareRenameResult{OK: true, Placeholder: plan.Placeholder, Span: plan.DeclSpan}, nil
}

// Rename runs the fail-closed verification and converts the verified plan to
// per-file edit groups with UTF-16 mapped spans handled by the transport.
func (a *queryAdapter) Rename(ctx context.Context, req lsp.RenameRequest) (*lsp.RenamePlan, error) {
	eng, snap := a.engine()
	plan, err := eng.Rename(ctx, analysis.Query{File: req.File, Offset: req.Offset}, req.NewName)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if refusal, ok := analysis.AsRenameRefusal(err); ok {
			return nil, refusalToError(refusal, req.File)
		}
		return nil, fmt.Errorf("app: rename: %w", err)
	}
	return a.buildRenamePlan(snap, plan)
}

// buildRenamePlan maps the analysis sites to lsp edit groups. Overlay files
// carry their overlay document version; disk files report version 0 meaning
// null on the wire (content ownership lies with the disk).
func (a *queryAdapter) buildRenamePlan(snap *workspace.Snapshot, plan *analysis.RenamePlan) (*lsp.RenamePlan, error) {
	if plan == nil || len(plan.Sites) == 0 {
		return nil, fmt.Errorf("app: rename: empty plan: %w", model.ErrInvalid)
	}
	byFile := make(map[model.FileID]*lsp.DocumentEdits)
	var order []model.FileID
	for _, site := range plan.Sites {
		group, ok := byFile[site.File]
		if !ok {
			open, version := overlayState(snap, site.File)
			group = &lsp.DocumentEdits{File: site.File, Open: open, Version: version}
			byFile[site.File] = group
			order = append(order, site.File)
		}
		group.Edits = append(group.Edits, lsp.TextEdit{Span: site.Span, NewText: plan.NewName})
	}
	out := &lsp.RenamePlan{Placeholder: plan.Placeholder}
	sort.SliceStable(order, func(i, j int) bool { return order[i] < order[j] })
	for _, fid := range order {
		out.Files = append(out.Files, *byFile[fid])
	}
	return out, nil
}

// overlayState reports whether the file is open as overlay and, if so, its
// document version. Disk files report version 0 (null on the wire).
func overlayState(snap *workspace.Snapshot, file model.FileID) (open bool, version int32) {
	if v, ok := snap.OverlayDocumentVersion(file); ok {
		return true, int32(v)
	}
	return false, 0
}

// renameRefusalError renders an analysis refusal reason as an error message
// with the reason code, mirroring the fail-closed contract.
func renameRefusalError(reason analysis.RenameReason, detail string, file model.FileID) error {
	return fmt.Errorf("app: rename refused [%s] %s: %w", reason.String(), detail, model.ErrInvalid)
}

// refusalToError formats a full refusal (first failure + summary count).
func refusalToError(refusal *analysis.RenameRefusal, queryFile model.FileID) error {
	first := refusal.Reason.String()
	if len(refusal.Failures) > 0 {
		f := refusal.Failures[0]
		path := f.Path
		if path == "" {
			path = fmt.Sprintf("file %d", f.File)
		}
		first = fmt.Sprintf("%s (offset %d..%d): %s", path, f.Span.Start, f.Span.End, f.Reason.String())
	}
	msg := fmt.Sprintf("rename refused [%s]: %s", refusal.Reason.String(), first)
	if n := len(refusal.Failures); n > 1 {
		msg += fmt.Sprintf(" (+%d more)", n-1)
	}
	return fmt.Errorf("%s: %w", msg, model.ErrInvalid)
}

func (a *queryAdapter) DidOpen(ctx context.Context, file model.FileID, textBytes []byte) error {
	path, err := a.pathFor(file)
	if err != nil {
		return err
	}
	return a.workspace().DidOpen(ctx, path, textBytes, 1)
}

func (a *queryAdapter) DidChange(ctx context.Context, file model.FileID, edits []lsp.Edit) error {
	path, err := a.pathFor(file)
	if err != nil {
		return err
	}
	content, ok := a.workspace().OverlayContent(file)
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
	return a.workspace().DidChange(ctx, path, cur, 2)
}

func (a *queryAdapter) DidSave(ctx context.Context, file model.FileID, textBytes []byte) error {
	path, err := a.pathFor(file)
	if err != nil {
		return err
	}
	return a.workspace().DidSave(ctx, path, textBytes)
}

func (a *queryAdapter) DidClose(ctx context.Context, file model.FileID) error {
	path, err := a.pathFor(file)
	if err != nil {
		return err
	}
	return a.workspace().DidClose(ctx, path)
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
	return a.workspace().DidChangeWatchedFiles(ctx, out)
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
	st := a.workspace().Status()
	return lsp.Status{
		Ready:        st.Ready,
		Indexing:     st.Scanning || st.Pipeline.Queued > 0 || st.Pipeline.InFlight > 0 || st.Pipeline.PendingWrites > 0,
		IndexedFiles: st.Pipeline.Completed,
		TotalFiles:   st.Files,
		Generation:   st.Generation,
	}, nil
}

func (a *queryAdapter) FileID(path string) (model.FileID, bool) { return a.workspace().FileID(path) }
func (a *queryAdapter) EnsureFile(path string) (model.FileID, error) {
	return a.workspace().EnsureFile(path)
}
func (a *queryAdapter) Path(id model.FileID) (string, bool) { return a.workspace().Path(id) }

// DocumentText returns overlay bytes for an opened file, otherwise reads the
// file from disk and decodes it to UTF-8 (best effort) for UTF-16 range
// mapping of unopened files.
func (a *queryAdapter) DocumentText(file model.FileID) ([]byte, bool) {
	if content, ok := a.workspace().OverlayContent(file); ok {
		return content, true
	}
	path, ok := a.workspace().Path(file)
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
