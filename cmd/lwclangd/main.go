package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"lwclangd/internal/app"
)

const usage = `lwclangd - lightweight C/C++ language server

Usage:
  lwclangd serve --stdio [--config PATH]
  lwclangd index [--config PATH]
  lwclangd init [--config PATH] [--force] [--print]
  lwclangd version
  lwclangd --help

Flags:
  --config PATH   path to .lwclangd.toml (default: ./.lwclangd.toml if present)
  --stdio         use stdin/stdout for JSON-RPC (required by serve)
  --force         init: overwrite an existing config file
  --print         init: print the generated config instead of writing it
  --help          print this help to stderr
`

type cliArgs struct {
	subcommand app.Subcommand
	configPath string
	stdio      bool
	initForce  bool
	initPrint  bool
	help       bool
}

func parseArgs(argv []string, stderr io.Writer) (cliArgs, error) {
	var out cliArgs
	fs := flag.NewFlagSet("lwclangd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprint(stderr, usage) }
	fs.StringVar(&out.configPath, "config", "", "path to .lwclangd.toml")
	fs.BoolVar(&out.stdio, "stdio", false, "use stdin/stdout for JSON-RPC")
	fs.BoolVar(&out.initForce, "force", false, "init: overwrite an existing config file")
	fs.BoolVar(&out.initPrint, "print", false, "init: print the generated config instead of writing it")
	fs.BoolVar(&out.help, "help", false, "print usage")
	subcommand := ""
	parseArgv := argv
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		subcommand = argv[0]
		parseArgv = argv[1:]
	}
	if err := fs.Parse(parseArgv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cliArgs{help: true}, nil
		}
		return cliArgs{}, err
	}
	rest := fs.Args()
	if subcommand == "" {
		if len(rest) == 0 {
			if out.help {
				return cliArgs{help: true}, nil
			}
			return cliArgs{}, errors.New("missing subcommand (serve, index, init, version)")
		}
		subcommand = rest[0]
		rest = rest[1:]
	}
	if len(rest) > 0 {
		return cliArgs{}, fmt.Errorf("unexpected argument %q", rest[0])
	}
	out.subcommand = app.Subcommand(subcommand)
	switch out.subcommand {
	case app.SubcommandServe:
		if !out.stdio {
			return cliArgs{}, errors.New("serve requires --stdio")
		}
	case app.SubcommandIndex, app.SubcommandInit, app.SubcommandVersion:
	default:
		return cliArgs{}, fmt.Errorf("unknown subcommand %q", out.subcommand)
	}
	return out, nil
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	parsed, err := parseArgs(argv, stderr)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "lwclangd:", err)
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	if parsed.help {
		_, _ = fmt.Fprint(stderr, usage)
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	code, err := app.Run(ctx, app.Args{
		Subcommand: parsed.subcommand,
		ConfigPath: parsed.configPath,
		Stdio:      parsed.stdio,
		InitForce:  parsed.initForce,
		InitPrint:  parsed.initPrint,
		Stdin:      stdin,
		Stdout:     stdout,
		Stderr:     stderr,
	})
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "lwclangd:", err)
	}
	return code
}
