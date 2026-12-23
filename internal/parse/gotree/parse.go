package gotree

import (
	"bytes"
	"context"
	"fmt"

	gts "github.com/odvcencio/gotreesitter"

	"lwclangd/internal/parse"
)

func (a *Adapter) Parse(ctx context.Context, lang parse.Lang, src []byte) (tree *parse.Tree, err error) {
	defer func() {
		if r := recover(); r != nil {
			if tree != nil {
				tree.Release()
				tree = nil
			}
			err = fmt.Errorf("%w: panic: %v", parse.ErrInternal, r)
		}
	}()
	return a.parseFresh(ctx, lang, src, nil, nil, false)
}

func (a *Adapter) ParseUTF16(ctx context.Context, lang parse.Lang, src []uint16) (tree *parse.Tree, err error) {
	defer func() {
		if r := recover(); r != nil {
			if tree != nil {
				tree.Release()
				tree = nil
			}
			err = fmt.Errorf("%w: panic: %v", parse.ErrInternal, r)
		}
	}()
	return a.parseFresh(ctx, lang, nil, nil, src, true)
}

func rootHasErrorOrMissing(t *gts.Tree) bool {
	if t == nil {
		return true
	}
	root := t.RootNode()
	if root == nil {
		return true
	}
	return root.HasErrorOrMissing()
}

func (a *Adapter) Reparse(ctx context.Context, lang parse.Lang, src []byte, old *parse.Tree, edits []parse.Edit) (tree *parse.Tree, err error) {
	keepOld := false
	defer func() {
		if r := recover(); r != nil {
			if tree != nil {
				tree.Release()
				tree = nil
			}
			if old != nil && !keepOld && !old.Released() {
				old.Release()
			}
			err = fmt.Errorf("%w: panic: %v", parse.ErrInternal, r)
		}
	}()
	if err := a.checkOpen(); err != nil {
		return nil, err
	}
	if old == nil || old.Released() {
		return a.parseFresh(ctx, lang, src, nil, nil, false)
	}
	if old.Lang() != lang {
		old.Release()
		return nil, parse.ErrEditsMismatch
	}
	if len(src) > a.cfg.EffectiveMaxSourceBytes() {
		old.Release()
		return nil, parse.ErrTooLarge
	}
	if len(edits) == 0 {
		if bytes.Equal(src, old.Source()) {
			keepOld = true
			return old, nil
		}
		tree, err = a.parseFresh(ctx, lang, src, nil, nil, false)
		old.Release()
		return tree, err
	}
	ti, terr := treeImplOf(old, a)
	if terr != nil || ti.utf16 {
		// Missing or incompatible base: fall back to a fresh parse.
		old.Release()
		return a.parseFresh(ctx, lang, src, nil, nil, false)
	}
	gtsEdits, verr := validateByteEdits(old.Source(), src, edits)
	if verr != nil {
		old.Release()
		return nil, verr
	}
	if a.cfg.WorkLimits != nil {
		// Configured work limits disable incremental reuse by contract.
		old.Release()
		return a.parseFresh(ctx, lang, src, a.cfg.WorkLimits, nil, false)
	}
	ls, serr := a.stateFor(lang)
	if serr != nil {
		old.Release()
		return nil, serr
	}
	ctx = effectiveContext(ctx)
	if stopErr := precheckContext(ctx); stopErr != nil {
		old.Release()
		return nil, stopErr
	}
	p := a.checkoutParser(ls, len(src), ctx, nil)
	defer a.releaseParser(ls, p)

	for _, edit := range gtsEdits {
		ti.tree.Edit(edit)
	}
	incTree, incErr := p.ParseIncrementalStrict(src, ti.tree)
	if incTree != nil && incErr == nil && !incTree.ParseStoppedEarly() && !rootHasErrorOrMissing(incTree) {
		newTree, nerr := a.newTree(lang, ls, incTree, ctx, false)
		if nerr == nil {
			old.Release()
			return newTree, nil
		}
		// newTree already wraps incTree; release through the wrapper.
		newTree.Release()
		old.Release()
		return nil, nerr
	}
	if incTree != nil {
		incTree.Release()
	}
	old.Release()
	return a.parseFresh(ctx, lang, src, nil, nil, false)
}

func (a *Adapter) ReparseUTF16(ctx context.Context, lang parse.Lang, src []uint16, old *parse.Tree, edits []parse.UTF16Edit) (tree *parse.Tree, err error) {
	keepOld := false
	defer func() {
		if r := recover(); r != nil {
			if tree != nil {
				tree.Release()
				tree = nil
			}
			if old != nil && !keepOld && !old.Released() {
				old.Release()
			}
			err = fmt.Errorf("%w: panic: %v", parse.ErrInternal, r)
		}
	}()
	if err := a.checkOpen(); err != nil {
		return nil, err
	}
	if int64(len(src))*2 > int64(a.cfg.EffectiveMaxSourceBytes()) {
		if old != nil {
			old.Release()
		}
		return nil, parse.ErrTooLarge
	}
	if old == nil || old.Released() {
		return a.parseFresh(ctx, lang, nil, nil, src, true)
	}
	if old.Lang() != lang {
		old.Release()
		return nil, parse.ErrEditsMismatch
	}
	if len(edits) == 0 {
		if ti, terr := treeImplOf(old, a); terr == nil && ti.utf16 && equalUTF16(ti.tree.SourceUTF16(), src) {
			keepOld = true
			return old, nil
		}
		tree, err = a.parseFresh(ctx, lang, nil, nil, src, true)
		old.Release()
		return tree, err
	}
	ti, terr := treeImplOf(old, a)
	if terr != nil || !ti.utf16 {
		// A UTF-8 or missing base cannot be incrementally reparsed as UTF-16.
		old.Release()
		return a.parseFresh(ctx, lang, nil, nil, src, true)
	}
	oldUnits := ti.tree.SourceUTF16()
	steps, verr := validateUTF16Edits(oldUnits, src, edits)
	if verr != nil {
		old.Release()
		return nil, verr
	}
	if a.cfg.WorkLimits != nil {
		old.Release()
		return a.parseFresh(ctx, lang, nil, a.cfg.WorkLimits, src, true)
	}
	ls, serr := a.stateFor(lang)
	if serr != nil {
		old.Release()
		return nil, serr
	}
	ctx = effectiveContext(ctx)
	if stopErr := precheckContext(ctx); stopErr != nil {
		old.Release()
		return nil, stopErr
	}
	p := a.checkoutParser(ls, len(src)*2, ctx, nil)
	defer a.releaseParser(ls, p)

	for _, step := range steps {
		if !ti.tree.EditUTF16(step.edit, step.newSource) {
			old.Release()
			return nil, fmt.Errorf("%w: UTF-16 edit rejected by parser", parse.ErrEditsMismatch)
		}
	}
	incTree, incErr := p.ParseIncrementalUTF16(src, ti.tree)
	if incErr == nil && incTree != nil && !incTree.ParseStoppedEarly() && !rootHasErrorOrMissing(incTree) {
		newTree, nerr := a.newTree(lang, ls, incTree, ctx, true)
		if nerr == nil {
			old.Release()
			return newTree, nil
		}
		newTree.Release()
		old.Release()
		return nil, nerr
	}
	if incTree != nil {
		incTree.Release()
	}
	old.Release()
	return a.parseFresh(ctx, lang, nil, nil, src, true)
}

func (a *Adapter) UTF16Range(tree *parse.Tree, span parse.Span) (out parse.UTF16Span, ok bool) {
	defer func() {
		if recover() != nil {
			out = parse.UTF16Span{}
			ok = false
		}
	}()
	if a.closed.Load() || tree == nil || tree.Released() || span.End < span.Start {
		return parse.UTF16Span{}, false
	}
	ti, err := treeImplOf(tree, a)
	if err != nil || !ti.utf16 || ti.tree == nil {
		return parse.UTF16Span{}, false
	}
	rng, ok := ti.tree.UTF16RangeForByteRange(span.Start, span.End)
	if !ok {
		return parse.UTF16Span{}, false
	}
	return parse.UTF16Span{Start: rng.StartCodeUnit, End: rng.EndCodeUnit}, true
}

func (a *Adapter) ByteRange(tree *parse.Tree, span parse.UTF16Span) (out parse.Span, ok bool) {
	defer func() {
		if recover() != nil {
			out = parse.Span{}
			ok = false
		}
	}()
	if a.closed.Load() || tree == nil || tree.Released() || span.End < span.Start {
		return parse.Span{}, false
	}
	ti, err := treeImplOf(tree, a)
	if err != nil || !ti.utf16 || ti.tree == nil {
		return parse.Span{}, false
	}
	start, ok := ti.tree.UTF8ByteForUTF16Offset(span.Start)
	if !ok {
		return parse.Span{}, false
	}
	end, ok := ti.tree.UTF8ByteForUTF16Offset(span.End)
	if !ok || end < start {
		return parse.Span{}, false
	}
	return parse.Span{Start: start, End: end}, true
}
