package store

import (
	"testing"
	"time"
)

const (
	testClient = "claude"
	testPid    = 4242
	testStart  = 1754280000123
)

func hostRecord(id string) SessionRecord {
	return SessionRecord{
		ID: id, Tool: testClient, Root: "/tmp/workspace",
		HostClient: testClient, HostPid: testPid, HostStart: testStart,
	}
}

func lookup(t *testing.T, s *Store, pid int, start int64) string {
	t.Helper()
	id, err := s.SessionByHost(t.Context(), testClient, pid, start, DefaultStale)
	if err != nil {
		t.Fatalf("SessionByHost: %v", err)
	}
	return id
}

// TestBothUpsertsKeepThePurpose covers a preservation rule that lives in two
// statements.
//
// RecordSession branches on whether host detection found a process, and each
// branch carries its own ON CONFLICT clause. A hook-level test cannot choose
// which one runs — that depends on walking the real process ancestry — so it
// would pin whichever branch the machine happened to take and leave the other
// free to blank the column. Calling RecordSession directly with HostPid 0 and
// then with a real-looking pid is what makes both reachable.
//
// The rule being pinned: a hook with no prompt (SessionStart, Stop) must refresh
// the heartbeat without erasing what the session already said it was doing.
func TestBothUpsertsKeepThePurpose(t *testing.T) {
	for _, tc := range []struct {
		name string
		pid  int
	}{
		{"hostless upsert", 0},
		{"host-bound upsert", testPid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			first := SessionRecord{
				ID: "s1", Tool: testClient, Root: "/tmp/workspace",
				HostClient: testClient, HostPid: tc.pid, HostStart: testStart,
				Purpose: "wire up the roster",
			}
			if err := s.RecordSession(t.Context(), first); err != nil {
				t.Fatalf("RecordSession: %v", err)
			}

			// The same session heartbeating from an event that carries no
			// prompt at all.
			second := first
			second.Purpose = ""
			if err := s.RecordSession(t.Context(), second); err != nil {
				t.Fatalf("RecordSession without a purpose: %v", err)
			}

			var got string
			if err := s.DB().QueryRowContext(t.Context(),
				"SELECT COALESCE(purpose, '') FROM sessions WHERE session_id = ?", "s1").Scan(&got); err != nil {
				t.Fatalf("read purpose: %v", err)
			}
			if got != "wire up the roster" {
				t.Errorf("purpose = %q after a promptless heartbeat, want it preserved", got)
			}
		})
	}
}

// TestPurposeIsReplacedByALaterPrompt is the other half: preservation must not
// become immutability, or the column would freeze on a session's first prompt
// and describe work that finished hours ago.
func TestPurposeIsReplacedByALaterPrompt(t *testing.T) {
	s, _ := newStore(t)
	rec := hostRecord("s1")
	rec.Purpose = "first thing"
	if err := s.RecordSession(t.Context(), rec); err != nil {
		t.Fatalf("RecordSession: %v", err)
	}
	rec.Purpose = "second thing"
	if err := s.RecordSession(t.Context(), rec); err != nil {
		t.Fatalf("RecordSession again: %v", err)
	}

	var got string
	if err := s.DB().QueryRowContext(t.Context(),
		"SELECT COALESCE(purpose, '') FROM sessions WHERE session_id = ?", "s1").Scan(&got); err != nil {
		t.Fatalf("read purpose: %v", err)
	}
	if got != "second thing" {
		t.Errorf("purpose = %q, want the later prompt", got)
	}
}

func TestRecordSessionBindsHost(t *testing.T) {
	s, _ := newStore(t)
	if err := s.RecordSession(t.Context(), hostRecord("s1")); err != nil {
		t.Fatalf("RecordSession: %v", err)
	}
	if got := lookup(t, s, testPid, testStart); got != "s1" {
		t.Errorf("SessionByHost = %q, want %q", got, "s1")
	}
}

// TestRecordSessionTransfersHostKey is the /clear-and-resume case: the same
// host process reports a new session id. The key must move, leaving exactly one
// holder — the unique index would reject the write outright if the old row kept
// it, and a reader must never see the superseded session.
func TestRecordSessionTransfersHostKey(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()

	if err := s.RecordSession(ctx, hostRecord("s1")); err != nil {
		t.Fatalf("record first: %v", err)
	}
	if err := s.RecordSession(ctx, hostRecord("s2")); err != nil {
		t.Fatalf("record second: %v", err)
	}

	if got := lookup(t, s, testPid, testStart); got != "s2" {
		t.Errorf("SessionByHost = %q, want the new session %q", got, "s2")
	}

	// The superseded session survives as a row — it may still own aliases and
	// undelivered mail — but no longer answers to the host key.
	var holders int
	if err := s.db.QueryRowContext(ctx,
		"SELECT count(*) FROM sessions WHERE host_pid = ?", testPid).Scan(&holders); err != nil {
		t.Fatalf("count holders: %v", err)
	}
	if holders != 1 {
		t.Errorf("%d sessions hold the host key, want 1", holders)
	}
	var exists int
	if err := s.db.QueryRowContext(ctx,
		"SELECT count(*) FROM sessions WHERE session_id = 's1'").Scan(&exists); err != nil {
		t.Fatalf("count s1: %v", err)
	}
	if exists != 1 {
		t.Error("the superseded session row was removed, want kept")
	}
}

// TestRecordSessionWithoutHostPreservesBinding covers a hook that momentarily
// cannot see its ancestry: refreshing the heartbeat must not cost the session
// the attribution it already had.
func TestRecordSessionWithoutHostPreservesBinding(t *testing.T) {
	s, fake := newStore(t)
	ctx := t.Context()

	if err := s.RecordSession(ctx, hostRecord("s1")); err != nil {
		t.Fatalf("record with host: %v", err)
	}
	fake.Advance(time.Minute)
	if err := s.RecordSession(ctx, SessionRecord{ID: "s1", Tool: testClient, Root: "/tmp/workspace"}); err != nil {
		t.Fatalf("record without host: %v", err)
	}

	if got := lookup(t, s, testPid, testStart); got != "s1" {
		t.Errorf("SessionByHost = %q, want %q — the binding was cleared", got, "s1")
	}
}

// TestSessionByHostRejectsReusedPid is why the start token exists. A later
// process inheriting the pid produces a different token, so the lookup misses
// rather than attributing a send to a dead session.
func TestSessionByHostRejectsReusedPid(t *testing.T) {
	s, _ := newStore(t)
	if err := s.RecordSession(t.Context(), hostRecord("s1")); err != nil {
		t.Fatalf("RecordSession: %v", err)
	}
	if got := lookup(t, s, testPid, testStart+1); got != "" {
		t.Errorf("SessionByHost with a different start token = %q, want none", got)
	}
	if got := lookup(t, s, testPid+1, testStart); got != "" {
		t.Errorf("SessionByHost with a different pid = %q, want none", got)
	}
}

// TestSessionByHostRejectsStaleHeartbeat covers the other failure this guards:
// the host is alive but its hooks stopped running, so what is recorded can no
// longer be trusted to describe the live session.
func TestSessionByHostRejectsStaleHeartbeat(t *testing.T) {
	s, fake := newStore(t)
	if err := s.RecordSession(t.Context(), hostRecord("s1")); err != nil {
		t.Fatalf("RecordSession: %v", err)
	}

	fake.Advance(DefaultStale - time.Minute)
	if got := lookup(t, s, testPid, testStart); got != "s1" {
		t.Errorf("just inside the window: got %q, want %q", got, "s1")
	}

	fake.Advance(2 * time.Minute) // now past DefaultStale
	if got := lookup(t, s, testPid, testStart); got != "" {
		t.Errorf("past the window: got %q, want none", got)
	}
}

func TestSessionByHostIgnoresInvalidPid(t *testing.T) {
	s, _ := newStore(t)
	for _, pid := range []int{0, 1, -1} {
		if got := lookup(t, s, pid, testStart); got != "" {
			t.Errorf("SessionByHost(pid=%d) = %q, want none", pid, got)
		}
	}
}

// TestRecordSessionRefreshesHeartbeatAndKeepsPMRef checks the two fields a
// repeat hook call must treat differently: the heartbeat always advances, while
// an omitted pm_ref leaves the stored one alone.
func TestRecordSessionRefreshesHeartbeatAndKeepsPMRef(t *testing.T) {
	s, fake := newStore(t)
	ctx := t.Context()

	rec := hostRecord("s1")
	rec.PMRef = "CORE/pager-core-delivery"
	if err := s.RecordSession(ctx, rec); err != nil {
		t.Fatalf("record: %v", err)
	}
	first := s.Now()

	fake.Advance(time.Hour)
	bare := hostRecord("s1") // no PMRef
	if err := s.RecordSession(ctx, bare); err != nil {
		t.Fatalf("re-record: %v", err)
	}

	var beat int64
	var pmRef string
	if err := s.db.QueryRowContext(ctx,
		"SELECT heartbeat_at, pm_ref FROM sessions WHERE session_id = 's1'").Scan(&beat, &pmRef); err != nil {
		t.Fatalf("read session: %v", err)
	}
	if beat <= first {
		t.Errorf("heartbeat_at = %d, want later than %d", beat, first)
	}
	if pmRef != "CORE/pager-core-delivery" {
		t.Errorf("pm_ref = %q, want it preserved", pmRef)
	}
}

func TestRecordSessionRejectsEmptyID(t *testing.T) {
	s, _ := newStore(t)
	if err := s.RecordSession(t.Context(), SessionRecord{Tool: testClient, Root: "/tmp/w"}); err == nil {
		t.Error("recorded a session with no id, want an error")
	}
}

// TestAPersonNeverHoldsAHostKey: an app attaches the person's inbox from
// whatever process it happens to run under. Taking the host key there would
// strip the agent session that really runs under that host of its attribution.
func TestAPersonNeverHoldsAHostKey(t *testing.T) {
	s, _ := newStore(t)
	if err := s.RecordSession(t.Context(), hostRecord("agent")); err != nil {
		t.Fatalf("record agent: %v", err)
	}
	person := hostRecord("person")
	person.Tool = ToolHuman
	if err := s.RecordSession(t.Context(), person); err != nil {
		t.Fatalf("record person: %v", err)
	}
	if got := lookup(t, s, testPid, testStart); got != "agent" {
		t.Errorf("host key resolves to %q, want the agent that held it", got)
	}
	if n := boundHosts(t, s, "person"); n != 0 {
		t.Errorf("the person's row holds a host process")
	}
}

// TestBecomingAPersonReleasesTheHost covers a row that was bound before it was
// attached as a person: keeping the key would attribute an agent's sends to it.
func TestBecomingAPersonReleasesTheHost(t *testing.T) {
	s, _ := newStore(t)
	if err := s.RecordSession(t.Context(), hostRecord("me")); err != nil {
		t.Fatalf("record: %v", err)
	}
	if err := s.RecordSession(t.Context(), SessionRecord{ID: "me", Tool: ToolHuman, Root: "/tmp/workspace"}); err != nil {
		t.Fatalf("record person: %v", err)
	}
	if n := boundHosts(t, s, "me"); n != 0 {
		t.Errorf("the host binding survived becoming a person")
	}
}

func boundHosts(t *testing.T, s *Store, session string) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRowContext(t.Context(), `
		SELECT count(*) FROM sessions
		 WHERE session_id = ? AND (host_client IS NOT NULL OR host_pid IS NOT NULL OR host_start IS NOT NULL)`,
		session).Scan(&n); err != nil {
		t.Fatalf("read host binding: %v", err)
	}
	return n
}
