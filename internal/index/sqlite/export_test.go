package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
)

// setBeforeCommitHook installs a test-only hook called before commit.
func (s *Store) setBeforeCommitHook(fn func() error) {
	s.hooks.beforeCommit = fn
}

// setBeforeChunkHook installs a test-only hook called before each chunked
// insert batch.
func (s *Store) setBeforeChunkHook(fn func(table string, chunk int) error) {
	s.hooks.beforeChunk = fn
}

// setBeforeRollbackHook installs a test-only hook called before rollback.
func (s *Store) setBeforeRollbackHook(fn func() error) {
	s.hooks.beforeRollback = fn
}

func (s *Store) clearHooks() {
	s.hooks = storeHooks{}
}

func (s *Store) writerDB() *sql.DB { return s.writer }

func (s *Store) readerDB() *sql.DB { return s.reader }

// stmtCacheLen reports how many prepared statements are currently cached.
func (s *Store) stmtCacheLen() int { return len(s.stmts) }

// stmtPrepareCount reports how many statements were prepared since Open.
func (s *Store) stmtPrepareCount() int { return s.stmtPrepares }

// macroCacheState reports the injected macro set cache contents.
func (s *Store) macroCacheState() (valid bool, id int64) {
	return s.macroCache.valid, s.macroCache.id
}

// runTestStatements executes queries inside one write transaction to exercise
// the statement cache with arbitrary SQL shapes.
func (s *Store) runTestStatements(ctx context.Context, queries []string) error {
	return s.withWriteTx(ctx, func(tx *writeTx) error {
		for _, q := range queries {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
}

// discardWriterConn forces database/sql to drop the pooled writer connection
// and lazily open a fresh one on the next use.
func (s *Store) discardWriterConn() error {
	ctx := context.Background()
	conn, err := s.writer.Conn(ctx)
	if err != nil {
		return err
	}
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
	return nil
}
