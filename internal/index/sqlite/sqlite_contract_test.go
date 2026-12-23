package sqlite

import (
	"path/filepath"
	"testing"

	"lwclangd/internal/index"
	"lwclangd/internal/index/storetest"
)

type contractStore struct {
	index.Store
	path string
}

func openContractStore(t *testing.T, path string) index.Store {
	t.Helper()
	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open(%s): %v", path, err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &contractStore{Store: store, path: path}
}

func TestStoreContract(t *testing.T) {
	storetest.Run(t, storetest.Options{
		New: func(t *testing.T) index.Store {
			t.Helper()
			return openContractStore(t, filepath.Join(t.TempDir(), "index.db"))
		},
		Reopen: func(t *testing.T, prev index.Store) index.Store {
			t.Helper()
			cs, ok := prev.(*contractStore)
			if !ok {
				t.Fatalf("unexpected store type %T", prev)
			}
			return openContractStore(t, cs.path)
		},
	})
}
