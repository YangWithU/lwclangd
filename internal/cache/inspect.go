package cache

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	indexDBName    = "index.db"
	indexWALName   = "index.db-wal"
	indexSHMName   = "index.db-shm"
	sysrootTmpPref = ".linux-x86_64-tmp-"
)

// workspaceInfo is the shared classification result for a directory under
// workspaces/.
type workspaceInfo struct {
	kind   Kind
	reason string
	meta   Meta
	inUse  bool
}

// inspectWorkspaceDir classifies one workspace cache directory.
func inspectWorkspaceDir(dir string) workspaceInfo {
	info := workspaceInfo{inUse: hasLiveOwner(dir)}
	m, ok := ReadMeta(dir)
	if !ok {
		info.kind = KindOrphan
		if _, err := os.Stat(filepath.Join(dir, metaFileName)); err == nil {
			info.reason = "orphan: invalid meta.json"
		} else {
			info.reason = "orphan: missing meta.json"
		}
		return info
	}
	if m.LayoutVersion != LayoutVersion {
		info.kind = KindOrphan
		info.reason = fmt.Sprintf("orphan: layout_version %d", m.LayoutVersion)
		return info
	}
	if staleWALWithoutDB(dir) {
		info.kind = KindOrphan
		info.reason = "orphan: stale wal without index.db"
		return info
	}
	info.kind = KindWorkspace
	info.meta = m
	return info
}

func staleWALWithoutDB(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, indexDBName)); err == nil {
		return false
	}
	for _, name := range []string{indexWALName, indexSHMName} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

func isLegacyKey(name string) bool {
	if len(name) != 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// dirSize sums regular file sizes under dir without following symlinks.
func dirSize(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		total += info.Size()
		return nil
	})
	return total
}

func entryModTime(dir string, entry fs.DirEntry) time.Time {
	info, err := entry.Info()
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}
