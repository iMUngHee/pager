package deliver

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/store/storetest"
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
	st, _ := storetest.Open(t)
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
	st, fake := storetest.Open(t)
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
	st, _ := storetest.Open(t)
	person(t, st, "P", "me")
	id := queue(t, st, "me", "a", "leaving")
	if _, err := st.DB().ExecContext(t.Context(), "UPDATE messages SET dst_peer = 'vm' WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if _, err := MarkRead(t.Context(), st, "P", []int64{id}); err == nil {
		t.Error("an outbound message was accepted as inbox mail")
	}
}

// TestMarkUnreadPutsMailBack: undone mail waits again, and undoing it twice is
// the same as once.
func TestMarkUnreadPutsMailBack(t *testing.T) {
	st, _ := storetest.Open(t)
	person(t, st, "P", "me")
	id := queue(t, st, "me", "a", "hello")
	if _, err := MarkRead(t.Context(), st, "P", []int64{id}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int64{1, 0} {
		if n, err := MarkUnread(t.Context(), st, "P", []int64{id}); err != nil || n != want {
			t.Errorf("undo %d = %d, %v; want %d", i+1, n, err, want)
		}
	}
	waiting, err := List(t.Context(), st, "P", FilterWaiting, LimitsFromEnv())
	if err != nil || len(waiting) != 1 {
		t.Errorf("waiting = %d, %v; want the undone message", len(waiting), err)
	}
}

// TestMarkUnreadIsAllOrNothing: mail of another inbox and mail a hook delivered
// both refuse the call, and what else it named stays read.
func TestMarkUnreadIsAllOrNothing(t *testing.T) {
	st, _ := storetest.Open(t)
	inboxSession(t, st, "A", "agent")
	inboxSession(t, st, "B", "other")
	read := queue(t, st, "agent", "a", "read")
	delivered := queue(t, st, "agent", "a", "delivered")
	theirs := queue(t, st, "other", "a", "for someone else")
	if _, err := MarkRead(t.Context(), st, "A", []int64{read, delivered}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(t.Context(), "UPDATE messages SET delivered_at = 1 WHERE id = ?", delivered); err != nil {
		t.Fatal(err)
	}

	_, err := MarkUnread(t.Context(), st, "A", []int64{read, delivered})
	var already *DeliveredError
	if !errors.As(err, &already) || !slices.Equal(already.IDs, []int64{delivered}) {
		t.Errorf("err = %v, want the delivered id", err)
	}
	_, err = MarkUnread(t.Context(), st, "A", []int64{read, theirs})
	var notYours *NotYoursError
	if !errors.As(err, &notYours) || !slices.Equal(notYours.IDs, []int64{theirs}) {
		t.Errorf("err = %v, want the id of the other inbox", err)
	}
	if _, ok := listedAt(t, st, read); !ok {
		t.Error("a refused call changed the message it could have changed")
	}
}

// TestListSaysWhereAnAnswerGoes covers each kind of sender an app can meet.
func TestListSaysWhereAnAnswerGoes(t *testing.T) {
	st, _ := storetest.Open(t)
	own, err := store.ID(t.Context(), st)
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
	st, _ := storetest.Open(t)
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
	st, _ := storetest.Open(t)
	_, err := Send(t.Context(), st, SendRequest{Alias: "kipa@vm", Peer: "vm", Body: "x", Human: true, ExpectSession: "s"})
	if err == nil || !strings.Contains(err.Error(), "another store") {
		t.Errorf("err = %v, want a refusal that says why", err)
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
