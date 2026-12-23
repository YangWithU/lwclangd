package storetest

import (
	"context"
	"errors"

	"reflect"
	"testing"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

// collectAllOccurrences drains OccurrencesByName into a single slice using
// pageSize-sized pages; it fails the test when pagination loops forever.
func collectAllOccurrences(t *testing.T, store index.Store, ns model.NameSpace, name string, pageSize int) []model.SymbolOccurrence {
	t.Helper()
	ctx := context.Background()
	out := make([]model.SymbolOccurrence, 0)
	cursor := index.OccurrenceCursor{}
	pages := 0
	for {
		page, err := store.OccurrencesByName(ctx, ns, name, pageSize, cursor)
		if err != nil {
			t.Fatalf("OccurrencesByName(%v,%q,page %d): %v", ns, name, pages, err)
		}
		out = append(out, page.Items...)
		if !page.Next.Valid {
			return out
		}
		cursor = page.Next
		pages++
		if pages > 10000 {
			t.Fatalf("OccurrencesByName(%v,%q) pagination did not terminate", ns, name)
		}
	}
}

func makeOccurrenceFacts(path, tag string, occurrences ...model.SymbolOccurrence) model.FileFacts {
	facts := newFacts(path)
	for i := range occurrences {
		occ := occurrences[i]
		occ.File = facts.File
		if occ.Span.Start == 0 && occ.Span.End == 0 {
			occ.Span = model.Span{Start: uint32(100 + i*10), End: uint32(104 + i*10)}
		}
		if len(facts.Guards) > 0 && occ.Guard != model.NoGuard {
			// Guard ids are validated against the file's guard rows by
			// callers via Guard IDs kept in range.
		}
		facts.Occurrences = append(facts.Occurrences, occ)
	}
	_ = tag
	return facts
}

func testOccurrencesByNameRoundTrip(t *testing.T, opts Options) {
	store := openNew(t, opts)
	facts := makeOccurrenceFacts("src/round.c", "round",
		model.SymbolOccurrence{Name: "main", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 10, End: 14}},
		model.SymbolOccurrence{Name: "main", Kind: model.OccurrenceCall, NS: model.NameSpaceOrdinary, Args: 2, Span: model.Span{Start: 20, End: 24}},
		model.SymbolOccurrence{Name: "Widget", Kind: model.OccurrenceType, NS: model.NameSpaceTag, Span: model.Span{Start: 30, End: 36}},
		model.SymbolOccurrence{Name: "value", Kind: model.OccurrenceMember, NS: model.NameSpaceMember, Write: true, Span: model.Span{Start: 40, End: 45}},
		model.SymbolOccurrence{Name: "LOG", Kind: model.OccurrenceMacro, NS: model.NameSpaceMacro, Span: model.Span{Start: 50, End: 53}},
		model.SymbolOccurrence{Name: "", Kind: model.OccurrenceCall, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 60, End: 62}},
	)
	mustReplace(t, store, facts)

	got := collectAllOccurrences(t, store, model.NameSpaceOrdinary, "main", 0)
	want := []model.SymbolOccurrence{facts.Occurrences[0], facts.Occurrences[1]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("OccurrencesByName(main) = %#v, want %#v", got, want)
	}
	for _, tc := range []struct {
		ns   model.NameSpace
		name string
		want model.SymbolOccurrence
	}{
		{model.NameSpaceTag, "Widget", facts.Occurrences[2]},
		{model.NameSpaceMember, "value", facts.Occurrences[3]},
		{model.NameSpaceMacro, "LOG", facts.Occurrences[4]},
	} {
		got := collectAllOccurrences(t, store, tc.ns, tc.name, 0)
		if len(got) != 1 || !reflect.DeepEqual(got[0], tc.want) {
			t.Fatalf("OccurrencesByName(%v,%q) = %#v, want [%#v]", tc.ns, tc.name, got, tc.want)
		}
	}
	// An empty occurrence name is persisted and queryable (extract emits
	// non-identifier call tokens with an empty name).
	gotEmpty := collectAllOccurrences(t, store, model.NameSpaceOrdinary, "", 0)
	if len(gotEmpty) != 1 || gotEmpty[0].Span.Start != 60 {
		t.Fatalf("OccurrencesByName(empty) = %#v", gotEmpty)
	}
	if got := collectAllOccurrences(t, store, model.NameSpaceOrdinary, "missing", 0); len(got) != 0 {
		t.Fatalf("OccurrencesByName(missing) = %#v, want empty", got)
	}
}

func testOccurrencesByNamePagination(t *testing.T, opts Options) {
	store := openNew(t, opts)
	const total = 37
	var occurrences []model.SymbolOccurrence
	for i := 0; i < total; i++ {
		occurrences = append(occurrences, model.SymbolOccurrence{
			Name: "loop", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary,
			Span:  model.Span{Start: uint32(10 + i*8), End: uint32(14 + i*8)},
			Write: i%3 == 0,
		})
	}
	facts := makeOccurrenceFacts("src/paged.c", "paged", occurrences...)
	mustReplace(t, store, facts)

	drain := func(pageSize int) []model.SymbolOccurrence {
		return collectAllOccurrences(t, store, model.NameSpaceOrdinary, "loop", pageSize)
	}
	full := drain(0)
	byOne := drain(1)
	byFive := drain(5)
	huge := drain(total * 10)
	if len(full) != total || len(byOne) != total || len(byFive) != total || len(huge) != total {
		t.Fatalf("drained counts = %d/%d/%d/%d, want %d each", len(full), len(byOne), len(byFive), len(huge), total)
	}
	if !reflect.DeepEqual(byOne, full) || !reflect.DeepEqual(byFive, full) || !reflect.DeepEqual(huge, full) {
		t.Fatal("pagination page sizes produced different streams")
	}
	// Ordering follows (file_id, file_order): spans strictly ascending.
	for i := 1; i < len(full); i++ {
		if full[i].Span.Start <= full[i-1].Span.Start {
			t.Fatalf("occurrence %d span out of order: %v after %v", i, full[i].Span, full[i-1].Span)
		}
	}

	// Manual cursor stepping: exactly one item per page.
	ctx := context.Background()
	cursor := index.OccurrenceCursor{}
	stepped := 0
	for {
		page, err := store.OccurrencesByName(ctx, model.NameSpaceOrdinary, "loop", 1, cursor)
		if err != nil {
			t.Fatalf("OccurrencesByName step %d: %v", stepped, err)
		}
		if len(page.Items) > 1 {
			t.Fatalf("pageSize=1 returned %d items", len(page.Items))
		}
		if len(page.Items) == 1 && !reflect.DeepEqual(page.Items[0], full[stepped]) {
			t.Fatalf("step %d item = %#v, want %#v", stepped, page.Items[0], full[stepped])
		}
		if !page.Next.Valid {
			if stepped != total && stepped != total-1 && len(page.Items) != 0 {
				t.Fatalf("exhausted at step %d with items remaining", stepped)
			}
			break
		}
		if len(page.Items) == 0 {
			t.Fatalf("cursor valid but page empty at step %d", stepped)
		}
		stepped += len(page.Items)
		cursor = page.Next
	}
	if stepped != total {
		t.Fatalf("stepped %d items, want %d", stepped, total)
	}
}

func testOccurrencesByNameCursorResume(t *testing.T, opts Options) {
	store := openNew(t, opts)
	facts := makeOccurrenceFacts("src/resume.c", "resume")
	for i := 0; i < 12; i++ {
		facts.Occurrences = append(facts.Occurrences, model.SymbolOccurrence{
			Name: "resume", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary,
			Span: model.Span{Start: uint32(20 + i*6), End: uint32(26 + i*6)},
		})
	}
	mustReplace(t, store, facts)

	ctx := context.Background()
	first, err := store.OccurrencesByName(ctx, model.NameSpaceOrdinary, "resume", 5, index.OccurrenceCursor{})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(first.Items) != 5 || !first.Next.Valid {
		t.Fatalf("first page = %d items, next valid %v", len(first.Items), first.Next.Valid)
	}

	reopened := reopenStore(t, opts, store)
	second, err := reopened.OccurrencesByName(ctx, model.NameSpaceOrdinary, "resume", 100, first.Next)
	if err != nil {
		t.Fatalf("resumed page after reopen: %v", err)
	}
	want := make([]model.SymbolOccurrence, 0, 7)
	for i := 5; i < 12; i++ {
		occ := facts.Occurrences[i]
		occ.File = facts.File
		want = append(want, occ)
	}
	if !reflect.DeepEqual(second.Items, want) {
		t.Fatalf("resumed page = %#v, want %#v", second.Items, want)
	}
	if second.Next.Valid {
		t.Fatal("resumed stream should be exhausted")
	}
}

func testOccurrencesByNameCaseSensitivityAndNS(t *testing.T, opts Options) {
	store := openNew(t, opts)
	facts := makeOccurrenceFacts("src/occcase.c", "occcase",
		model.SymbolOccurrence{Name: "Foo", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 10, End: 13}},
		model.SymbolOccurrence{Name: "foo", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 20, End: 23}},
		model.SymbolOccurrence{Name: "Foo", Kind: model.OccurrenceType, NS: model.NameSpaceTag, Span: model.Span{Start: 30, End: 33}},
		model.SymbolOccurrence{Name: "Foo", Kind: model.OccurrenceMember, NS: model.NameSpaceMember, Span: model.Span{Start: 40, End: 43}},
	)
	mustReplace(t, store, facts)

	cases := []struct {
		ns    model.NameSpace
		name  string
		start uint32
	}{
		{model.NameSpaceOrdinary, "Foo", 10},
		{model.NameSpaceOrdinary, "foo", 20},
		{model.NameSpaceTag, "Foo", 30},
		{model.NameSpaceMember, "Foo", 40},
	}
	for _, tc := range cases {
		got := collectAllOccurrences(t, store, tc.ns, tc.name, 0)
		if len(got) != 1 || got[0].Span.Start != tc.start {
			t.Fatalf("OccurrencesByName(%v,%q) = %#v, want single span %d", tc.ns, tc.name, got, tc.start)
		}
	}
	for _, missing := range []struct {
		ns   model.NameSpace
		name string
	}{{model.NameSpaceOrdinary, "FoO"}, {model.NameSpaceTag, "foo"}, {model.NameSpaceMacro, "Foo"}} {
		if got := collectAllOccurrences(t, store, missing.ns, missing.name, 0); len(got) != 0 {
			t.Fatalf("OccurrencesByName(%v,%q) = %#v, want empty", missing.ns, missing.name, got)
		}
	}
}

func testOccurrencesDeleteCascadeLookup(t *testing.T, opts Options) {
	store := openNew(t, opts)
	kept := makeOccurrenceFacts("src/kept.c", "kept",
		model.SymbolOccurrence{Name: "shared", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 10, End: 16}},
	)
	doomed := makeOccurrenceFacts("src/doomed.c", "doomed",
		model.SymbolOccurrence{Name: "shared", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 10, End: 16}},
		model.SymbolOccurrence{Name: "only", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 20, End: 24}},
	)
	mustReplace(t, store, kept)
	mustReplace(t, store, doomed)

	if got := collectAllOccurrences(t, store, model.NameSpaceOrdinary, "shared", 0); len(got) != 2 {
		t.Fatalf("shared occurrences = %d, want 2", len(got))
	}
	mustDelete(t, store, doomed.File)
	got := collectAllOccurrences(t, store, model.NameSpaceOrdinary, "shared", 0)
	if len(got) != 1 || got[0].File != kept.File {
		t.Fatalf("shared after delete = %#v, want only kept.c hit", got)
	}
	if got := collectAllOccurrences(t, store, model.NameSpaceOrdinary, "only", 0); len(got) != 0 {
		t.Fatalf("only after delete = %#v, want empty", got)
	}
}

func testNamesGCKeepOccurrences(t *testing.T, opts Options) {
	store := openNew(t, opts)
	a := makeOccurrenceFacts("src/gc_a.c", "gc_a",
		model.SymbolOccurrence{Name: "ghost", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 10, End: 15}},
		model.SymbolOccurrence{Name: "shared", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 20, End: 26}},
	)
	b := makeOccurrenceFacts("src/gc_b.c", "gc_b",
		model.SymbolOccurrence{Name: "shared", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 10, End: 16}},
	)
	mustReplace(t, store, a)
	mustReplace(t, store, b)
	if got := collectAllOccurrences(t, store, model.NameSpaceOrdinary, "ghost", 0); len(got) != 1 {
		t.Fatalf("ghost occurrences = %d, want 1", len(got))
	}

	// Replacing a with facts lacking both names leaves shared (still in b)
	// but drops ghost via names GC.
	empty := newFacts("src/gc_a.c")
	mustReplace(t, store, empty)
	if got := collectAllOccurrences(t, store, model.NameSpaceOrdinary, "ghost", 0); len(got) != 0 {
		t.Fatalf("ghost after replace = %#v, want empty", got)
	}
	if got := collectAllOccurrences(t, store, model.NameSpaceOrdinary, "shared", 0); len(got) != 1 {
		t.Fatalf("shared after replace = %#v, want 1", got)
	}

	// Re-interning ghost allocates a fresh row (id may be reused) and the
	// lookup still works.
	again := makeOccurrenceFacts("src/gc_c.c", "gc_c",
		model.SymbolOccurrence{Name: "ghost", Kind: model.OccurrenceCall, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 30, End: 35}},
	)
	mustReplace(t, store, again)
	got := collectAllOccurrences(t, store, model.NameSpaceOrdinary, "ghost", 0)
	if len(got) != 1 || got[0].Kind != model.OccurrenceCall || got[0].File != again.File {
		t.Fatalf("ghost re-interned = %#v", got)
	}
}

func testRebuildMigrationOccurrencesByName(t *testing.T, opts Options) {
	// The contract interface cannot craft a raw v2 database; the SQLite
	// implementation covers this with TestSchemaAndVersionMismatchRebuild and
	// the dedicated v2 migration test in sqlite_test.go. Here we only assert
	// the generic contract: reopen after writes keeps lookups working.
	store := openNew(t, opts)
	facts := makeOccurrenceFacts("src/migrate.c", "migrate",
		model.SymbolOccurrence{Name: "carry", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 10, End: 15}},
	)
	mustReplace(t, store, facts)
	reopened := reopenStore(t, opts, store)
	got := collectAllOccurrences(t, reopened, model.NameSpaceOrdinary, "carry", 0)
	if len(got) != 1 || got[0].Span.Start != 10 || got[0].File != facts.File {
		t.Fatalf("carry after reopen = %#v", got)
	}
}

func testOccurrencesByNameRandomSequence(t *testing.T, opts Options) {
	store := openNew(t, opts)
	ref := newRefModel()
	rng := newDetRNG(0xC0FFEE)
	paths := []string{"occ_a.c", "occ_b.h"}
	ids := make([]model.FileID, len(paths))
	for i, path := range paths {
		ids[i] = model.ComputeFileID(path)
	}
	namePool := []string{"Foo", "foo", "Bar", "Ä"}
	nsPool := []model.NameSpace{model.NameSpaceOrdinary, model.NameSpaceTag, model.NameSpaceMember}

	for step := 0; step < 40; step++ {
		switch op := rng.intn(100); {
		case op < 50:
			facts := randomFacts(rng, paths[rng.intn(len(paths))], ref.existingIDs())
			occCount := rng.intn(6)
			for i := 0; i < occCount; i++ {
				facts.Occurrences = append(facts.Occurrences, model.SymbolOccurrence{
					Name:  namePool[rng.intn(len(namePool))],
					Kind:  model.OccurrenceIdent,
					NS:    nsPool[rng.intn(len(nsPool))],
					Span:  model.Span{Start: uint32(1000 + i*20), End: uint32(1010 + i*20)},
					Args:  uint16(rng.intn(4)),
					Write: rng.bool(),
					Guard: model.NoGuard,
				})
			}
			mustReplace(t, store, facts)
			ref.replace(facts)
		case op < 70:
			idx := rng.intn(len(paths))
			mustDelete(t, store, ids[idx])
			ref.delete(ids[idx])
		default:
			if opts.Reopen != nil && rng.intn(4) == 0 {
				if err := store.Close(); err != nil {
					t.Fatalf("step %d Close: %v", step, err)
				}
				store = reopenStore(t, opts, store)
			}
		}
		for _, ns := range nsPool {
			for _, name := range namePool {
				got := collectAllOccurrences(t, store, ns, name, 1+rng.intn(4))
				want := ref.occurrencesByName(ns, name)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("step %d OccurrencesByName(%v,%q) = %#v, want %#v", step, ns, name, got, want)
				}
			}
		}
	}
}

// closedStoreOccurrenceLookupGuard documents the ErrClosed contract checked in
// testOccurrencesByNameClosed: it exists to keep the subtest name meaningful.
func testOccurrencesByNameClosed(t *testing.T, opts Options) {
	store := openNew(t, opts)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := store.OccurrencesByName(canceled, model.NameSpaceOrdinary, "x", 0, index.OccurrenceCursor{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("OccurrencesByName canceled err = %v, want context.Canceled", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	_, err = store.OccurrencesByName(context.Background(), model.NameSpaceOrdinary, "x", 0, index.OccurrenceCursor{})
	if !errors.Is(err, index.ErrClosed) {
		t.Fatalf("OccurrencesByName after close err = %v, want ErrClosed", err)
	}
}
