package app

import (
	"context"
	"fmt"
	"text/tabwriter"
	"time"

	"lwclangd/internal/cache"
	"lwclangd/internal/sysroot"
)

func runCache(ctx context.Context, args Args) (int, error) {
	switch args.CacheAction {
	case "list":
		return runCacheList(ctx, args)
	case "prune":
		return runCachePrune(ctx, args)
	default:
		err := fmt.Errorf("app: unknown cache action %q", args.CacheAction)
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 2, err
	}
}

func cacheRootFromConfig(args Args) (cache.Root, error) {
	cfg, err := loadConfig(args)
	if err != nil {
		return cache.Root{}, err
	}
	return cache.ResolveRoot(cfg.Index.CacheDir)
}

func runCacheList(ctx context.Context, args Args) (int, error) {
	_ = ctx
	root, err := cacheRootFromConfig(args)
	if err != nil {
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 1, err
	}
	now := time.Now()
	entries, err := cache.List(root, now)
	if err != nil {
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 1, err
	}
	_, _ = fmt.Fprintf(args.Stdout, "CACHE ROOT  %s\n", root.Dir)
	tw := tabwriter.NewWriter(args.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "KIND\tKEY/NAME\tWORKSPACE\tSIZE\tLAST USED\tIN USE")
	for _, e := range entries {
		workspace := "-"
		switch e.Kind {
		case cache.KindWorkspace:
			if e.WorkspaceRoot != "" {
				workspace = e.WorkspaceRoot
			}
		case cache.KindLegacy:
			workspace = "(old layout)"
		case cache.KindSysroot:
			workspace = "(shared)"
		}
		lastUsed := "-"
		if e.Kind == cache.KindWorkspace && !e.LastUsedAt.IsZero() {
			lastUsed = formatRelative(e.LastUsedAt, now)
		}
		inUse := "-"
		if e.Kind != cache.KindSysroot {
			if e.InUse {
				inUse = "yes"
			} else {
				inUse = "no"
			}
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			e.Kind, e.Name, workspace, formatSize(e.Size), lastUsed, inUse)
	}
	_ = tw.Flush()
	return 0, nil
}

func runCachePrune(ctx context.Context, args Args) (int, error) {
	cfg, err := loadConfig(args)
	if err != nil {
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 1, err
	}
	root, err := cache.ResolveRoot(cfg.Index.CacheDir)
	if err != nil {
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 1, err
	}
	olderThan := time.Duration(cfg.Cache.MaxAgeDays) * 24 * time.Hour
	if args.PruneOlderThanSet {
		olderThan = args.PruneOlderThan
	}
	maxSize := int64(cfg.Cache.MaxSizeMB) * 1024 * 1024
	if args.PruneMaxSizeSet {
		maxSize = args.PruneMaxSize
	}
	keepSysroot := ""
	if version, err := sysroot.EmbeddedVersion(ctx); err == nil {
		keepSysroot = sysroot.Profile + "-" + version
	}
	res, err := cache.Prune(root, cache.PruneOptions{
		OlderThan:   olderThan,
		MaxSize:     maxSize,
		All:         args.PruneAll,
		DryRun:      args.PruneDryRun,
		KeepSysroot: keepSysroot,
		Now:         time.Now(),
	})
	if err != nil {
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 1, err
	}
	for _, a := range res.Actions {
		prefix := "removed"
		if a.Skipped {
			prefix = "skipped"
		}
		_, _ = fmt.Fprintf(args.Stdout, "%s  %s (%s, %s)\n",
			prefix, a.Path, a.Reason, formatSize(a.Size))
	}
	if args.PruneDryRun {
		_, _ = fmt.Fprintf(args.Stdout, "would free %s\n", formatSize(res.Freed))
	} else {
		_, _ = fmt.Fprintf(args.Stdout, "freed %s\n", formatSize(res.Freed))
	}
	return 0, nil
}

func formatRelative(t, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return pluralAgo(int(d/time.Minute), "minute")
	case d < 24*time.Hour:
		return pluralAgo(int(d/time.Hour), "hour")
	default:
		return pluralAgo(int(d/(24*time.Hour)), "day")
	}
}

func pluralAgo(n int, unit string) string {
	if n == 1 {
		return "1 " + unit + " ago"
	}
	return fmt.Sprintf("%d %ss ago", n, unit)
}

func formatSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	unit := "B"
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		value /= 1024
		unit = u
		if value < 1024 {
			break
		}
	}
	if value >= 10 {
		return fmt.Sprintf("%.0f %s", value, unit)
	}
	return fmt.Sprintf("%.1f %s", value, unit)
}
