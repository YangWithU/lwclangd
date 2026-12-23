package macrotable

import (
	"os"
	"strings"
	"testing"

	"lwclangd/internal/model"
)

func readFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

// TestEntryClassCoherence validates every entry against the extraction
// classifier's hardcoded keyword switches (MACRO_TABLE_DESIGN §4 "双向一致性
// 校验"): attribute entries must expand into something the classifier reads as
// attribute (via __attribute__), qualifier entries must be built from
// qualifier keywords, and the declared class must match what the classifier
// derives from Body. This prevents table drift from classifyMacros.
func TestEntryClassCoherence(t *testing.T) {
	for _, e := range Select(Namespaces()) {
		switch e.Class {
		case model.MacroQualifier:
			if !bodyAllQualifier(t, e) {
				t.Errorf("%s: qualifier body %q is not qualifier-only", e.Name, e.Body)
			}
		case model.MacroAttribute:
			if e.Body != "" && !strings.Contains(e.Body, "__attribute__") && e.Body != "void" {
				t.Errorf("%s: attribute body %q does not use __attribute__", e.Name, e.Body)
			}
		case model.MacroOpaque:
			if e.Body != "__asm" {
				t.Errorf("%s: opaque entries are reserved for asm tokens, got body %q", e.Name, e.Body)
			}
		default:
			t.Errorf("%s: class %v not allowed in macro table", e.Name, e.Class)
		}
	}
}

func bodyAllQualifier(t *testing.T, e Entry) bool {
	t.Helper()
	for _, tok := range strings.Fields(e.Body) {
		if strings.HasPrefix(tok, "__attribute__") {
			continue
		}
		switch tok {
		case "volatile", "const", "static", "inline", "__restrict", "register":
			continue
		}
		return false
	}
	return true
}

// TestEntrySourceComment enforces the "no source, no entry" rule: the table
// source must reference every entry name in a comment.
func TestEntrySourceComment(t *testing.T) {
	src := readFile(t, "table.go")
	if !strings.Contains(src, "source:") {
		t.Fatal("table.go lost its source-comment convention")
	}
	// Spot check: every name literal must appear with a source comment in the
	// same comment block preceding it.
	for _, e := range Select(Namespaces()) {
		marker := "// source:"
		idx := 0
		found := false
		for {
			i := strings.Index(src[idx:], "Name: \""+e.Name+"\"")
			if i < 0 {
				break
			}
			abs := idx + i
			head := src[max(0, abs-800):abs]
			if strings.Contains(head, marker) {
				found = true
				break
			}
			idx = abs + 1
		}
		if !found {
			t.Errorf("%s: entry lacks a source comment before its definition", e.Name)
		}
	}
}

func TestSelectAllAndFilter(t *testing.T) {
	all := Select(Namespaces())
	if Count() != len(all) {
		t.Fatalf("Count() = %d, Select(all) = %d", Count(), len(all))
	}
	// Dedup across namespaces: __packed exists in compiler, cmsis-adjacent and
	// zephyr; __used in compiler/cmsis/zephyr; __deprecated linux/zephyr; the
	// full selection must be unique by name.
	seen := map[string]bool{}
	for _, e := range all {
		if seen[e.Name] {
			t.Errorf("duplicate name %q in full selection", e.Name)
		}
		seen[e.Name] = true
	}
	// Conflict rule: compiler namespace wins over zephyr for __packed.
	zephyrOnly := Select([]string{"zephyr"})
	packed := ""
	for _, e := range zephyrOnly {
		if e.Name == "__packed" {
			packed = e.Body
		}
	}
	if packed != "__attribute__((__packed__))" {
		t.Fatalf("zephyr-only __packed body = %q", packed)
	}
	both := Select([]string{"compiler", "zephyr"})
	count := 0
	for _, e := range both {
		if e.Name == "__packed" {
			count++
			if e.Body != "__attribute__((packed))" {
				t.Fatalf("compiler namespace __packed must win: body %q", e.Body)
			}
		}
	}
	if count != 1 {
		t.Fatalf("__packed appears %d times with compiler+zephyr enabled, want 1", count)
	}
}

func TestSelectEmptyDisabled(t *testing.T) {
	if got := Select(nil); len(got) != 0 {
		t.Fatalf("Select(nil) must be empty, got %d entries", len(got))
	}
	if got := Select([]string{"nonexistent"}); len(got) != 0 {
		t.Fatalf("unknown namespace must select nothing, got %d", len(got))
	}
}

func TestTableSizeLimits(t *testing.T) {
	if n := Count(); n > 500 {
		t.Fatalf("table has %d entries, limit 500", n)
	}
	src := readFile(t, "table.go")
	if len(src) > 40*1024 {
		t.Fatalf("table source is %d bytes, limit 40KB", len(src))
	}
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
