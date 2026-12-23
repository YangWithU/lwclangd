package macroexpand

import (
	"context"
	"testing"
	"time"
)

func FuzzTokenize(f *testing.F) {
	seeds := []string{
		"",
		"abc",
		"a+b++->...%:%:",
		`"a\"b" 'c' L"w"`,
		"a/**/b //x\nc",
		"ab\\\ncd",
		"1..2 .5 1e+2 0x1p-2",
		"x \"unterminated",
		"\xff\xfe",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, src string) {
		tokens := Tokenize(src)
		for i, tok := range tokens {
			if tok.Kind == KindInvalid || tok.Kind == kindPlacemarker {
				t.Fatalf("token %d has invalid kind %s", i, tok.Kind)
			}
			if tok.Text == "" {
				t.Fatalf("token %d has empty text", i)
			}
		}
		rendered := Render(tokens)
		if !roundTripSafe(tokens) {
			return
		}
		again := Tokenize(rendered)
		if !sameTokens(again, tokens) {
			t.Fatalf("round trip of %q: rendered %q gave %s, want %s",
				src, rendered, tokenSignatureList(again), tokenSignatureList(tokens))
		}
	})
}

func FuzzExpand(f *testing.F) {
	seeds := []struct {
		body  string
		input string
	}{
		{"A", "A"},
		{"x", "F(1,2)"},
		{"a*g", "f(2)(9)"},
		{"#x", "F(a,b) G()"},
		{"a##b", "F(a,b)"},
		{"__VA_ARGS__", "F(1) A"},
		{"# ## #", "A"},
		{"x __VA_OPT__(y)", "F(1,2)"},
		{"", "A A A"},
		{`"a,b"`, `F("a,b", G())`},
		{"a /* c */ + b", "F(1,2)"},
		{"1 ## 2", "F(1,2)"},
	}
	for _, seed := range seeds {
		f.Add(seed.body, seed.input)
	}
	f.Fuzz(func(t *testing.T, body, input string) {
		defs := []Definition{
			{Name: "A", Body: body},
			{Name: "F", Body: body, Params: []string{"x", "y"}, FunctionLike: true},
			{Name: "G", Body: body, FunctionLike: true},
			{Name: "V", Body: body, Params: []string{"x"}, Variadic: true, FunctionLike: true},
		}
		opts := DefaultOptions()
		opts.TimeBudget = time.Hour
		resolver := resolverFor(defs...)

		res, err := Expand(context.Background(), input, resolver, opts)
		if err != nil {
			t.Fatalf("Expand returned error: %v", err)
		}
		checkFuzzResult(t, opts, res)

		again, err := Expand(context.Background(), input, resolver, opts)
		if err != nil {
			t.Fatalf("second Expand returned error: %v", err)
		}
		if again.Status != res.Status || again.Text != res.Text || !sameTokens(again.Tokens, res.Tokens) {
			t.Fatalf("expansion is not deterministic: first %s %q, second %s %q",
				res.Status, res.Text, again.Status, again.Text)
		}
	})
}

func checkFuzzResult(t *testing.T, opts Options, res Result) {
	t.Helper()
	if res.Steps > opts.MaxSteps {
		t.Fatalf("steps = %d, limit %d", res.Steps, opts.MaxSteps)
	}
	if res.Depth > opts.MaxDepth {
		t.Fatalf("depth = %d, limit %d", res.Depth, opts.MaxDepth)
	}
	if len(res.Tokens) > opts.MaxTokens {
		t.Fatalf("tokens = %d, limit %d", len(res.Tokens), opts.MaxTokens)
	}
	if res.Truncated != (res.Status == StatusPartial) {
		t.Fatalf("truncated = %v for status %s", res.Truncated, res.Status)
	}
	if res.Status == StatusComplete && res.Reason != "" {
		t.Fatalf("complete result has reason %q", res.Reason)
	}
	if res.Status != StatusComplete && res.Reason == "" {
		t.Fatalf("%s result has no reason", res.Status)
	}
	for i, tok := range res.Tokens {
		if tok.Kind == KindInvalid || tok.Kind == kindPlacemarker {
			t.Fatalf("result token %d has invalid kind %s", i, tok.Kind)
		}
		if tok.Text == "" {
			t.Fatalf("result token %d has empty text", i)
		}
	}
	if got := Render(res.Tokens); got != res.Text {
		t.Fatalf("Text = %q, Render(Tokens) = %q", res.Text, got)
	}
	if !roundTripSafe(res.Tokens) {
		return
	}
	if again := Tokenize(res.Text); !sameTokens(again, res.Tokens) {
		t.Fatalf("result text %q tokenizes to %s, want %s",
			res.Text, tokenSignatureList(again), tokenSignatureList(res.Tokens))
	}
}
