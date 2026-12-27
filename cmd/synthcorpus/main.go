package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"lwclangd/internal/synthrepo"
)

const usage = `synthcorpus - generate a deterministic synthetic C repository

Usage:
  synthcorpus --out DIR [--files N] [--seed SEED] [--force]

Flags:
  --out DIR     output directory (required; must not exist or be empty)
  --files N     total number of generated .c and .h files (default 30000)
  --seed SEED   deterministic PRNG seed (default 1)
  --force       clear a non-empty output directory before generating
  --help        print this help to stderr
`

type cliArgs struct {
	out   string
	files int
	seed  uint64
	force bool
}

func parseArgs(argv []string, stderr io.Writer) (cliArgs, error) {
	var out cliArgs
	fs := flag.NewFlagSet("synthcorpus", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprint(stderr, usage) }
	fs.StringVar(&out.out, "out", "", "output directory")
	fs.IntVar(&out.files, "files", 30000, "total number of generated .c and .h files")
	fs.Uint64Var(&out.seed, "seed", 1, "deterministic PRNG seed")
	fs.BoolVar(&out.force, "force", false, "clear a non-empty output directory first")
	if err := fs.Parse(argv); err != nil {
		return cliArgs{}, err
	}
	if fs.NArg() > 0 {
		return cliArgs{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if out.out == "" {
		return cliArgs{}, errors.New("--out is required")
	}
	if out.files < synthrepo.MinFiles {
		return cliArgs{}, fmt.Errorf("--files must be at least %d", synthrepo.MinFiles)
	}
	return out, nil
}

func run(argv []string, stdout, stderr io.Writer) int {
	args, err := parseArgs(argv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "synthcorpus: %v\n", err)
		return 2
	}
	manifest, err := synthrepo.Generate(synthrepo.Options{
		OutDir: args.out,
		Files:  args.files,
		Seed:   args.seed,
		Force:  args.force,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "synthcorpus: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "files=%d c_files=%d h_files=%d bytes=%d dirs=%d out=%s\n",
		manifest.Files, manifest.CFiles, manifest.HFiles, manifest.Bytes, manifest.Dirs, args.out)
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
