package makefile

import (
	"sort"
	"strconv"
	"strings"
)

// evalFunction evaluates one pure make function. Functions that require
// executing commands or touching the filesystem ($(shell), $(eval),
// $(wildcard), $(realpath), ...) are not evaluated: they return empty and mark
// the expansion lossy so callers record a caveat.
func (p *parser) evalFunction(name, argText string, fc fileCtx, depth int, inProgress map[string]bool) (string, bool) {
	switch name {
	case "subst":
		args := splitFuncArgs(argText, 3)
		a, l1 := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		b, l2 := p.expandArg(funcArg(args, 1), fc, depth, inProgress)
		text, l3 := p.expandArg(funcArg(args, 2), fc, depth, inProgress)
		lossy := l1 || l2 || l3
		if a == "" {
			return text, lossy
		}
		return strings.ReplaceAll(text, a, b), lossy
	case "patsubst":
		args := splitFuncArgs(argText, 3)
		pat, l1 := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		repl, l2 := p.expandArg(funcArg(args, 1), fc, depth, inProgress)
		text, l3 := p.expandArg(funcArg(args, 2), fc, depth, inProgress)
		words := strings.Fields(text)
		for i, w := range words {
			words[i] = patsubstWord(pat, repl, w)
		}
		return strings.Join(words, " "), l1 || l2 || l3
	case "strip":
		args := splitFuncArgs(argText, 1)
		text, l := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		return strings.Join(strings.Fields(text), " "), l
	case "findstring":
		args := splitFuncArgs(argText, 2)
		find, l1 := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		in, l2 := p.expandArg(funcArg(args, 1), fc, depth, inProgress)
		if strings.Contains(in, find) {
			return find, l1 || l2
		}
		return "", l1 || l2
	case "filter", "filter-out":
		args := splitFuncArgs(argText, 2)
		patText, l1 := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		text, l2 := p.expandArg(funcArg(args, 1), fc, depth, inProgress)
		patterns := strings.Fields(patText)
		words := strings.Fields(text)
		out := make([]string, 0, len(words))
		for _, w := range words {
			m := matchesAnyPattern(patterns, w)
			if (name == "filter" && m) || (name == "filter-out" && !m) {
				out = append(out, w)
			}
		}
		return strings.Join(out, " "), l1 || l2
	case "sort":
		args := splitFuncArgs(argText, 1)
		text, l := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		words := strings.Fields(text)
		sort.Strings(words)
		out := words[:0]
		for _, w := range words {
			if len(out) == 0 || out[len(out)-1] != w {
				out = append(out, w)
			}
		}
		return strings.Join(out, " "), l
	case "word":
		args := splitFuncArgs(argText, 2)
		nText, l1 := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		text, l2 := p.expandArg(funcArg(args, 1), fc, depth, inProgress)
		n, err := strconv.Atoi(strings.TrimSpace(nText))
		if err != nil || n <= 0 {
			return "", true
		}
		words := strings.Fields(text)
		if n > len(words) {
			return "", l1 || l2
		}
		return words[n-1], l1 || l2
	case "wordlist":
		args := splitFuncArgs(argText, 3)
		sText, l1 := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		eText, l2 := p.expandArg(funcArg(args, 1), fc, depth, inProgress)
		text, l3 := p.expandArg(funcArg(args, 2), fc, depth, inProgress)
		start, err1 := strconv.Atoi(strings.TrimSpace(sText))
		end, err2 := strconv.Atoi(strings.TrimSpace(eText))
		if err1 != nil || err2 != nil || start <= 0 || end < start {
			return "", true
		}
		words := strings.Fields(text)
		if start > len(words) {
			return "", l1 || l2 || l3
		}
		if end > len(words) {
			end = len(words)
		}
		return strings.Join(words[start-1:end], " "), l1 || l2 || l3
	case "words":
		args := splitFuncArgs(argText, 1)
		text, l := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		return strconv.Itoa(len(strings.Fields(text))), l
	case "firstword":
		args := splitFuncArgs(argText, 1)
		text, l := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		words := strings.Fields(text)
		if len(words) == 0 {
			return "", l
		}
		return words[0], l
	case "lastword":
		args := splitFuncArgs(argText, 1)
		text, l := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		words := strings.Fields(text)
		if len(words) == 0 {
			return "", l
		}
		return words[len(words)-1], l
	case "dir":
		return p.pathFunc(argText, fc, depth, inProgress, func(w string) string {
			if i := lastPathSep(w); i >= 0 {
				return w[:i+1]
			}
			return "./"
		}, false)
	case "notdir":
		return p.pathFunc(argText, fc, depth, inProgress, func(w string) string {
			if i := lastPathSep(w); i >= 0 {
				return w[i+1:]
			}
			return w
		}, true)
	case "suffix":
		return p.pathFunc(argText, fc, depth, inProgress, func(w string) string {
			start := 0
			if i := lastPathSep(w); i >= 0 {
				start = i + 1
			}
			base := w[start:]
			if dot := strings.LastIndexByte(base, '.'); dot >= 0 {
				return base[dot:]
			}
			return ""
		}, true)
	case "basename":
		return p.pathFunc(argText, fc, depth, inProgress, func(w string) string {
			start := 0
			if i := lastPathSep(w); i >= 0 {
				start = i + 1
			}
			if dot := strings.LastIndexByte(w[start:], '.'); dot >= 0 {
				return w[:start+dot]
			}
			return w
		}, false)
	case "addsuffix":
		args := splitFuncArgs(argText, 2)
		suffix, l1 := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		text, l2 := p.expandArg(funcArg(args, 1), fc, depth, inProgress)
		words := strings.Fields(text)
		for i, w := range words {
			words[i] = w + suffix
		}
		return strings.Join(words, " "), l1 || l2
	case "addprefix":
		args := splitFuncArgs(argText, 2)
		prefix, l1 := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		text, l2 := p.expandArg(funcArg(args, 1), fc, depth, inProgress)
		words := strings.Fields(text)
		for i, w := range words {
			words[i] = prefix + w
		}
		return strings.Join(words, " "), l1 || l2
	case "join":
		args := splitFuncArgs(argText, 2)
		a, l1 := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		b, l2 := p.expandArg(funcArg(args, 1), fc, depth, inProgress)
		w1, w2 := strings.Fields(a), strings.Fields(b)
		n := len(w1)
		if len(w2) > n {
			n = len(w2)
		}
		out := make([]string, 0, n)
		for i := 0; i < n; i++ {
			switch {
			case i < len(w1) && i < len(w2):
				out = append(out, w1[i]+w2[i])
			case i < len(w1):
				out = append(out, w1[i])
			default:
				out = append(out, w2[i])
			}
		}
		return strings.Join(out, " "), l1 || l2
	case "abspath":
		args := splitFuncArgs(argText, 1)
		text, l := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
		words := strings.Fields(text)
		lossy := l
		out := make([]string, 0, len(words))
		for _, w := range words {
			resolved, err := resolveSlash(p.anchor, w)
			if err != nil {
				lossy = true
				out = append(out, w)
				continue
			}
			out = append(out, resolved)
		}
		return strings.Join(out, " "), lossy
	case "if":
		args := splitFuncArgs(argText, 3)
		if len(args) == 0 {
			return "", false
		}
		cond, condLossy := p.expandArg(args[0], fc, depth, inProgress)
		if strings.TrimSpace(cond) != "" {
			if len(args) < 2 {
				return "", condLossy
			}
			t, l := p.expandArg(args[1], fc, depth, inProgress)
			return t, condLossy || l
		}
		if len(args) < 3 {
			return "", condLossy
		}
		t, l := p.expandArg(args[2], fc, depth, inProgress)
		return t, condLossy || l
	case "or":
		args := splitFuncArgs(argText, 0)
		lossy := false
		for _, a := range args {
			t, l := p.expandArg(a, fc, depth, inProgress)
			lossy = lossy || l
			if t != "" {
				return t, lossy
			}
			if p.budgetExhausted() {
				return "", true
			}
		}
		return "", lossy
	case "and":
		args := splitFuncArgs(argText, 0)
		lossy := false
		last := ""
		for _, a := range args {
			t, l := p.expandArg(a, fc, depth, inProgress)
			lossy = lossy || l
			if t == "" {
				return "", lossy
			}
			last = t
			if p.budgetExhausted() {
				return "", true
			}
		}
		return last, lossy
	case "foreach":
		return p.evalForeach(argText, fc, depth, inProgress)
	case "call":
		return p.evalCall(argText, fc, depth, inProgress)
	case "shell", "eval", "wildcard", "realpath", "origin", "flavor", "value",
		"file", "error", "warning", "info":
		return "", true
	default:
		return "", true
	}
}

func (p *parser) expandArg(arg string, fc fileCtx, depth int, inProgress map[string]bool) (string, bool) {
	exp, lossy := p.expandLossy(arg, fc, depth+1, inProgress)
	return exp.text, lossy || exp.lossy
}

func funcArg(args []string, i int) string {
	if i < 0 || i >= len(args) {
		return ""
	}
	return args[i]
}

func (p *parser) pathFunc(argText string, fc fileCtx, depth int, inProgress map[string]bool, fn func(string) string, dropEmpty bool) (string, bool) {
	args := splitFuncArgs(argText, 1)
	text, l := p.expandArg(funcArg(args, 0), fc, depth, inProgress)
	words := strings.Fields(text)
	out := make([]string, 0, len(words))
	for _, w := range words {
		v := fn(w)
		if dropEmpty && v == "" {
			continue
		}
		out = append(out, v)
	}
	return strings.Join(out, " "), l
}

func lastPathSep(s string) int {
	i := strings.LastIndexByte(s, '/')
	if j := strings.LastIndexByte(s, '\\'); j > i {
		i = j
	}
	return i
}

func (p *parser) evalForeach(argText string, fc fileCtx, depth int, inProgress map[string]bool) (string, bool) {
	args := splitFuncArgs(argText, 3)
	varName := strings.TrimSpace(funcArg(args, 0))
	if varName == "" {
		return "", true
	}
	listText, listLossy := p.expandArg(funcArg(args, 1), fc, depth, inProgress)
	body := funcArg(args, 2)
	words := strings.Fields(listText)
	lossy := listLossy
	if len(words) > maxForeachItems {
		words = words[:maxForeachItems]
		lossy = true
	}
	old, hadOld := p.vars[varName]
	results := make([]string, 0, len(words))
	total := 0
	for _, w := range words {
		if p.budgetExhausted() {
			lossy = true
			break
		}
		p.vars[varName] = expansion{text: w, defined: true, simple: true}
		t, l := p.expandArg(body, fc, depth, inProgress)
		if total+len(t) > maxExpansionBytes {
			lossy = true
			break
		}
		total += len(t) + 1
		results = append(results, t)
		lossy = lossy || l
	}
	if hadOld {
		p.vars[varName] = old
	} else {
		delete(p.vars, varName)
	}
	return strings.Join(results, " "), lossy
}

func (p *parser) evalCall(argText string, fc fileCtx, depth int, inProgress map[string]bool) (string, bool) {
	args := splitFuncArgs(argText, 0)
	if len(args) == 0 {
		return "", true
	}
	nameText, lossy := p.expandArg(args[0], fc, depth, inProgress)
	varName := strings.TrimSpace(nameText)
	if varName == "" || !validVarName(varName) {
		return "", true
	}
	e, ok := p.vars[varName]
	if !ok || !e.defined || inProgress[varName] {
		return "", true
	}
	params := args[1:]
	if len(params) > maxCallParams {
		params = params[:maxCallParams]
		lossy = true
	}
	vals := make([]string, len(params))
	for i, pText := range params {
		t, l := p.expandArg(pText, fc, depth, inProgress)
		vals[i] = t
		lossy = lossy || l
	}
	// Save and bind $(0), $(1), ...
	count := len(vals) + 1
	old := make(map[string]expansion, count)
	oldOK := make(map[string]bool, count)
	bind := func(key, val string) {
		if _, seen := old[key]; !seen {
			oe, ok := p.vars[key]
			old[key] = oe
			oldOK[key] = ok
		}
		p.vars[key] = expansion{text: val, defined: true, simple: true}
	}
	bind("0", varName)
	for i, v := range vals {
		bind(strconv.Itoa(i+1), v)
	}
	inProgress[varName] = true
	var text string
	if strings.ContainsRune(e.text, '$') {
		res, l := p.expandLossy(e.text, fc, depth+1, inProgress)
		text = res.text
		lossy = lossy || l || e.lossy
	} else {
		text = e.text
		lossy = lossy || e.lossy
	}
	delete(inProgress, varName)
	for key, oe := range old {
		if oldOK[key] {
			p.vars[key] = oe
		} else {
			delete(p.vars, key)
		}
	}
	return text, lossy
}

// splitFuncArgs splits function argument text on top-level commas. max > 0
// limits the number of arguments (extra commas stay in the last argument).
func splitFuncArgs(s string, max int) []string {
	var out []string
	start := 0
	paren, brace := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '$' && i+1 < len(s) {
			switch s[i+1] {
			case '$':
				i++
				continue
			case '(':
				paren++
				i++
				continue
			case '{':
				brace++
				i++
				continue
			}
		}
		switch c {
		case ')':
			if paren > 0 {
				paren--
			}
		case '}':
			if brace > 0 {
				brace--
			}
		case ',':
			if paren == 0 && brace == 0 {
				if max > 0 && len(out)+1 >= max {
					continue
				}
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

// patternMatch matches word against a make % pattern.
func patternMatch(pattern, word string) (stem string, wildcard, ok bool) {
	i := strings.IndexByte(pattern, '%')
	if i < 0 {
		return "", false, pattern == word
	}
	prefix, suffix := pattern[:i], pattern[i+1:]
	if len(word) < len(prefix)+len(suffix) {
		return "", true, false
	}
	if !strings.HasPrefix(word, prefix) || !strings.HasSuffix(word, suffix) {
		return "", true, false
	}
	return word[len(prefix) : len(word)-len(suffix)], true, true
}

func patsubstWord(pattern, repl, word string) string {
	stem, wildcard, ok := patternMatch(pattern, word)
	if !ok {
		return word
	}
	if !wildcard {
		return repl
	}
	if j := strings.IndexByte(repl, '%'); j >= 0 {
		return repl[:j] + stem + repl[j+1:]
	}
	return repl
}

func matchesAnyPattern(patterns []string, word string) bool {
	for _, pat := range patterns {
		if _, _, ok := patternMatch(pat, word); ok {
			return true
		}
	}
	return false
}
