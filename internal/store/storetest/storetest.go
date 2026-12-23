// Package storetest opens stores for the tests of the packages built on store.
package storetest

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/iMUngHee/pager/internal/clock"
	"github.com/iMUngHee/pager/internal/store"
)

// Workspace is the root AddSession's callers share.
const Workspace = "/tmp/workspace"

// Open returns an empty store in a temporary directory and the clock it reads.
func Open(t testing.TB) (*store.Store, *clock.Fake) {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 8, 4, 12, 0, 0, 0, time.UTC))
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), ".pager", "msg.db"), fake)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, fake
}

// AddSession records a Claude session, heard from at the clock's current time.
func AddSession(t testing.TB, st *store.Store, id, root, pmRef string) {
	t.Helper()
	if err := st.RecordSession(t.Context(), store.SessionRecord{
		ID: id, Tool: "claude", Root: root, PMRef: pmRef,
	}); err != nil {
		t.Fatalf("record session %s: %v", id, err)
	}
}

// BindHost gives a session a host process, which AddSession deliberately does
// not: a session is recorded by a hook whether or not detection found a host,
// so every reader has to answer for a session without one.
func BindHost(t testing.TB, st *store.Store, session string, pid int, start int64) {
	t.Helper()
	if _, err := st.Exec(t.Context(),
		"UPDATE sessions SET host_client = 'claude', host_pid = ?, host_start = ? WHERE session_id = ?",
		pid, start, session); err != nil {
		t.Fatalf("bind host to %s: %v", session, err)
	}
}

// InsertAlias writes an alias row in Workspace as given, for states no
// production path writes: a name holding '@' from before such names were
// refused, or, with no session, a name nobody holds. The schema permits the
// second, so queries have to answer for it, but nothing produces it.
func InsertAlias(t testing.TB, st *store.Store, alias, session string) {
	t.Helper()
	if _, err := st.Exec(t.Context(), `
		INSERT INTO aliases(alias, session_id, root, tool, updated_at)
		VALUES (?, NULLIF(?, ''), ?, 'claude', ?)`, alias, session, Workspace, st.Now()); err != nil {
		t.Fatalf("insert alias %s: %v", alias, err)
	}
}
