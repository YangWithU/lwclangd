package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestExtractSamples(t *testing.T) {
	src := `#include <stdio.h>

static int helper(int a, int b)
{
    return a + b;
}

int *pointer_fn(struct item *it) {
    return &it->field;
}

void caller(void)
{
    helper(1, 2);
    if (1) {
        caller();
    }
}

struct item *make_item(void) {
    return 0;
}

int prototype(int a);
`
	samples := extractSamples("/x/a.c", []byte(src))
	var names []string
	for _, s := range samples {
		names = append(names, s.Name)
	}
	want := []string{"helper", "pointer_fn", "caller", "make_item"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
	if samples[0].Line != 2 {
		t.Errorf("helper line = %d, want 2", samples[0].Line)
	}
	if samples[1].Line != 7 || samples[1].Char != len("int *") {
		t.Errorf("pointer_fn position = line %d char %d", samples[1].Line, samples[1].Char)
	}
	for _, s := range samples {
		if s.Path != "/x/a.c" {
			t.Errorf("path = %q", s.Path)
		}
	}
}

func TestExtractSamplesSkipsCallsAndControlFlow(t *testing.T) {
	src := `int foo(int a) {
    return a;
}

int main(void) {
    foo(1);
    while (foo(1)) {
        break;
    }
    return 0;
}
`
	samples := extractSamples("/x/a.c", []byte(src))
	if len(samples) != 2 || samples[0].Name != "foo" || samples[1].Name != "main" {
		t.Fatalf("samples = %+v, want foo and main", samples)
	}
}

func TestUTF16Column(t *testing.T) {
	line := "/* é😀 */ int foo(int a) {"
	byteOffset := len("/* é😀 */ ")
	// "/* " 3 + "é" 1 + "😀" 2 + " */ " 4 = 10 UTF-16 units.
	if got := utf16Column(line, byteOffset); got != 10 {
		t.Errorf("utf16Column = %d, want 10", got)
	}
	if got := utf16Column(line, 0); got != 0 {
		t.Errorf("utf16Column(0) = %d, want 0", got)
	}
	if got := utf16Column(line, len(line)+5); got != 26 {
		t.Errorf("utf16Column past end = %d, want 26", got)
	}
}

func TestCollectSamplesDeterministic(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/b.c", "int beta(void) { return 1; }\n")
	write("src/a.c", "int alpha(void) { return 1; }\n")
	write("src/a.h", "int alpha(void);\n")
	write("src/c.txt", "int ignored(void) { return 1; }\n")

	first, err := collectSamples(dir, 10)
	if err != nil {
		t.Fatalf("collectSamples: %v", err)
	}
	second, err := collectSamples(dir, 10)
	if err != nil {
		t.Fatalf("collectSamples second: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("selection not deterministic: %+v vs %+v", first, second)
	}
	if len(first) != 2 {
		t.Fatalf("samples = %+v, want 2", first)
	}
	if filepath.Base(first[0].Path) != "a.c" || filepath.Base(first[1].Path) != "b.c" {
		t.Errorf("samples not sorted by path: %+v", first)
	}
	limited, err := collectSamples(dir, 1)
	if err != nil || len(limited) != 1 || limited[0].Name != "alpha" {
		t.Errorf("limited samples = %+v err=%v", limited, err)
	}
}

func TestIsEmptyResult(t *testing.T) {
	empty := []json.RawMessage{
		json.RawMessage("null"),
		json.RawMessage("[]"),
		json.RawMessage("{}"),
		json.RawMessage(""),
	}
	for _, raw := range empty {
		if !isEmptyResult(raw) {
			t.Errorf("isEmptyResult(%s) = false, want true", raw)
		}
	}
	nonEmpty := []json.RawMessage{
		json.RawMessage(`[{"uri":"file:///a.c"}]`),
		json.RawMessage(`{"contents":"x"}`),
		json.RawMessage(`"text"`),
	}
	for _, raw := range nonEmpty {
		if isEmptyResult(raw) {
			t.Errorf("isEmptyResult(%s) = true, want false", raw)
		}
	}
}
