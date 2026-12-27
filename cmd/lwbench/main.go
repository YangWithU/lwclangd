package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const usage = `lwbench - benchmark tool for lwclangd

Usage:
  lwbench cold  --corpus DIR [--cache-root DIR] [common flags]
  lwbench warm  --corpus DIR --cache-root DIR [common flags]
  lwbench query --corpus DIR --cache-root DIR [--requests N] [common flags]
  lwbench soak  --corpus DIR --cache-root DIR [--duration D] [--interval D] [--qps N] [--heap-profile FILE] [common flags]
  lwbench compare BASE.json NEW.json
  lwbench --help

Common flags:
  --lwclangd PATH        lwclangd binary (default: found via PATH)
  --corpus DIR           workspace directory (required)
  --cache-root DIR       child XDG_CACHE_HOME (required except cold; cold may omit)
  --corpus-manifest FILE optional corpus manifest JSON embedded in the report
  --cpus LIST            taskset CPU list, e.g. 0-3
  --gomaxprocs N         child GOMAXPROCS (default: CPU count of --cpus)
  --label TEXT           report label
  --out FILE             report path (default: bench-results/<mode>-<UTC>.json)
  --timeout DUR          subcommand timeout (default: 30m)
  --repeat N             number of index runs for cold/warm (default: 1)

Mode flags:
  query --requests N     number of requests (default: 100)
  soak  --duration D     soak duration (default: 1h)
  soak  --interval D     RSS sampling interval (default: 15s)
  soak  --qps N          request rate limit (default: 5)
  soak  --heap-profile F write a heap profile at the end
`

type options struct {
	cmd            string
	lwclangd       string
	corpus         string
	cacheRoot      string
	corpusManifest string
	cpus           string
	gomaxprocs     int
	label          string
	out            string
	timeout        time.Duration
	repeat         int

	requests    int
	duration    time.Duration
	interval    time.Duration
	qps         float64
	heapProfile string

	compareBase string
	compareNew  string
}

func parseArgs(argv []string, stderr io.Writer) (options, error) {
	if len(argv) == 0 {
		return options{}, errors.New("missing subcommand (cold, warm, query, soak, compare)")
	}
	cmd := argv[0]
	switch cmd {
	case "cold", "warm", "query", "soak", "compare":
	default:
		return options{}, fmt.Errorf("unknown subcommand %q", cmd)
	}
	if cmd == "compare" {
		if len(argv) == 2 && (argv[1] == "-h" || argv[1] == "--help") {
			return options{}, flag.ErrHelp
		}
		if len(argv) != 3 {
			return options{}, errors.New("usage: lwbench compare BASE.json NEW.json")
		}
		return options{cmd: cmd, compareBase: argv[1], compareNew: argv[2]}, nil
	}

	opts := options{
		cmd:        cmd,
		lwclangd:   "lwclangd",
		timeout:    30 * time.Minute,
		repeat:     1,
		gomaxprocs: -1,
		requests:   100,
		duration:   time.Hour,
		interval:   15 * time.Second,
		qps:        5,
	}
	fs := flag.NewFlagSet("lwbench "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprint(stderr, usage) }
	fs.StringVar(&opts.lwclangd, "lwclangd", opts.lwclangd, "lwclangd binary path")
	fs.StringVar(&opts.corpus, "corpus", "", "workspace directory")
	fs.StringVar(&opts.cacheRoot, "cache-root", "", "child XDG_CACHE_HOME")
	fs.StringVar(&opts.corpusManifest, "corpus-manifest", "", "corpus manifest JSON path")
	fs.StringVar(&opts.cpus, "cpus", "", "taskset CPU list")
	fs.IntVar(&opts.gomaxprocs, "gomaxprocs", opts.gomaxprocs, "child GOMAXPROCS")
	fs.StringVar(&opts.label, "label", "", "report label")
	fs.StringVar(&opts.out, "out", "", "report output path")
	fs.DurationVar(&opts.timeout, "timeout", opts.timeout, "subcommand timeout")
	fs.IntVar(&opts.repeat, "repeat", opts.repeat, "number of index runs")
	switch cmd {
	case "query":
		fs.IntVar(&opts.requests, "requests", opts.requests, "number of requests")
	case "soak":
		fs.DurationVar(&opts.duration, "duration", opts.duration, "soak duration")
		fs.DurationVar(&opts.interval, "interval", opts.interval, "RSS sampling interval")
		fs.Float64Var(&opts.qps, "qps", opts.qps, "request rate limit")
		fs.StringVar(&opts.heapProfile, "heap-profile", "", "heap profile output path")
	}
	if err := fs.Parse(argv[1:]); err != nil {
		return options{}, err
	}
	if fs.NArg() > 0 {
		return options{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if strings.TrimSpace(opts.corpus) == "" {
		return options{}, errors.New("--corpus is required")
	}
	if cmd != "cold" && strings.TrimSpace(opts.cacheRoot) == "" {
		return options{}, fmt.Errorf("--cache-root is required for %s", cmd)
	}
	if opts.timeout <= 0 {
		return options{}, errors.New("--timeout must be positive")
	}
	if opts.repeat < 1 {
		return options{}, errors.New("--repeat must be at least 1")
	}
	if opts.cpus != "" {
		if _, err := parseCPUCount(opts.cpus); err != nil {
			return options{}, fmt.Errorf("--cpus: %w", err)
		}
	}
	if opts.gomaxprocs == -1 {
		if opts.cpus != "" {
			n, err := parseCPUCount(opts.cpus)
			if err != nil {
				return options{}, fmt.Errorf("--cpus: %w", err)
			}
			opts.gomaxprocs = n
		} else {
			opts.gomaxprocs = 0
		}
	} else if opts.gomaxprocs <= 0 {
		return options{}, errors.New("--gomaxprocs must be positive")
	}
	switch cmd {
	case "query":
		if opts.requests < 1 {
			return options{}, errors.New("--requests must be at least 1")
		}
	case "soak":
		if opts.duration <= 0 {
			return options{}, errors.New("--duration must be positive")
		}
		if opts.interval <= 0 {
			return options{}, errors.New("--interval must be positive")
		}
		if opts.qps <= 0 {
			return options{}, errors.New("--qps must be positive")
		}
	}
	if opts.out == "" {
		opts.out = defaultOutPath(cmd, time.Now())
	}
	if strings.ContainsAny(opts.lwclangd, `/\`) && !filepath.IsAbs(opts.lwclangd) {
		if abs, err := filepath.Abs(opts.lwclangd); err == nil {
			opts.lwclangd = abs
		}
	}
	return opts, nil
}

func run(argv []string, stdout, stderr io.Writer) int {
	opts, err := parseArgs(argv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "lwbench: %v\n", err)
		return 2
	}
	ctx := context.Background()
	switch opts.cmd {
	case "cold", "warm":
		err = runIndex(ctx, opts, stdout, stderr)
	case "query":
		err = runQuery(ctx, opts, stdout, stderr)
	case "soak":
		err = runSoak(ctx, opts, stdout, stderr)
	case "compare":
		err = compareReports(opts.compareBase, opts.compareNew, stdout)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "lwbench: %v\n", err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
