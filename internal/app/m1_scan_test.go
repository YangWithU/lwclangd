package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lwclangd/internal/config"
)

func TestRunRejectsInvalidJobsOverride(t *testing.T) {
	cases := []Args{
		{Subcommand: SubcommandIndex, Jobs: -1, JobsSet: true},
		{Subcommand: SubcommandIndex, Jobs: runtime.NumCPU() + 1, JobsSet: true},
		{Subcommand: SubcommandServe, Jobs: runtime.NumCPU() + 1, JobsSet: true},
		{Subcommand: SubcommandInit, Jobs: 1, JobsSet: true},
	}
	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		args.CWD = t.TempDir()
		args.Stdout = &stdout
		args.Stderr = &stderr
		code, err := Run(context.Background(), args)
		if code != 2 || err == nil {
			t.Errorf("Run(%+v) = code %d err %v, want code 2 and error", args, code, err)
		}
		if !strings.Contains(stderr.String(), "jobs") {
			t.Errorf("Run(%+v) stderr = %q, want mention of jobs", args, stderr.String())
		}
	}
}

func TestNewIndexEnvJobsOverrideAndLibraryMaxFilesWiring(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, "lib")
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.c"), []byte("int main;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.h", "b.h", "c.h"} {
		if err := os.WriteFile(filepath.Join(lib, name), []byte("int x;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cacheDir := filepath.Join(dir, ".lwcache")
	cfgText := "[index]\ncache_dir = \"" + filepath.ToSlash(cacheDir) + "\"\njobs = 1\nlibrary_max_files = 2\n" +
		"[[root]]\nname = \"lib\"\npath = \"" + filepath.ToSlash(lib) + "\"\nkind = \"library\"\nheaders_only = true\n"
	if err := os.WriteFile(filepath.Join(dir, ".lwclangd.toml"), []byte(cfgText), 0o644); err != nil {
		t.Fatal(err)
	}
	override := 0
	if runtime.NumCPU() > 1 {
		override = runtime.NumCPU() - 1
	}
	var stderr bytes.Buffer
	env, err := newIndexEnv(context.Background(), Args{
		CWD:     dir,
		Jobs:    override,
		JobsSet: true,
		Stderr:  &stderr,
		Stdout:  &bytes.Buffer{},
	})
	if err != nil {
		t.Fatalf("newIndexEnv: %v (stderr=%s)", err, stderr.String())
	}
	t.Cleanup(env.close)
	if env.cfg.Index.Jobs != override {
		t.Fatalf("cfg.Index.Jobs = %d, want override %d", env.cfg.Index.Jobs, override)
	}
	if got, want := env.cfg.Index.EffectiveJobs(), config.EffectiveJobs(override, runtime.NumCPU()); got != want {
		t.Fatalf("EffectiveJobs = %d, want %d", got, want)
	}
	if err := env.ws.Scan(context.Background()); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	st := env.ws.Status()
	if len(st.ScanLimitHits) != 1 || st.ScanLimitHits[0].Limit != 2 {
		t.Fatalf("ScanLimitHits = %+v, want one hit with limit 2", st.ScanLimitHits)
	}
}
