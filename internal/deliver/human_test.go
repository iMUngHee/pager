package deliver

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/store"
)

func person(t *testing.T, st *store.Store, session, alias string) {
	t.Helper()
	if err := st.RecordSession(t.Context(), store.SessionRecord{ID: session, Tool: store.ToolHuman, Root: workspace}); err != nil {
		t.Fatalf("record person: %v", err)
	}
	mustSetAlias(t, st, alias, session)
}

// TestMarkReadIsAllOrNothing: one id that is not the caller's refuses the whole
// call, so a mistake in a list can neither consume another inbox's mail nor
// half-apply to this one.
func TestMarkReadIsAllOrNothing(t *testing.T) {
	st, _ := newStore(t)
	person(t, st, "P", "me")
	inboxSession(t, st, "A", "agent")
	mine := queue(t, st, "me", "a", "for me")
	theirs := queue(t, st, "agent", "a", "for the agent")

	_, err := MarkRead(t.Context(), st, "P", []int64{mine, theirs, 999})
	var notYours *NotYoursError
	if !errors.As(err, &notYours) || !slices.Equal(notYours.IDs, []int64{theirs, 999}) {
		t.Fatalf("err = %v, want the two ids that are not in the inbox", err)
	}
	for _, id := range []int64{mine, theirs} {
		if _, ok := listedAt(t, st, id); ok {
			t.Errorf("#%d was marked by a refused call", id)
		}
	}
}

// TestMarkReadCanBeRepeated: an app that lost the answer calls again.
func TestMarkReadCanBeRepeated(t *testing.T) {
	st, fake := newStore(t)
	person(t, st, "P", "me")
	id := queue(t, st, "me", "a", "hello")

	if n, err := MarkRead(t.Context(), st, "P", []int64{id, id}); err != nil || n != 1 {
		t.Fatalf("first read = %d, %v; want 1", n, err)
	}
	first, _ := listedAt(t, st, id)
	fake.Advance(1)
	if n, err := MarkRead(t.Context(), st, "P", []int64{id}); err != nil || n != 0 {
		t.Fatalf("second read = %d, %v; want 0 and no error", n, err)
	}
	if again, _ := listedAt(t, st, id); again != first {
		t.Errorf("the first sighting moved from %d to %d", first, again)
	}
}

// TestMarkReadIgnoresMailWaitingToLeave: a legacy alias can be spelled like a
// remote address, and an outbound row under that spelling is nobody's inbox.
func TestMarkReadIgnoresMailWaitingToLeave(t *testing.T) {
	st, _ := newStore(t)
	person(t, st, "P", "me")
	id := queue(t, st, "me", "a", "leaving")
	if _, err := st.DB().ExecContext(t.Context(), "UPDATE messages SET dst_peer = 'vm' WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if _, err := MarkRead(t.Context(), st, "P", []int64{id}); err == nil {
		t.Error("an outbound message was accepted as inbox mail")
	}
}

// TestListSaysWhereAnAnswerGoes covers each kind of sender an app can meet.
func TestListSaysWhereAnAnswerGoes(t *testing.T) {
	st, _ := newStore(t)
	own, err := st.ID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	person(t, st, "P", "me")
	inboxSession(t, st, "A", "agent")
	if _, err := st.DB().ExecContext(t.Context(),
		"INSERT INTO peers(name, store_id, link_id, added_at) VALUES ('vm', 'remote-store', 'l', 0)"); err != nil {
		t.Fatal(err)
	}

	sent, err := Send(t.Context(), st, SendRequest{Alias: "me", Body: "from a session", Sender: "A", Label: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	anonymous := queue(t, st, "me", "human", "from nobody")
	relayed := func(peer, from any, srcID int) int64 {
		id := queue(t, st, "me", "kipa", "relayed")
		if _, err := st.DB().ExecContext(t.Context(),
			"UPDATE messages SET src_peer = ?, src_store = 'remote-store', src_id = ?, src_from = ? WHERE id = ?",
			peer, srcID, from, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	remote := relayed("vm", "kipa", 41)
	remoteAnonymous := relayed("vm", nil, 42)
	forgottenPeer := relayed("gone", "kipa", 43)

	want := map[int64]Listed{
		sent.ID:         {ReplyTo: "agent", SenderSession: "A", OriginStore: own, OriginID: sent.ID},
		anonymous:       {OriginStore: own, OriginID: anonymous},
		remote:          {ReplyTo: "kipa@vm", OriginStore: "remote-store", OriginID: 41},
		remoteAnonymous: {OriginStore: "remote-store", OriginID: 42},
		forgottenPeer:   {OriginStore: "remote-store", OriginID: 43},
	}
	got, err := List(t.Context(), st, "P", FilterAll, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("listed %d messages, want %d", len(got), len(want))
	}
	for _, m := range got {
		w := want[m.ID]
		if m.ReplyTo != w.ReplyTo || m.SenderSession != w.SenderSession || m.OriginStore != w.OriginStore || m.OriginID != w.OriginID {
			t.Errorf("#%d %q: reply %q session %q origin %s/%d, want %q %q %s/%d", m.ID, m.Body,
				m.ReplyTo, m.SenderSession, m.OriginStore, m.OriginID, w.ReplyTo, w.SenderSession, w.OriginStore, w.OriginID)
		}
	}
}

// TestExpectedHolderIsCheckedWithTheWrite: an answer written for one session
// must not land with whoever took its name in the meantime.
func TestExpectedHolderIsCheckedWithTheWrite(t *testing.T) {
	st, _ := newStore(t)
	inboxSession(t, st, "old", "agent")
	inboxSession(t, st, "new", "other")
	req := SendRequest{Alias: "agent", Body: "yes", Human: true, Label: "me", ExpectSession: "old",
		Metadata: Metadata{EventID: "e1"}}

	first, err := Send(t.Context(), st, req)
	if err != nil {
		t.Fatalf("send to the expected holder: %v", err)
	}
	if _, err := st.DB().ExecContext(t.Context(), "UPDATE aliases SET session_id = 'new' WHERE alias = 'agent'"); err != nil {
		t.Fatal(err)
	}

	// The retry of a send that succeeded still finds its message.
	again, err := Send(t.Context(), st, req)
	if err != nil || !again.Existing || again.ID != first.ID {
		t.Fatalf("retry = %+v, %v; want the first message", again, err)
	}
	req.EventID = "e2"
	if _, err := Send(t.Context(), st, req); !errors.Is(err, ErrHolderChanged) {
		t.Fatalf("send after the name moved: %v, want ErrHolderChanged", err)
	}
	var n int
	if err := st.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM messages").Scan(&n); err != nil || n != 1 {
		t.Errorf("%d messages stored (%v), want only the first", n, err)
	}
}

func TestExpectedHolderIsRefusedForAnotherStore(t *testing.T) {
	st, _ := newStore(t)
	_, err := Send(t.Context(), st, SendRequest{Alias: "kipa@vm", Peer: "vm", Body: "x", Human: true, ExpectSession: "s"})
	if err == nil || !strings.Contains(err.Error(), "another store") {
		t.Errorf("err = %v, want a refusal that says why", err)
	}
}

// TestNobodyInheritsAPersonsInbox: takeover follows workspace and tool, so an
// agent working where the app was started is neither offered the inbox nor able
// to claim it, however long the person has been away.
func TestNobodyInheritsAPersonsInbox(t *testing.T) {
	st, fake := newStore(t)
	person(t, st, "P", "me")
	queue(t, st, "me", "a", "private")
	fake.Advance(store.DefaultStale * 2)
	addSession(t, st, "A", workspace, "")
	refuseTakeover(t, st, "me")
}

// TestAnAgentsNameIsAPersonsOnceItsSessionIs: an alias copies its tool when it
// is made, so a session that becomes a person has to take its names along.
func TestAnAgentsNameIsAPersonsOnceItsSessionIs(t *testing.T) {
	st, fake := newStore(t)
	inboxSession(t, st, "P", "me")
	if err := st.RecordSession(t.Context(), store.SessionRecord{ID: "P", Tool: store.ToolHuman}); err != nil {
		t.Fatal(err)
	}
	queue(t, st, "me", "a", "private")
	fake.Advance(store.DefaultStale * 2)
	addSession(t, st, "A", workspace, "")
	refuseTakeover(t, st, "me")
}

func refuseTakeover(t *testing.T, st *store.Store, alias string) {
	t.Helper()
	if ok, err := ClaimAlias(t.Context(), st, alias, "A", store.DefaultStale, ClaimOptions{AllowUnknown: true}); err != nil || ok {
		t.Errorf("claim = %v, %v; want refused", ok, err)
	}
	orphans, err := OrphanAliases(t.Context(), st, workspace, tool, store.DefaultStale,
		func(context.Context, presence.Session) presence.Evidence { return presence.Evidence{Host: "gone"} })
	if err != nil || len(orphans) != 0 {
		t.Errorf("the inbox was offered: %v, %v", orphans, err)
	}
}

func TestAliasRefusesWhatCouldForgeALine(t *testing.T) {
	st, _ := newStore(t)
	addSession(t, st, "A", workspace, "")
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

// TestTruncationSaysHowToReadTheRest, within the byte budget: the hint is part
// of the rendered text the budget measures.
func TestTruncationSaysHowToReadTheRest(t *testing.T) {
	lim := DefaultLimits()
	long := strings.Repeat("가", lim.MaxBodyRunes+1)
	chosen, held := selectWithinBudget([]Pending{{ID: 1, Sender: "me", Body: long}, {ID: 2, Sender: "me", Body: long}, {ID: 3, Sender: "me", Body: long}}, 0, lim)
	out := Render(Batch{Messages: chosen, Held: held})
	if n := strings.Count(out, "msg_list"); n != len(chosen) {
		t.Errorf("%d hints for %d truncated messages:\n%s", n, len(chosen), out)
	}
	if len(out) > lim.MaxInjectBytes {
		t.Errorf("rendered %d bytes, the budget is %d", len(out), lim.MaxInjectBytes)
	}
	if out := Render(Batch{Messages: []Pending{{ID: 1, Sender: "me", Body: "short"}}}); strings.Contains(out, "msg_list") {
		t.Errorf("a whole message carries the hint:\n%s", out)
	}
}
