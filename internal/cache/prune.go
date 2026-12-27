package cache

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

// PruneOptions controls Prune.
type PruneOptions struct {
	OlderThan   time.Duration // 0 = no time-based pruning
	MaxSize     int64         // 0 = no size-based pruning
	All         bool
	DryRun      bool
	Now         time.Time // zero = time.Now()
	KeepSysroot string    // current embedded sysroot directory name; empty keeps all
}

// Action reports one processed cache entry.
type Action struct {
	Kind    Kind
	Name    string
	Path    string
	Size    int64
	Reason  string
	Skipped bool
}

// PruneResult summarizes a Prune run.
type PruneResult struct {
	Actions []Action
	Freed   int64
}

type pruner struct {
	opts PruneOptions
	now  time.Time
	res  PruneResult
}

// Prune deletes stale cache entries in the documented order: legacy layout,
// orphans and stale sysroots, then workspace caches by age and size.
func Prune(root Root, opts PruneOptions) (PruneResult, error) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	p := &pruner{opts: opts, now: now}
	if _, err := os.Stat(root.Dir); err != nil {
		if os.IsNotExist(err) {
			return PruneResult{}, nil
		}
		return PruneResult{}, err
	}
	if err := p.pruneLegacy(root); err != nil {
		return p.res, err
	}
	if err := p.pruneOrphans(root); err != nil {
		return p.res, err
	}
	if err := p.pruneWorkspaces(root); err != nil {
		return p.res, err
	}
	return p.res, nil
}

func (p *pruner) handle(kind Kind, name, path, reason string, inUse bool) error {
	size := dirSize(path)
	if inUse {
		p.res.Actions = append(p.res.Actions, Action{
			Kind:    kind,
			Name:    name,
			Path:    path,
			Size:    size,
			Reason:  "in use",
			Skipped: true,
		})
		return nil
	}
	if !p.opts.DryRun {
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	p.res.Actions = append(p.res.Actions, Action{
		Kind:   kind,
		Name:   name,
		Path:   path,
		Size:   size,
		Reason: reason,
	})
	p.res.Freed += size
	return nil
}

func (p *pruner) pruneLegacy(root Root) error {
	entries, err := os.ReadDir(root.Dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !isLegacyKey(entry.Name()) {
			continue
		}
		if err := p.handle(KindLegacy, entry.Name(), filepath.Join(root.Dir, entry.Name()), "legacy", false); err != nil {
			return err
		}
	}
	return nil
}

func (p *pruner) pruneOrphans(root Root) error {
	if err := p.pruneOrphanWorkspaces(root); err != nil {
		return err
	}
	return p.pruneSysroot(root)
}

func (p *pruner) pruneOrphanWorkspaces(root Root) error {
	dir := root.WorkspacesDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info := inspectWorkspaceDir(path)
		if info.kind != KindOrphan {
			continue
		}
		if err := p.handle(KindOrphan, entry.Name(), path, info.reason, info.inUse); err != nil {
			return err
		}
	}
	return nil
}

func (p *pruner) pruneSysroot(root Root) error {
	dir := root.SysrootDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		path := filepath.Join(dir, name)
		if isSysrootTmp(name) {
			if p.now.Sub(entryModTime(dir, entry)) > time.Hour {
				if err := p.handle(KindOrphan, name, path, "orphan: stale staging temp", false); err != nil {
					return err
				}
			}
			continue
		}
		if p.opts.KeepSysroot != "" && name != p.opts.KeepSysroot {
			if err := p.handle(KindSysroot, name, path, "stale sysroot", false); err != nil {
				return err
			}
		}
	}
	return nil
}

type wsCandidate struct {
	name         string
	path         string
	lastUsed     time.Time
	size         int64
	inUse        bool
	removed      bool
	skipReported bool
}

func (p *pruner) pruneWorkspaces(root Root) error {
	dir := root.WorkspacesDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var cands []wsCandidate
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info := inspectWorkspaceDir(path)
		if info.kind != KindWorkspace {
			continue
		}
		lastUsed := info.meta.LastUsedAt
		if lastUsed.IsZero() {
			lastUsed = entryModTime(dir, entry)
		}
		cands = append(cands, wsCandidate{
			name:     entry.Name(),
			path:     path,
			lastUsed: lastUsed,
			size:     dirSize(path),
			inUse:    info.inUse,
		})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if !cands[i].lastUsed.Equal(cands[j].lastUsed) {
			return cands[i].lastUsed.Before(cands[j].lastUsed)
		}
		return cands[i].name < cands[j].name
	})
	if p.opts.All {
		for i := range cands {
			c := &cands[i]
			if err := p.removeCandidate(c, "all"); err != nil {
				return err
			}
		}
		return nil
	}
	if p.opts.OlderThan > 0 {
		threshold := p.now.Add(-p.opts.OlderThan)
		for i := range cands {
			c := &cands[i]
			if !c.lastUsed.Before(threshold) {
				continue
			}
			if err := p.removeCandidate(c, "older than "+formatDuration(p.opts.OlderThan)); err != nil {
				return err
			}
		}
	}
	if p.opts.MaxSize > 0 {
		var total int64
		for i := range cands {
			if cands[i].removed {
				continue
			}
			total += cands[i].size
		}
		for i := range cands {
			if total <= p.opts.MaxSize {
				break
			}
			c := &cands[i]
			if c.removed {
				continue
			}
			if c.inUse {
				if err := p.skipCandidate(c); err != nil {
					return err
				}
				continue
			}
			if err := p.removeCandidate(c, "max size exceeded"); err != nil {
				return err
			}
			total -= c.size
		}
	}
	return nil
}

func (p *pruner) skipCandidate(c *wsCandidate) error {
	if c.skipReported {
		return nil
	}
	c.skipReported = true
	return p.handle(KindWorkspace, c.name, c.path, "", true)
}

func (p *pruner) removeCandidate(c *wsCandidate, reason string) error {
	if c.inUse {
		return p.skipCandidate(c)
	}
	c.removed = true
	return p.handle(KindWorkspace, c.name, c.path, reason, false)
}

func formatDuration(d time.Duration) string {
	if d > 0 && d%(24*time.Hour) == 0 {
		return strconv.FormatInt(int64(d/(24*time.Hour)), 10) + "d"
	}
	return d.String()
}
