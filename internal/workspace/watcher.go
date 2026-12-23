package workspace

import (
	"fmt"
	"sync"

	"github.com/fsnotify/fsnotify"
)

// FSWatcher adapts fsnotify to the Watcher port. It watches exactly the
// directories passed to Add; recursive watching is the workspace's job.
type FSWatcher struct {
	w         *fsnotify.Watcher
	events    chan Event
	errs      chan error
	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
	closeErr  error
}

// NewFSWatcher creates a real fsnotify-backed watcher.
func NewFSWatcher() (*FSWatcher, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("workspace: create fsnotify watcher: %w", err)
	}
	f := &FSWatcher{
		w:      fw,
		events: make(chan Event, 256),
		errs:   make(chan error, 16),
		done:   make(chan struct{}),
	}
	f.wg.Add(1)
	go f.forward()
	return f, nil
}

func (f *FSWatcher) forward() {
	defer f.wg.Done()
	defer close(f.events)
	defer close(f.errs)
	evCh := f.w.Events
	errCh := f.w.Errors
	for evCh != nil || errCh != nil {
		select {
		case <-f.done:
			return
		case ev, ok := <-evCh:
			if !ok {
				evCh = nil
				continue
			}
			normalized, keep := normalizeFSNotifyEvent(ev)
			if !keep {
				continue
			}
			select {
			case f.events <- normalized:
			case <-f.done:
				return
			}
		case err, ok := <-errCh:
			if !ok {
				errCh = nil
				continue
			}
			if err == nil {
				continue
			}
			select {
			case f.errs <- err:
			case <-f.done:
				return
			}
		}
	}
}

func normalizeFSNotifyEvent(ev fsnotify.Event) (Event, bool) {
	var kind EventKind
	switch {
	case ev.Op&fsnotify.Create != 0:
		kind = EventCreate
	case ev.Op&fsnotify.Remove != 0:
		kind = EventRemove
	case ev.Op&fsnotify.Rename != 0:
		kind = EventRename
	case ev.Op&fsnotify.Write != 0:
		kind = EventWrite
	case ev.Op&fsnotify.Chmod != 0:
		kind = EventChmod
	default:
		return Event{}, false
	}
	return Event{Path: ev.Name, Kind: kind}, true
}

// Add watches dir without recursion.
func (f *FSWatcher) Add(dir string) error {
	if err := f.w.Add(dir); err != nil {
		return fmt.Errorf("workspace: watch %s: %w", dir, err)
	}
	return nil
}

// Remove stops watching dir.
func (f *FSWatcher) Remove(dir string) error {
	if err := f.w.Remove(dir); err != nil {
		return fmt.Errorf("workspace: unwatch %s: %w", dir, err)
	}
	return nil
}

// Events returns normalized filesystem events.
func (f *FSWatcher) Events() <-chan Event { return f.events }

// Errors returns watcher errors, including overflow notifications.
func (f *FSWatcher) Errors() <-chan error { return f.errs }

// Close stops the watcher and closes its channels. It is idempotent.
func (f *FSWatcher) Close() error {
	f.closeOnce.Do(func() {
		close(f.done)
		f.closeErr = f.w.Close()
		f.wg.Wait()
	})
	return f.closeErr
}
