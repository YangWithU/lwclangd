package gotree_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/parsetest"
)

func TestConcurrentTreeReadsAndParentLinks(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})
	tree := parseBytes(t, rt, model.LangC, readFixture(t, "c/basic.c"))
	defer tree.Release()
	root := tree.Root()
	wantDigest, err := parsetest.DigestTree(tree)
	if err != nil {
		t.Fatalf("base digest: %v", err)
	}

	const goroutines = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, goroutines)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < 20; i++ {
				var walk func(n parse.Node) error
				walk = func(n parse.Node) error {
					if !n.Valid() {
						return fmt.Errorf("invalid node")
					}
					_ = n.Kind()
					_ = n.Field()
					_ = n.Text()
					sp, ep := n.Points()
					_, _ = sp, ep
					for c := 0; c < n.ChildCount(); c++ {
						child := n.Child(c)
						parent := child.Parent()
						if !parent.Valid() || parent.Kind() != n.Kind() || parent.Span() != n.Span() {
							return fmt.Errorf("parent mismatch for %s", child.Kind())
						}
						if err := walk(child); err != nil {
							return err
						}
					}
					return nil
				}
				if err := walk(root); err != nil {
					errCh <- err
					return
				}
				count := 0
				if err := rt.Query(context.Background(), model.LangC, tree, parse.QueryAll, func(parse.Match) bool {
					count++
					return true
				}); err != nil {
					errCh <- err
					return
				}
				if count == 0 {
					errCh <- fmt.Errorf("concurrent query returned no matches")
					return
				}
				if _, err := rt.Tags(context.Background(), model.LangC, tree); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent read error: %v", err)
	}
	gotDigest, err := parsetest.DigestTree(tree)
	if err != nil {
		t.Fatalf("post-read digest: %v", err)
	}
	if gotDigest != wantDigest {
		t.Fatal("tree changed during concurrent reads")
	}
}

func TestConcurrentParseAndIndependentReparse(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{})
	cSrc := readFixture(t, "c/basic.c")
	cppSrc := readFixture(t, "cpp/basic.cpp")

	tmpC := parseBytes(t, rt, model.LangC, cSrc)
	wantC, err := parsetest.DigestNode(tmpC.Root())
	tmpC.Release()
	if err != nil {
		t.Fatalf("C base digest: %v", err)
	}
	tmpCPP := parseBytes(t, rt, model.LangCPP, cppSrc)
	wantCPP, err := parsetest.DigestNode(tmpCPP.Root())
	tmpCPP.Release()
	if err != nil {
		t.Fatalf("C++ base digest: %v", err)
	}

	const goroutines = 6
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, goroutines)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			<-start
			for i := 0; i < 6; i++ {
				lang := model.LangC
				src := cSrc
				want := wantC
				if (g+i)%2 == 1 {
					lang = model.LangCPP
					src = cppSrc
					want = wantCPP
				}
				tree, err := rt.Parse(context.Background(), lang, src)
				if err != nil {
					errCh <- err
					return
				}
				got, err := parsetest.DigestNode(tree.Root())
				if err != nil {
					tree.Release()
					errCh <- err
					return
				}
				if got != want {
					tree.Release()
					errCh <- fmt.Errorf("concurrent parse digest mismatch")
					return
				}

				// Each goroutine owns its tree and performs an independent Reparse.
				edit, next := parsetest.MakeByteEdit(src, len(src), len(src), "int concurrent_tail;\n")
				reparsed, err := rt.Reparse(context.Background(), lang, next, tree, []parse.Edit{edit})
				if err != nil {
					errCh <- err
					return
				}
				fresh, err := rt.Parse(context.Background(), lang, next)
				if err != nil {
					reparsed.Release()
					errCh <- err
					return
				}
				d1, e1 := parsetest.DigestTree(reparsed)
				d2, e2 := parsetest.DigestTree(fresh)
				reparsed.Release()
				fresh.Release()
				if e1 != nil || e2 != nil {
					errCh <- fmt.Errorf("digest error: %v / %v", e1, e2)
					return
				}
				if d1 != d2 {
					errCh <- fmt.Errorf("concurrent reparse digest mismatch")
					return
				}
			}
		}(g)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent parse/reparse error: %v", err)
	}
}
