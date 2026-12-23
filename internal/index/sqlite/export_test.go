package sqlite

import "database/sql"

// setBeforeCommitHook installs a test-only hook called before commit.
func (s *Store) setBeforeCommitHook(fn func() error) {
	s.hooks.beforeCommit = fn
}

// setBeforeChunkHook installs a test-only hook called before each chunked
// insert batch.
func (s *Store) setBeforeChunkHook(fn func(table string, chunk int) error) {
	s.hooks.beforeChunk = fn
}

func (s *Store) clearHooks() {
	s.hooks = storeHooks{}
}

func (s *Store) writerDB() *sql.DB { return s.writer }

func (s *Store) readerDB() *sql.DB { return s.reader }
