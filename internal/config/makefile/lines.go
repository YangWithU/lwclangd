package makefile

import (
	"strings"
)

// normalizeText strips a UTF-8 BOM and converts CRLF/CR to LF.
func normalizeText(text []byte) string {
	b := text
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		b = b[3:]
	}
	// Replace \r\n and lone \r with \n.
	if !containsCR(b) {
		return string(b)
	}
	var sb strings.Builder
	sb.Grow(len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == '\r' {
			if i+1 < len(b) && b[i+1] == '\n' {
				i++
			}
			sb.WriteByte('\n')
			continue
		}
		sb.WriteByte(b[i])
	}
	return sb.String()
}

func containsCR(b []byte) bool {
	for _, c := range b {
		if c == '\r' {
			return true
		}
	}
	return false
}

// logicalLine is one source line after continuation joining.
type logicalLine struct {
	text string
	line int // 1-based number of the first physical line
}

// splitLogicalLines joins backslash continuations and removes define/endef
// blocks. Continuation joining replaces the trailing backslash-newline with a
// single space (GNU make semantics for ordinary lines). A define block without
// endef (EOF) is dropped as well. The returned first element is the line
// number of a dropped (unterminated) define block, or 0.
func splitLogicalLines(body string) (out []logicalLine, droppedDefineLine int) {
	raw := strings.Split(body, "\n")
	i := 0
	inDefine := false
	defineDepth := 0
	defineLine := 0
	for i < len(raw) {
		text := raw[i]
		lineNo := i + 1
		i++
		// Join continuations.
		for strings.HasSuffix(text, "\\") && i < len(raw) && len(out) < continuationMaxLines {
			text = text[:len(text)-1] + " " + raw[i]
			if len(text) > maxLineLength {
				text = text[:maxLineLength]
				i = len(raw)
				break
			}
			i++
		}
		text = strings.TrimRight(text, "\r")
		if len(text) > maxLineLength {
			text = text[:maxLineLength]
		}

		if inDefine {
			t := strings.TrimLeft(text, " \t")
			if isDefineStart(t) {
				// Nested define: its endef closes the inner, not the outer.
				defineDepth++
			} else if t == "endef" || strings.HasPrefix(t, "endef ") || strings.HasPrefix(t, "endef\t") {
				defineDepth--
				if defineDepth <= 0 {
					inDefine = false
				}
			}
			continue
		}
		if isDefineStart(strings.TrimLeft(text, " \t")) {
			inDefine = true
			defineLine = lineNo
			continue
		}
		out = append(out, logicalLine{text: text, line: lineNo})
	}
	return out, defineLine
}
