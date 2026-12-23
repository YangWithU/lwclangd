package analysis

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

// This file implements the fail-closed rename verification engine
// (RENAME_CALLHIERARCHY design Part A.2–A.6, D73). The pipeline reuses the
// references seam (collectReferenceCandidates / verifyBatch /
// globalOccurrenceBindsTarget): every candidate occurrence is re-resolved
// against the target entity and any single unresolved site refuses the whole
// rename — no partial edits, ever.
//
// Failure is expressed through RenameRefusal carrying a reason code plus the
// first failing site and a bounded summary of all failing sites, so the LSP
// layer can surface an actionable message instead of guessing.

// Rename reason codes (fail-closed, D38 honest form on the write path).
type RenameReason string

const (
	// RenameGuardUnknown: a reference sits inside a guard whose state cannot
	// be decided (D38: explicit unknown, no guessing).
	RenameGuardUnknown RenameReason = "guard-unknown"
	// RenameInsideMacroBody: a reference falls inside a macro definition body
	// and the target is not a macro name; expansion artifact vs literal
	// spelling is undecidable without preprocessing.
	RenameInsideMacroBody RenameReason = "inside-macro-body"
	// RenameMacroBodyAmbiguous: the macro-name variant of inside-macro-body
	// (design A.6): the spelled name inside a macro body does not uniquely
	// resolve to the target macro.
	RenameMacroBodyAmbiguous RenameReason = "macro-body-candidate-ambiguous"
	// RenameMacroPaste: the target macro's body (or a macro body covering the
	// target) contains token pasting (##); renaming such a macro rewrites
	// generated identifiers.
	RenameMacroPaste RenameReason = "macro-paste"
	// RenameLocalOutOfScope: a reference of a local symbol resolves to a
	// binding outside the target symbol's block scope.
	RenameLocalOutOfScope RenameReason = "local-out-of-scope"
	// RenameCoveragePartial: the workspace roots do not cover every indexed
	// source root (headers_only roots excluded from indexing), so the
	// reference set cannot be proven total.
	RenameCoveragePartial RenameReason = "coverage-partial"
	// RenameFileDrift: a disk file changed (content hash mismatch) between
	// candidate collection and edit generation.
	RenameFileDrift RenameReason = "file-drift"
	// RenameAmbiguous: the reference resolves to more than one candidate and
	// sameEntity cannot merge them (design A.1 step 2).
	RenameAmbiguous RenameReason = "ambiguous"
	// RenameUnresolved: the reference could not be re-resolved to the target
	// entity (same-spelled name bound elsewhere, expansion artifact, or no
	// evidence at all).
	RenameUnresolved RenameReason = "unresolved"
	// RenameCancelled: the request context was canceled mid-verification.
	RenameCancelled RenameReason = "cancelled"
)

// RenameFailure records one site that failed verification.
type RenameFailure struct {
	File   model.FileID
	Path   string
	Span   model.Span
	Reason RenameReason
	Detail string
}

// RenameRefusal is the fail-closed outcome: a rename is refused with the
// first failing site plus a bounded summary of every failing site.
type RenameRefusal struct {
	Reason   RenameReason
	Failures []RenameFailure
}

// Error renders the refusal as an error whose message carries the first
// failure position, the reason code and a bounded summary (design A.3).
func (r *RenameRefusal) Error() string {
	first := r.Reason.String()
	if len(r.Failures) > 0 {
		f := r.Failures[0]
		first = fmt.Sprintf("%s:%d:%d %s (%s)", f.Path, f.Span.Start, f.Span.End, f.Reason.String(), f.Detail)
	}
	summary := first
	if n := len(r.Failures); n > 1 {
		summary = fmt.Sprintf("%s (+%d more)", first, n-1)
	}
	return fmt.Sprintf("rename refused [%s]: %s", r.Reason.String(), summary)
}

func (r RenameReason) String() string { return string(r) }

// renameRefusalError wraps a RenameRefusal as a plain error so callers can
// distinguish refusal (expected, user-facing) from internal failure.
type renameRefusalError struct{ refusal *RenameRefusal }

func (e *renameRefusalError) Error() string { return e.refusal.Error() }

func refusalErr(r *RenameRefusal) error { return &renameRefusalError{refusal: r} }

// AsRenameRefusal extracts a fail-closed refusal from an error returned by
// PrepareRename/Rename. ok is false for internal errors and cancellation.
func AsRenameRefusal(err error) (*RenameRefusal, bool) {
	var wrapper *renameRefusalError
	if errors.As(err, &wrapper) {
		return wrapper.refusal, true
	}
	return nil, false
}

// RenamePlan is the verified outcome of a rename: every site that must be
// rewritten, spanning all files. Spans are the UTF-8 byte ranges of the name
// token; the caller maps them per document.
type RenamePlan struct {
	// Target is the resolved entity being renamed.
	Target referenceTarget
	// NewName is the replacement identifier for every site.
	NewName string
	// Placeholder mirrors the target's current name (prepareRename).
	Placeholder string
	// DeclSpan is the target's own name token span.
	DeclSpan model.Span
	// Sites are the verified occurrences plus the target's declaration name
	// token, ordered by (file, span start).
	Sites []model.SymbolOccurrence
}

// renameOptions carries the parameters shared by PrepareRename and Rename.
type renameOptions struct {
	newName string
}

// renameTargetAt resolves the rename target at the cursor using the shared
// definition/references resolution entry (targetAt), with the fail-closed
// pre-checks: no target, macro-paste targets, and members are not renamable.
// Returns (target, placeholder span, refusal reason) — targetOK distinguishes
// "nothing here" (nil placeholder, LSP null) from "here but refused".
func (e *Engine) renameTargetAt(env *queryEnv, offset uint32) (referenceTarget, model.Span, RenameReason, bool) {
	target := e.referenceTargetAt(env, offset)
	if target.name == "" {
		return target, model.Span{}, "", false
	}
	span := model.Span{}
	if target.hasSymbol {
		span = target.symbol.NameSpan
		if !span.Valid() {
			span = target.symbol.Span
		}
	} else if target.hasMacro {
		span = target.macro.Span
	}
	if !span.Valid() {
		return target, span, "", false
	}
	// Macro-paste targets are refused outright (design A.6): the macro body
	// generates identifiers through ## and a naive rewrite would corrupt them.
	if target.hasMacro && e.macroBodyPastes(target.macro) {
		return target, span, RenameMacroPaste, true
	}
	// A plain symbol whose spelling takes part in token pasting is equally
	// unsafe: the spelling may be assembled (or share a pasted prefix/suffix)
	// by a macro body, so its occurrences are not all rewritable by name.
	if !target.hasMacro {
		if _, pasted := e.macroPasteOnSpelling(env, target); pasted {
			return target, span, RenameMacroPaste, true
		}
	}
	// Members resolve per file; a global rename of a member name would cross
	// every class boundary. Not renamable in v1.
	if target.hasSymbol && !target.local && target.symbol.NS == model.NameSpaceMember {
		return target, span, RenameAmbiguous, true
	}
	return target, span, "", true
}

// macroBodyPastes reports whether the macro body contains token pasting (##).
func (e *Engine) macroBodyPastes(m model.Macro) bool {
	return strings.Contains(m.Body, "##")
}

// macroPasteOnSpelling reports whether a macro body containing ## uses a
// literal token adjacent to the paste (ignoring whitespace) whose spelling
// relates to the target name. This is the rename-time detection when the
// target itself is not a pasted macro (design A.6 row 1). Macro parameters are
// skipped: a parameter's name is a placeholder, not a literal token produced
// by the paste.
func (e *Engine) macroPasteOnSpelling(env *queryEnv, target referenceTarget) (model.Macro, bool) {
	for _, id := range env.e.facts.AllFileIDs() {
		fv, ok := env.e.view(id)
		if !ok {
			continue
		}
		for _, m := range fv.macroList {
			if !strings.Contains(m.Body, "##") {
				continue
			}
			if macroBodyPastesName(m, target.name) {
				return m, true
			}
		}
	}
	return model.Macro{}, false
}

// macroBodyPastesName scans a macro body for a token-paste operand whose
// literal spelling equals, prefixes or suffixes the target name. Prefix and
// suffix matches are deliberately conservative: pasting a literal fragment
// with another token can assemble identifiers sharing that fragment, so a
// rename of any such identifier cannot be proven complete without expanding
// macros. Parameters (the a/b in JOIN(a,b)) are skipped because they are
// placeholders rather than literal fragments.
func macroBodyPastesName(m model.Macro, name string) bool {
	params := make(map[string]bool, len(m.Params))
	for _, p := range m.Params {
		params[p] = true
	}
	for i := 0; i+1 < len(m.Body); i++ {
		if m.Body[i] != '#' || m.Body[i+1] != '#' {
			continue
		}
		left := pasteOperandLeft(m.Body, i)
		right := pasteOperandRight(m.Body, i+2)
		if pasteOperandMatches(left, name, params) || pasteOperandMatches(right, name, params) {
			return true
		}
		i++
	}
	return false
}

func pasteOperandMatches(operand, name string, params map[string]bool) bool {
	if operand == "" || params[operand] {
		return false
	}
	if name == operand {
		return true
	}
	return strings.HasPrefix(name, operand) || strings.HasSuffix(name, operand)
}

// pasteOperandLeft returns the identifier token immediately left of a ##.
func pasteOperandLeft(body string, at int) string {
	i := at - 1
	for i >= 0 && isCSpace(body[i]) {
		i--
	}
	end := i + 1
	for i >= 0 && isIdentByte(body[i]) {
		i--
	}
	return body[i+1 : end]
}

// pasteOperandRight returns the identifier token immediately right of a ##.
func pasteOperandRight(body string, at int) string {
	i := at
	for i < len(body) && isCSpace(body[i]) {
		i++
	}
	start := i
	for i < len(body) && isIdentByte(body[i]) {
		i++
	}
	return body[start:i]
}

func isIdentByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isCSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// PrepareRename resolves the symbol at the cursor and reports whether it can
// be renamed. The returned placeholder span is the target's own name token;
// a refusal reason is returned for known-unrenamable targets (macro paste,
// members), and ok=false with an empty reason means nothing renameable here
// (LSP null).
func (e *Engine) PrepareRename(ctx context.Context, q Query) (*RenamePlan, RenameReason, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", false, err
	}
	env, ok := e.newEnv(q.File)
	if !ok {
		return nil, "", false, errors.New("analysis: rename: file not found in facts")
	}
	target, span, reason, ok := e.renameTargetAt(env, q.Offset)
	if !ok {
		return nil, "", false, nil
	}
	if reason != "" {
		return nil, reason, true, nil
	}
	return &RenamePlan{Target: target, Placeholder: target.name, DeclSpan: span, Sites: []model.SymbolOccurrence{{
		File: q.File,
		Span: span,
		Name: target.name,
	}}}, "", true, nil
}

// Rename verifies every reference of the symbol at the cursor and returns the
// full edit plan, or a RenameRefusal error when any site fails.
func (e *Engine) Rename(ctx context.Context, q Query, newName string) (*RenamePlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !isValidIdentifier(newName) {
		return nil, refusalErr(&RenameRefusal{
			Reason: RenameUnresolved,
			Failures: []RenameFailure{{
				File:   q.File,
				Span:   model.Span{Start: q.Offset, End: q.Offset},
				Reason: RenameUnresolved,
				Detail: fmt.Sprintf("new name %q is not a valid identifier", newName),
			}},
		})
	}
	env, ok := e.newEnv(q.File)
	if !ok {
		return nil, errors.New("analysis: rename: file not found in facts")
	}
	target, span, reason, ok := e.renameTargetAt(env, q.Offset)
	if !ok {
		return nil, refusalErr(&RenameRefusal{Reason: RenameUnresolved, Failures: []RenameFailure{{
			File:   q.File,
			Span:   model.Span{Start: q.Offset, End: q.Offset},
			Reason: RenameUnresolved,
			Detail: "no symbol at cursor",
		}}})
	}
	if reason != "" {
		return nil, refusalErr(&RenameRefusal{Reason: reason, Failures: []RenameFailure{{
			File:   q.File,
			Span:   span,
			Reason: reason,
			Detail: "target cannot be renamed",
		}}})
	}
	// Multi-candidate target resolution must merge to one entity, or fail
	// closed (design A.1 step 2).
	ts := e.targetAt(env, Query{File: q.File, Offset: q.Offset})
	if !target.hasMacro && len(ts.symbols) > 1 {
		merged := false
		for _, other := range ts.symbols[1:] {
			if !env.sameEntity(ts.symbols[0], other) {
				return nil, refusalErr(&RenameRefusal{Reason: RenameAmbiguous, Failures: []RenameFailure{{
					File:   q.File,
					Span:   span,
					Reason: RenameAmbiguous,
					Detail: fmt.Sprintf("%d candidates at cursor do not merge to one entity", len(ts.symbols)),
				}}})
			}
			_ = other
			merged = true
		}
		_ = merged
	}
	// headers_only roots are excluded from indexing; a rename over a partially
	// indexed workspace cannot prove Coverage=Total (design A.6 last row).
	if reason, covered := e.renameCoverageOK(); !covered {
		return nil, refusalErr(&RenameRefusal{Reason: reason, Failures: []RenameFailure{{
			File:   q.File,
			Span:   span,
			Reason: reason,
			Detail: "indexed roots exclude source (headers_only); reference coverage is partial",
		}}})
	}
	return e.renamePlan(ctx, env, target, span, newName)
}

// renameCoverageOK reports whether every configured library root indexes its
// sources (headers_only=false) or declares headers_only deliberately; a
// headers_only root means source-code occurrences of library symbols are not
// in the index, so coverage is partial unless the target is not in that root.
// We refuse only when a headers_only root exists AND the target symbol lives
// under it — conservative: other roots' sources are fully indexed.
func (e *Engine) renameCoverageOK() (RenameReason, bool) {
	for _, r := range e.rootsList() {
		if r.HeadersOnly && r.Kind == model.RootLibrary {
			// headers_only library roots exist: source occurrences under them
			// are missing from the index. Coverage is partial for any rename.
			return RenameCoveragePartial, false
		}
	}
	return "", true
}

// renamePlan collects and verifies all candidate sites, then appends the
// declaration name token. Any failing site refuses the whole rename.
func (e *Engine) renamePlan(ctx context.Context, env *queryEnv, target referenceTarget, declSpan model.Span, newName string) (*RenamePlan, error) {
	genBefore := e.facts.Generation()
	var res referencesResult
	var failures []RenameFailure
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if target.local {
		e.renameLocalSites(env, target, &res, &failures)
	} else {
		if err := e.renameGlobalSites(ctx, env, target, &res, &failures); err != nil {
			return nil, err
		}
	}
	if e.facts.Generation() != genBefore {
		return nil, refusalErr(&RenameRefusal{Reason: RenameFileDrift, Failures: failures})
	}
	// Same-entity declarations across the include closure join the plan
	// (design A.3: every token of the entity is a site), deduplicated the
	// same way references collectDeclarations does.
	if !target.hasMacro {
		var decls referencesResult
		e.collectDeclarations(env, target, &decls)
		seen := make(map[[2]uint32]bool, len(res.hits))
		for _, h := range res.hits {
			seen[[2]uint32{h.Span.Start, h.Span.End}] = true
		}
		for _, sym := range decls.decls {
			span := sym.NameSpan
			if !span.Valid() {
				span = sym.Span
			}
			if !span.Valid() || seen[[2]uint32{span.Start, span.End}] {
				continue
			}
			seen[[2]uint32{span.Start, span.End}] = true
			res.hits = append(res.hits, model.SymbolOccurrence{
				File: sym.File,
				Span: span,
				Name: target.name,
				Kind: model.OccurrenceIdent,
				NS:   target.ns,
			})
		}
	}
	// The declaration name token itself is always a site; re-verify it binds
	// to the target (it does by construction, but the span must be valid).
	if declSpan.Valid() {
		res.hits = append(res.hits, model.SymbolOccurrence{
			File: env.file,
			Span: declSpan,
			Name: target.name,
			Kind: model.OccurrenceIdent,
			NS:   target.ns,
		})
	}
	if len(failures) > 0 {
		sortFailures(failures)
		return nil, refusalErr(&RenameRefusal{Reason: failures[0].Reason, Failures: failures})
	}
	plan := &RenamePlan{Target: target, NewName: newName, Sites: res.hits}
	sort.SliceStable(plan.Sites, func(i, j int) bool {
		a, b := plan.Sites[i], plan.Sites[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Span.Start != b.Span.Start {
			return a.Span.Start < b.Span.Start
		}
		return a.Span.End < b.Span.End
	})
	return plan, nil
}

// renameLocalSites verifies document-internal occurrences of a local target.
// Local variables never leave the document (D13); the local-out-of-scope
// check refuses same-spelled occurrences bound outside the target scope.
func (e *Engine) renameLocalSites(env *queryEnv, target referenceTarget, res *referencesResult, failures *[]RenameFailure) {
	path, _ := e.facts.FileByPath(env.view.facts.Path)
	_ = path
	for _, occ := range e.docOccurrences(env) {
		if occ.Name != target.name {
			continue
		}
		// The target's declaration scope bounds the rename (design A.6 local
		// row): a same-spelled occurrence outside that block belongs to a
		// different local binding even when the unqualified lookup path would
		// still find the target.
		if env.view.localOutOfScope(target.symbol, occ.Span.Start) {
			*failures = append(*failures, RenameFailure{
				File:   env.file,
				Span:   occ.Span,
				Reason: RenameLocalOutOfScope,
				Detail: "same-spelled name sits outside the target's block scope",
			})
			continue
		}
		occModel := model.SymbolOccurrence{
			File:  env.file,
			Span:  occ.Span,
			Name:  occ.Name,
			Kind:  occurrenceModelKind(occ.Kind),
			NS:    occ.NS,
			Write: occ.Write,
		}
		binding, ok := e.bindingForOccurrence(env, occ)
		if !ok || binding.ID != target.symbol.ID {
			if ok && isLocalSymbol(binding) {
				*failures = append(*failures, RenameFailure{
					File:   env.file,
					Span:   occ.Span,
					Reason: RenameLocalOutOfScope,
					Detail: "same-spelled name binds to a different local symbol",
				})
				continue
			}
			*failures = append(*failures, RenameFailure{
				File:   env.file,
				Span:   occ.Span,
				Reason: RenameUnresolved,
				Detail: "occurrence does not resolve to the target symbol",
			})
			continue
		}
		if occ.Kind == OccurrenceCall {
			// Call rows cover the whole call expression, not the name token.
			continue
		}
		res.hits = append(res.hits, occModel)
	}
}

// renameGlobalSites streams by-name candidates and verifies each one, using
// the references verifyBatch seam (file-grouped, sameEntity memoized). Fails
// append to failures instead of dropping silently: rename is fail-closed
// where references degrades (D38 write path).
func (e *Engine) renameGlobalSites(ctx context.Context, env *queryEnv, target referenceTarget, res *referencesResult, failures *[]RenameFailure) error {
	if target.hasSymbol && e.isStaticSymbol(target.symbol) {
		// Static symbols: a by-name lookup still streams other files' rows;
		// verification below handles closure membership per site.
		_ = env
	}
	overlayFiles := make(map[model.FileID]bool)
	for _, id := range e.facts.AllFileIDs() {
		if _, ok := e.facts.Overlay(id); ok {
			overlayFiles[id] = true
		}
	}
	envs := newFileEnvCache()
	cursor := index.OccurrenceCursor{}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := e.facts.OccurrencesByName(ctx, target.ns, target.name, defaultReferencePageSize, cursor)
		if err != nil {
			return err
		}
		e.renameVerifyPage(ctx, env, target, page.Items, overlayFiles, envs, res, failures)
		if !page.Next.Valid {
			break
		}
		cursor = page.Next
	}
	e.renameVerifyOverlay(ctx, env, target, overlayFiles, envs, res, failures)
	return nil
}

// renameVerifyPage mirrors verifyGlobalPage but collects failures.
func (e *Engine) renameVerifyPage(ctx context.Context, env *queryEnv, target referenceTarget, items []model.SymbolOccurrence, overlayFiles map[model.FileID]bool, envs *fileEnvCache, res *referencesResult, failures *[]RenameFailure) {
	byFile := make(map[model.FileID][]model.SymbolOccurrence)
	order := make([]model.FileID, 0, len(items))
	for _, occ := range items {
		if overlayFiles[occ.File] {
			continue
		}
		if _, ok := byFile[occ.File]; !ok {
			order = append(order, occ.File)
		}
		byFile[occ.File] = append(byFile[occ.File], occ)
	}
	for _, fid := range order {
		if err := ctx.Err(); err != nil {
			return
		}
		fenv, ok := envs.get(e, fid)
		if !ok {
			*failures = append(*failures, RenameFailure{File: fid, Reason: RenameUnresolved, Detail: "no facts for file"})
			continue
		}
		e.renameVerifyBatch(target, fenv, byFile[fid], res, failures)
	}
}

// renameVerifyOverlay verifies open-file occurrences (unsaved content wins).
func (e *Engine) renameVerifyOverlay(ctx context.Context, env *queryEnv, target referenceTarget, overlayFiles map[model.FileID]bool, envs *fileEnvCache, res *referencesResult, failures *[]RenameFailure) {
	sp, ok := e.facts.(SyntaxProvider)
	if !ok {
		return
	}
	streamed := make(map[[2]uint32]map[model.FileID]bool)
	for _, occ := range res.hits {
		perFile, ok := streamed[[2]uint32{occ.Span.Start, occ.Span.End}]
		if !ok {
			perFile = make(map[model.FileID]bool)
			streamed[[2]uint32{occ.Span.Start, occ.Span.End}] = perFile
		}
		perFile[occ.File] = true
	}
	for _, id := range e.facts.AllFileIDs() {
		if !overlayFiles[id] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return
		}
		fenv, ok := envs.get(e, id)
		if !ok {
			continue
		}
		for _, occ := range sp.Occurrences(id) {
			if occ.Name != target.name {
				continue
			}
			if streamed[[2]uint32{occ.Span.Start, occ.Span.End}][id] {
				continue
			}
			mo := model.SymbolOccurrence{
				File:  id,
				Span:  occ.Span,
				Name:  occ.Name,
				Kind:  occurrenceModelKind(occ.Kind),
				NS:    occ.NS,
				Write: occ.Write,
			}
			if occ.Kind == OccurrenceMacro && !target.hasMacro {
				continue
			}
			if target.hasMacro && occ.Kind != OccurrenceMacro {
				continue
			}
			e.renameVerifyOne(target, fenv, mo, res, failures, nil)
		}
	}
}

// renameVerifyBatch is the fail-closed twin of verifyBatch: visible sites
// verify against the target entity; anything not provably the target is a
// failure, not a drop.
func (e *Engine) renameVerifyBatch(target referenceTarget, fenv *queryEnv, occs []model.SymbolOccurrence, res *referencesResult, failures *[]RenameFailure) {
	memo := newEntityMemo()
	for _, occ := range occs {
		e.renameVerifyOne(target, fenv, occ, res, failures, memo)
	}
}

// renameVerifyOne applies the per-site checks (design A.3) in order:
// visibility (static closure), guard state, macro body, then entity binding.
// memo may be nil (per-occurrence resolution without reuse).
func (e *Engine) renameVerifyOne(target referenceTarget, fenv *queryEnv, occ model.SymbolOccurrence, res *referencesResult, failures *[]RenameFailure, memo *entityMemo) {
	// Guard state must be decidable, or the site is unrewritable (D38).
	if occ.Guard != model.NoGuard {
		state, _, known := fenv.guardState(fenv.file, occ.Guard)
		if !known || state == model.GuardUnknown {
			*failures = append(*failures, RenameFailure{
				File:   occ.File,
				Span:   occ.Span,
				Reason: RenameGuardUnknown,
				Detail: "guard state cannot be decided",
			})
			return
		}
		if state == model.GuardInactive {
			// Dead branch: rewriting it is safe from the language's view but
			// the reference is not live evidence; references drop these and
			// so does rename (consistency with the read pipeline).
			return
		}
	}
	// Static targets: the site must sit in the defining file's include
	// closure (D33); outside is a distinct same-named entity.
	if target.hasSymbol && e.isStaticSymbol(target.symbol) {
		if !e.fileInClosureOf(fenv.file, target.symbol.File) {
			*failures = append(*failures, RenameFailure{
				File:   occ.File,
				Span:   occ.Span,
				Reason: RenameUnresolved,
				Detail: "static symbol not visible from this file (outside include closure)",
			})
			return
		}
	}
	// Macro-body check (design A.3 rule 3 / A.6 macro-name narrowing).
	if m, inside := fenv.view.macroAtOffset(occ.Span.Start); inside && m.Span.Start != occ.Span.Start {
		// The site falls inside a macro definition body. For macro-name
		// renames the body is a literal spelling of the macro name and the
		// ambiguity check applies (macro-body-candidate-ambiguous); for other
		// targets the site is undecidable (inside-macro-body).
		if target.hasMacro {
			if occ.Name == target.name {
				// The macro's own name spelled inside another macro's body:
				// resolve through macroCandidates; only the unique target
				// passes.
				cands := fenv.macroCandidates(occ.Name, occ.Span.Start)
				unique := len(cands) == 1 && cands[0].macro.File == target.macro.File && cands[0].macro.Span == target.macro.Span
				if !unique {
					*failures = append(*failures, RenameFailure{
						File:   occ.File,
						Span:   occ.Span,
						Reason: RenameMacroBodyAmbiguous,
						Detail: fmt.Sprintf("macro body spelling resolves to %d candidates", len(cands)),
					})
					return
				}
			}
		} else {
			*failures = append(*failures, RenameFailure{
				File:   occ.File,
				Span:   occ.Span,
				Reason: RenameInsideMacroBody,
				Detail: "occurrence sits inside macro body " + m.Name,
			})
			return
		}
	}
	// Entity binding: the occurrence must re-resolve to the target entity.
	// Failure for an already-seen (name, offset) key repeats the memoized
	// verdict so identical offsets share one resolution pass.
	if !e.entityBindsMemoized(fenv, target, occ, memo) {

		*failures = append(*failures, RenameFailure{
			File:   occ.File,
			Span:   occ.Span,
			Reason: RenameUnresolved,
			Detail: "occurrence does not resolve to the rename target",
		})
		return
	}
	res.hits = append(res.hits, occ)
}

// sortFailures orders failures by (file, span) so the first failure is the
// earliest site deterministically.
func sortFailures(fs []RenameFailure) {
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].File != fs[j].File {
			return fs[i].File < fs[j].File
		}
		if fs[i].Span.Start != fs[j].Span.Start {
			return fs[i].Span.Start < fs[j].Span.Start
		}
		return fs[i].Span.End < fs[j].Span.End
	})
}

// isValidIdentifier checks a C/C++ identifier lexically (design A.1 step 1).
func isValidIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_':
			continue
		case c >= '0' && c <= '9':
			if i == 0 {
				return false
			}
			continue
		default:
			return false
		}
	}
	return true
}
