package parsetest

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"lwclangd/internal/parse"
)

// KnownDifference is one allowlisted incremental-vs-fresh divergence.
type KnownDifference struct {
	Language  string `json:"language"`
	EditClass string `json:"edit_class"`
	Signature string `json:"signature"`
	Reason    string `json:"reason"`
}

// IncrementalAllowlist stores known incremental-vs-fresh differences. Every
// entry must match a real divergence; stale entries fail the suite.
type IncrementalAllowlist struct {
	Version int               `json:"version"`
	Entries []KnownDifference `json:"entries"`
	used    []bool
}

// NewIncrementalAllowlist constructs an allowlist from in-memory entries.
func NewIncrementalAllowlist(entries []KnownDifference) *IncrementalAllowlist {
	al := &IncrementalAllowlist{Version: 1, Entries: entries, used: make([]bool, len(entries))}
	return al
}

// LoadIncrementalAllowlist reads and validates an allowlist JSON file.
func LoadIncrementalAllowlist(path string) (*IncrementalAllowlist, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("parse allowlist: %w", err)
	}
	var al IncrementalAllowlist
	if err := json.Unmarshal(data, &al); err != nil {
		return nil, fmt.Errorf("parse allowlist %s: %w", path, err)
	}
	if al.Version != 1 {
		return nil, fmt.Errorf("parse allowlist %s: unsupported version %d", path, al.Version)
	}
	seen := make(map[string]bool, len(al.Entries))
	for i, e := range al.Entries {
		if e.Language == "" || e.EditClass == "" || e.Signature == "" || e.Reason == "" {
			return nil, fmt.Errorf("parse allowlist %s: entry %d is missing required fields", path, i)
		}
		key := e.Language + "|" + e.EditClass + "|" + e.Signature
		if seen[key] {
			return nil, fmt.Errorf("parse allowlist %s: duplicate entry %q", path, key)
		}
		seen[key] = true
	}
	al.used = make([]bool, len(al.Entries))
	return &al, nil
}

// DifferenceSignature returns a stable signature for the first divergence
// between got and want in the form "<diverging-node-kind>:<category>".
func DifferenceSignature(lang, editClass string, got, want parse.Node) string {
	_ = lang
	_ = editClass
	diff := FirstDifference(got, want)
	if diff == "" {
		return "match:match"
	}
	kind := "root"
	category := firstWord(diff)
	if pathPart, detail, ok := strings.Cut(diff, ": "); ok {
		kind = pathKind(pathPart)
		category = firstWord(detail)
	}
	return kind + ":" + category
}

func pathKind(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		path = path[i+1:]
	}
	if i := strings.IndexByte(path, '['); i >= 0 {
		path = path[:i]
	}
	if path == "" {
		return "root"
	}
	return path
}

func firstWord(s string) string {
	if i := strings.IndexByte(s, ' '); i >= 0 {
		return s[:i]
	}
	if s == "" {
		return "match"
	}
	return s
}

// Allow marks a matching entry as used and reports whether the divergence is
// allowlisted.
func (a *IncrementalAllowlist) Allow(lang, editClass, signature string) bool {
	if a == nil {
		return false
	}
	if len(a.used) != len(a.Entries) {
		a.used = make([]bool, len(a.Entries))
	}
	for i, e := range a.Entries {
		if e.Language == lang && e.EditClass == editClass && e.Signature == signature {
			a.used[i] = true
			return true
		}
	}
	return false
}

// Check verifies that a divergence between got and want is allowlisted.
func (a *IncrementalAllowlist) Check(lang, editClass string, got, want parse.Node) error {
	sig := DifferenceSignature(lang, editClass, got, want)
	if a.Allow(lang, editClass, sig) {
		return nil
	}
	return fmt.Errorf("unlisted incremental divergence (%s/%s/%s): %s",
		lang, editClass, sig, FirstDifference(got, want))
}

// Stale returns allowlist entries that were never matched.
func (a *IncrementalAllowlist) Stale() []KnownDifference {
	if a == nil || len(a.used) != len(a.Entries) {
		return nil
	}
	var out []KnownDifference
	for i, e := range a.Entries {
		if !a.used[i] {
			out = append(out, e)
		}
	}
	return out
}
