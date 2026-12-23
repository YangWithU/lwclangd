package gotree_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/parsetest"
)

func largeLimitSource() []byte {
	return []byte(strings.Repeat("int limit_fn(int x) { return x + 1; }\n", 2000))
}

func TestTimeoutStopPartialTree(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{Timeout: time.Nanosecond})
	src := largeLimitSource()
	tree, err := rt.Parse(context.Background(), model.LangC, src)
	if !errors.Is(err, parse.ErrStopped) {
		t.Fatalf("timeout error = %v, want ErrStopped", err)
	}
	var stop *parse.StopError
	if !errors.As(err, &stop) || stop.Reason != parse.StopTimeout || !stop.Partial {
		t.Fatalf("timeout StopError = %+v, want timeout partial", stop)
	}
	if tree == nil {
		t.Fatal("timeout must return the partial tree alongside ErrStopped")
	}
	defer tree.Release()
	if stopped, reason := tree.Stopped(); !stopped || reason != parse.StopTimeout {
		t.Fatalf("partial tree Stopped = %v,%v, want true,timeout", stopped, reason)
	}
	root := tree.Root()
	if !root.Valid() {
		t.Fatal("partial tree root is invalid")
	}
	root.Walk(func(n parse.Node) bool {
		span := n.Span()
		if span.End < span.Start || uint64(span.End) > uint64(len(src)) {
			t.Errorf("partial tree span out of bounds: %v", span)
		}
		return true
	})
}

func TestMemoryBudgetStopPartialTree(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{MemoryBudgetBytes: 1 << 20})
	src := largeLimitSource()
	tree, err := rt.Parse(context.Background(), model.LangC, src)
	if !errors.Is(err, parse.ErrStopped) {
		t.Fatalf("memory budget error = %v, want ErrStopped", err)
	}
	var stop *parse.StopError
	if !errors.As(err, &stop) || stop.Reason != parse.StopMemoryBudget || !stop.Partial {
		t.Fatalf("memory budget StopError = %+v, want memory_budget partial", stop)
	}
	if tree == nil {
		t.Fatal("memory budget stop must return the partial tree alongside ErrStopped")
	}
	defer tree.Release()
	if stopped, reason := tree.Stopped(); !stopped || reason != parse.StopMemoryBudget {
		t.Fatalf("partial tree Stopped = %v,%v, want true,memory_budget", stopped, reason)
	}
	if !tree.Root().Valid() {
		t.Fatal("partial tree root is invalid")
	}
}

func TestWorkLimitsFreshAndReparseFallback(t *testing.T) {
	// A high node limit still forces Reparse onto the fresh path, which must
	// produce the same clean tree as a normal fresh parse.
	rt := newTestRuntime(t, parse.Config{WorkLimits: &parse.WorkLimits{NodeLimit: 100000}})
	src := []byte("int base_fn(int x) { return x + 1; }\n")
	old := parseBytes(t, rt, model.LangC, src)
	oldRoot := old.Root()
	edit, next := parsetest.MakeByteEdit(src, len(src), len(src), "int tail_fn(void) { return 0; }\n")
	inc, err := rt.Reparse(context.Background(), model.LangC, next, old, []parse.Edit{edit})
	if err != nil {
		t.Fatalf("WorkLimits Reparse: %v", err)
	}
	if !old.Released() || oldRoot.Valid() {
		t.Fatal("old tree/nodes must be invalid after WorkLimits Reparse")
	}
	fresh := parseBytes(t, rt, model.LangC, next)
	defer fresh.Release()
	defer inc.Release()
	requireSameStructure(t, inc, fresh, "work_limits_reparse")

	// Iteration limits stop fresh parses and map to StopWorkLimit.
	iterRT := newTestRuntime(t, parse.Config{WorkLimits: &parse.WorkLimits{IterationLimit: 1}})
	iterTree, err := iterRT.Parse(context.Background(), model.LangC, []byte(strings.Repeat("int f(int x) { return x; }\n", 64)))
	if !errors.Is(err, parse.ErrStopped) {
		t.Fatalf("iteration limit error = %v, want ErrStopped", err)
	}
	var stop *parse.StopError
	if !errors.As(err, &stop) || stop.Reason != parse.StopWorkLimit {
		t.Fatalf("iteration limit StopError = %+v, want work_limit", stop)
	}
	if iterTree != nil {
		if !stop.Partial {
			t.Fatal("partial tree returned but StopError.Partial is false")
		}
		if stopped, reason := iterTree.Stopped(); !stopped || reason != parse.StopWorkLimit {
			t.Fatalf("iteration partial tree Stopped = %v,%v", stopped, reason)
		}
		iterTree.Release()
	}
}

func TestMaxSourceBytesBoundary(t *testing.T) {
	rt := newTestRuntime(t, parse.Config{MaxSourceBytes: 8})
	if _, err := rt.Parse(context.Background(), model.LangC, []byte("int xyz;")); err != nil {
		t.Fatalf("source at limit rejected: %v", err)
	}
	if _, err := rt.Parse(context.Background(), model.LangC, []byte("int xyzw;")); !errors.Is(err, parse.ErrTooLarge) {
		t.Fatalf("source over limit error = %v, want ErrTooLarge", err)
	}
	if _, err := rt.ParseUTF16(context.Background(), model.LangC, []uint16{'i', 'n', 't', ' '}); err != nil {
		t.Fatalf("UTF-16 source at limit rejected: %v", err)
	}
	if _, err := rt.ParseUTF16(context.Background(), model.LangC, []uint16{'i', 'n', 't', ' ', 'x'}); !errors.Is(err, parse.ErrTooLarge) {
		t.Fatalf("UTF-16 source over limit error = %v, want ErrTooLarge", err)
	}
}
