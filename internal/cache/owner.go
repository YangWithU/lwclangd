package cache

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const ownerPrefix = "owner."

// AcquireOwner creates dir/owner.<pid> and removes stale owner files of dead
// processes in dir. The returned release function removes the file and is
// safe to call more than once.
func AcquireOwner(dir string) (release func(), err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("cache: create owner dir: %w", err)
	}
	if err := cleanupDeadOwners(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, ownerName(os.Getpid()))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, fmt.Errorf("cache: create owner file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("cache: close owner file: %w", err)
	}
	return func() {
		_ = os.Remove(path)
	}, nil
}

func ownerName(pid int) string {
	return fmt.Sprintf("%s%d", ownerPrefix, pid)
}

func cleanupDeadOwners(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("cache: read owner dir: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), ownerPrefix) {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimPrefix(entry.Name(), ownerPrefix))
		if err != nil {
			continue
		}
		if IsAlive(pid) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, entry.Name()))
	}
	return nil
}

func hasLiveOwner(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), ownerPrefix) {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimPrefix(entry.Name(), ownerPrefix))
		if err != nil {
			continue
		}
		if IsAlive(pid) {
			return true
		}
	}
	return false
}
