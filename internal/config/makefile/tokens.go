package makefile

import (
	"path/filepath"
	"strings"
)

// flags returns the flag accumulator of the current invocation scope.
func (p *parser) flags() *ExtractedFlags {
	if p.scope != nil {
		return &p.scope.Flags
	}
	if p.res == nil {
		p.res = &Result{}
	}
	return &p.res.Flags
}

// extractTokens classifies the whitespace-separated tokens of one expanded
// assignment value (design 2.4). Only -D / -I / -isystem / -std= forms are
// collected; everything else is ignored without a caveat. Extracted items are
// deduplicated (matching the compile_commands importer's append-unique order).
//
// When the expansion was lossy (a function call, undefined reference, or cycle
// was dropped to empty), include tokens are discarded — the path cannot be
// trusted (design 2.2's cycle example "-I$(X)/inc" → "-I/inc"). -D tokens are
// still collected at ConfidenceLow ("宁多勿丢").
func (p *parser) extractTokens(exp expansion, lineNo int, fc fileCtx) {
	conf := ConfidenceHigh
	if exp.lossy {
		conf = ConfidenceLow
	} else if p.cond.inUnknown() {
		conf = ConfidenceCondition
	}
	args := splitTokens(exp.text)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-D":
			if i+1 >= len(args) {
				continue
			}
			i++
			p.addDefine(args[i], lineNo, fc, conf)
		case strings.HasPrefix(a, "-D") && len(a) > 2:
			p.addDefine(a[2:], lineNo, fc, conf)
		case a == "-I":
			if i+1 >= len(args) || exp.lossy {
				continue
			}
			i++
			p.addInclude(args[i], false, lineNo, fc, conf)
		case strings.HasPrefix(a, "-I") && len(a) > 2:
			if exp.lossy {
				continue
			}
			p.addInclude(a[2:], false, lineNo, fc, conf)
		case a == "-isystem":
			if i+1 >= len(args) || exp.lossy {
				continue
			}
			i++
			p.addInclude(args[i], true, lineNo, fc, conf)
		case strings.HasPrefix(a, "-isystem") && len(a) > len("-isystem"):
			if exp.lossy {
				continue
			}
			val := strings.TrimPrefix(a[len("-isystem"):], "=")
			p.addInclude(val, true, lineNo, fc, conf)
		case strings.HasPrefix(a, "-std=") && len(a) > len("-std="):
			p.flags().Std = a[len("-std="):]
		case strings.HasPrefix(a, "--std=") && len(a) > len("--std="):
			p.flags().Std = a[len("--std="):]
		}
		// -U and all other tokens (-Wall, -O2, -L...) are ignored silently.
	}
}

// addDefine appends a define unless a same-valued one already exists.
func (p *parser) addDefine(value string, lineNo int, fc fileCtx, conf Confidence) {
	if value == "" {
		return
	}
	for _, d := range p.flags().Defines {
		if d.Value == value {
			return
		}
	}
	p.flags().Defines = append(p.flags().Defines, Define{
		Value:      value,
		Source:     sourceTag(fc, lineNo),
		Confidence: conf,
	})
}

// addInclude anchors one include path against the Makefile's directory and
// appends it unless an identical one already exists.
func (p *parser) addInclude(raw string, isSystem bool, lineNo int, fc fileCtx, conf Confidence) {
	if raw == "" {
		return
	}
	resolved, err := resolveSlash(p.anchor, raw)
	if err != nil {
		return
	}
	path := filepath.FromSlash(resolved)
	for _, inc := range p.flags().Includes {
		if inc.Path == path && inc.IsSystem == isSystem {
			return
		}
	}
	p.flags().Includes = append(p.flags().Includes, Include{
		Path:       path,
		IsSystem:   isSystem,
		Source:     sourceTag(fc, lineNo),
		Confidence: conf,
	})
}

// splitTokens splits an expanded value on whitespace, stripping wrapping
// double quotes (design 2.4: whitespace + double-quote unwrap; single quotes
// are rare in Makefiles and are not special here).
func splitTokens(s string) []string {
	var out []string
	var cur strings.Builder
	inToken := false
	quote := false
	flush := func() {
		if inToken {
			out = append(out, cur.String())
			cur.Reset()
			inToken = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			quote = !quote
			inToken = true
		case (c == ' ' || c == '\t' || c == '\n' || c == '\r') && !quote:
			flush()
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	flush()
	return out
}
