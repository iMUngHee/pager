package store

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iMUngHee/pager/internal/clock"
)

func TestStartupCreditIsTakenOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "msg.db")
	// Each hook is a process of its own, so each racer has its own handle.
	var hooks [8]*Store
	for i := range hooks {
		st, err := Open(t.Context(), path, clock.System{})
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		defer st.Close()
		hooks[i] = st
	}

	// How the calls interleave differs from run to run, so they race many times.
	for round := range 50 {
		// A second grant adds nothing: one startup, one pass.
		for range 2 {
			if err := hooks[0].GrantStartupCredit(t.Context(), "s1"); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := hooks[0].TakeStartupCredit(t.Context(), "s2"); got || err != nil {
			t.Fatalf("another session took the credit: got=%v err=%v", got, err)
		}
		var taken atomic.Int32
		var workers sync.WaitGroup
		for _, st := range hooks {
			workers.Go(func() {
				got, err := st.TakeStartupCredit(t.Context(), "s1")
				if err != nil {
					t.Error(err)
				}
				if got {
					taken.Add(1)
				}
			})
		}
		workers.Wait()
		if n := taken.Load(); n != 1 {
			t.Fatalf("round %d: credit taken %d times, want exactly once", round, n)
		}
	}
}

// Every Codex prompt asks for the credit, and almost none has one.
func TestAnAbsentStartupCreditNeedsNoWriteLock(t *testing.T) {
	st, _ := newStore(t)
	holdWriteLock(t, st.path)

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if got, err := st.TakeStartupCredit(ctx, "s1"); got || err != nil {
		t.Fatalf("take with no credit = %v, %v; want false without the lock", got, err)
	}
}
