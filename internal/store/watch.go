package store

import (
	"runtime"
	"time"

	"github.com/fsnotify/fsnotify"
)

// WatchWrites hints that a new transaction may be visible. Register before
// reading. The WAL can change before commit and a filesystem may drop events
// or not support watches at all, so callers still need a timer.
func (s *Store) WatchWrites() (<-chan time.Time, func()) {
	// Windows may defer last-write notifications until writers close their
	// handles. SQLite keeps the WAL open through the wait itself.
	if runtime.GOOS == "windows" {
		t := time.NewTicker(50 * time.Millisecond)
		return t.C, t.Stop
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, func() {}
	}
	stop := func() { _ = w.Close() } // Best effort, like the hints themselves.
	if err := w.Add(s.path + "-wal"); err != nil {
		stop()
		return nil, func() {}
	}
	hints := make(chan time.Time, 1)
	go func() {
		var pending <-chan time.Time
		for {
			select {
			case event, ok := <-w.Events:
				if !ok {
					return
				}
				if event.Has(fsnotify.Write) && pending == nil {
					// Group a burst of page writes and let SQLite publish its commit.
					// Continuous writes must not postpone a lookup indefinitely.
					pending = time.After(5 * time.Millisecond)
				}
			case at := <-pending:
				pending = nil
				select {
				case hints <- at:
				default:
				}
			case _, ok := <-w.Errors:
				if !ok {
					return
				}
				// The next timer tick also covers an overflowing event queue.
			}
		}
	}()
	return hints, stop
}
