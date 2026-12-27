package indexer

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"sync"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

// dedupeKey identifies one queued version of a file. The content hash is the
// primary key; the flags hash is included so a flags change is not deduped
// against an older queued task with the same content.
type dedupeKey struct {
	file        model.FileID
	contentHash [32]byte
	flagsHash   [32]byte
}

type task struct {
	req       model.IndexRequest
	key       dedupeKey
	priority  Priority
	seq       int64
	ctx       context.Context
	stopWatch func() bool
}

type readyEntry struct {
	file     model.FileID
	task     *task
	priority Priority
	seq      int64
}

type readyHeap []*readyEntry

func (h readyHeap) Len() int { return len(h) }

func (h readyHeap) Less(i, j int) bool {
	if h[i].priority != h[j].priority {
		return h[i].priority > h[j].priority
	}
	return h[i].seq < h[j].seq
}

func (h readyHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h *readyHeap) Push(x any) { *h = append(*h, x.(*readyEntry)) }

func (h *readyHeap) Pop() any {
	old := *h
	n := len(old)
	e := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	return e
}

func initPool(ix *Indexer) {
	ix.cond = sync.NewCond(&ix.mu)
}

// Submit enqueues one file on the worker pool with workspace priority.
func (ix *Indexer) Submit(ctx context.Context, req model.IndexRequest) error {
	return ix.SubmitPriority(ctx, req, PriorityWorkspace)
}

// SubmitPriority enqueues one file with an explicit priority. Work with a
// higher priority runs first; work at the same priority is FIFO. A queued task
// with the same file, content hash and flags hash is deduplicated; a new
// content or flags version is enqueued and runs after earlier versions of the
// same file (per-file serialization).
func (ix *Indexer) SubmitPriority(ctx context.Context, req model.IndexRequest, pri Priority) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.File == 0 {
		return fmt.Errorf("indexer: submit: zero file id: %w", model.ErrInvalid)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("indexer: submit file %d: %w", req.File, err)
	}
	key := dedupeKey{
		file:        req.File,
		contentHash: contentHashFor(req),
		flagsHash:   flagsHashFor(req),
	}
	ix.mu.Lock()
	if ix.closed {
		ix.mu.Unlock()
		return fmt.Errorf("indexer: submit file %d: %w", req.File, model.ErrClosed)
	}
	if err := ctx.Err(); err != nil {
		ix.mu.Unlock()
		return fmt.Errorf("indexer: submit file %d: %w", req.File, err)
	}
	if existing, ok := ix.queuedKeys[key]; ok {
		ix.promoteLocked(existing, pri)
		ix.mu.Unlock()
		return nil
	}
	if busyKey, ok := ix.busy[req.File]; ok && busyKey == key {
		ix.mu.Unlock()
		return nil
	}
	if !ix.started {
		ix.startLocked()
	}
	t := &task{req: req, key: key, priority: pri, seq: ix.nextSeq, ctx: ctx}
	ix.nextSeq++
	wasEmpty := len(ix.pending[req.File]) == 0
	ix.pending[req.File] = append(ix.pending[req.File], t)
	ix.queuedKeys[key] = t
	ix.queued.Add(1)
	if wasEmpty {
		if _, busy := ix.busy[req.File]; !busy {
			heap.Push(&ix.ready, &readyEntry{file: req.File, task: t, priority: t.priority, seq: t.seq})
		}
	}
	if ctx.Done() != nil {
		t.stopWatch = context.AfterFunc(ctx, func() { ix.cancelQueued(t) })
	}
	ix.cond.Signal()
	status := ix.statusSnapshot()
	ix.mu.Unlock()
	ix.notify(status)
	return nil
}

func (ix *Indexer) promoteLocked(t *task, pri Priority) {
	if pri <= t.priority {
		return
	}
	t.priority = pri
	pend := ix.pending[t.req.File]
	if len(pend) == 0 || pend[0] != t {
		return
	}
	if _, busy := ix.busy[t.req.File]; busy {
		return
	}
	heap.Push(&ix.ready, &readyEntry{file: t.req.File, task: t, priority: t.priority, seq: t.seq})
}

func (ix *Indexer) startLocked() {
	ix.started = true
	ix.writeWG.Add(1)
	go ix.writer()
	for i := 0; i < ix.workers; i++ {
		ix.wg.Add(1)
		go ix.worker()
	}
}

func (ix *Indexer) worker() {
	defer ix.wg.Done()
	for {
		t, ok := ix.nextTask()
		if !ok {
			return
		}
		ix.processTask(t)
	}
}

func (ix *Indexer) nextTask() (*task, bool) {
	ix.mu.Lock()
	for {
		if ix.closed {
			ix.mu.Unlock()
			return nil, false
		}
		if t := ix.popReadyLocked(); t != nil {
			status := ix.statusSnapshot()
			ix.mu.Unlock()
			ix.notify(status)
			return t, true
		}
		ix.cond.Wait()
	}
}

func (ix *Indexer) popReadyLocked() *task {
	for ix.ready.Len() > 0 {
		entry := heap.Pop(&ix.ready).(*readyEntry)
		pend := ix.pending[entry.file]
		if len(pend) == 0 || pend[0] != entry.task {
			continue
		}
		if _, busy := ix.busy[entry.file]; busy {
			continue
		}
		t := pend[0]
		pend = pend[1:]
		if len(pend) == 0 {
			delete(ix.pending, entry.file)
		} else {
			ix.pending[entry.file] = pend
		}
		delete(ix.queuedKeys, t.key)
		if t.stopWatch != nil {
			t.stopWatch()
			t.stopWatch = nil
		}
		ix.busy[entry.file] = t.key
		ix.queued.Add(-1)
		ix.inFlight.Add(1)
		return t
	}
	return nil
}

func (ix *Indexer) finishTask(t *task, err error, pendingWrite bool) {
	ix.mu.Lock()
	delete(ix.busy, t.req.File)
	ix.inFlight.Add(-1)
	if pendingWrite {
		ix.pendingWrites.Add(-1)
	}
	if err == nil {
		ix.completed.Add(1)
	} else {
		ix.failed.Add(1)
		ix.recordFailure(err)
	}
	if pend := ix.pending[t.req.File]; len(pend) > 0 {
		head := pend[0]
		heap.Push(&ix.ready, &readyEntry{file: t.req.File, task: head, priority: head.priority, seq: head.seq})
		ix.cond.Signal()
	}
	status := ix.statusSnapshot()
	ix.mu.Unlock()
	if err != nil && ix.errHandler != nil {
		ix.errHandler(t.req, err)
	}
	ix.notify(status)
}

func (ix *Indexer) cancelQueued(t *task) {
	ix.mu.Lock()
	if ix.closed {
		ix.mu.Unlock()
		return
	}
	pend := ix.pending[t.req.File]
	idx := -1
	for i, p := range pend {
		if p == t {
			idx = i
			break
		}
	}
	if idx < 0 {
		ix.mu.Unlock()
		return
	}
	pend = append(pend[:idx], pend[idx+1:]...)
	if len(pend) == 0 {
		delete(ix.pending, t.req.File)
	} else {
		ix.pending[t.req.File] = pend
	}
	if ix.queuedKeys[t.key] == t {
		delete(ix.queuedKeys, t.key)
	}
	ix.queued.Add(-1)
	if idx == 0 && len(pend) > 0 {
		if _, busy := ix.busy[t.req.File]; !busy {
			head := pend[0]
			heap.Push(&ix.ready, &readyEntry{file: t.req.File, task: head, priority: head.priority, seq: head.seq})
		}
	}
	status := ix.statusSnapshot()
	ix.mu.Unlock()
	ix.notify(status)
}

// Shutdown stops accepting new Submit work, drops queued work, waits for
// in-flight tasks to finish and stops the worker pool. In-flight tasks are
// bounded by their request context; cancel request contexts before Shutdown to
// stop them early. Shutdown is idempotent.
func (ix *Indexer) Shutdown() {
	ix.mu.Lock()
	if ix.closed {
		done := ix.shutdownDone
		ix.mu.Unlock()
		<-done
		return
	}
	ix.closed = true
	started := ix.started
	var cleared int64
	for file, pend := range ix.pending {
		for _, t := range pend {
			if t.stopWatch != nil {
				t.stopWatch()
				t.stopWatch = nil
			}
			if ix.queuedKeys[t.key] == t {
				delete(ix.queuedKeys, t.key)
			}
			cleared++
		}
		delete(ix.pending, file)
	}
	ix.ready = nil
	if cleared > 0 {
		ix.queued.Add(-cleared)
	}
	ix.cond.Broadcast()
	status := ix.statusSnapshot()
	ix.mu.Unlock()
	if cleared > 0 {
		ix.notify(status)
	}
	ix.wg.Wait()
	if started {
		close(ix.writeCh)
		ix.writeWG.Wait()
	}
	close(ix.shutdownDone)
}

func (ix *Indexer) statusSnapshot() model.PipelineStatus {
	return model.PipelineStatus{
		Queued:        int(ix.queued.Load()),
		InFlight:      int(ix.inFlight.Load()),
		PendingWrites: int(ix.pendingWrites.Load()),
		Completed:     int(ix.completed.Load()),
		Failed:        int(ix.failed.Load()),
		Timeout:       int(ix.timeout.Load()),
		Budget:        int(ix.budget.Load()),
		TooLarge:      int(ix.tooLarge.Load()),
		OtherFailed:   int(ix.otherFailed.Load()),
	}
}

// recordFailure increments the per-cause failure counter for err.
func (ix *Indexer) recordFailure(err error) {
	var stop *parse.StopError
	if errors.As(err, &stop) {
		if stop.Reason == parse.StopTimeout {
			ix.timeout.Add(1)
		} else {
			ix.budget.Add(1)
		}
		return
	}
	if errors.Is(err, parse.ErrTooLarge) {
		ix.tooLarge.Add(1)
		return
	}
	ix.otherFailed.Add(1)
}

func (ix *Indexer) notify(st model.PipelineStatus) {
	if ix.progress != nil {
		ix.progress(st)
	}
}
