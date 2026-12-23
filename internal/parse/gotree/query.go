package gotree

import (
	"context"
	"embed"
	"fmt"
	"math"
	"sort"
	"strings"

	gts "github.com/odvcencio/gotreesitter"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

//go:embed queries
var queryFS embed.FS

func curatedQuerySource(lang parse.Lang, kind parse.QueryKind) (string, error) {
	dir := "c"
	if lang == model.LangCPP {
		dir = "cpp"
	}
	var name string
	switch kind {
	case parse.QuerySymbols:
		name = "symbols.scm"
	case parse.QueryScopes:
		name = "scopes.scm"
	case parse.QueryCalls:
		name = "calls.scm"
	case parse.QueryFields:
		name = "fields.scm"
	case parse.QueryMacros:
		name = "macros.scm"
	default:
		return "", fmt.Errorf("unknown query kind %d", kind)
	}
	b, err := queryFS.ReadFile("queries/" + dir + "/" + name)
	if err != nil {
		return "", fmt.Errorf("read curated query %s/%s: %w", dir, name, err)
	}
	return string(b), nil
}

func curatedTagsSource(lang parse.Lang) (string, error) {
	dir := "c"
	if lang == model.LangCPP {
		dir = "cpp"
	}
	b, err := queryFS.ReadFile("queries/" + dir + "/tags.scm")
	if err != nil {
		return "", fmt.Errorf("read curated tags query %s: %w", dir, err)
	}
	return string(b), nil
}

type queryStream struct {
	ls      *langState
	root    *gts.Node
	lang    *gts.Language
	src     []byte
	entries []parse.QueryKind
	idx     int
	cur     *gts.QueryCursor
	kind    parse.QueryKind
	limit   uint32
	exceed  bool
}

func (s *queryStream) next() (gts.QueryMatch, parse.QueryKind, bool) {
	for {
		if s.cur == nil {
			if s.idx >= len(s.entries) {
				return gts.QueryMatch{}, 0, false
			}
			s.kind = s.entries[s.idx]
			s.idx++
			q := s.ls.queries[queryKindIndex(s.kind)]
			if q == nil {
				continue
			}
			s.cur = q.Exec(s.root, s.lang, s.src)
			if s.cur != nil && s.limit > 0 {
				s.cur.SetMatchLimit(s.limit)
			}
		}
		m, ok := s.cur.NextMatch()
		if ok {
			return m, s.kind, true
		}
		if s.cur.DidExceedMatchLimit() {
			s.exceed = true
		}
		s.cur = nil
	}
}

func queryKindIndex(kind parse.QueryKind) int {
	for i := uint(0); i < 5; i++ {
		if kind == parse.QueryKind(1)<<i {
			return int(i)
		}
	}
	return -1
}

func (a *Adapter) Query(ctx context.Context, lang parse.Lang, tree *parse.Tree, kinds parse.QueryKind, fn parse.MatchFunc) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: panic: %v", parse.ErrInternal, r)
		}
	}()
	_ = ctx
	if cerr := a.checkOpen(); cerr != nil {
		return cerr
	}
	if kinds == 0 || fn == nil {
		return parse.ErrInvalidArgument
	}
	if tree == nil || tree.Released() {
		return parse.ErrTreeClosed
	}
	if tree.Lang() != lang {
		return parse.ErrInvalidArgument
	}
	ti, terr := treeImplOf(tree, a)
	if terr != nil {
		return terr
	}
	ls, serr := a.stateFor(lang)
	if serr != nil {
		return serr
	}
	if ti.tree == nil {
		return parse.ErrTreeClosed
	}
	root := ti.tree.RootNode()
	if root == nil {
		return fmt.Errorf("%w: nil root node", parse.ErrInternal)
	}
	maxMatches := a.cfg.EffectiveMaxMatches()
	stream := &queryStream{
		ls:   ls,
		root: root,
		lang: ls.lang,
		src:  ti.src,
		kind: 0,
	}
	for i := uint(0); i < 5; i++ {
		k := parse.QueryKind(1) << i
		if kinds&k != 0 {
			stream.entries = append(stream.entries, k)
		}
	}
	if stream.entries == nil {
		return parse.ErrInvalidArgument
	}
	if maxMatches < math.MaxUint32 {
		stream.limit = maxMatches + 1
	}

	match, kind, ok := stream.next()
	var emitted uint32
	truncated := false
	for ok {
		nextMatch, nextKind, nextOK := stream.next()
		m := parse.Match{
			Kind:     kind,
			Pattern:  uint32(match.PatternIndex),
			Captures: make([]parse.Capture, 0, len(match.Captures)),
		}
		for _, capture := range match.Captures {
			if capture.Node == nil {
				continue
			}
			span := parse.Span{Start: capture.Node.StartByte(), End: capture.Node.EndByte()}
			m.Captures = append(m.Captures, parse.Capture{
				Name: capture.Name,
				Span: span,
				Node: parse.MakeNode(ti.ops, capture.Node, ti.src),
			})
		}
		if emitted+1 >= maxMatches && nextOK {
			m.Truncated = true
			truncated = true
		}
		emitted++
		if !fn(m) {
			return nil
		}
		if m.Truncated {
			break
		}
		match, kind, ok = nextMatch, nextKind, nextOK
	}
	if truncated || stream.exceed {
		return parse.ErrTruncated
	}
	return nil
}

// Tags runs the curated tags query and returns value-type tags sorted by span.
func (a *Adapter) Tags(ctx context.Context, lang parse.Lang, tree *parse.Tree) (tags []parse.Tag, err error) {
	defer func() {
		if r := recover(); r != nil {
			tags = nil
			err = fmt.Errorf("%w: panic: %v", parse.ErrInternal, r)
		}
	}()
	_ = ctx
	if cerr := a.checkOpen(); cerr != nil {
		return nil, cerr
	}
	if tree == nil || tree.Released() {
		return nil, parse.ErrTreeClosed
	}
	if tree.Lang() != lang {
		return nil, parse.ErrInvalidArgument
	}
	ti, terr := treeImplOf(tree, a)
	if terr != nil {
		return nil, terr
	}
	ls, serr := a.stateFor(lang)
	if serr != nil {
		return nil, serr
	}
	if ti.tree == nil {
		return nil, parse.ErrTreeClosed
	}
	if ls.tags == nil {
		return nil, fmt.Errorf("%w: tags query unavailable", parse.ErrInternal)
	}
	root := ti.tree.RootNode()
	if root == nil {
		return nil, fmt.Errorf("%w: nil root node", parse.ErrInternal)
	}
	cur := ls.tags.Exec(root, ls.lang, ti.src)
	if cur == nil {
		return nil, fmt.Errorf("%w: nil query cursor", parse.ErrInternal)
	}
	type tagKey struct {
		kind     string
		name     string
		span     parse.Span
		nameSpan parse.Span
	}
	seen := make(map[tagKey]struct{})
	out := make([]parse.Tag, 0)
	for {
		match, ok := cur.NextMatch()
		if !ok {
			break
		}
		kind := ""
		span := parse.Span{}
		var nameNode *gts.Node
		nameSpan := parse.Span{}
		for _, capture := range match.Captures {
			if capture.Node == nil {
				continue
			}
			if strings.HasPrefix(capture.Name, "definition.") || strings.HasPrefix(capture.Name, "reference.") {
				if kind == "" {
					kind = capture.Name
					span = parse.Span{Start: capture.Node.StartByte(), End: capture.Node.EndByte()}
				}
				continue
			}
			if capture.Name == "name" && nameNode == nil {
				nameNode = capture.Node
				nameSpan = parse.Span{Start: capture.Node.StartByte(), End: capture.Node.EndByte()}
			}
		}
		if kind == "" || nameNode == nil {
			continue
		}
		key := tagKey{kind: kind, name: nameNode.Text(ti.src), span: span, nameSpan: nameSpan}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, parse.Tag{
			Kind:     kind,
			Name:     key.name,
			Span:     span,
			NameSpan: nameSpan,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Span.Start != b.Span.Start {
			return a.Span.Start < b.Span.Start
		}
		if a.Span.End != b.Span.End {
			return a.Span.End < b.Span.End
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.NameSpan.Start != b.NameSpan.Start {
			return a.NameSpan.Start < b.NameSpan.Start
		}
		return a.NameSpan.End < b.NameSpan.End
	})
	return out, nil
}

// ValidateQueryPatterns compiles both curated grammars and reports every
// structural query issue. Curated queries must return zero issues.
func (a *Adapter) ValidateQueryPatterns() (issues []parse.QueryIssue) {
	defer func() {
		if r := recover(); r != nil {
			issues = append(issues, parse.QueryIssue{Message: fmt.Sprintf("panic: %v", r)})
		}
	}()
	if a.closed.Load() {
		return []parse.QueryIssue{{Message: parse.ErrClosed.Error()}}
	}
	for _, lang := range []parse.Lang{model.LangC, model.LangCPP} {
		ls := &a.states[langIndex(lang)]
		ls.once.Do(func() { a.initState(ls, lang) })
		if ls.err != nil {
			issues = append(issues, parse.QueryIssue{Query: 0, Message: ls.err.Error()})
			continue
		}
		issues = append(issues, ls.issues...)
	}
	return issues
}
