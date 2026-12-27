package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// sample is one function definition location selected from the corpus. Line
// is zero-based; Char is the UTF-16 code unit offset within that line.
type sample struct {
	Path string
	Name string
	Line int
	Char int
}

// requestKind is one of the LSP navigation requests issued by query/soak.
type requestKind int

const (
	kindDefinition requestKind = iota
	kindHover
	kindReferences
	kindWorkspaceSymbol
)

func methodForKind(kind requestKind) string {
	switch kind {
	case kindDefinition:
		return "textDocument/definition"
	case kindHover:
		return "textDocument/hover"
	case kindReferences:
		return "textDocument/references"
	case kindWorkspaceSymbol:
		return "workspace/symbol"
	default:
		return ""
	}
}

// queryKinds is the 60/20/20 mix: three definition, one hover and one
// workspace/symbol request per five requests.
var queryKinds = []requestKind{
	kindDefinition, kindDefinition, kindDefinition, kindHover, kindWorkspaceSymbol,
}

// soakKinds rotates through definition, hover, references and workspace/symbol.
var soakKinds = []requestKind{
	kindDefinition, kindHover, kindReferences, kindWorkspaceSymbol,
}

// The two function definition regexes share the same prefix: optional
// storage/qualifier keywords, one or more return type tokens (including
// pointer stars), optional pointer stars, then the function name and a
// parameter list. A definition either opens its body on the same line
// (funcDefBraceRe) or on the next non-empty line starting with "{" (K&R
// style, matched by funcDefLineRe). Lines without a return type, calls ending
// in ";", and control statements do not match.
const funcDefPrefix = `^[ \t]*(?:(?:static|inline|extern|const|volatile|unsigned|signed|struct|union|enum|register|__inline__|__inline)[ \t]+)*(?:[A-Za-z_][A-Za-z0-9_]*[ \t\*]+)+(?:[ \t]*\*[ \t]*)*([A-Za-z_][A-Za-z0-9_]*)[ \t]*\([^;{}]*\)[ \t]*`

var (
	funcDefBraceRe = regexp.MustCompile(funcDefPrefix + `\{`)
	funcDefLineRe  = regexp.MustCompile(funcDefPrefix + `$`)
)

var reservedFuncNames = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true,
	"return": true, "sizeof": true, "do": true, "else": true,
}

// utf16Column converts a byte offset within line to a UTF-16 code unit offset.
func utf16Column(line string, byteOffset int) int {
	if byteOffset < 0 {
		byteOffset = 0
	}
	if byteOffset > len(line) {
		byteOffset = len(line)
	}
	units := 0
	for _, r := range line[:byteOffset] {
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
	}
	return units
}

// extractSamples scans one .c file's text for function definitions.
func extractSamples(path string, data []byte) []sample {
	lines := strings.Split(string(data), "\n")
	var samples []sample
	for i, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		m := funcDefBraceRe.FindStringSubmatchIndex(line)
		if m == nil {
			m = funcDefLineRe.FindStringSubmatchIndex(line)
			if m == nil || !nextLineOpensBrace(lines, i) {
				continue
			}
		}
		nameStart, nameEnd := m[2], m[3]
		if nameStart < 0 || nameEnd <= nameStart {
			continue
		}
		name := line[nameStart:nameEnd]
		if reservedFuncNames[name] {
			continue
		}
		samples = append(samples, sample{
			Path: path,
			Name: name,
			Line: i,
			Char: utf16Column(line, nameStart),
		})
	}
	return samples
}

func nextLineOpensBrace(lines []string, i int) bool {
	for j := i + 1; j < len(lines); j++ {
		trimmed := strings.TrimSpace(strings.TrimSuffix(lines[j], "\r"))
		if trimmed == "" {
			continue
		}
		return strings.HasPrefix(trimmed, "{")
	}
	return false
}

// collectSamples walks corpus in sorted path order over .c files and returns
// up to limit samples. The selection is deterministic for the same corpus.
func collectSamples(corpus string, limit int) ([]sample, error) {
	if limit < 1 {
		limit = 1
	}
	var files []string
	err := filepath.WalkDir(corpus, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".c") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk corpus: %w", err)
	}
	sort.Strings(files)
	var samples []sample
	for _, path := range files {
		if len(samples) >= limit {
			break
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		samples = append(samples, extractSamples(path, data)...)
	}
	if len(samples) > limit {
		samples = samples[:limit]
	}
	if len(samples) == 0 {
		return nil, fmt.Errorf("no function definition samples found under %s", corpus)
	}
	return samples, nil
}

// fileURI converts a filesystem path to a file:// URI.
func fileURI(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

// isEmptyResult reports whether a successful LSP result is null, an empty
// array, or an empty object.
func isEmptyResult(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	switch x := value.(type) {
	case nil:
		return true
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	default:
		return false
	}
}

func requestParams(kind requestKind, s sample) map[string]any {
	if kind == kindWorkspaceSymbol {
		return map[string]any{"query": s.Name}
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": fileURI(s.Path)},
		"position":     map[string]any{"line": s.Line, "character": s.Char},
	}
	if kind == kindReferences {
		params["context"] = map[string]any{"includeDeclaration": true}
	}
	return params
}

// executeQueryRequest issues one navigation request. For hover it sends
// textDocument/didOpen once per file using the real file text before the
// request.
func executeQueryRequest(ctx context.Context, c *lspClient, kind requestKind, s sample, opened map[string]bool) (bool, error) {
	if kind == kindHover && !opened[s.Path] {
		data, err := os.ReadFile(s.Path)
		if err != nil {
			return false, fmt.Errorf("read %s for didOpen: %w", s.Path, err)
		}
		params := map[string]any{
			"textDocument": map[string]any{
				"uri":        fileURI(s.Path),
				"languageId": "c",
				"version":    1,
				"text":       string(data),
			},
		}
		if err := c.notify("textDocument/didOpen", params); err != nil {
			return false, fmt.Errorf("didOpen: %w", err)
		}
		opened[s.Path] = true
	}
	raw, err := c.request(ctx, methodForKind(kind), requestParams(kind, s))
	if err != nil {
		return false, err
	}
	return isEmptyResult(raw), nil
}

// runQuery implements the query mode: warm serve, wait for indexSummary, send
// --requests serial navigation requests and record latencies.
func runQuery(ctx context.Context, opts options, stdout, stderr io.Writer) error {
	if err := checkPlatform(); err != nil {
		return err
	}
	corpus, err := resolveCorpus(opts.corpus)
	if err != nil {
		return err
	}
	cacheRoot, err := filepath.Abs(opts.cacheRoot)
	if err != nil {
		return err
	}
	opts.corpus = corpus
	opts.cacheRoot = cacheRoot
	samples, err := collectSamples(corpus, opts.requests)
	if err != nil {
		return err
	}

	started := time.Now()
	queryCtx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()
	c, err := startServe(queryCtx, opts, nil)
	if err != nil {
		return err
	}
	defer c.forceKill()
	pid := c.cmd.Process.Pid

	rssBefore := int64(0)
	if st, err := readProcStatus(pid); err == nil {
		rssBefore = st.RSSKB
	}
	opened := make(map[string]bool)
	latencies := make([]float64, 0, opts.requests)
	emptyResults := 0
	errCount := 0
	for i := 0; i < opts.requests; i++ {
		if err := queryCtx.Err(); err != nil {
			return fmt.Errorf("query timed out after %s: %w", opts.timeout, err)
		}
		s := samples[i%len(samples)]
		kind := queryKinds[i%len(queryKinds)]
		reqCtx, reqCancel := context.WithTimeout(queryCtx, 10*time.Second)
		start := time.Now()
		empty, reqErr := executeQueryRequest(reqCtx, c, kind, s, opened)
		latencyMS := time.Since(start).Seconds() * 1000
		reqCancel()
		latencies = append(latencies, latencyMS)
		if reqErr != nil {
			errCount++
			_, _ = fmt.Fprintf(stderr, "lwbench: query %d/%d %s failed: %v\n", i+1, opts.requests, methodForKind(kind), reqErr)
			continue
		}
		if empty {
			emptyResults++
		}
	}
	rssAfter := int64(0)
	if st, err := readProcStatus(pid); err == nil {
		rssAfter = st.RSSKB
	}
	c.shutdown(5 * time.Second)

	stats := computeLatencyStats(latencies)
	summary := map[string]any{
		"requests":      opts.requests,
		"latency_ms":    map[string]any{"p50": stats.P50, "p95": stats.P95, "max": stats.Max, "mean": stats.Mean},
		"empty_results": emptyResults,
		"errors":        errCount,
		"rss_before_kb": rssBefore,
		"rss_after_kb":  rssAfter,
	}
	// runs carries the per-request latencies in milliseconds under the
	// stable field name "latencies_ms".
	runs := []map[string]any{{
		"run":          1,
		"latencies_ms": latencies,
	}}
	rep, err := buildReport(opts, "query", started, runs, summary)
	if err != nil {
		return err
	}
	if err := writeReport(opts.out, rep); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "report=%s\n", opts.out)
	return nil
}
