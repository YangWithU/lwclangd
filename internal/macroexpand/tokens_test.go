package macroexpand

import (
	"strings"
	"testing"
)

func tokenStrings(tokens []Token) []string {
	out := make([]string, len(tokens))
	for i, t := range tokens {
		out[i] = t.Kind.String() + "=" + t.Text
	}
	return out
}

func TestTokenize(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "empty",
			src:  "",
		},
		{
			name: "whitespace",
			src:  " \t\n\r\v\f",
		},
		{
			name: "identifiers and numbers",
			src:  "abc 123 1.5e+3 0x1p-2",
			want: []string{"ident=abc", "number=123", "number=1.5e+3", "number=0x1p-2"},
		},
		{
			name: "longest punctuator match",
			src:  "a+b++->...%:%:",
			want: []string{"ident=a", "punct=+", "ident=b", "punct=++", "punct=->", "punct=...", "punct=%:%:"},
		},
		{
			name: "comments and newlines",
			src:  "a/**/b //x\nc",
			want: []string{"ident=a", "ident=b", "ident=c"},
		},
		{
			name: "line splice inside identifier",
			src:  "ab\\\ncd",
			want: []string{"ident=abcd"},
		},
		{
			name: "CRLF line splice inside identifier",
			src:  "ab\\\r\ncd",
			want: []string{"ident=abcd"},
		},
		{
			name: "line splice joins tokens",
			src:  "1 + \\\n2",
			want: []string{"number=1", "punct=+", "number=2"},
		},
		{
			name: "string and character literals",
			src:  `"a b" 'c' L"w" u8"x"`,
			want: []string{`string="a b"`, `char='c'`, `string=L"w"`, `string=u8"x"`},
		},
		{
			name: "prefixed character literals",
			src:  `L'x' u8'x'`,
			want: []string{`char=L'x'`, `char=u8'x'`},
		},
		{
			name: "literal contents are not comments",
			src:  `"/*" 'x'`,
			want: []string{`string="/*"`, `char='x'`},
		},
		{
			name: "digraphs",
			src:  "<: :> <% %> %: %:%:",
			want: []string{"punct=<:", "punct=:>", "punct=<%", "punct=%>", "punct=%:", "punct=%:%:"},
		},
		{
			name: "hash and paste operators",
			src:  "# ## #x",
			want: []string{"punct=#", "punct=##", "punct=#", "ident=x"},
		},
		{
			name: "pp numbers",
			src:  "1..2 .5 1e+2 0x1p-2",
			want: []string{"number=1..2", "number=.5", "number=1e+2", "number=0x1p-2"},
		},
		{
			name: "ellipsis between identifiers",
			src:  "a...b",
			want: []string{"ident=a", "punct=...", "ident=b"},
		},
		{
			name: "unterminated string ends at newline",
			src:  "x \"abc\ny",
			want: []string{"ident=x", "string=\"abc", "ident=y"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tokenStrings(Tokenize(tc.src))
			if len(got) != len(tc.want) {
				t.Fatalf("tokens = %q, want %q", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("tokens = %q, want %q", got, tc.want)
				}
			}
		})
	}
}

func TestTokenizeSpace(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []bool
	}{
		{
			name: "plain spaces",
			src:  "a b",
			want: []bool{false, true},
		},
		{
			name: "comment acts as whitespace",
			src:  "a/**/b",
			want: []bool{false, true},
		},
		{
			name: "line splice is removed",
			src:  "a\\\nb",
			want: []bool{false},
		},
		{
			name: "operators without spaces",
			src:  "a+b",
			want: []bool{false, false, false},
		},
		{
			name: "line comment",
			src:  "a//x\nb",
			want: []bool{false, true},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tokens := Tokenize(tc.src)
			if len(tokens) != len(tc.want) {
				t.Fatalf("got %d tokens, want %d", len(tokens), len(tc.want))
			}
			for i, want := range tc.want {
				if tokens[i].Space != want {
					t.Fatalf("token %d (%q) Space = %v, want %v", i, tokens[i].Text, tokens[i].Space, want)
				}
			}
		})
	}
}

func TestRenderTokenBoundaries(t *testing.T) {
	ident := func(text string) Token { return Token{Kind: KindIdent, Text: text} }
	punct := func(text string) Token { return Token{Kind: KindPunct, Text: text} }
	tests := []struct {
		name   string
		tokens []Token
		want   string
	}{
		{
			name: "empty",
			want: "",
		},
		{
			name:   "identifiers do not merge",
			tokens: []Token{ident("a"), ident("b")},
			want:   "a b",
		},
		{
			name:   "plus tokens do not merge into increment",
			tokens: []Token{ident("a"), punct("+"), punct("+")},
			want:   "a+ +",
		},
		{
			name:   "two plus tokens",
			tokens: []Token{punct("+"), punct("+")},
			want:   "+ +",
		},
		{
			name:   "three dots do not merge into ellipsis",
			tokens: []Token{punct("."), punct("."), punct(".")},
			want:   ".. .",
		},
		{
			name:   "slash and star do not form a comment",
			tokens: []Token{punct("/"), punct("*")},
			want:   "/ *",
		},
		{
			name:   "string prefix does not merge",
			tokens: []Token{ident("L"), {Kind: KindString, Text: `"x"`}},
			want:   `L "x"`,
		},
		{
			name:   "identifier and plus are safe",
			tokens: []Token{ident("a"), punct("+")},
			want:   "a+",
		},
		{
			name:   "number exponent and plus do not merge",
			tokens: []Token{{Kind: KindNumber, Text: "1e"}, punct("+")},
			want:   "1e +",
		},
		{
			name:   "identifiers u and 8 do not merge",
			tokens: []Token{ident("u"), ident("8")},
			want:   "u 8",
		},
		{
			name:   "leading space is ignored",
			tokens: []Token{{Kind: KindIdent, Text: "a", Space: true}},
			want:   "a",
		},
		{
			name:   "recorded space is kept",
			tokens: []Token{ident("a"), {Kind: KindPunct, Text: "+", Space: true}},
			want:   "a +",
		},
		{
			name:   "hash tokens do not merge",
			tokens: []Token{punct("#"), punct("#")},
			want:   "# #",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Render(tc.tokens); got != tc.want {
				t.Fatalf("Render = %q, want %q", got, tc.want)
			}
		})
	}
}

// roundTripSafe reports whether tokens can be rendered and re-tokenized without
// changing their spelling. Tokens containing a raw line break (a phase-2
// splicing artifact) or an unterminated literal ending in a backslash cannot be
// separated from a following token by text, because the backslash escapes or
// splices the separator. They are still rendered safely, but their exact
// spelling is not guaranteed to survive a text round trip.
func roundTripSafe(tokens []Token) bool {
	for _, t := range tokens {
		if strings.ContainsAny(t.Text, "\r\n") {
			return false
		}
		if isUnterminatedLiteral(t) && strings.HasSuffix(t.Text, "\\") {
			return false
		}
	}
	return true
}

func TestRenderRoundTripsTokenize(t *testing.T) {
	inputs := []string{
		"a+b++->...%:%:",
		"x \"a\\\"b\" 'c' L\"w\"",
		"1..2 .5 1e+2",
		"a/**/b //x\nc",
		"ab\\\ncd",
		"a \"abc\ny",
	}
	for _, input := range inputs {
		tokens := Tokenize(input)
		rendered := Render(tokens)
		if !roundTripSafe(tokens) {
			continue
		}
		again := Tokenize(rendered)
		if !sameTokens(again, tokens) {
			t.Fatalf("round trip of %q: got %s via %q, want %s",
				input, tokenSignatureList(again), rendered, tokenSignatureList(tokens))
		}
		if strings.Contains(rendered, "  ") {
			t.Fatalf("Render(%q) = %q contains double spaces", input, rendered)
		}
	}
}
