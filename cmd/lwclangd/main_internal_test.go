package main

import (
	"io"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"lwclangd/internal/app"
)

func TestParseArgsSubcommandFlagsAfter(t *testing.T) {
	args, err := parseArgs([]string{"serve", "--stdio", "--config", "lw.toml"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if args.subcommand != app.SubcommandServe || !args.stdio || args.configPath != "lw.toml" {
		t.Fatalf("parsed args = %+v", args)
	}
}

func TestParseArgsFlagsBeforeSubcommand(t *testing.T) {
	args, err := parseArgs([]string{"--stdio", "--config", "lw.toml", "serve"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if args.subcommand != app.SubcommandServe || !args.stdio || args.configPath != "lw.toml" {
		t.Fatalf("parsed args = %+v", args)
	}
}

func TestParseArgsInitFlagsAfter(t *testing.T) {
	args, err := parseArgs([]string{"init", "--print", "--force", "--config", "custom.toml"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if args.subcommand != app.SubcommandInit || !args.initPrint || !args.initForce || args.configPath != "custom.toml" {
		t.Fatalf("parsed args = %+v", args)
	}
}

func TestParseArgsRejectsExtraPositional(t *testing.T) {
	if _, err := parseArgs([]string{"serve", "--stdio", "extra"}, io.Discard); err == nil {
		t.Fatal("parseArgs accepted an extra positional argument")
	}
}

func TestParseArgsIndexObservabilityFlags(t *testing.T) {
	args, err := parseArgs([]string{"index", "--json", "--cpuprofile", "cpu.pprof", "--memprofile", "mem.pprof"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if args.subcommand != app.SubcommandIndex || !args.jsonOutput ||
		args.cpuProfile != "cpu.pprof" || args.memProfile != "mem.pprof" {
		t.Fatalf("parsed args = %+v", args)
	}
}

func TestParseArgsCacheList(t *testing.T) {
	args, err := parseArgs([]string{"cache", "list", "--config", "lw.toml"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if args.subcommand != app.SubcommandCache || args.cacheAction != "list" || args.configPath != "lw.toml" {
		t.Fatalf("parsed args = %+v", args)
	}
}

func TestParseArgsCachePruneFlags(t *testing.T) {
	args, err := parseArgs([]string{
		"cache", "prune", "--older-than", "30d", "--max-size", "512MB",
		"--all", "--dry-run", "--config", "lw.toml",
	}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if args.subcommand != app.SubcommandCache || args.cacheAction != "prune" {
		t.Fatalf("parsed args = %+v", args)
	}
	if !args.pruneOlderThanSet || args.pruneOlderThan != 30*24*time.Hour {
		t.Fatalf("older-than = %v set=%v", args.pruneOlderThan, args.pruneOlderThanSet)
	}
	if !args.pruneMaxSizeSet || args.pruneMaxSize != 512*1024*1024 {
		t.Fatalf("max-size = %v set=%v", args.pruneMaxSize, args.pruneMaxSizeSet)
	}
	if !args.pruneAll || !args.pruneDryRun || args.configPath != "lw.toml" {
		t.Fatalf("parsed args = %+v", args)
	}
}

func TestParseArgsCachePruneZeroAndFlagsBeforeSubcommand(t *testing.T) {
	args, err := parseArgs([]string{"--config", "lw.toml", "cache", "prune", "--older-than", "0", "--max-size", "0"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if !args.pruneOlderThanSet || args.pruneOlderThan != 0 {
		t.Fatalf("older-than = %v set=%v", args.pruneOlderThan, args.pruneOlderThanSet)
	}
	if !args.pruneMaxSizeSet || args.pruneMaxSize != 0 {
		t.Fatalf("max-size = %v set=%v", args.pruneMaxSize, args.pruneMaxSizeSet)
	}
}

func TestParseArgsCacheErrors(t *testing.T) {
	cases := [][]string{
		{"cache"},
		{"cache", "bogus"},
		{"cache", "list", "extra"},
		{"cache", "list", "--all"},
		{"cache", "prune", "--older-than", "abc"},
		{"cache", "prune", "--max-size", "1XB"},
	}
	for _, argv := range cases {
		if _, err := parseArgs(argv, io.Discard); err == nil {
			t.Errorf("parseArgs(%v) succeeded, want error", argv)
		}
	}
}

func TestParseArgsJobsIndexServe(t *testing.T) {
	indexArgs, err := parseArgs([]string{"index", "--json", "--jobs", "1"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs index: %v", err)
	}
	if !indexArgs.jobsSet || indexArgs.jobs != 1 || !indexArgs.jsonOutput {
		t.Fatalf("index args = %+v", indexArgs)
	}
	serveArgs, err := parseArgs([]string{"--jobs", "0", "serve", "--stdio"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs serve: %v", err)
	}
	if !serveArgs.jobsSet || serveArgs.jobs != 0 || serveArgs.subcommand != app.SubcommandServe {
		t.Fatalf("serve args = %+v", serveArgs)
	}
	defaultArgs, err := parseArgs([]string{"index"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs default: %v", err)
	}
	if defaultArgs.jobsSet {
		t.Fatalf("jobsSet = true without --jobs: %+v", defaultArgs)
	}
}

func TestParseArgsJobsRejectsInvalid(t *testing.T) {
	cases := [][]string{
		{"index", "--jobs=-1"},
		{"index", "--jobs", strconv.Itoa(runtime.NumCPU() + 1)},
		{"serve", "--stdio", "--jobs", strconv.Itoa(runtime.NumCPU() + 1)},
		{"init", "--jobs", "1"},
		{"cache", "list", "--jobs", "1"},
	}
	for _, argv := range cases {
		_, err := parseArgs(argv, io.Discard)
		if err == nil {
			t.Errorf("parseArgs(%v) succeeded, want error", argv)
			continue
		}
		if !strings.Contains(err.Error(), "jobs") {
			t.Errorf("parseArgs(%v) error = %q, want mention of jobs", argv, err)
		}
	}
}
