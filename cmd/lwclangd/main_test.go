package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// buildBinary compiles the lwclangd binary once per test run. Skips when the
// Go toolchain is unavailable (see D65: external tooling missing -> t.Skip).
func buildBinary(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not in PATH; skipping CLI smoke test")
	}
	bin := filepath.Join(t.TempDir(), "lwclangd")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/lwclangd")
	cmd.Dir = repoRoot(t)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}
	return bin
}

// repoRoot walks up from this package directory to find go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above test directory")
		}
		dir = parent
	}
}

func runBinary(t *testing.T, bin string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %v: %v", args, err)
	}
	go func() { done <- cmd.Wait() }()
	select {
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("command %v timed out", args)
	case err := <-done:
		code := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("wait %v: %v", args, err)
			}
		}
		return code, stdout.String(), stderr.String()
	}
	return 0, "", ""
}

func TestCLIVersion(t *testing.T) {
	bin := buildBinary(t)
	code, out, errOut := runBinary(t, bin, "version")
	if code != 0 {
		t.Fatalf("version exit = %d stderr=%q", code, errOut)
	}
	if out != "lwclangd 0.3.0\n" {
		t.Fatalf("version stdout = %q", out)
	}
}

func TestCLIServeRequiresStdio(t *testing.T) {
	bin := buildBinary(t)
	code, _, errOut := runBinary(t, bin)
	if code == 0 {
		t.Fatal("no-args run exited 0, want nonzero")
	}
	if !strings.Contains(errOut, "stdio") {
		t.Fatalf("stderr = %q, want mention of stdio", errOut)
	}
}

// Note: main.go currently prints --help usage to stderr, so the assertion
// accepts either stream carrying the usage text.
func TestCLIHelp(t *testing.T) {
	bin := buildBinary(t)
	code, out, errOut := runBinary(t, bin, "--help")
	if code != 0 {
		t.Fatalf("help exit = %d stderr=%q", code, errOut)
	}
	usage := out + errOut
	if !strings.Contains(usage, "Usage") || !strings.Contains(usage, "lwclangd") {
		t.Fatalf("help output = stdout %q stderr %q", out, errOut)
	}
}

func TestCLIUnknownSubcommand(t *testing.T) {
	bin := buildBinary(t)
	code, _, errOut := runBinary(t, bin, "bogus")
	if code != 2 {
		t.Fatalf("unknown subcommand exit = %d, want 2 (stderr=%q)", code, errOut)
	}
}

func TestCLIJobsOutOfRangeExit2(t *testing.T) {
	bin := buildBinary(t)
	code, _, errOut := runBinary(t, bin, "index", "--jobs", strconv.Itoa(runtime.NumCPU()+1))
	if code != 2 {
		t.Fatalf("invalid --jobs exit = %d, want 2 (stderr=%q)", code, errOut)
	}
	if !strings.Contains(errOut, "jobs") {
		t.Fatalf("stderr = %q, want mention of jobs", errOut)
	}
}
