package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"lwclangd/internal/app"
	"lwclangd/internal/cache"
)

const usage = `lwclangd - lightweight C/C++ language server

Usage:
  lwclangd serve --stdio [--config PATH] [--jobs N]
  lwclangd index [--config PATH] [--json] [--jobs N] [--cpuprofile FILE] [--memprofile FILE]
  lwclangd init [--config PATH] [--force] [--print]
  lwclangd cache list [--config PATH]
  lwclangd cache prune [--older-than DUR] [--max-size SIZE] [--all] [--dry-run] [--config PATH]
  lwclangd version
  lwclangd --help

Flags:
  --config PATH   path to .lwclangd.toml (default: ./.lwclangd.toml if present)
  --stdio         use stdin/stdout for JSON-RPC (required by serve)
  --json          index: print a single JSON summary object to stdout
  --jobs N        index/serve: parse/extract workers; overrides [index] jobs (0 = auto)
  --cpuprofile FILE  index: write a CPU profile to FILE
  --memprofile FILE  index: write a heap profile to FILE
  --force         init: overwrite an existing config file
  --print         init: print the generated config instead of writing it
  --older-than DUR  cache prune: remove caches older than DUR (e.g. 30d, 12h, 0)
  --max-size SIZE   cache prune: cap workspace cache size (e.g. 2GB, 512MB, 0)
  --all             cache prune: remove all unused workspace caches
  --dry-run         cache prune: print actions without deleting
  --help          print this help to stderr
`

type cliArgs struct {
	subcommand        app.Subcommand
	configPath        string
	stdio             bool
	initForce         bool
	initPrint         bool
	cacheAction       string
	pruneOlderThan    time.Duration
	pruneOlderThanSet bool
	pruneMaxSize      int64
	pruneMaxSizeSet   bool
	pruneAll          bool
	pruneDryRun       bool
	jsonOutput        bool
	jobs              int
	jobsSet           bool
	cpuProfile        string
	memProfile        string
	help              bool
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
	var olderThanRaw, maxSizeRaw string
	fs.StringVar(&olderThanRaw, "older-than", "", "cache prune: remove caches older than DUR")
	fs.StringVar(&maxSizeRaw, "max-size", "", "cache prune: cap workspace cache size")
	fs.BoolVar(&out.pruneAll, "all", false, "cache prune: remove all unused workspace caches")
	fs.BoolVar(&out.pruneDryRun, "dry-run", false, "cache prune: print actions without deleting")
	fs.BoolVar(&out.jsonOutput, "json", false, "index: print a single JSON summary object to stdout")
	fs.IntVar(&out.jobs, "jobs", 0, "index/serve: parse/extract workers; overrides [index] jobs")
	fs.StringVar(&out.cpuProfile, "cpuprofile", "", "index: write a CPU profile to FILE")
	fs.StringVar(&out.memProfile, "memprofile", "", "index: write a heap profile to FILE")
	fs.BoolVar(&out.help, "help", false, "print usage")
	var positional []string
	remaining := argv
	for len(remaining) > 0 {
		if err := fs.Parse(remaining); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return cliArgs{help: true}, nil
			}
			return cliArgs{}, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		remaining = rest[1:]
	}
	if out.help {
		return cliArgs{help: true}, nil
	}
	if len(positional) == 0 {
		return cliArgs{}, errors.New("missing subcommand (serve, index, init, version, cache)")
	}
	subcommand := positional[0]
	rest := positional[1:]
	out.subcommand = app.Subcommand(subcommand)
	switch out.subcommand {
	case app.SubcommandServe:
		if len(rest) > 0 {
			return cliArgs{}, fmt.Errorf("unexpected argument %q", rest[0])
		}
		if !out.stdio {
			return cliArgs{}, errors.New("serve requires --stdio")
		}
	case app.SubcommandIndex, app.SubcommandInit, app.SubcommandVersion:
		if len(rest) > 0 {
			return cliArgs{}, fmt.Errorf("unexpected argument %q", rest[0])
		}
	case app.SubcommandCache:
		if len(rest) == 0 {
			return cliArgs{}, errors.New("cache requires an action (list, prune)")
		}
		if len(rest) > 1 {
			return cliArgs{}, fmt.Errorf("unexpected argument %q", rest[1])
		}
		action := rest[0]
		switch action {
		case "list":
			if flagWasSet(fs, "older-than") || flagWasSet(fs, "max-size") ||
				flagWasSet(fs, "all") || flagWasSet(fs, "dry-run") {
				return cliArgs{}, errors.New("cache list does not accept prune flags")
			}
		case "prune":
			if flagWasSet(fs, "older-than") {
				d, err := cache.ParseDuration(olderThanRaw)
				if err != nil {
					return cliArgs{}, fmt.Errorf("--older-than: %w", err)
				}
				out.pruneOlderThan = d
				out.pruneOlderThanSet = true
			}
			if flagWasSet(fs, "max-size") {
				n, err := cache.ParseSize(maxSizeRaw)
				if err != nil {
					return cliArgs{}, fmt.Errorf("--max-size: %w", err)
				}
				out.pruneMaxSize = n
				out.pruneMaxSizeSet = true
			}
		default:
			return cliArgs{}, fmt.Errorf("unknown cache action %q (want list or prune)", action)
		}
		out.cacheAction = action
	default:
		return cliArgs{}, fmt.Errorf("unknown subcommand %q", out.subcommand)
	}
	if flagWasSet(fs, "jobs") {
		if out.subcommand != app.SubcommandServe && out.subcommand != app.SubcommandIndex {
			return cliArgs{}, errors.New("--jobs is only supported by index and serve")
		}
		if out.jobs < 0 || out.jobs > runtime.NumCPU() {
			return cliArgs{}, fmt.Errorf("--jobs: must be in 0..%d, got %d", runtime.NumCPU(), out.jobs)
		}
		out.jobsSet = true
	}
	return out, nil
}

func flagWasSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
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
		Subcommand:        parsed.subcommand,
		ConfigPath:        parsed.configPath,
		Stdio:             parsed.stdio,
		InitForce:         parsed.initForce,
		InitPrint:         parsed.initPrint,
		CacheAction:       parsed.cacheAction,
		PruneOlderThan:    parsed.pruneOlderThan,
		PruneOlderThanSet: parsed.pruneOlderThanSet,
		PruneMaxSize:      parsed.pruneMaxSize,
		PruneMaxSizeSet:   parsed.pruneMaxSizeSet,
		PruneAll:          parsed.pruneAll,
		PruneDryRun:       parsed.pruneDryRun,
		JSONOutput:        parsed.jsonOutput,
		Jobs:              parsed.jobs,
		JobsSet:           parsed.jobsSet,
		CPUProfile:        parsed.cpuProfile,
		MemProfile:        parsed.memProfile,
		Stdin:             stdin,
		Stdout:            stdout,
		Stderr:            stderr,
	})
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "lwclangd:", err)
	}
	return code
}
