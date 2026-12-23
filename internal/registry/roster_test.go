package registry

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/store/storetest"
)

// TestRosterNamesAndSkipsStale covers what the roster is for: it answers "who
// can I page", so a session that stopped heartbeating is not in it, and one
// that has no name yet is still shown by an address that works.
func TestRosterNamesAndSkipsStale(t *testing.T) {
	st, fake := storetest.Open(t)
	ctx := t.Context()
	storetest.AddSession(t, st, "named", workspace, "")
	storetest.AddSession(t, st, "nameless", workspace, "")
	if _, _, err := ensureAutoAlias(ctx, st, "named", func(int) (string, error) { return "bavu", nil }); err != nil {
		t.Fatalf("ensureAutoAlias: %v", err)
	}

	fake.Advance(stale + time.Hour)
	storetest.AddSession(t, st, "named", workspace, "")
	storetest.AddSession(t, st, "nameless", workspace, "")
	// This one last heartbeat was a day ago and never came back.
	storetest.AddSession(t, st, "gone", workspace, "")
	fake.Advance(stale + time.Hour)
	storetest.AddSession(t, st, "named", workspace, "")
	storetest.AddSession(t, st, "nameless", workspace, "")

	entries, err := Roster(ctx, st, stale, unseen, RosterOptions{})
	if err != nil {
		t.Fatalf("Roster: %v", err)
	}
	got := map[string]string{}
	for _, e := range entries.Entries {
		got[e.SessionID] = e.Name
	}
	if _, listed := got["gone"]; listed {
		t.Error("the roster lists a session that stopped heartbeating")
	}
	if got["named"] != "bavu" {
		t.Errorf("named session shows as %q, want %q", got["named"], "bavu")
	}
	if got["nameless"] != "nameless" {
		t.Errorf("a session with no name shows as %q, want its session id", got["nameless"])
	}
}

// TestFormatRosterRendersEveryColumn covers the rendering both `pager who` and
// msg_roster print, including all three HOST words.
//
// The seeded ages sit well inside their buckets so the LAST column cannot flake
// on a boundary.
func TestFormatRosterRendersEveryColumn(t *testing.T) {
	const now = int64(1_000_000_000_000)
	entries := []RosterEntry{
		{SessionID: "s-live", Name: "bavu", Tool: "claude", Root: "/tmp/one",
			LastSeen: now - 30_000, HostPid: 101, HostStart: 11},
		{SessionID: "s-gone", Name: "hica", Tool: "codex", Root: "/tmp/two",
			LastSeen: now - 5*60_000, HostPid: 102, HostStart: 22},
		{SessionID: "s-unknown", Name: "s-unknown", Tool: "claude", Root: "/tmp/three",
			LastSeen: now - 3*3_600_000},
	}
	for i, host := range []string{"live", "gone", "unknown"} {
		entries[i].State = presence.State{Evidence: presence.Evidence{Host: host, Thread: "unknown"}}
	}
	got := FormatRoster(RosterView{Entries: entries}, now, false)
	for _, want := range []string{
		"NAME", "TOOL", "ROOT", "HOST", "LAST",
		"bavu", "claude", "/tmp/one", "live", "just now",
		"hica", "codex", "/tmp/two", "gone", "5m ago",
		"s-unknown", "/tmp/three", "unknown", "3h ago",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the roster does not render %q:\n%s", want, got)
		}
	}

	// An empty roster is a sentence, not a bare header: the CLI said so first
	// and the MCP tool must not word it differently.
	if empty := FormatRoster(RosterView{}, now, false); empty != "no recent or confirmed available sessions\n" {
		t.Errorf("an empty roster rendered %q", empty)
	}
}

// TestRosterReadsAPreExistingSession is the migration's other half.
//
// ALTER TABLE ADD COLUMN leaves purpose NULL on every row that already existed,
// and database/sql refuses to scan NULL into a string. Without the COALESCE in
// Roster's SELECT the scan fails, and it fails for every session recorded before
// this shipped — which on the day it ships is all of them — so `pager who` and
// msg_roster would go down together rather than showing a blank column.
//
// The fixture leaves purpose untouched precisely because that is what a real
// upgraded row looks like; setting it to "" here would test nothing.
func TestRosterReadsAPreExistingSession(t *testing.T) {
	st, _ := storetest.Open(t)
	ctx := t.Context()
	storetest.AddSession(t, st, "upgraded", workspace, "")

	var isNull bool
	if err := st.DB().QueryRowContext(ctx,
		"SELECT purpose IS NULL FROM sessions WHERE session_id = ?", "upgraded").Scan(&isNull); err != nil {
		t.Fatalf("read purpose: %v", err)
	}
	if !isNull {
		t.Fatal("the fixture's purpose is not NULL — it no longer stands in for an upgraded row")
	}

	entries, err := Roster(ctx, st, stale, unseen, RosterOptions{})
	if err != nil {
		t.Fatalf("Roster over a row with a NULL purpose: %v", err)
	}
	if len(entries.Entries) != 1 {
		t.Fatalf("Roster returned %d entries, want 1", len(entries.Entries))
	}
	if entries.Entries[0].Purpose != "" {
		t.Errorf("Purpose = %q for a session that never had one, want empty", entries.Entries[0].Purpose)
	}
}

// TestRosterCarriesTheHostColumns pins the host columns to the fields they
// belong in, which the column count alone does not.
//
// Roster's SELECT and its Scan are positional, and heartbeat_at, host_start and
// host_pid are all integers: a swap among them compiles, runs, and hands back
// numbers that look like the ones asked for. TestRosterNamesAndSkipsStale reads
// only SessionID and Name, so it stays green through exactly that mistake — and
// the mistake ages every row wrong or calls a live session gone. The three
// seeded values are deliberately unlike each other so no two can be confused.
//
// The hostless session is the other half: those columns are nullable, and a
// session that never had a host detected must read as zero rather than fail the
// scan, because zero is what HostState answers "unknown" to.
func TestRosterCarriesTheHostColumns(t *testing.T) {
	st, _ := storetest.Open(t)
	ctx := t.Context()
	storetest.AddSession(t, st, "hosted", workspace, "")
	storetest.AddSession(t, st, "hostless", workspace, "")
	storetest.BindHost(t, st, "hosted", 4321, 111222333)
	heartbeat := st.Now()

	entries, err := Roster(ctx, st, stale, unseen, RosterOptions{})
	if err != nil {
		t.Fatalf("Roster: %v", err)
	}
	got := map[string]RosterEntry{}
	for _, e := range entries.Entries {
		got[e.SessionID] = e
	}

	hosted, ok := got["hosted"]
	if !ok {
		t.Fatal("the roster does not list the hosted session")
	}
	if hosted.HostPid != 4321 {
		t.Errorf("HostPid = %d, want 4321", hosted.HostPid)
	}
	if hosted.HostStart != 111222333 {
		t.Errorf("HostStart = %d, want 111222333", hosted.HostStart)
	}
	if hosted.LastSeen != heartbeat {
		t.Errorf("LastSeen = %d, want the heartbeat %d", hosted.LastSeen, heartbeat)
	}

	hostless, ok := got["hostless"]
	if !ok {
		t.Fatal("the roster does not list the session with no host")
	}
	if hostless.HostPid != 0 || hostless.HostStart != 0 {
		t.Errorf("a session with no host reads pid=%d start=%d, want both zero",
			hostless.HostPid, hostless.HostStart)
	}
}

func TestRosterAndSubstringKeepOldLoadedThreadsAfterHostKeyTransfer(t *testing.T) {
	st, fake := storetest.Open(t)
	for _, id := range []string{"idle", "active", "history"} {
		if err := st.RecordSession(t.Context(), store.SessionRecord{ID: id, Tool: "codex", Root: workspace, HostClient: "codex", HostPid: 4321, HostStart: 123}); err != nil {
			t.Fatal(err)
		}
	}
	mustSetAlias(t, st, "project-idle", "idle")
	mustSetAlias(t, st, "other-active", "active")
	mustSetAlias(t, st, "project-history", "history")
	fake.Advance(26*time.Hour + 31*time.Minute)
	probe := func(_ context.Context, s presence.Session) presence.Evidence {
		return presence.Evidence{Host: "live", Thread: map[string]string{"idle": "idle", "active": "active"}[s.ID]}
	}
	view, err := Roster(t.Context(), st, stale, probe, RosterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Entries) != 2 || view.HiddenUnknown != 1 {
		t.Fatalf("view=%+v", view)
	}
	for _, e := range view.Entries {
		if e.HostPid != 0 {
			t.Fatalf("shared key should have moved off loaded session: %+v", e)
		}
		if !e.State.Available || e.State.Recent {
			t.Fatalf("state=%+v", e.State)
		}
	}
	target, err := ResolveTarget(t.Context(), st, "project", stale, probe)
	if err != nil || target.SessionID != "idle" {
		t.Fatalf("target=%+v err=%v", target, err)
	}
	exact, err := ResolveTarget(t.Context(), st, "project-history", stale, probe)
	if err != nil || exact.SessionID != "history" {
		t.Fatalf("exact=%+v err=%v", exact, err)
	}
	if text := FormatRoster(view, st.Now(), false); !strings.Contains(text, "1 older session(s) have unknown presence") || !strings.Contains(text, "THREAD") {
		t.Fatalf("roster=%s", text)
	}
	all, err := Roster(t.Context(), st, stale, probe, RosterOptions{All: true})
	if err != nil || len(all.Entries) != 3 || all.HiddenUnknown != 0 {
		t.Fatalf("all=%+v err=%v", all, err)
	}
}

func TestFormatRosterIncludesPurposeOnlyWhenRequested(t *testing.T) {
	view := RosterView{Entries: []RosterEntry{{Name: "named", Tool: "claude", Root: "/repo", LastSeen: 100, State: presence.State{Evidence: presence.Evidence{Host: "unknown", Thread: "unknown"}}, Purpose: "Review stored messages"}}}
	with := FormatRoster(view, 100, true)
	without := FormatRoster(view, 100, false)
	if !strings.Contains(with, "PURPOSE") || !strings.Contains(with, "Review stored messages") {
		t.Fatalf("purpose output=%s", with)
	}
	if strings.Contains(without, "PURPOSE") || strings.Contains(without, "Review stored messages") {
		t.Fatalf("purpose leaked into compact roster=%s", without)
	}
}
