package workspace

import (
	"runtime"
	"testing"

	"lwclangd/internal/model"
)

func TestPathKeyNormalization(t *testing.T) {
	// POSIX-style paths fold case only on Windows hosts (D27/D52).
	wantPOSIX := "/A/B"
	if runtime.GOOS == "windows" {
		wantPOSIX = "/a/b"
	}
	cases := []struct {
		in   string
		want string
	}{
		{"/a/b/../c", "/a/c"},
		{`C:\Proj\Foo.C`, "c:/proj/foo.c"},
		{`\\server\Share\A.h`, "//server/share/a.h"},
		{"/A/B", wantPOSIX},
	}
	for _, tc := range cases {
		if got := PathKey(tc.in); got != tc.want {
			t.Errorf("PathKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFileIDUsesNormalizedPathKey(t *testing.T) {
	a := fileIDForPath(`C:\Proj\Foo.C`)
	b := fileIDForPath("c:/proj/foo.c")
	if a == 0 {
		t.Fatal("zero FileID")
	}
	if a != b {
		t.Fatalf("FileID differs for equivalent Windows paths: %d != %d", a, b)
	}
	if a != model.ComputeFileID("c:/proj/foo.c") {
		t.Fatalf("FileID is not ComputeFileID(PathKey)")
	}
}

func TestExtensionClass(t *testing.T) {
	cases := []struct {
		name     string
		extra    []string
		isHeader bool
		ok       bool
	}{
		{"a.c", nil, false, true},
		{"a.CPP", nil, false, true},
		{"a.h", nil, true, true},
		{"a.hpp", nil, true, true},
		{"a.cppm", nil, true, true},
		{"a.hh", nil, false, false},
		{"a.txt", nil, false, false},
		{"a.inc", []string{".inc"}, false, true},
		{"b.inc", nil, false, false},
	}
	for _, tc := range cases {
		_, isHeader, ok := extensionClass(tc.name, tc.extra)
		if isHeader != tc.isHeader || ok != tc.ok {
			t.Errorf("extensionClass(%q, %v) = (header=%v, ok=%v), want (%v, %v)", tc.name, tc.extra, isHeader, ok, tc.isHeader, tc.ok)
		}
	}
}

func TestExcludeMatcher(t *testing.T) {
	m := newExcludeMatcher(testConfig(t.TempDir()))
	cases := []struct {
		rel  string
		want bool
	}{
		{"build", true},
		{"build/x.c", true},
		{"a/build/x.c", false},
		{"generated/x.h", true},
		{"a/generated/b/x.h", true},
		{".git/config", true},
		{"src/a.c", false},
	}
	for _, tc := range cases {
		if got := m.matches(tc.rel); got != tc.want {
			t.Errorf("matches(%q) = %v, want %v", tc.rel, got, tc.want)
		}
	}
}
