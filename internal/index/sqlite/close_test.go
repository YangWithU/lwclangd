package sqlite

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCloseRemovesWALAndSHM(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "index.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	mustReplaceTest(t, store, testFacts(filepath.Join(dir, "a.c"), 3))
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for _, name := range []string{"index.db-wal", "index.db-shm"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s still present after Close: %v", name, err)
		}
	}
}
