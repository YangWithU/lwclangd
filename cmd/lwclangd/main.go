package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"lwclangd/internal/app"
)

const usage = `lwclangd - lightweight C/C++ language server

Usage:
  lwclangd serve --stdio [--config PATH]
  lwclangd index [--config PATH]
  lwclangd version
  lwclangd --help

Flags:
  --config PATH   path to .lwclangd.toml (default: ./.lwclangd.toml if present)
  --stdio         use stdin/stdout for JSON-RPC (required by serve)
  --help          print this help to stderr
`

type cliArgs struct {
	subcommand app.Subcommand
	configPath string
	stdio      bool
	help       bool
}

func parseArgs(argv []string, stderr io.Writer) (cliArgs, error) {
	var out cliArgs
	fs := flag.NewFlagSet("lwclangd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprint(stderr, usage) }
	fs.StringVar(&out.configPath, "config", "", "path to .lwclangd.toml")
	fs.BoolVar(&out.stdio, "stdio", false, "use stdin/stdout for JSON-RPC")
	fs.BoolVar(&out.help, "help", false, "print usage")
	if err := fs.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cliArgs{help: true}, nil
		}
		return cliArgs{}, err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		if out.help {
			return cliArgs{help: true}, nil
		}
		return cliArgs{}, errors.New("missing subcommand (serve, index, version)")
	}
	out.subcommand = app.Subcommand(rest[0])
	if len(rest) > 1 {
		return cliArgs{}, fmt.Errorf("unexpected argument %q", rest[1])
	}
	switch out.subcommand {
	case app.SubcommandServe:
		if !out.stdio {
			return cliArgs{}, errors.New("serve requires --stdio")
		}
	case app.SubcommandIndex, app.SubcommandVersion:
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
		Stdin:      stdin,
		Stdout:     stdout,
		Stderr:     stderr,
	})
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "lwclangd:", err)
	}
	return code
}
