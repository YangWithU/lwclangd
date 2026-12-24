package main

import (
	"io"
	"testing"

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
