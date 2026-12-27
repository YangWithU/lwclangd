package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"lwclangd/internal/model"
)

func TestStatusIncludeCounts(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "index.db"))
	ctx := context.Background()

	// Empty store reports zero include edges.
	st, err := store.Status(ctx)
	if err != nil {
		t.Fatalf("Status(empty): %v", err)
	}
	if st.IncludesTotal != 0 || st.IncludesUnresolved != 0 {
		t.Fatalf("empty includes = (%d,%d), want (0,0)", st.IncludesTotal, st.IncludesUnresolved)
	}

	target := testFacts("inc/target.h", 1)
	includer := testFacts("src/main.c", 1)
	includer.Includes = append(includer.Includes,
		model.IncludeEdge{
			File:       includer.File,
			Line:       1,
			Raw:        `"target.h"`,
			RawNorm:    "target.h",
			TailKey:    "target.h",
			Form:       model.IncludeQuoted,
			Resolved:   target.File,
			Resolution: model.ResolutionExact,
			Guard:      model.NoGuard,
		},
		model.IncludeEdge{
			File:       includer.File,
			Line:       2,
			Raw:        `"missing.h"`,
			RawNorm:    "missing.h",
			TailKey:    "missing.h",
			Form:       model.IncludeQuoted,
			Resolution: model.ResolutionUnresolved,
			Guard:      model.NoGuard,
		},
	)
	mustReplaceTest(t, store, target)
	mustReplaceTest(t, store, includer)

	st, err = store.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.IncludesTotal != 2 || st.IncludesUnresolved != 1 {
		t.Fatalf("includes = (total=%d unresolved=%d), want (2,1)", st.IncludesTotal, st.IncludesUnresolved)
	}

	// Deleting the target clears resolved_file_id via ON DELETE SET NULL.
	if err := store.DeleteFile(ctx, target.File); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	st, err = store.Status(ctx)
	if err != nil {
		t.Fatalf("Status after delete: %v", err)
	}
	if st.IncludesTotal != 2 || st.IncludesUnresolved != 2 {
		t.Fatalf("includes after delete = (total=%d unresolved=%d), want (2,2)", st.IncludesTotal, st.IncludesUnresolved)
	}
}
