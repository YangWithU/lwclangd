// Package synthrepo generates a deterministic synthetic C repository for
// indexing benchmarks. It depends only on the Go standard library and writes
// plain C sources, headers, generated headers, a few large source files, a
// recursive Makefile and a manifest.json file.
package synthrepo

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	// GeneratorName identifies the manifest format written by Generate.
	GeneratorName = "synthrepo-v1"
	// MinFiles is the smallest file count accepted by Generate.
	MinFiles = 16
)

// Options controls one corpus generation run.
type Options struct {
	OutDir string
	Files  int
	Seed   uint64
	Force  bool
}

// Manifest is the summary written to <OutDir>/manifest.json.
type Manifest struct {
	Generator string `json:"generator"`
	Seed      uint64 `json:"seed"`
	Files     int    `json:"files"`
	CFiles    int    `json:"c_files"`
	HFiles    int    `json:"h_files"`
	Bytes     int64  `json:"bytes"`
	Dirs      int    `json:"dirs"`
}

// Generate writes a deterministic synthetic C corpus to opts.OutDir and
// returns its manifest. Bytes counts every generated file except manifest.json
// itself (C/H files and the root Makefile).
func Generate(opts Options) (Manifest, error) {
	if opts.OutDir == "" {
		return Manifest{}, errors.New("out directory is required")
	}
	if opts.Files < MinFiles {
		return Manifest{}, fmt.Errorf("files must be at least %d", MinFiles)
	}
	if err := prepareOutDir(opts.OutDir, opts.Force); err != nil {
		return Manifest{}, err
	}

	p, err := buildPlan(opts.Files, opts.Seed)
	if err != nil {
		return Manifest{}, err
	}
	if err := createDirs(opts.OutDir, p); err != nil {
		return Manifest{}, err
	}

	var totalBytes int64
	var buf bytes.Buffer
	write := func(rel string) error {
		if err := writeCorpusFile(opts.OutDir, rel, buf.Bytes()); err != nil {
			return err
		}
		totalBytes += int64(buf.Len())
		return nil
	}

	renderRng := newRand(opts.Seed ^ 0xa5a5a5a5a5a5a5a5)
	for _, mod := range p.modules {
		for _, h := range mod.headers {
			renderHeader(h, &buf)
			if err := write(h.path); err != nil {
				return Manifest{}, err
			}
		}
		for _, src := range mod.sources {
			renderSource(src, &buf, renderRng)
			if err := write(src.path); err != nil {
				return Manifest{}, err
			}
		}
	}
	for _, h := range p.commonHeaders {
		renderHeader(h, &buf)
		if err := write(h.path); err != nil {
			return Manifest{}, err
		}
	}
	for _, h := range p.genHeaders {
		renderHeader(h, &buf)
		if err := write(h.path); err != nil {
			return Manifest{}, err
		}
	}
	for _, b := range p.bigs {
		renderBig(b, p.commonHeaders[0], p.genHeaders[0], &buf)
		if err := write(b.path); err != nil {
			return Manifest{}, err
		}
	}
	renderMakefile(p, &buf)
	if err := write("Makefile"); err != nil {
		return Manifest{}, err
	}

	m := Manifest{
		Generator: GeneratorName,
		Seed:      opts.Seed,
		Files:     p.counts.files,
		CFiles:    p.counts.cTotal,
		HFiles:    p.counts.hTotal,
		Bytes:     totalBytes,
		Dirs:      len(p.dirs),
	}
	if err := writeManifest(opts.OutDir, m); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

func prepareOutDir(outDir string, force bool) error {
	clean := filepath.Clean(outDir)
	if clean == "." || clean == ".." {
		return fmt.Errorf("invalid output directory %q", outDir)
	}
	abs, err := filepath.Abs(clean)
	if err != nil {
		return err
	}
	root := filepath.VolumeName(abs) + string(filepath.Separator)
	if abs == root {
		return fmt.Errorf("refusing to use filesystem root %q as output directory", outDir)
	}

	info, err := os.Stat(outDir)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("output path %q is not a directory", outDir)
		}
		entries, readErr := os.ReadDir(outDir)
		if readErr != nil {
			return readErr
		}
		if len(entries) > 0 {
			if !force {
				return fmt.Errorf("output directory %q is not empty (use --force to overwrite)", outDir)
			}
			if err := os.RemoveAll(outDir); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.MkdirAll(outDir, 0o755)
}

func createDirs(outDir string, p *plan) error {
	for _, d := range p.dirs {
		full := filepath.Join(outDir, filepath.FromSlash(d))
		if err := os.MkdirAll(full, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func writeCorpusFile(outDir, rel string, data []byte) error {
	full := filepath.Join(outDir, filepath.FromSlash(rel))
	return os.WriteFile(full, data, 0o644)
}

func writeManifest(outDir string, m Manifest) error {
	content := fmt.Sprintf(
		"{\"generator\":%q,\"seed\":%d,\"files\":%d,\"c_files\":%d,\"h_files\":%d,\"bytes\":%d,\"dirs\":%d}\n",
		m.Generator, m.Seed, m.Files, m.CFiles, m.HFiles, m.Bytes, m.Dirs,
	)
	return os.WriteFile(filepath.Join(outDir, "manifest.json"), []byte(content), 0o644)
}
