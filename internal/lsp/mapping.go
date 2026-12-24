package lsp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"lwclangd/internal/model"
	"lwclangd/internal/text"
)

// serverCapabilities returns the capabilities of the implemented features.
// Only UTF-16 positions and full document synchronization are advertised.
func serverCapabilities() protocol.ServerCapabilities {
	openClose := true
	change := protocol.TextDocumentSyncKindFull
	caps := protocol.ServerCapabilities{
		PositionEncoding: protocol.PositionEncodingKindUTF16,
		TextDocumentSync: &protocol.TextDocumentSyncOptions{
			OpenClose: &openClose,
			Change:    &change,
			Save:      protocol.Boolean(true),
		},
		HoverProvider:             protocol.Boolean(true),
		DeclarationProvider:       protocol.Boolean(true),
		DefinitionProvider:        protocol.Boolean(true),
		TypeDefinitionProvider:    protocol.Boolean(true),
		ImplementationProvider:    protocol.Boolean(true),
		DocumentHighlightProvider: protocol.Boolean(true),
		ReferencesProvider:        protocol.Boolean(true),
		DocumentSymbolProvider:    protocol.Boolean(true),
		WorkspaceSymbolProvider:   protocol.Boolean(true),
		CallHierarchyProvider:     protocol.Boolean(true),
		CompletionProvider: &protocol.CompletionOptions{
			TriggerCharacters: []string{".", ">", ":", "\"", "<"},
		},
		SignatureHelpProvider: &protocol.SignatureHelpOptions{
			TriggerCharacters: []string{"(", ","},
		},
	}
	caps.SemanticTokensProvider = &protocol.SemanticTokensOptions{
		Legend: protocol.SemanticTokensLegend{
			TokenTypes:     append([]string(nil), semanticTokenLegend...),
			TokenModifiers: []string{},
		},
		Full: protocol.Boolean(true),
	}
	prepare := true
	caps.RenameProvider = &protocol.RenameOptions{PrepareProvider: &prepare}
	workspaceFoldersSupported := true
	caps.Workspace = &protocol.WorkspaceOptions{
		WorkspaceFolders: &protocol.WorkspaceFoldersServerCapabilities{
			Supported: &workspaceFoldersSupported,
		},
	}
	return caps
}

func initializeResult(cfg config) protocol.InitializeResult {
	info := protocol.ServerInfo{Name: cfg.serverName}
	if cfg.serverVersion != "" {
		info.Version = protocol.NewOptional(cfg.serverVersion)
	}
	return protocol.InitializeResult{
		Capabilities: serverCapabilities(),
		ServerInfo:   info,
	}
}

func completionItemKind(item CompletionItem) protocol.CompletionItemKind {
	if item.IsFile {
		return protocol.CompletionItemKindFile
	}
	if item.IsMacro {
		return protocol.CompletionItemKindFunction
	}
	switch item.Kind {
	case model.SymbolFunction:
		return protocol.CompletionItemKindFunction
	case model.SymbolVariable, model.SymbolParameter:
		return protocol.CompletionItemKindVariable
	case model.SymbolField:
		return protocol.CompletionItemKindField
	case model.SymbolStruct, model.SymbolUnion:
		return protocol.CompletionItemKindStruct
	case model.SymbolClass:
		return protocol.CompletionItemKindClass
	case model.SymbolEnum:
		return protocol.CompletionItemKindEnum
	case model.SymbolEnumerator:
		return protocol.CompletionItemKindEnumMember
	case model.SymbolTypedef, model.SymbolTypeAlias:
		return protocol.CompletionItemKindTypeParameter
	case model.SymbolNamespace:
		return protocol.CompletionItemKindModule
	case model.SymbolMacro:
		return protocol.CompletionItemKindFunction
	case model.SymbolLabel:
		return protocol.CompletionItemKindConstant
	default:
		return protocol.CompletionItemKindText
	}
}

func (sess *session) mapCompletionList(list *CompletionList) protocol.CompletionList {
	items := make([]protocol.CompletionItem, 0, len(list.Items))
	for _, it := range list.Items {
		item := protocol.CompletionItem{
			Label: it.Label,
			Kind:  completionItemKind(it),
		}
		if it.Detail != "" {
			item.Detail = protocol.NewOptional(it.Detail)
		}
		if it.Documentation != "" {
			item.Documentation = protocol.String(it.Documentation)
		}
		if it.InsertText != "" && it.InsertText != it.Label {
			item.InsertText = protocol.NewOptional(it.InsertText)
		}
		items = append(items, item)
	}
	return protocol.CompletionList{Items: items, IsIncomplete: list.IsIncomplete}
}

func mapSignatureHelp(sh *SignatureHelp) *protocol.SignatureHelp {
	sigs := make([]protocol.SignatureInformation, 0, len(sh.Signatures))
	for _, sig := range sh.Signatures {
		info := protocol.SignatureInformation{Label: sig.Label}
		if len(sig.Parameters) > 0 {
			info.Parameters = make([]protocol.ParameterInformation, 0, len(sig.Parameters))
			for _, p := range sig.Parameters {
				info.Parameters = append(info.Parameters, protocol.ParameterInformation{Label: protocol.String(p.Label)})
			}
		}
		sigs = append(sigs, info)
	}
	active := sh.ActiveSignature
	out := &protocol.SignatureHelp{
		Signatures:      sigs,
		ActiveSignature: &active,
		ActiveParameter: protocol.NewNullable(sh.ActiveParameter),
	}
	return out
}

func symbolKind(k model.SymbolKind) protocol.SymbolKind {
	switch k {
	case model.SymbolFunction:
		return protocol.SymbolKindFunction
	case model.SymbolVariable, model.SymbolParameter:
		return protocol.SymbolKindVariable
	case model.SymbolField:
		return protocol.SymbolKindField
	case model.SymbolStruct, model.SymbolUnion:
		return protocol.SymbolKindStruct
	case model.SymbolClass:
		return protocol.SymbolKindClass
	case model.SymbolEnum:
		return protocol.SymbolKindEnum
	case model.SymbolEnumerator:
		return protocol.SymbolKindEnumMember
	case model.SymbolTypedef, model.SymbolTypeAlias:
		return protocol.SymbolKindTypeParameter
	case model.SymbolNamespace:
		return protocol.SymbolKindNamespace
	case model.SymbolMacro:
		return protocol.SymbolKindConstant
	case model.SymbolLabel:
		return protocol.SymbolKindKey
	default:
		return protocol.SymbolKindObject
	}
}

func highlightKind(k HighlightKind) protocol.DocumentHighlightKind {
	switch k {
	case HighlightRead:
		return protocol.DocumentHighlightKindRead
	case HighlightWrite:
		return protocol.DocumentHighlightKindWrite
	default:
		return protocol.DocumentHighlightKindText
	}
}

func toProtocolPosition(p text.Position) protocol.Position {
	if p.Line < 0 {
		p.Line = 0
	}
	if p.Column < 0 {
		p.Column = 0
	}
	return protocol.Position{Line: uint32(p.Line), Character: uint32(p.Column)}
}

func spanToRange(idx text.LineIndex, span model.Span) protocol.Range {
	if span.End < span.Start {
		span.End = span.Start
	}
	return protocol.Range{
		Start: toProtocolPosition(idx.PositionAt(int(span.Start))),
		End:   toProtocolPosition(idx.PositionAt(int(span.End))),
	}
}

func (sess *session) mapLocations(locs []Location) (protocol.LocationSlice, error) {
	out := make(protocol.LocationSlice, 0, len(locs))
	for _, loc := range locs {
		path, ok := sess.pathFor(loc.File)
		if !ok {
			return nil, fmt.Errorf("lsp: no path for file %d", loc.File)
		}
		idx := sess.lineIndex(loc.File)
		out = append(out, protocol.Location{
			URI:   PathToURI(path),
			Range: spanToRange(idx, loc.Span),
		})
	}
	return out, nil
}

func (sess *session) mapHover(file model.FileID, h *Hover) *protocol.Hover {
	if h == nil {
		return nil
	}
	out := &protocol.Hover{
		Contents: &protocol.MarkupContent{
			Kind:  protocol.MarkupKindMarkdown,
			Value: hoverMarkdown(h),
		},
	}
	if h.Span.Start != 0 || h.Span.End != 0 {
		rng := spanToRange(sess.lineIndex(file), h.Span)
		out.Range = &rng
	}
	return out
}

func hoverMarkdown(h *Hover) string {
	var b strings.Builder
	if body := strings.TrimSpace(h.Markdown); body != "" {
		b.WriteString(body)
	}
	if !h.Debug {
		return b.String()
	}
	if h.Kind != model.SymbolUnknown {
		writeMarkdownSection(&b, fmt.Sprintf("**Kind:** `%s`", h.Kind.String()))
	}
	if h.UnknownWhy != model.UnknownNone {
		writeMarkdownSection(&b, fmt.Sprintf("**Unknown:** `%s`", h.UnknownWhy.String()))
	}
	if notes := evidenceMarkdown(h.Confidence, h.Evidence); notes != "" {
		writeMarkdownSection(&b, notes)
	}
	return b.String()
}

func writeMarkdownSection(b *strings.Builder, section string) {
	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	b.WriteString(section)
}

func evidenceMarkdown(conf model.Confidence, ev model.Evidence) string {
	meaningful := ev.Fidelity != model.FidelityNone ||
		ev.Completeness != model.CompletenessScopeUnknown ||
		ev.Status != model.StatusOK ||
		len(ev.Caveats) > 0 || ev.Answered || ev.Lowered ||
		conf != model.ConfidenceUnknown
	if !meaningful {
		return ""
	}
	parts := []string{
		"fidelity=" + ev.Fidelity.String(),
		"completeness=" + ev.Completeness.String(),
		"status=" + ev.Status.String(),
		"confidence=" + conf.String(),
	}
	if ev.Answered {
		parts = append(parts, "answered=true")
	}
	if ev.Lowered {
		parts = append(parts, "lowered=true")
	}
	note := "**Evidence:** " + strings.Join(parts, ", ")
	if len(ev.Caveats) > 0 {
		caveats := make([]string, 0, len(ev.Caveats))
		for _, c := range ev.Caveats {
			caveats = append(caveats, c.String())
		}
		note += "\n\n**Caveats:** " + strings.Join(caveats, ", ")
	}
	return note
}

func symbolAnnotations(guard model.GuardState, caveats []model.Caveat) string {
	parts := make([]string, 0, 2)
	if guard != model.GuardActive {
		parts = append(parts, "guard="+guard.String())
	}
	if len(caveats) > 0 {
		names := make([]string, 0, len(caveats))
		for _, c := range caveats {
			names = append(names, c.String())
		}
		parts = append(parts, "caveats="+strings.Join(names, ","))
	}
	if len(parts) == 0 {
		return ""
	}
	return "[" + strings.Join(parts, "; ") + "]"
}

// semanticTokenLegend is the single source of truth for the advertised legend
// and the token type indexes emitted by encodeSemanticTokens. Keep the order in
// sync with SemanticTokenType.
var semanticTokenLegend = []string{
	"macro", "function", "method", "variable", "parameter", "type",
	"struct", "enum", "enumMember", "namespace", "property", "keyword",
}

// mapSemanticTokens converts analysis tokens to the protocol full-document
// result. The legend index is the token type enum value, so the two cannot
// drift independently.
func (sess *session) mapSemanticTokens(file model.FileID, tokens []SemanticToken) *protocol.SemanticTokens {
	return &protocol.SemanticTokens{Data: encodeSemanticTokens(sess.lineIndex(file), tokens)}
}

// encodeSemanticTokens delta-encodes tokens using UTF-16 positions. Tokens are
// sorted by byte offset (which is source order), zero-length tokens are dropped,
// and tokens that span a line break are clipped to the first line.
func encodeSemanticTokens(idx text.LineIndex, tokens []SemanticToken) []uint32 {
	sorted := append([]SemanticToken(nil), tokens...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Span.Start != sorted[j].Span.Start {
			return sorted[i].Span.Start < sorted[j].Span.Start
		}
		if sorted[i].Span.End != sorted[j].Span.End {
			return sorted[i].Span.End < sorted[j].Span.End
		}
		return sorted[i].Type < sorted[j].Type
	})
	data := make([]uint32, 0, len(sorted)*5)
	var prevLine, prevStart uint32
	for _, tok := range sorted {
		start := idx.PositionAt(int(tok.Span.Start))
		end := idx.PositionAt(int(tok.Span.End))
		if end.Line != start.Line {
			end = idx.PositionAt(idx.LineEnd(start.Line))
		}
		if end.Column <= start.Column {
			continue
		}
		line, startCol := uint32(start.Line), uint32(start.Column)
		length := uint32(end.Column - start.Column)
		deltaLine := line - prevLine
		deltaStart := startCol
		if deltaLine == 0 {
			deltaStart = startCol - prevStart
		}
		data = append(data, deltaLine, deltaStart, length, uint32(tok.Type), 0)
		prevLine, prevStart = line, startCol
	}
	return data
}

func (sess *session) mapDocumentSymbols(file model.FileID, syms []DocumentSymbol) protocol.DocumentSymbolSlice {
	idx := sess.lineIndex(file)
	out := make(protocol.DocumentSymbolSlice, 0, len(syms))
	for i := range syms {
		out = append(out, mapDocumentSymbol(idx, syms[i]))
	}
	return out
}

func mapDocumentSymbol(idx text.LineIndex, sym DocumentSymbol) protocol.DocumentSymbol {
	rng := spanToRange(idx, sym.Span)
	sel := rng
	if sym.NameSpan.Start != 0 || sym.NameSpan.End != 0 {
		sel = spanToRange(idx, sym.NameSpan)
	}
	detail := sym.Detail
	if ann := symbolAnnotations(sym.Guard, sym.Caveats); ann != "" {
		if detail != "" {
			detail += " "
		}
		detail += ann
	}
	var detailPtr *string
	if detail != "" {
		detailPtr = &detail
	}
	var children []protocol.DocumentSymbol
	if len(sym.Children) > 0 {
		children = make([]protocol.DocumentSymbol, 0, len(sym.Children))
		for i := range sym.Children {
			children = append(children, mapDocumentSymbol(idx, sym.Children[i]))
		}
	}
	return protocol.DocumentSymbol{
		Name:           sym.Name,
		Detail:         detailPtr,
		Kind:           symbolKind(sym.Kind),
		Range:          rng,
		SelectionRange: sel,
		Children:       children,
	}
}

func (sess *session) mapWorkspaceSymbols(syms []WorkspaceSymbol) (protocol.WorkspaceSymbolSlice, error) {
	out := make(protocol.WorkspaceSymbolSlice, 0, len(syms))
	for _, ws := range syms {
		path, ok := sess.pathFor(ws.File)
		if !ok {
			return nil, fmt.Errorf("lsp: no path for file %d", ws.File)
		}
		idx := sess.lineIndex(ws.File)
		loc := &protocol.Location{
			URI:   PathToURI(path),
			Range: spanToRange(idx, ws.Span),
		}
		item := protocol.WorkspaceSymbol{
			BaseSymbolInformation: protocol.BaseSymbolInformation{
				Name: ws.Name,
				Kind: symbolKind(ws.Kind),
			},
			Location: loc,
		}
		if ws.ContainerName != "" {
			name := ws.ContainerName
			item.ContainerName = &name
		}
		if data := workspaceSymbolData(ws.Confidence, ws.Evidence); data != nil {
			item.Data = data
		}
		out = append(out, item)
	}
	return out, nil
}

type workspaceEvidenceData struct {
	Fidelity     string   `json:"fidelity,omitempty"`
	Completeness string   `json:"completeness,omitempty"`
	Status       string   `json:"status,omitempty"`
	Caveats      []string `json:"caveats,omitempty"`
	Answered     bool     `json:"answered,omitempty"`
	Lowered      bool     `json:"lowered,omitempty"`
}

type workspaceSymbolDataJSON struct {
	Confidence string                 `json:"confidence"`
	Evidence   *workspaceEvidenceData `json:"evidence,omitempty"`
}

func workspaceSymbolData(conf model.Confidence, ev model.Evidence) protocol.LSPAny {
	meaningful := conf != model.ConfidenceUnknown ||
		ev.Fidelity != model.FidelityNone ||
		ev.Completeness != model.CompletenessScopeUnknown ||
		ev.Status != model.StatusOK ||
		len(ev.Caveats) > 0 || ev.Answered || ev.Lowered
	if !meaningful {
		return nil
	}
	data := workspaceSymbolDataJSON{Confidence: conf.String()}
	evidence := &workspaceEvidenceData{
		Status:   ev.Status.String(),
		Answered: ev.Answered,
		Lowered:  ev.Lowered,
	}
	if ev.Fidelity != model.FidelityNone {
		evidence.Fidelity = ev.Fidelity.String()
	}
	if ev.Completeness != model.CompletenessScopeUnknown {
		evidence.Completeness = ev.Completeness.String()
	}
	for _, c := range ev.Caveats {
		evidence.Caveats = append(evidence.Caveats, c.String())
	}
	data.Evidence = evidence
	b, err := json.Marshal(data)
	if err != nil {
		return nil
	}
	return protocol.LSPAny(b)
}

func (sess *session) mapHighlights(file model.FileID, hs []Highlight) []protocol.DocumentHighlight {
	idx := sess.lineIndex(file)
	out := make([]protocol.DocumentHighlight, 0, len(hs))
	for _, h := range hs {
		out = append(out, protocol.DocumentHighlight{
			Range: spanToRange(idx, h.Span),
			Kind:  highlightKind(h.Kind),
		})
	}
	return out
}

// mapPrepareRename converts the prepareRename result to the LSP
// PrepareRenamePlaceholder form (range + placeholder).
func (sess *session) mapPrepareRename(file model.FileID, res *PrepareRenameResult) *protocol.PrepareRenamePlaceholder {
	idx := sess.lineIndex(file)
	rng := spanToRange(idx, res.Span)
	return &protocol.PrepareRenamePlaceholder{Range: rng, Placeholder: res.Placeholder}
}

// mapRenamePlan converts the verified rename plan into a protocol WorkspaceEdit.
// Each file's edits are ordered by descending span so clients applying them
// sequentially do not invalidate later offsets (design A.5). Overlay (open)
// files carry their document version; disk files report version null.
func (sess *session) mapRenamePlan(plan *RenamePlan) (protocol.WorkspaceEdit, error) {
	changes := make(map[uri.URI][]protocol.TextEdit)
	for _, doc := range plan.Files {
		path, ok := sess.pathFor(doc.File)
		if !ok {
			return protocol.WorkspaceEdit{}, fmt.Errorf("lsp: no path for file %d", doc.File)
		}
		idx := sess.lineIndex(doc.File)
		ordered := append([]TextEdit(nil), doc.Edits...)
		sort.SliceStable(ordered, func(i, j int) bool {
			if ordered[i].Span.Start != ordered[j].Span.Start {
				return ordered[i].Span.Start > ordered[j].Span.Start
			}
			return ordered[i].Span.End > ordered[j].Span.End
		})
		edits := make([]protocol.TextEdit, 0, len(ordered))
		for _, e := range ordered {
			edits = append(edits, protocol.TextEdit{
				Range:   spanToRange(idx, e.Span),
				NewText: e.NewText,
			})
		}
		changes[PathToURI(path)] = edits
	}
	return protocol.WorkspaceEdit{Changes: changes}, nil
}

// mapCallHierarchyItem converts one call hierarchy item to the protocol shape.
// Range is the enclosing symbol span and SelectionRange the name token; both
// are mapped through the per-file UTF-16 line index.
func (sess *session) mapCallHierarchyItem(item CallHierarchyItem) (protocol.CallHierarchyItem, error) {
	path, ok := sess.pathFor(item.File)
	if !ok {
		return protocol.CallHierarchyItem{}, fmt.Errorf("lsp: no path for file %d", item.File)
	}
	idx := sess.lineIndex(item.File)
	rng := spanToRange(idx, item.Span)
	sel := rng
	if item.SelectionSpan.Valid() {
		sel = spanToRange(idx, item.SelectionSpan)
	}
	out := protocol.CallHierarchyItem{
		Name:           item.Name,
		Kind:           symbolKind(item.Kind),
		URI:            PathToURI(path),
		Range:          rng,
		SelectionRange: sel,
	}
	if item.Detail != "" {
		detail := item.Detail
		out.Detail = &detail
	}
	return out, nil
}

// mapIncomingCalls converts incoming edges. FromRanges are relative to the
// caller item (FromFile), which may be a different file than the queried item.
func (sess *session) mapIncomingCalls(calls []CallHierarchyIncomingCall) ([]protocol.CallHierarchyIncomingCall, error) {
	out := make([]protocol.CallHierarchyIncomingCall, 0, len(calls))
	for _, call := range calls {
		from, err := sess.mapCallHierarchyItem(call.From)
		if err != nil {
			return nil, err
		}
		ranges := sess.mapCallRanges(call.FromFile, call.FromRanges)
		out = append(out, protocol.CallHierarchyIncomingCall{From: from, FromRanges: ranges})
	}
	return out, nil
}

// mapOutgoingCalls converts outgoing edges. FromRanges are relative to the
// queried caller (FromFile), not the callee item.
func (sess *session) mapOutgoingCalls(calls []CallHierarchyOutgoingCall) ([]protocol.CallHierarchyOutgoingCall, error) {
	out := make([]protocol.CallHierarchyOutgoingCall, 0, len(calls))
	for _, call := range calls {
		to, err := sess.mapCallHierarchyItem(call.To)
		if err != nil {
			return nil, err
		}
		ranges := sess.mapCallRanges(call.FromFile, call.FromRanges)
		out = append(out, protocol.CallHierarchyOutgoingCall{To: to, FromRanges: ranges})
	}
	return out, nil
}

func (sess *session) mapCallRanges(file model.FileID, spans []model.Span) []protocol.Range {
	idx := sess.lineIndex(file)
	out := make([]protocol.Range, 0, len(spans))
	for _, span := range spans {
		out = append(out, spanToRange(idx, span))
	}
	return out
}
