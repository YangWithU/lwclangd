package testkit

import "testing"

// IsolateCache points XDG_CACHE_HOME at a fresh per-test directory and returns
// that directory. Tests that resolve the default user cache root must call it
// (or set [index] cache_dir) so they never write into the real user cache.
func IsolateCache(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	return dir
}
