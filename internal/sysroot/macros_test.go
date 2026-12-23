package sysroot_test

import (
	"reflect"
	"strings"
	"testing"

	"lwclangd/internal/extract"
	"lwclangd/internal/sysroot"
)

func TestPredefinedDefinesRequired(t *testing.T) {
	defs := sysroot.PredefinedDefines()
	if len(defs) == 0 {
		t.Fatal("PredefinedDefines returned no defines")
	}
	parsed := extract.ParseCmdDefines(defs)
	if len(parsed) != len(defs) {
		t.Fatalf("ParseCmdDefines kept %d of %d defines", len(parsed), len(defs))
	}
	byName := make(map[string]string, len(parsed))
	for _, d := range parsed {
		byName[d.Name] = d.Body
	}

	required := map[string]string{
		"__linux__":               "1",
		"__linux":                 "1",
		"linux":                   "1",
		"__unix__":                "1",
		"__unix":                  "1",
		"unix":                    "1",
		"__ELF__":                 "1",
		"__x86_64__":              "1",
		"__amd64__":               "1",
		"__LP64__":                "1",
		"_LP64":                   "1",
		"__GNUC__":                "16",
		"__GNUC_MINOR__":          "2",
		"__GNUC_PATCHLEVEL__":     "1",
		"__GLIBC__":               "2",
		"__GLIBC_MINOR__":         "44",
		"__SIZEOF_LONG__":         "8",
		"__SIZEOF_POINTER__":      "8",
		"__CHAR_BIT__":            "8",
		"__SIZE_TYPE__":           "long unsigned int",
		"__PTRDIFF_TYPE__":        "long int",
		"__WCHAR_TYPE__":          "int",
		"__INT64_TYPE__":          "long int",
		"__UINT64_TYPE__":         "long unsigned int",
		"__BYTE_ORDER__":          "__ORDER_LITTLE_ENDIAN__",
		"__ORDER_LITTLE_ENDIAN__": "1234",
		"__FLT_RADIX__":           "2",
		"__STDC_HOSTED__":         "1",
	}
	for name, want := range required {
		got, ok := byName[name]
		if !ok {
			t.Errorf("required macro %s missing", name)
			continue
		}
		if got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestPredefinedDefinesExcludeDynamic(t *testing.T) {
	defs := sysroot.PredefinedDefines()
	names := make(map[string]bool, len(defs))
	for _, d := range defs {
		name := d
		if i := strings.IndexByte(d, '='); i >= 0 {
			name = d[:i]
		}
		names[name] = true
	}
	excluded := []string{
		"__LINE__", "__FILE__", "__BASE_FILE__", "__INCLUDE_LEVEL__",
		"__DATE__", "__TIME__", "__TIMESTAMP__", "__COUNTER__",
		"__PIC__", "__pic__", "__PIE__", "__pie__",
		"__NO_INLINE__", "__OPTIMIZE__", "__VERSION__",
		"__INT64_C", "__UINT64_C",
	}
	for _, name := range excluded {
		if names[name] {
			t.Errorf("dynamic or non-deterministic macro %s must not be predefined", name)
		}
	}
}

func TestPredefinedDefinesDeterministicAndFresh(t *testing.T) {
	a := sysroot.PredefinedDefines()
	b := sysroot.PredefinedDefines()
	if !reflect.DeepEqual(a, b) {
		t.Fatal("PredefinedDefines is not deterministic")
	}
	if len(a) != len(b) || len(a) == 0 {
		t.Fatalf("unexpected define counts: %d and %d", len(a), len(b))
	}
	// Callers may mutate the slice they receive.
	a[0] = "MUTATED=1"
	c := sysroot.PredefinedDefines()
	if c[0] == "MUTATED=1" {
		t.Fatal("PredefinedDefines returned shared mutable storage")
	}
}
