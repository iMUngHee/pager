package dispatch

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/iMUngHee/pager/internal/clock"
	"github.com/iMUngHee/pager/internal/codex/codextest"
	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/wake"
)

// ClearWakes ties the queue to the inbox: mail that arrived while a reader was
// finishing keeps its wake, and the reader's own mail no longer needs one.
func TestClearWakesFollowsTheInbox(t *testing.T) {
	db := codextest.Queue(t)
	t.Setenv("PAGER_WAKE", "on")
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "mail.db"), clock.System{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.RecordSession(t.Context(), store.SessionRecord{ID: "t1", Tool: "codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.SetAlias(t.Context(), st, "box", "t1"); err != nil {
		t.Fatal(err)
	}
	mail, err := deliver.Send(t.Context(), st, deliver.SendRequest{Alias: "box", Body: "new mail arrived before cleanup", Human: true})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]map[string]string{{"type": "text", "text": wake.PokeBody("box", "sender", "claude")}})
	if _, err := db.Exec("INSERT INTO fixture_queue(thread,input) VALUES('t1',?)", string(raw)); err != nil {
		t.Fatal(err)
	}
	queued := func() (n int) {
		t.Helper()
		if err := db.QueryRow("SELECT COUNT(*) FROM fixture_queue WHERE thread='t1'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := ClearWakes(t.Context(), st, "t1"); err != nil {
		t.Fatal(err)
	}
	if n := queued(); n != 1 {
		t.Fatalf("cleanup removed the new mail's wake: count=%d", n)
	}
	if _, err := deliver.MarkListed(t.Context(), st, []int64{mail.ID}); err != nil {
		t.Fatal(err)
	}
	if err := ClearWakes(t.Context(), st, "t1"); err != nil {
		t.Fatal(err)
	}
	if n := queued(); n != 0 {
		t.Fatalf("after read: queue count=%d, want none", n)
	}
}
