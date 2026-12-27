package cache

import (
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Kind classifies a cache entry.
type Kind string

const (
	KindWorkspace Kind = "workspace"
	KindLegacy    Kind = "legacy"
	KindOrphan    Kind = "orphan"
	KindSysroot   Kind = "sysroot"
)

// Entry describes one cache directory for listing.
type Entry struct {
	Kind          Kind
	Name          string
	Path          string
	WorkspaceRoot string
	Size          int64
	ModTime       time.Time
	LastUsedAt    time.Time
	InUse         bool
	Reason        string
}

// List returns all recognized cache entries under root. A missing root yields
// an empty list and no error. Entries are ordered by kind (workspace, legacy,
// orphan, sysroot) and then by name.
func List(root Root, now time.Time) ([]Entry, error) {
	rootEntries, err := os.ReadDir(root.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Entry
	for _, entry := range rootEntries {
		if !entry.IsDir() || !isLegacyKey(entry.Name()) {
			continue
		}
		path := filepath.Join(root.Dir, entry.Name())
		out = append(out, Entry{
			Kind:    KindLegacy,
			Name:    entry.Name(),
			Path:    path,
			Size:    dirSize(path),
			ModTime: entryModTime(root.Dir, entry),
			Reason:  "legacy",
		})
	}
	wsEntries, err := listWorkspaces(root)
	if err != nil {
		return nil, err
	}
	out = append(out, wsEntries...)
	sysEntries, err := listSysroot(root)
	if err != nil {
		return nil, err
	}
	out = append(out, sysEntries...)
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := kindRank(out[i].Kind), kindRank(out[j].Kind)
		if ri != rj {
			return ri < rj
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func listWorkspaces(root Root) ([]Entry, error) {
	dir := root.WorkspacesDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Entry
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info := inspectWorkspaceDir(path)
		e := Entry{
			Kind:    info.kind,
			Name:    entry.Name(),
			Path:    path,
			Size:    dirSize(path),
			ModTime: entryModTime(dir, entry),
			InUse:   info.inUse,
			Reason:  info.reason,
		}
		if info.kind == KindWorkspace {
			e.WorkspaceRoot = info.meta.WorkspaceRoot
			e.LastUsedAt = info.meta.LastUsedAt
		}
		out = append(out, e)
	}
	return out, nil
}

func listSysroot(root Root) ([]Entry, error) {
	dir := root.SysrootDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Entry
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		e := Entry{
			Kind:    KindSysroot,
			Name:    entry.Name(),
			Path:    path,
			Size:    dirSize(path),
			ModTime: entryModTime(dir, entry),
		}
		if isSysrootTmp(entry.Name()) {
			e.Kind = KindOrphan
			e.Reason = "orphan: staging temp"
		}
		out = append(out, e)
	}
	return out, nil
}

func isSysrootTmp(name string) bool {
	return len(name) > len(sysrootTmpPref) && name[:len(sysrootTmpPref)] == sysrootTmpPref
}

func kindRank(k Kind) int {
	switch k {
	case KindWorkspace:
		return 0
	case KindLegacy:
		return 1
	case KindOrphan:
		return 2
	case KindSysroot:
		return 3
	default:
		return 4
	}
}
