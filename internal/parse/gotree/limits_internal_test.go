package gotree

import (
	"context"
	"testing"
	"time"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

func TestCheckoutParserDefaultsAndReset(t *testing.T) {
	a := New(parse.Config{})
	defer a.Close()
	ls, err := a.stateFor(model.LangC)
	if err != nil {
		t.Fatalf("stateFor: %v", err)
	}

	p := a.checkoutParser(ls, 100, context.Background(), nil)
	if got := p.TimeoutMicros(); got != uint64((2 * time.Second).Microseconds()) {
		t.Fatalf("default timeout micros = %d, want 2000000", got)
	}
	if got := p.MemoryBudgetBytes(); got != 128<<20 {
		t.Fatalf("default memory budget for 100 bytes = %d, want 128 MiB", got)
	}
	if limits := p.ParseWorkLimits(); limits.IterationLimit != 0 || limits.NodeLimit != 0 {
		t.Fatalf("default work limits = %+v, want zero", limits)
	}
	a.releaseParser(ls, p)

	// Large inputs scale the default memory budget as max(128 MiB, 64*len).
	p = a.checkoutParser(ls, 4<<20, context.Background(), nil)
	if got := p.MemoryBudgetBytes(); got != 256<<20 {
		t.Fatalf("memory budget for 4 MiB = %d, want 256 MiB", got)
	}
	a.releaseParser(ls, p)

	custom := New(parse.Config{
		Timeout:           5 * time.Millisecond,
		MemoryBudgetBytes: 1 << 20,
		WorkLimits:        &parse.WorkLimits{IterationLimit: -2, NodeLimit: 3},
	})
	defer custom.Close()
	ls2, err := custom.stateFor(model.LangC)
	if err != nil {
		t.Fatalf("custom stateFor: %v", err)
	}
	p = custom.checkoutParser(ls2, 100, context.Background(), custom.cfg.WorkLimits)
	if got := p.TimeoutMicros(); got != 5000 {
		t.Fatalf("custom timeout micros = %d, want 5000", got)
	}
	if got := p.MemoryBudgetBytes(); got != 1<<20 {
		t.Fatalf("custom memory budget = %d, want 1 MiB", got)
	}
	limits := p.ParseWorkLimits()
	if limits.IterationLimit != 0 || limits.NodeLimit != 3 {
		t.Fatalf("custom work limits = %+v, want iteration 0 node 3", limits)
	}
	custom.releaseParser(ls2, p)

	// Release resets limits and budgets so pooled parsers do not leak state.
	p = custom.checkoutParser(ls2, 100, context.Background(), nil)
	if limits := p.ParseWorkLimits(); limits.IterationLimit != 0 || limits.NodeLimit != 0 {
		t.Fatalf("reused parser kept work limits: %+v", limits)
	}
	custom.releaseParser(ls2, p)

	// A context deadline shorter than the configured timeout wins.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	p = a.checkoutParser(ls, 100, ctx, nil)
	if got := p.TimeoutMicros(); got == 0 || got > uint64((100*time.Millisecond).Microseconds()) {
		t.Fatalf("deadline timeout micros = %d, want 1..100000", got)
	}
	a.releaseParser(ls, p)
}
