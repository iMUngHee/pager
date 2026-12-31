package deliver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/store/storetest"
)

// look answers WaitNew for one look: a deadline that has passed still gets one.
func look(t *testing.T, st *store.Store, session string, after int64) string {
	t.Helper()
	answer, err := WaitNew(t.Context(), st, session, after, time.Now().Add(-time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

func TestWaitNewCountsOnlyUnreadMailPastTheCursor(t *testing.T) {
	st, _ := storetest.Open(t)
	person(t, st, "P", "me")
	inboxSession(t, st, "A", "agent")

	if got := look(t, st, "P", 0); got != Timeout {
		t.Errorf("empty inbox = %q", got)
	}
	old := queue(t, st, "me", "a", "waiting, and already shown")
	if got := look(t, st, "P", 0); got != Ready {
		t.Errorf("mail before any listing = %q", got)
	}
	queue(t, st, "agent", "a", "for someone else")
	if got := look(t, st, "P", old); got != Timeout {
		t.Errorf("only shown mail and another inbox's = %q", got)
	}
	fresh := queue(t, st, "me", "a", "new")
	if got := look(t, st, "P", old); got != Ready {
		t.Errorf("new mail = %q", got)
	}
	if _, err := MarkRead(t.Context(), st, "P", []int64{fresh}); err != nil {
		t.Fatal(err)
	}
	if got := look(t, st, "P", old); got != Timeout {
		t.Errorf("new mail that is already read = %q", got)
	}
}

func TestWaitNewHearsMailThatComesDuringTheWait(t *testing.T) {
	st, _ := storetest.Open(t)
	person(t, st, "P", "me")
	answer := make(chan string, 1)
	go func() {
		got, err := WaitNew(t.Context(), st, "P", 0, time.Now().Add(30*time.Second))
		if err != nil {
			got = err.Error()
		}
		answer <- got
	}()
	queue(t, st, "me", "a", "hello")
	select {
	case got := <-answer:
		if got != Ready {
			t.Errorf("answer = %q, want %q", got, Ready)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the wait did not notice the mail")
	}
}

func TestWaitNewEndsQuietlyWithItsCaller(t *testing.T) {
	st, _ := storetest.Open(t)
	person(t, st, "P", "me")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := WaitNew(ctx, st, "P", 0, time.Now().Add(time.Minute)); got != "" || err != nil {
		t.Errorf("after the caller left = %q, %v; want nothing", got, err)
	}
}

// TestWaitNewAnswersMailBeforeAHangUp: which of the two came first cannot be
// told when both are there at the first look, so one of them has to win.
func TestWaitNewAnswersMailBeforeAHangUp(t *testing.T) {
	st, _ := storetest.Open(t)
	person(t, st, "P", "me")
	queue(t, st, "me", "a", "waiting")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := WaitNew(ctx, st, "P", 0, time.Now().Add(time.Minute)); got != Ready || err != nil {
		t.Errorf("mail and a hang-up at once = %q, %v; want %q", got, err, Ready)
	}
}

// TestWaitNewReadsNoOldMail keeps a look cheap for a person: none of their mail
// is ever delivered, so all of it is in the range the index starts from.
func TestWaitNewReadsNoOldMail(t *testing.T) {
	st, _ := storetest.Open(t)
	plan := queryPlan(t, st, newMailQuery, "P", 0)
	if want := "messages_pending (alias=? AND delivered_at=? AND rowid>?)"; !strings.Contains(plan, want) {
		t.Errorf("the look does not start after the cursor, want %q in:\n%s", want, plan)
	}
}

func queryPlan(t *testing.T, st *store.Store, query string, args ...any) string {
	t.Helper()
	rows, err := st.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return plan
}
