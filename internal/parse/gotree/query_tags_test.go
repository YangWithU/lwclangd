package gotree_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

var allQueryKinds = []parse.QueryKind{
	parse.QuerySymbols,
	parse.QueryScopes,
	parse.QueryCalls,
	parse.QueryFields,
	parse.QueryMacros,
}

func TestEveryCuratedQueryHasFixtureMatch(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})
	if issues := rt.ValidateQueryPatterns(); len(issues) != 0 {
		t.Fatalf("ValidateQueryPatterns returned %d issues: %+v", len(issues), issues)
	}
	for _, lang := range []parse.Lang{model.LangC, model.LangCPP} {
		counts := make(map[parse.QueryKind]int, len(allQueryKinds))
		tagCount := 0
		for _, tc := range fixtures {
			if tc.lang != lang {
				continue
			}
			tree := parseBytes(t, rt, lang, readFixture(t, tc.rel))
			for _, kind := range allQueryKinds {
				err := rt.Query(context.Background(), lang, tree, kind, func(parse.Match) bool {
					counts[kind]++
					return true
				})
				if err != nil {
					t.Fatalf("%s %v query: %v", tc.rel, kind, err)
				}
			}
			tags, err := rt.Tags(context.Background(), lang, tree)
			if err != nil {
				t.Fatalf("%s tags: %v", tc.rel, err)
			}
			tagCount += len(tags)
			tree.Release()
		}
		for _, kind := range allQueryKinds {
			if counts[kind] == 0 {
				t.Errorf("curated query kind %v has no match in any %s fixture", kind, langName(lang))
			}
		}
		if tagCount == 0 {
			t.Errorf("curated tags query has no match in any %s fixture", langName(lang))
		}
	}
}

func TestTagsAreValueTypes(t *testing.T) {
	typ := reflect.TypeOf(parse.Tag{})
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.Type.Kind() == reflect.Ptr || strings.Contains(field.Type.String(), "parse.Node") {
			t.Fatalf("parse.Tag field %s has non-value type %s", field.Name, field.Type)
		}
	}
	rt := newTestRuntime(t, parse.Config{})
	for _, tc := range []struct {
		lang parse.Lang
		rel  string
	}{
		{model.LangC, "c/basic.c"},
		{model.LangCPP, "cpp/basic.cpp"},
	} {
		src := readFixture(t, tc.rel)
		tree := parseBytes(t, rt, tc.lang, src)
		tags, err := rt.Tags(context.Background(), tc.lang, tree)
		if err != nil {
			t.Fatalf("%s tags: %v", tc.rel, err)
		}
		tree.Release()
		if len(tags) == 0 {
			t.Fatalf("%s produced no tags", tc.rel)
		}
		for _, tag := range tags {
			if tag.Name == "" || tag.Kind == "" {
				t.Fatalf("%s produced incomplete tag %+v", tc.rel, tag)
			}
			if uint64(tag.Span.End) > uint64(len(src)) || tag.Span.End < tag.Span.Start {
				t.Fatalf("%s tag span out of bounds: %+v", tc.rel, tag)
			}
			if tag.NameSpan.Start < tag.Span.Start || tag.NameSpan.End > tag.Span.End {
				t.Fatalf("%s tag name span outside span: %+v", tc.rel, tag)
			}
		}
	}
}

func TestMaxMatchesTruncationExplicit(t *testing.T) {
	for _, lang := range []parse.Lang{model.LangC, model.LangCPP} {
		lang := lang
		t.Run(langName(lang), func(t *testing.T) {
			rt := newTestRuntime(t, parse.Config{MaxMatches: 2})
			rel := "c/basic.c"
			if lang == model.LangCPP {
				rel = "cpp/basic.cpp"
			}
			tree := parseBytes(t, rt, lang, readFixture(t, rel))
			defer tree.Release()
			var matches []parse.Match
			err := rt.Query(context.Background(), lang, tree, parse.QueryAll, func(m parse.Match) bool {
				matches = append(matches, m)
				return true
			})
			if !errors.Is(err, parse.ErrTruncated) {
				t.Fatalf("query error = %v, want ErrTruncated", err)
			}
			if len(matches) != 2 {
				t.Fatalf("truncated query callbacks = %d, want 2", len(matches))
			}
			if matches[0].Truncated || !matches[1].Truncated {
				t.Fatalf("truncation flags = %v,%v; want false,true", matches[0].Truncated, matches[1].Truncated)
			}
		})
	}
}
