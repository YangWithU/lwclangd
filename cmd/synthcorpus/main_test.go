package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunArgumentErrors(t *testing.T) {
	cases := [][]string{
		{},
		{"--files", "100"},
		{"--out", "", "--files", "100"},
		{"--out", "/tmp/unused", "--files", "0"},
		{"--out", "/tmp/unused", "--files", "100", "extra"},
		{"--out", "/tmp/unused", "--bogus"},
	}
	for _, argv := range cases {
		var stdout, stderr bytes.Buffer
		code := run(argv, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("run(%v) exit=%d, want 2 (stderr=%q)", argv, code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Fatalf("run(%v) wrote stdout on error: %q", argv, stdout.String())
		}
	}
}

func TestRunGeneratesCorpus(t *testing.T) {
	base := t.TempDir()
	out := filepath.Join(base, "corpus")
	var stdout, stderr bytes.Buffer
	code := run([]string{"--out", out, "--files", "20", "--seed", "3"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run exit=%d stderr=%q", code, stderr.String())
	}
	line := strings.TrimSpace(stdout.String())
	if !strings.HasPrefix(line, "files=20 c_files=") ||
		!strings.Contains(line, " h_files=") ||
		!strings.Contains(line, " bytes=") ||
		!strings.Contains(line, " dirs=") ||
		!strings.HasSuffix(line, " out="+out) {
		t.Fatalf("unexpected summary line: %q", line)
	}
	if _, err := os.Stat(filepath.Join(out, "manifest.json")); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "Makefile")); err != nil {
		t.Fatalf("Makefile missing: %v", err)
	}
}

func TestRunNonEmptyOutAndForce(t *testing.T) {
	base := t.TempDir()
	out := filepath.Join(base, "corpus")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	marker := filepath.Join(out, "old.txt")
	if err := os.WriteFile(marker, []byte("old"), 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"--out", out, "--files", "20", "--seed", "4"}, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected failure on non-empty out dir, stdout=%q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "not empty") {
		t.Fatalf("stderr missing not-empty message: %q", stderr.String())
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("marker vanished after rejected run: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"--out", out, "--files", "20", "--seed", "4", "--force"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run --force exit=%d stderr=%q", code, stderr.String())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker still exists after --force")
	}
	if _, err := os.Stat(filepath.Join(out, "manifest.json")); err != nil {
		t.Fatalf("manifest missing after --force: %v", err)
	}
}
