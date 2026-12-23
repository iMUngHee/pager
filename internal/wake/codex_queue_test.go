package wake

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/iMUngHee/pager/internal/codex/codextest"
)

func TestMain(m *testing.M) {
	codextest.ServeIfFixture()
	os.Exit(m.Run())
}

func queueCount(t *testing.T, db *sql.DB, thread string) int {
	t.Helper()
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM fixture_queue WHERE thread=?", thread).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestCodexQueueCoalescesAndRearms(t *testing.T) {
	db := codextest.Queue(t)
	body := PokeBody("box", "sender", "codex")
	for i := 0; i < 4; i++ {
		if err := runCodexQueue(t.Context(), "t1", body); err != nil && !strings.Contains(err.Error(), "already queued") {
			t.Fatal(err)
		}
	}
	if n := queueCount(t, db, "t1"); n != 1 {
		t.Fatalf("pending notifications=%d, want 1", n)
	}
	if _, err := db.Exec("DELETE FROM fixture_queue WHERE thread='t1'"); err != nil {
		t.Fatal(err)
	}
	if err := runCodexQueue(t.Context(), "t1", body); err != nil {
		t.Fatal(err)
	}
	if n := queueCount(t, db, "t1"); n != 1 {
		t.Fatalf("after consumption=%d, want 1", n)
	}
	if err := runCodexQueue(t.Context(), "t2", body); err != nil {
		t.Fatal(err)
	}
	if n := queueCount(t, db, "t2"); n != 1 {
		t.Fatalf("other thread=%d, want 1", n)
	}
}

func TestCodexQueueConcurrentProcessesKeepOneWake(t *testing.T) {
	db := codextest.Queue(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := runCodexQueue(context.Background(), "busy-thread", PokeBody("box", "sender", "claude")); err != nil && !strings.Contains(err.Error(), "already queued") {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := queueCount(t, db, "busy-thread"); n != 1 {
		t.Fatalf("concurrent pending notifications=%d, want 1", n)
	}
}

func TestCodexQueueRepairsDuplicatesAndPreservesUserInput(t *testing.T) {
	db := codextest.Queue(t)
	body := PokeBody("box", "sender", "claude")
	for _, text := range []string{body, body, body, "Explain " + body} {
		raw, _ := json.Marshal([]map[string]string{{"type": "text", "text": text}})
		if _, err := db.Exec("INSERT INTO fixture_queue(thread,input) VALUES('t1',?)", string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if err := runCodexQueue(t.Context(), "t1", body); err != nil && !strings.Contains(err.Error(), "already queued") {
		t.Fatal(err)
	}
	if n := queueCount(t, db, "t1"); n != 2 {
		t.Fatalf("queue entries=%d, want 1 wake + 1 user input", n)
	}
}

// A queue filled by a 0.8.0 sender holds the long hint. A sender must count
// that entry as the pending wake rather than add a second one.
func TestCodexQueueCoalescesWithLegacyNotification(t *testing.T) {
	db := codextest.Queue(t)
	legacy := "pager: new mail for box from sender (claude session). [pager-poke] If it is not shown with this turn, run msg_list (or `pager ls`, which shows it without marking it read)."
	raw, _ := json.Marshal([]map[string]string{{"type": "text", "text": legacy}})
	if _, err := db.Exec("INSERT INTO fixture_queue(thread,input) VALUES('t1',?)", string(raw)); err != nil {
		t.Fatal(err)
	}
	err := runCodexQueue(t.Context(), "t1", PokeBody("box", "sender", "claude"))
	if !errors.Is(err, errAlreadyQueued) {
		t.Fatalf("runCodexQueue() = %v, want errAlreadyQueued", err)
	}
	if n := queueCount(t, db, "t1"); n != 1 {
		t.Fatalf("queue entries=%d, want the legacy wake alone", n)
	}
}

func TestCodexQueueUnsupportedProtocolDoesNotEnqueueBlindly(t *testing.T) {
	db := codextest.Queue(t)
	t.Setenv("PAGER_TEST_BAD_QUEUE_LIST", "1")
	if err := runCodexQueue(t.Context(), "t1", PokeBody("box", "sender", "codex")); err == nil {
		t.Fatal("unsupported protocol succeeded")
	}
	if n := queueCount(t, db, "t1"); n != 0 {
		t.Fatalf("unsupported protocol still queued %d notifications", n)
	}
}

// A reader finishing with old mail must not cancel the notification a sender
// queued for newer mail, and never touches what the person queued themselves.
func TestClearQueueKeepsWakesForUnreadMailAndUserInput(t *testing.T) {
	db := codextest.Queue(t)
	t.Setenv("PAGER_WAKE", "on")
	if err := runCodexQueue(t.Context(), "t1", PokeBody("box", "sender", "claude")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fixture_queue(thread,input) VALUES('t1','[{"type":"text","text":"Keep my queued input"}]')`); err != nil {
		t.Fatal(err)
	}
	unread := true
	clearQueue := func() {
		t.Helper()
		if err := ClearQueue(t.Context(), "t1", func(context.Context) (bool, error) { return unread, nil }); err != nil {
			t.Fatal(err)
		}
	}
	clearQueue()
	if n := queueCount(t, db, "t1"); n != 2 {
		t.Fatalf("cleanup removed the new mail's wake: count=%d", n)
	}
	unread = false
	clearQueue()
	var kept string
	if err := db.QueryRow("SELECT input FROM fixture_queue WHERE thread='t1'").Scan(&kept); err != nil || !strings.Contains(kept, "Keep my queued input") {
		t.Fatalf("after read the queue holds %q, %v; want only the user's input", kept, err)
	}
	if n := queueCount(t, db, "t1"); n != 1 {
		t.Fatalf("after read: queue count=%d, want only user input", n)
	}
}
