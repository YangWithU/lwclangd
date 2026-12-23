package gotree

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/c"
	"github.com/odvcencio/gotreesitter/grammars/cpp"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

// Adapter implements parse.Runtime on top of the pure-Go gotreesitter
// runtime. It is safe for concurrent use: parsers are checked out from a
// per-language pool and compiled queries are immutable after initialization.
// Runtime.Close must not run concurrently with other Runtime calls, and a Tree
// must not be reparsed or released while another goroutine reads it.
type Adapter struct {
	cfg    parse.Config
	closed atomic.Bool
	states [3]langState
}

type langState struct {
	once    sync.Once
	lang    *gts.Language
	pool    sync.Pool
	queries [5]*gts.Query
	tags    *gts.Query
	issues  []parse.QueryIssue
	err     error
}

// grammarIdentity returns the loaded grammar version, the blob SHA computed
// from the language table, and the SHA declared by the grammar package.
func grammarIdentity(lang parse.Lang) (version uint32, blobSHA, declaredSHA string, ok bool) {
	var l *gts.Language
	switch lang {
	case model.LangC:
		l = c.Language()
		declaredSHA = c.BlobSHA256
	case model.LangCPP:
		l = cpp.Language()
		declaredSHA = cpp.BlobSHA256
	default:
		return 0, "", "", false
	}
	if l == nil {
		return 0, "", declaredSHA, false
	}
	sum, has := l.GrammarBlobSHA256()
	if !has {
		return l.Version(), "", declaredSHA, false
	}
	return l.Version(), hex.EncodeToString(sum[:]), declaredSHA, true
}

// New constructs a Runtime adapter with cfg. Grammar tables and curated
// queries are loaded lazily on first use per language.
func New(cfg parse.Config) *Adapter {
	return &Adapter{cfg: cfg}
}

func langIndex(lang parse.Lang) int {
	switch lang {
	case model.LangC:
		return int(model.LangC)
	case model.LangCPP:
		return int(model.LangCPP)
	default:
		return -1
	}
}

func (a *Adapter) stateFor(lang parse.Lang) (*langState, error) {
	idx := langIndex(lang)
	if idx < 0 {
		return nil, parse.ErrUnsupportedLang
	}
	ls := &a.states[idx]
	ls.once.Do(func() { a.initState(ls, lang) })
	if ls.err != nil {
		return nil, ls.err
	}
	if len(ls.issues) > 0 {
		return nil, fmt.Errorf("%w: curated query validation failed", parse.ErrInternal)
	}
	return ls, nil
}

func (a *Adapter) initState(ls *langState, lang parse.Lang) {
	switch lang {
	case model.LangC:
		ls.lang = c.Language()
	case model.LangCPP:
		ls.lang = cpp.Language()
	}
	if ls.lang == nil {
		ls.err = fmt.Errorf("%w: grammar unavailable for %s", parse.ErrInternal, lang)
		return
	}
	for idx := 0; idx < 5; idx++ {
		kind := parse.QueryKind(1) << uint(idx)
		src, err := curatedQuerySource(lang, kind)
		if err != nil {
			ls.err = fmt.Errorf("%w: %v", parse.ErrInternal, err)
			return
		}
		q, err := gts.NewQuery(src, ls.lang)
		if err != nil {
			ls.issues = append(ls.issues, parse.QueryIssue{
				Query:   kind,
				Message: err.Error(),
			})
			continue
		}
		ls.queries[idx] = q
		for _, issue := range gts.ValidateQueryPatterns(ls.lang, q) {
			ls.issues = append(ls.issues, parse.QueryIssue{
				Query:   kind,
				Pattern: uint32(issue.PatternIndex),
				Message: issue.String(),
			})
		}
	}
	tagsSrc, err := curatedTagsSource(lang)
	if err != nil {
		ls.err = fmt.Errorf("%w: %v", parse.ErrInternal, err)
		return
	}
	tq, err := gts.NewQuery(tagsSrc, ls.lang)
	if err != nil {
		ls.issues = append(ls.issues, parse.QueryIssue{Message: "tags: " + err.Error()})
	} else {
		ls.tags = tq
		for _, issue := range gts.ValidateQueryPatterns(ls.lang, tq) {
			ls.issues = append(ls.issues, parse.QueryIssue{
				Pattern: uint32(issue.PatternIndex),
				Message: "tags: " + issue.String(),
			})
		}
	}
	language := ls.lang
	ls.pool.New = func() any {
		return gts.NewParser(language)
	}
}

// Close makes the adapter unusable. It is idempotent and does not release
// trees still owned by callers; callers must release those themselves.
func (a *Adapter) Close() error {
	a.closed.Store(true)
	return nil
}

func (a *Adapter) checkOpen() error {
	if a.closed.Load() {
		return parse.ErrClosed
	}
	return nil
}

func (a *Adapter) checkoutParser(ls *langState, srcLen int, ctx context.Context, limits *parse.WorkLimits) *gts.Parser {
	p := ls.pool.Get().(*gts.Parser)
	p.SetLogger(nil)
	p.SetIncludedRanges(nil)
	p.SetCancellationFlag(nil)
	p.SetProgressCallback(nil)
	p.SetParseWorkLimits(gts.ParseWorkLimits{})
	p.SetTimeoutMicros(0)
	p.SetMemoryBudgetBytes(0)

	timeout := a.cfg.EffectiveTimeout()
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			remaining := deadline.Sub(time.Now())
			if remaining < timeout {
				timeout = remaining
			}
		}
	}
	if timeout <= 0 {
		timeout = a.cfg.EffectiveTimeout()
	}
	micros := timeout.Microseconds()
	if micros < 1 {
		micros = 1
	}
	p.SetTimeoutMicros(uint64(micros))
	p.SetMemoryBudgetBytes(a.cfg.EffectiveMemoryBudget(srcLen))
	if limits != nil {
		p.SetParseWorkLimits(gts.ParseWorkLimits{
			IterationLimit: normalizeLimit(limits.IterationLimit),
			NodeLimit:      normalizeLimit(limits.NodeLimit),
		})
	}
	if ctx != nil && ctx.Done() != nil {
		p.SetProgressCallback(func(gts.ParseState) bool {
			return ctx.Err() != nil
		})
	}
	return p
}

func (a *Adapter) releaseParser(ls *langState, p *gts.Parser) {
	p.SetProgressCallback(nil)
	p.SetCancellationFlag(nil)
	p.SetParseWorkLimits(gts.ParseWorkLimits{})
	p.SetTimeoutMicros(0)
	p.SetMemoryBudgetBytes(0)
	ls.pool.Put(p)
}

func normalizeLimit(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func effectiveContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func precheckContext(ctx context.Context) *parse.StopError {
	if ctx == nil {
		return nil
	}
	err := ctx.Err()
	if err == nil {
		return nil
	}
	reason := parse.StopCancelled
	if errors.Is(err, context.DeadlineExceeded) {
		reason = parse.StopTimeout
	}
	return &parse.StopError{Reason: reason}
}

func mapStopReason(reason gts.ParseStopReason, ctx context.Context) parse.StopReason {
	switch reason {
	case gts.ParseStopTimeout:
		return parse.StopTimeout
	case gts.ParseStopMemoryBudget:
		return parse.StopMemoryBudget
	case gts.ParseStopNodeLimit:
		return parse.StopNodeLimit
	case gts.ParseStopCancelled:
		if ctx != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return parse.StopTimeout
			}
			if ctx.Err() != nil {
				return parse.StopCancelled
			}
		}
		return parse.StopCancelled
	case gts.ParseStopNone, gts.ParseStopAccepted, gts.ParseStopNoStacksAlive:
		return parse.StopNone
	default:
		return parse.StopWorkLimit
	}
}

func (a *Adapter) newTree(lang parse.Lang, ls *langState, gtsTree *gts.Tree, ctx context.Context, utf16 bool) (*parse.Tree, error) {
	ti := &treeImpl{
		owner:  a,
		lang:   ls.lang,
		langID: lang,
		tree:   gtsTree,
		src:    gtsTree.Source(),
		utf16:  utf16,
	}
	ti.ops = &treeOps{ti: ti}
	stopped := gtsTree.ParseStoppedEarly()
	reason := parse.StopNone
	if stopped {
		reason = mapStopReason(gtsTree.ParseStopReason(), ctx)
	}
	ti.stopped = stopped
	ti.stop = reason
	tree := parse.NewTree(ti.ops, ti, ti.src, lang)
	if stopped {
		return tree, &parse.StopError{Reason: reason, Partial: true}
	}
	return tree, nil
}

func (a *Adapter) parseFresh(ctx context.Context, lang parse.Lang, src []byte, limits *parse.WorkLimits, utf16Source []uint16, isUTF16 bool) (*parse.Tree, error) {
	if err := a.checkOpen(); err != nil {
		return nil, err
	}
	maxSource := a.cfg.EffectiveMaxSourceBytes()
	var sourceBytes int64
	if isUTF16 {
		sourceBytes = int64(len(utf16Source)) * 2
		if sourceBytes > int64(maxSource) {
			return nil, parse.ErrTooLarge
		}
	} else {
		sourceBytes = int64(len(src))
		if sourceBytes > int64(maxSource) {
			return nil, parse.ErrTooLarge
		}
	}
	if stopErr := precheckContext(ctx); stopErr != nil {
		return nil, stopErr
	}
	if limits == nil {
		limits = a.cfg.WorkLimits
	}
	ls, err := a.stateFor(lang)
	if err != nil {
		return nil, err
	}
	ctx = effectiveContext(ctx)
	p := a.checkoutParser(ls, int(sourceBytes), ctx, limits)
	defer a.releaseParser(ls, p)

	var (
		gtsTree *gts.Tree
		perr    error
	)
	if isUTF16 {
		gtsTree, perr = p.ParseUTF16(utf16Source)
	} else {
		gtsTree, perr = p.ParseStrict(src)
	}
	if perr != nil {
		if gtsTree != nil {
			if errors.Is(perr, gts.ErrParseStoppedEarly) {
				reason := mapStopReason(gtsTree.ParseStopReason(), ctx)
				tree, terr := a.newTree(lang, ls, gtsTree, ctx, isUTF16)
				if terr != nil {
					return tree, terr
				}
				return tree, &parse.StopError{Reason: reason, Partial: true}
			}
			gtsTree.Release()
		}
		if errors.Is(perr, gts.ErrParseStoppedEarly) {
			var stopped *gts.ParseStoppedEarlyError
			reason := parse.StopWorkLimit
			if errors.As(perr, &stopped) {
				reason = mapStopReason(stopped.Reason, ctx)
			}
			return nil, &parse.StopError{Reason: reason}
		}
		if isUTF16 {
			return nil, fmt.Errorf("%w: %v", parse.ErrInvalidArgument, perr)
		}
		return nil, fmt.Errorf("%w: %v", parse.ErrInternal, perr)
	}
	if gtsTree == nil {
		return nil, fmt.Errorf("%w: parser returned nil tree", parse.ErrInternal)
	}
	return a.newTree(lang, ls, gtsTree, ctx, isUTF16)
}

func treeImplOf(tree *parse.Tree, a *Adapter) (*treeImpl, error) {
	if tree == nil || tree.Released() {
		return nil, parse.ErrTreeClosed
	}
	ti, ok := tree.Raw().(*treeImpl)
	if !ok || ti == nil {
		return nil, parse.ErrInvalidArgument
	}
	if ti.released.Load() {
		return nil, parse.ErrTreeClosed
	}
	if ti.owner != a {
		return nil, parse.ErrInvalidArgument
	}
	return ti, nil
}
