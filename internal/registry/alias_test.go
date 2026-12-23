package registry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/store/storetest"
)

const (
	workspace = storetest.Workspace
	tool      = "claude"
	stale     = store.DefaultStale
)

// unseen observes nothing about any session.
func unseen(context.Context, presence.Session) presence.Evidence { return presence.Evidence{} }

func mustSetAlias(t *testing.T, st *store.Store, alias, session string) {
	t.Helper()
	ok, err := SetAlias(t.Context(), st, alias, session)
	if err != nil {
		t.Fatalf("SetAlias(%s, %s): %v", alias, session, err)
	}
	if !ok {
		t.Fatalf("SetAlias(%s, %s) did not take effect", alias, session)
	}
}

// addPending queues an undelivered message for an alias.
func addPending(t *testing.T, st *store.Store, alias string) {
	t.Helper()
	if _, err := st.DB().ExecContext(t.Context(),
		"INSERT INTO messages(alias, body, hop, origin, created_at) VALUES (?, 'body', 0, 'human', ?)",
		alias, st.Now()); err != nil {
		t.Fatalf("queue message for %s: %v", alias, err)
	}
}

// leaseGeneration is an alias's takeover counter.
func leaseGeneration(t *testing.T, st *store.Store, alias string) int {
	t.Helper()
	var gen int
	if err := st.QueryRowContext(t.Context(),
		"SELECT lease_generation FROM aliases WHERE alias = ?", alias).Scan(&gen); err != nil {
		t.Fatalf("read lease generation of %s: %v", alias, err)
	}
	return gen
}

func aliasHolder(t *testing.T, st *store.Store, alias string) string {
	t.Helper()
	var holder string
	if err := st.DB().QueryRowContext(t.Context(),
		"SELECT COALESCE(session_id, '') FROM aliases WHERE alias = ?", alias).Scan(&holder); err != nil {
		t.Fatalf("read holder of %s: %v", alias, err)
	}
	return holder
}

func TestResolveTargetTierOrder(t *testing.T) {
	st, _ := storetest.Open(t)
	ctx := t.Context()

	storetest.AddSession(t, st, "session-alpha", workspace, "CORE/pager-core-delivery")
	storetest.AddSession(t, st, "session-beta", workspace, "")
	mustSetAlias(t, st, "inbox", "session-alpha")
	mustSetAlias(t, st, "review-queue", "session-beta")

	for _, tc := range []struct{ name, ref, wantAlias string }{
		{"exact alias", "inbox", "inbox"},
		{"exact session id", "session-beta", "review-queue"},
		{"pm_ref suffix", "pager-core-delivery", "inbox"},
		{"full pm_ref", "CORE/pager-core-delivery", "inbox"},
		{"unique substring", "review", "review-queue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveTarget(ctx, st, tc.ref, stale, unseen)
			if err != nil {
				t.Fatalf("ResolveTarget(%q): %v", tc.ref, err)
			}
			if got.Alias != tc.wantAlias {
				t.Errorf("alias = %q, want %q", got.Alias, tc.wantAlias)
			}
		})
	}
}

// TestResolveTargetExactBeatsSubstring is why the tiers are ordered. "in" is a
// complete alias and also a substring of another; the exact match must win
// rather than the reference being called ambiguous.
func TestResolveTargetExactBeatsSubstring(t *testing.T) {
	st, _ := storetest.Open(t)
	storetest.AddSession(t, st, "s1", workspace, "")
	mustSetAlias(t, st, "in", "s1")
	mustSetAlias(t, st, "inbox", "s1")

	got, err := ResolveTarget(t.Context(), st, "in", stale, unseen)
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	if got.Alias != "in" {
		t.Errorf("alias = %q, want the exact match %q", got.Alias, "in")
	}
}

func TestResolveTargetAmbiguous(t *testing.T) {
	st, _ := storetest.Open(t)
	storetest.AddSession(t, st, "s1", workspace, "")
	mustSetAlias(t, st, "review-a", "s1")
	mustSetAlias(t, st, "review-b", "s1")

	_, err := ResolveTarget(t.Context(), st, "review", stale, unseen)
	var ambiguous *AmbiguousError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("err = %v, want an AmbiguousError", err)
	}
	if len(ambiguous.Candidates) != 2 {
		t.Errorf("candidates = %v, want both aliases", ambiguous.Candidates)
	}
}

// TestResolveTargetFoldsOneSession covers the regression automatic names would
// otherwise cause. Addressing a session by its id or its pm ref answers with
// every name that session holds, and once it holds two — the automatic one and
// one a person set — the old rule called that ambiguous and refused to deliver
// to a session that was never in doubt.
func TestResolveTargetFoldsOneSession(t *testing.T) {
	st, _ := storetest.Open(t)
	ctx := t.Context()
	storetest.AddSession(t, st, "s1", workspace, "CORE/some-item")

	if _, assigned, err := ensureAutoAlias(ctx, st, "s1", func(int) (string, error) { return "bavu", nil }); err != nil || !assigned {
		t.Fatalf("ensureAutoAlias: assigned %v, err %v", assigned, err)
	}
	mustSetAlias(t, st, "frontend", "s1")

	for _, ref := range []string{"s1", "some-item", "CORE/some-item"} {
		got, err := ResolveTarget(ctx, st, ref, stale, unseen)
		if err != nil {
			t.Fatalf("ResolveTarget(%q): %v", ref, err)
		}
		if got.SessionID != "s1" {
			t.Errorf("ResolveTarget(%q) session = %q, want %q", ref, got.SessionID, "s1")
		}
		if got.Alias != "frontend" {
			t.Errorf("ResolveTarget(%q) alias = %q, want the name the session is known by", ref, got.Alias)
		}
	}
}

// TestResolveTargetAmbiguousAcrossSessions is the boundary of that fold. Two
// sessions can carry the same pm ref, and collapsing those to one name would
// deliver to whichever happened to sort first — a wrong session, silently.
func TestResolveTargetAmbiguousAcrossSessions(t *testing.T) {
	st, _ := storetest.Open(t)
	storetest.AddSession(t, st, "s1", workspace, "CORE/shared")
	storetest.AddSession(t, st, "s2", workspace, "CORE/shared")
	mustSetAlias(t, st, "one", "s1")
	mustSetAlias(t, st, "two", "s2")

	_, err := ResolveTarget(t.Context(), st, "shared", stale, unseen)
	var ambiguous *AmbiguousError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("err = %v, want an AmbiguousError", err)
	}
	if len(ambiguous.Candidates) != 2 {
		t.Errorf("candidates = %v, want both sessions' names", ambiguous.Candidates)
	}
}

// TestResolveTargetSkipsDeadOnSubstring is the reason the live tier exists.
// Names are never reclaimed, so every session that ever ran leaves one behind,
// and without this the set a person picks from — what the roster shows — drifts
// away from the set a short reference is resolved against. An abbreviation that
// was unique when it was learned would start colliding with the name of a
// session that ended weeks ago.
func TestResolveTargetSkipsDeadOnSubstring(t *testing.T) {
	st, fake := storetest.Open(t)
	ctx := t.Context()

	storetest.AddSession(t, st, "departed", workspace, "")
	mustSetAlias(t, st, "fide", "departed")

	// Long enough that "departed" stops counting as reachable.
	fake.Advance(stale + time.Hour)
	storetest.AddSession(t, st, "here", workspace, "")
	mustSetAlias(t, st, "config", "here")

	got, err := ResolveTarget(ctx, st, "fi", stale, unseen)
	if err != nil {
		t.Fatalf(`ResolveTarget("fi"): %v`, err)
	}
	if got.Alias != "config" {
		t.Errorf("alias = %q, want the live %q — the dead name must not compete", got.Alias, "config")
	}
}

// TestResolveTargetAmbiguousAmongLive fixes the boundary of that skip. Two live
// names matching one reference is a real question for the person to answer, and
// the candidate list is the answer they act on — so a name nobody is behind has
// no business being in it.
func TestResolveTargetAmbiguousAmongLive(t *testing.T) {
	st, fake := storetest.Open(t)
	ctx := t.Context()

	storetest.AddSession(t, st, "departed", workspace, "")
	mustSetAlias(t, st, "review-old", "departed")

	fake.Advance(stale + time.Hour)
	storetest.AddSession(t, st, "s1", workspace, "")
	storetest.AddSession(t, st, "s2", workspace, "")
	mustSetAlias(t, st, "review-a", "s1")
	mustSetAlias(t, st, "review-b", "s2")

	_, err := ResolveTarget(ctx, st, "review", stale, unseen)
	var ambiguous *AmbiguousError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("err = %v, want an AmbiguousError", err)
	}
	for _, name := range ambiguous.Candidates {
		if name == "review-old" {
			t.Errorf("candidates = %v, want no name whose session is gone", ambiguous.Candidates)
		}
	}
	if len(ambiguous.Candidates) != 2 {
		t.Errorf("candidates = %v, want exactly the two live names", ambiguous.Candidates)
	}
}

// TestResolveTargetFallsBackToDead keeps the wider tier meaningful. Mail left
// for a name whose session ended is how a takeover starts — the message waits
// until someone claims the alias — so narrowing the search must not make those
// names unreachable, only outrankable.
func TestResolveTargetFallsBackToDead(t *testing.T) {
	st, fake := storetest.Open(t)
	ctx := t.Context()

	storetest.AddSession(t, st, "departed", workspace, "")
	mustSetAlias(t, st, "fide", "departed")
	fake.Advance(stale + time.Hour)

	got, err := ResolveTarget(ctx, st, "fid", stale, unseen)
	if err != nil {
		t.Fatalf(`ResolveTarget("fid"): %v`, err)
	}
	if got.Alias != "fide" {
		t.Errorf("alias = %q, want %q — with no live match the wider tier still answers", got.Alias, "fide")
	}
}

// TestResolveTargetExactReachesDead states the limit of the whole change: it
// touches how patterns are matched, never how a name is. Addressing a departed
// session by the name it was given is exactly what the orphan hint tells a
// person to do.
func TestResolveTargetExactReachesDead(t *testing.T) {
	st, fake := storetest.Open(t)
	ctx := t.Context()

	storetest.AddSession(t, st, "departed", workspace, "")
	mustSetAlias(t, st, "fide", "departed")

	fake.Advance(stale + time.Hour)
	storetest.AddSession(t, st, "here", workspace, "")
	mustSetAlias(t, st, "config", "here")

	got, err := ResolveTarget(ctx, st, "fide", stale, unseen)
	if err != nil {
		t.Fatalf(`ResolveTarget("fide"): %v`, err)
	}
	if got.Alias != "fide" {
		t.Errorf("alias = %q, want the exact %q", got.Alias, "fide")
	}
}

// TestPrunePreservesAutoName: names outlive the messages sent to them. Prune
// deletes messages only, and a name that disappeared with its last message
// would become free to hand to a different session — the surprise that
// automatic names are specifically built to avoid.
func TestPrunePreservesAutoName(t *testing.T) {
	st, fake := storetest.Open(t)
	ctx := t.Context()
	storetest.AddSession(t, st, "s1", workspace, "")
	name, _, err := ensureAutoAlias(ctx, st, "s1", func(int) (string, error) { return "bavu", nil })
	if err != nil {
		t.Fatalf("ensureAutoAlias: %v", err)
	}

	fake.Advance(store.DefaultRetention + time.Hour)
	if _, err := st.PruneNow(ctx, store.DefaultRetention, false); err != nil {
		t.Fatalf("PruneNow: %v", err)
	}

	if holder := aliasHolder(t, st, name); holder != "s1" {
		t.Errorf("after prune the name %q is held by %q, want %q", name, holder, "s1")
	}
}

func TestResolveTargetNoMatch(t *testing.T) {
	st, _ := storetest.Open(t)
	if _, err := ResolveTarget(t.Context(), st, "nobody", stale, unseen); !errors.Is(err, ErrNoTarget) {
		t.Errorf("err = %v, want ErrNoTarget", err)
	}
}

func TestSetAliasIsIdempotentForItsOwner(t *testing.T) {
	st, _ := storetest.Open(t)
	storetest.AddSession(t, st, "s1", workspace, "")
	mustSetAlias(t, st, "inbox", "s1")
	mustSetAlias(t, st, "inbox", "s1") // must not fail
}

func TestSetAliasRefusesAnotherSessionsAlias(t *testing.T) {
	st, _ := storetest.Open(t)
	storetest.AddSession(t, st, "s1", workspace, "")
	storetest.AddSession(t, st, "s2", workspace, "")
	mustSetAlias(t, st, "inbox", "s1")

	ok, err := SetAlias(t.Context(), st, "inbox", "s2")
	if err != nil {
		t.Fatalf("SetAlias: %v", err)
	}
	if ok {
		t.Error("a second session took the alias with SetAlias; that is ClaimAlias's job")
	}
	if got := aliasHolder(t, st, "inbox"); got != "s1" {
		t.Errorf("holder = %q, want %q", got, "s1")
	}
}

// TestNoAutomaticHandover is the misdelivery this design exists to prevent:
// matching workspace and a stale incumbent used to be enough to inherit an
// inbox, so today's session would silently receive yesterday's mail.
func TestNoAutomaticHandover(t *testing.T) {
	st, fake := storetest.Open(t)
	storetest.AddSession(t, st, "yesterday", workspace, "")
	mustSetAlias(t, st, "inbox", "yesterday")

	fake.Advance(stale + time.Hour) // yesterday's session goes stale
	storetest.AddSession(t, st, "today", workspace, "")

	if got := aliasHolder(t, st, "inbox"); got != "yesterday" {
		t.Errorf("holder = %q, want it unchanged at %q — attaching must not inherit", got, "yesterday")
	}
}

func TestClaimAliasTakesOverStaleHolder(t *testing.T) {
	st, fake := storetest.Open(t)
	ctx := t.Context()
	storetest.AddSession(t, st, "old", workspace, "")
	mustSetAlias(t, st, "inbox", "old")

	before := leaseGeneration(t, st, "inbox")

	fake.Advance(stale + time.Hour)
	storetest.AddSession(t, st, "new", workspace, "")

	ok, err := ClaimAlias(ctx, st, "inbox", "new", stale, unseen, ClaimOptions{AllowUnknown: true})
	if err != nil {
		t.Fatalf("ClaimAlias: %v", err)
	}
	if !ok {
		t.Fatal("claim of a stale alias failed")
	}
	if got := aliasHolder(t, st, "inbox"); got != "new" {
		t.Errorf("holder = %q, want %q", got, "new")
	}
	after := leaseGeneration(t, st, "inbox")
	if after != before+1 {
		t.Errorf("lease_generation = %d, want %d", after, before+1)
	}
}

// TestClaimRejectsLiveSession is the TOCTOU guard. The claimant observed the
// incumbent as stale, but the incumbent heartbeats before the claim lands. With
// the staleness test inside the UPDATE, the claim simply matches no rows.
func TestClaimRejectsLiveSession(t *testing.T) {
	st, fake := storetest.Open(t)
	ctx := t.Context()
	storetest.AddSession(t, st, "incumbent", workspace, "")
	mustSetAlias(t, st, "inbox", "incumbent")

	fake.Advance(stale + time.Hour)
	storetest.AddSession(t, st, "claimant", workspace, "")

	// ... and the incumbent comes back to life between observation and claim.
	storetest.AddSession(t, st, "incumbent", workspace, "")

	ok, err := ClaimAlias(ctx, st, "inbox", "claimant", stale, unseen, ClaimOptions{})
	if err != nil {
		t.Fatalf("ClaimAlias: %v", err)
	}
	if ok {
		t.Error("claimed an alias whose holder is alive")
	}
	if got := aliasHolder(t, st, "inbox"); got != "incumbent" {
		t.Errorf("holder = %q, want %q", got, "incumbent")
	}
}

// TestClaimRejectsForeignWorkspace proves the isolation is the CAS's own doing
// — there is no separate workspace check to forget.
func TestClaimRejectsForeignWorkspace(t *testing.T) {
	st, fake := storetest.Open(t)
	storetest.AddSession(t, st, "old", workspace, "")
	mustSetAlias(t, st, "inbox", "old")

	fake.Advance(stale + time.Hour)
	storetest.AddSession(t, st, "outsider", "/tmp/other-workspace", "")

	ok, err := ClaimAlias(t.Context(), st, "inbox", "outsider", stale, unseen, ClaimOptions{})
	if err != nil {
		t.Fatalf("ClaimAlias: %v", err)
	}
	if ok {
		t.Error("a session in another workspace claimed the alias")
	}
}

// TestClaimRejectsStaleClaimant closes the other half: a session that is itself
// gone cannot collect an inbox on its way out.
func TestClaimRejectsStaleClaimant(t *testing.T) {
	st, fake := storetest.Open(t)
	storetest.AddSession(t, st, "old", workspace, "")
	mustSetAlias(t, st, "inbox", "old")
	storetest.AddSession(t, st, "alsoOld", workspace, "")

	fake.Advance(stale + time.Hour) // both are now stale

	ok, err := ClaimAlias(t.Context(), st, "inbox", "alsoOld", stale, unseen, ClaimOptions{})
	if err != nil {
		t.Fatalf("ClaimAlias: %v", err)
	}
	if ok {
		t.Error("a stale session claimed the alias")
	}
}

func TestClaimRejectsUnknownSession(t *testing.T) {
	st, fake := storetest.Open(t)
	storetest.AddSession(t, st, "old", workspace, "")
	mustSetAlias(t, st, "inbox", "old")
	fake.Advance(stale + time.Hour)

	ok, err := ClaimAlias(t.Context(), st, "inbox", "never-attached", stale, unseen, ClaimOptions{})
	if err != nil {
		t.Fatalf("ClaimAlias: %v", err)
	}
	if ok {
		t.Error("a session that never attached claimed the alias")
	}
}

// TestConcurrentClaimAlias forces the race the CAS exists for: several live
// sessions all observe the same stale incumbent and claim at once.
func TestConcurrentClaimAlias(t *testing.T) {
	st, fake := storetest.Open(t)
	const claimants = 8

	storetest.AddSession(t, st, "old", workspace, "")
	mustSetAlias(t, st, "inbox", "old")
	fake.Advance(stale + time.Hour)
	for i := range claimants {
		storetest.AddSession(t, st, claimantID(i), workspace, "")
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	won := make([]bool, claimants)
	errs := make([]error, claimants)
	for i := range claimants {
		wg.Go(func() {
			<-start
			won[i], errs[i] = ClaimAlias(context.Background(), st, "inbox", claimantID(i), stale, unseen, ClaimOptions{AllowUnknown: true})
		})
	}
	close(start)
	wg.Wait()

	winners := 0
	for i, err := range errs {
		if err != nil {
			t.Fatalf("claimant %d: %v", i, err)
		}
		if won[i] {
			winners++
		}
	}
	if winners != 1 {
		t.Errorf("%d claimants won, want exactly 1", winners)
	}

	gen := leaseGeneration(t, st, "inbox")
	if gen != 1 {
		t.Errorf("lease_generation = %d, want 1 — one takeover, not %d", gen, gen)
	}
}

func claimantID(i int) string { return "claimant-" + string(rune('a'+i)) }

func TestClaimUsesEvidenceInsteadOfAge(t *testing.T) {
	for _, tc := range []struct {
		name, thread, host  string
		allow, recent, want bool
	}{
		{name: "old unknown refuses"},
		{name: "explicit old unknown", allow: true, want: true},
		{name: "recent unknown refuses override", allow: true, recent: true},
		{name: "old idle refuses override", thread: "idle", allow: true},
		{name: "old active refuses override", thread: "active", allow: true},
		{name: "unloaded is not proven gone", thread: "notLoaded"},
		{name: "system error is not proven gone", thread: "systemError"},
		{name: "shared gone is not proven gone", host: "gone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, fake := storetest.Open(t)
			if err := st.RecordSession(t.Context(), store.SessionRecord{ID: "old", Tool: "codex", Root: workspace}); err != nil {
				t.Fatal(err)
			}
			mustSetAlias(t, st, "inbox", "old")
			addPending(t, st, "inbox")
			if !tc.recent {
				fake.Advance(stale + time.Hour)
			}
			if err := st.RecordSession(t.Context(), store.SessionRecord{ID: "new", Tool: "codex", Root: workspace}); err != nil {
				t.Fatal(err)
			}
			probe := func(context.Context, presence.Session) presence.Evidence {
				return presence.Evidence{Thread: tc.thread, Host: tc.host}
			}
			orphans, err := OrphanAliases(t.Context(), st, workspace, "codex", stale, probe)
			if err != nil || len(orphans) != 0 {
				t.Fatalf("unknown/loaded holder suggested as orphan: %v %v", orphans, err)
			}
			ok, err := ClaimAlias(t.Context(), st, "inbox", "new", stale, probe, ClaimOptions{AllowUnknown: tc.allow})
			if err != nil || ok != tc.want {
				t.Fatalf("claim=%v err=%v want=%v", ok, err, tc.want)
			}
		})
	}
}

func TestClaimSnapshotRejectsChangesDuringProbe(t *testing.T) {
	for _, mutation := range []string{
		"UPDATE sessions SET heartbeat_at=heartbeat_at+1 WHERE session_id='old'",
		"UPDATE sessions SET host_client='codex',host_pid=9123,host_start=456 WHERE session_id='old'",
		"UPDATE aliases SET lease_generation=lease_generation+1 WHERE alias='inbox'",
		"UPDATE aliases SET session_id='other' WHERE alias='inbox'",
		"UPDATE sessions SET root='/other' WHERE session_id='old'",
	} {
		t.Run(mutation, func(t *testing.T) {
			st, fake := storetest.Open(t)
			storetest.AddSession(t, st, "old", workspace, "")
			mustSetAlias(t, st, "inbox", "old")
			fake.Advance(stale + time.Hour)
			storetest.AddSession(t, st, "new", workspace, "")
			storetest.AddSession(t, st, "other", workspace, "")
			probe := func(context.Context, presence.Session) presence.Evidence {
				if _, err := st.Exec(t.Context(), mutation); err != nil {
					t.Fatal(err)
				}
				return presence.Evidence{Host: "gone"}
			}
			ok, err := ClaimAlias(t.Context(), st, "inbox", "new", stale, probe, ClaimOptions{})
			if err != nil || ok {
				t.Fatalf("changed snapshot claimed: %v %v", ok, err)
			}
			if holder := aliasHolder(t, st, "inbox"); holder == "new" {
				t.Fatal("claimant owns changed alias")
			}
		})
	}
}

func TestClaimOverridePreservesClaimantConstraints(t *testing.T) {
	for _, kind := range []string{"foreign-root", "foreign-tool", "stale-claimant", "missing-claimant"} {
		t.Run(kind, func(t *testing.T) {
			st, fake := storetest.Open(t)
			storetest.AddSession(t, st, "old", workspace, "")
			mustSetAlias(t, st, "inbox", "old")
			if kind == "stale-claimant" {
				storetest.AddSession(t, st, "new", workspace, "")
			}
			fake.Advance(stale + time.Hour)
			if kind != "missing-claimant" && kind != "stale-claimant" {
				rec := store.SessionRecord{ID: "new", Root: workspace, Tool: tool}
				if kind == "foreign-root" {
					rec.Root = "/elsewhere"
				}
				if kind == "foreign-tool" {
					rec.Tool = "codex"
				}
				if err := st.RecordSession(t.Context(), rec); err != nil {
					t.Fatal(err)
				}
			}
			ok, err := ClaimAlias(t.Context(), st, "inbox", "new", stale, unseen, ClaimOptions{AllowUnknown: true})
			if err != nil || ok {
				t.Fatalf("claim=%v err=%v", ok, err)
			}
		})
	}
}

func TestClaimUnheldAndProvenGoneByDefault(t *testing.T) {
	for _, unheld := range []bool{false, true} {
		t.Run(fmt.Sprint(unheld), func(t *testing.T) {
			st, _ := storetest.Open(t)
			storetest.AddSession(t, st, "old", workspace, "")
			mustSetAlias(t, st, "inbox", "old")
			storetest.AddSession(t, st, "new", workspace, "")
			if unheld {
				if _, err := st.Exec(t.Context(), "UPDATE aliases SET session_id=NULL WHERE alias='inbox'"); err != nil {
					t.Fatal(err)
				}
			}
			ok, err := ClaimAlias(t.Context(), st, "inbox", "new", stale, func(context.Context, presence.Session) presence.Evidence { return presence.Evidence{Host: "gone"} }, ClaimOptions{})
			if err != nil || !ok {
				t.Fatalf("claim=%v err=%v", ok, err)
			}
			if holder := aliasHolder(t, st, "inbox"); holder != "new" {
				t.Fatalf("holder=%s", holder)
			}
		})
	}
}

// TestNobodyInheritsAPersonsInbox: takeover follows workspace and tool, so an
// agent working where the app was started is neither offered the inbox nor able
// to claim it, however long the person has been away.
func TestNobodyInheritsAPersonsInbox(t *testing.T) {
	st, fake := storetest.Open(t)
	if err := st.RecordSession(t.Context(), store.SessionRecord{ID: "P", Tool: store.ToolHuman, Root: workspace}); err != nil {
		t.Fatal(err)
	}
	mustSetAlias(t, st, "me", "P")
	addPending(t, st, "me")
	fake.Advance(store.DefaultStale * 2)
	storetest.AddSession(t, st, "A", workspace, "")
	refuseTakeover(t, st, "me")
}

// TestAnAgentsNameIsAPersonsOnceItsSessionIs: an alias copies its tool when it
// is made, so a session that becomes a person has to take its names along.
func TestAnAgentsNameIsAPersonsOnceItsSessionIs(t *testing.T) {
	st, fake := storetest.Open(t)
	storetest.AddSession(t, st, "P", workspace, "")
	mustSetAlias(t, st, "me", "P")
	if err := st.RecordSession(t.Context(), store.SessionRecord{ID: "P", Tool: store.ToolHuman}); err != nil {
		t.Fatal(err)
	}
	addPending(t, st, "me")
	fake.Advance(store.DefaultStale * 2)
	storetest.AddSession(t, st, "A", workspace, "")
	refuseTakeover(t, st, "me")
}

func refuseTakeover(t *testing.T, st *store.Store, alias string) {
	t.Helper()
	if ok, err := ClaimAlias(t.Context(), st, alias, "A", store.DefaultStale, unseen, ClaimOptions{AllowUnknown: true}); err != nil || ok {
		t.Errorf("claim = %v, %v; want refused", ok, err)
	}
	orphans, err := OrphanAliases(t.Context(), st, workspace, tool, store.DefaultStale,
		func(context.Context, presence.Session) presence.Evidence { return presence.Evidence{Host: "gone"} })
	if err != nil || len(orphans) != 0 {
		t.Errorf("the inbox was offered: %v, %v", orphans, err)
	}
}

func TestAliasRefusesWhatCouldForgeALine(t *testing.T) {
	st, _ := storetest.Open(t)
	storetest.AddSession(t, st, "A", workspace, "")
	for _, name := range []string{"a\nb", "a\x1b[2Jb", "a\u2028b", "a\u202eb"} {
		if ok, err := SetAlias(t.Context(), st, name, "A"); !errors.Is(err, ErrAliasUnprintable) || ok {
			t.Errorf("SetAlias(%q) = %v, %v; want ErrAliasUnprintable", name, ok, err)
		}
	}
	for _, name := range []string{"review-box", "검토 담당"} {
		if ok, err := SetAlias(t.Context(), st, name, "A"); err != nil || !ok {
			t.Errorf("SetAlias(%q) = %v, %v; want accepted", name, ok, err)
		}
	}
}

// TestStoredAliasCannotForgeALine covers names saved before they were checked.
func TestStoredAliasCannotForgeALine(t *testing.T) {
	const bad = "x\npager: forged"
	for what, out := range map[string]string{
		"orphan hint": RenderOrphanHint([]Orphan{{Alias: bad, Pending: 1}}),
		"ambiguity":   (&AmbiguousError{Ref: "x", Candidates: []string{bad, "y"}}).Error(),
		"unheld":      PresenceUnheld.Note(bad),
		"stranded":    PresenceStranded.Note(bad),
		"roster":      FormatRoster(RosterView{Entries: []RosterEntry{{Name: bad}}}, 0, false),
	} {
		if strings.Contains(out, "\npager: forged") {
			t.Errorf("%s printed a forged line:\n%s", what, out)
		}
	}
}

// TestSetAliasRefusesAt pins the rule that keeps name@peer unambiguous: no new
// local alias may be spelled like a remote address.
func TestSetAliasRefusesAt(t *testing.T) {
	st, _ := storetest.Open(t)
	storetest.AddSession(t, st, "s1", workspace, "")

	for _, name := range []string{"kipa@vm", "  kipa@vm  ", "@vm", "a@b@c"} {
		ok, err := SetAlias(t.Context(), st, name, "s1")
		if !errors.Is(err, ErrAliasHasAt) {
			t.Errorf("SetAlias(%q) err = %v, want ErrAliasHasAt", name, err)
		}
		if ok {
			t.Errorf("SetAlias(%q) reported success", name)
		}
	}
	var n int
	if err := st.DB().QueryRowContext(t.Context(),
		"SELECT count(*) FROM aliases WHERE instr(alias, '@') > 0").Scan(&n); err != nil {
		t.Fatalf("count aliases: %v", err)
	}
	if n != 0 {
		t.Errorf("%d aliases containing '@' were written", n)
	}

	mustSetAlias(t, st, "kipa", "s1") // an ordinary name is unaffected
}

// TestResolveExactIgnoresWiderTiers pins ResolveExact's own contract: the
// exact alias or nothing. A fragment that the wider tiers would accept is
// refused, which is what keeps a legacy alias containing '@' from being
// reached — or matched — by anything but its own spelling.
func TestResolveExactIgnoresWiderTiers(t *testing.T) {
	st, _ := storetest.Open(t)
	storetest.AddSession(t, st, "s1", workspace, "")
	storetest.InsertAlias(t, st, "old@box", "s1")

	if got, err := ResolveExact(t.Context(), st, "old@box"); err != nil || got.Alias != "old@box" || got.SessionID != "s1" {
		t.Errorf("ResolveExact(old@box) = %+v, %v", got, err)
	}
	if got, err := ResolveTarget(t.Context(), st, "old@bo", stale, unseen); err != nil || got.Alias != "old@box" {
		t.Fatalf("precondition: the wider tiers match old@bo to %+v, %v — this test proves nothing", got, err)
	}
	if got, err := ResolveExact(t.Context(), st, "old@bo"); !errors.Is(err, ErrNoTarget) {
		t.Errorf("ResolveExact(old@bo) = %+v, %v; want ErrNoTarget", got, err)
	}
}

// TestResolveTargetJudgesEveryCandidateAtOneTime: observing a quiet session can
// take a while, and two candidates heard from at the same moment must not end
// up on different sides of the staleness line because one was looked at later.
func TestResolveTargetJudgesEveryCandidateAtOneTime(t *testing.T) {
	st, fake := storetest.Open(t)
	storetest.AddSession(t, st, "quiet", workspace, "")
	mustSetAlias(t, st, "bx", "quiet")
	fake.Advance(2 * time.Second)
	for alias, session := range map[string]string{"ax": "first", "cx": "last"} {
		storetest.AddSession(t, st, session, workspace, "")
		mustSetAlias(t, st, alias, session)
	}
	fake.Advance(stale - 500*time.Millisecond)

	slow := func(context.Context, presence.Session) presence.Evidence {
		fake.Advance(time.Second)
		return presence.Evidence{}
	}
	got, err := ResolveTarget(t.Context(), st, "x", stale, slow)
	var ambiguous *AmbiguousError
	if !errors.As(err, &ambiguous) || len(ambiguous.Candidates) != 2 {
		t.Fatalf("ResolveTarget(x) = %+v, %v; want ax and cx reported as ambiguous", got, err)
	}
}
