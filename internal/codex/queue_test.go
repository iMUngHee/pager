package codex

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iMUngHee/pager/internal/codex/codextest"
)

func TestMain(m *testing.M) {
	codextest.ServeIfFixture()
	os.Exit(m.Run())
}

func ours(text string) bool { return strings.HasPrefix(text, "poke") }

// queueBoth puts up a daemon and a codex executable to fall back on, each with
// a queue of its own, so a test can tell which one was changed.
func queueBoth(t *testing.T, respond func(codexTestRequest) any) (child *sql.DB, calls func() []string) {
	t.Helper()
	child = codextest.Queue(t)
	var mu sync.Mutex
	var methods []string
	serveDaemon(t, []string{"thread/queue/list", "thread/queue/add", "thread/queue/delete"}, func(r codexTestRequest) any {
		mu.Lock()
		defer mu.Unlock()
		methods = append(methods, strings.TrimPrefix(r.Method, "thread/queue/"))
		return respond(r)
	})
	return child, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(methods)
	}
}

func inChild(t *testing.T, db *sql.DB) (n int) {
	t.Helper()
	if err := db.QueryRow("SELECT count(*) FROM fixture_queue").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func submissions(texts ...string) map[string]any {
	data := []any{}
	for i, text := range texts {
		data = append(data, map[string]any{"id": fmt.Sprint("q", i), "input": []any{map[string]string{"type": "text", "text": text}}})
	}
	return map[string]any{"data": data, "nextCursor": nil}
}

// The daemon starts a turn at once for what it queued itself, and takes seconds
// to notice what a child process queued, so it is asked first.
func TestQueueEditsGoToTheDaemon(t *testing.T) {
	var deleted []string
	waiting := submissions()
	child, calls := queueBoth(t, func(r codexTestRequest) any {
		switch r.Method {
		case "thread/queue/list":
			return waiting
		case "thread/queue/delete":
			var params struct {
				ID string `json:"queuedSubmissionId"`
			}
			_ = json.Unmarshal(r.Params, &params)
			deleted = append(deleted, params.ID)
		}
		return map[string]any{}
	})

	if added, err := EnqueueOnce(t.Context(), "t1", "poke", ours); !added || err != nil {
		t.Fatalf("EnqueueOnce = %v, %v; want one added", added, err)
	}
	waiting = submissions("the person's own", "poke 1", "poke 2")
	if added, err := EnqueueOnce(t.Context(), "t1", "poke", ours); added || err != nil {
		t.Fatalf("EnqueueOnce with one waiting = %v, %v; want none added", added, err)
	}
	if err := RemoveQueued(t.Context(), "t1", ours, func(context.Context) (bool, error) { return false, nil }); err != nil {
		t.Fatal(err)
	}
	if got, want := calls(), []string{"list", "add", "list", "delete", "list", "delete", "delete"}; !slices.Equal(got, want) {
		t.Errorf("daemon calls = %v, want %v", got, want)
	}
	if want := []string{"q2", "q1", "q2"}; !slices.Equal(deleted, want) {
		t.Errorf("deleted = %v, want %v", deleted, want)
	}
	if n := inChild(t, child); n != 0 {
		t.Errorf("a child process queued %d as well", n)
	}
}

// Until the queue has been listed nothing is changed, so any trouble before
// that is the child's to make good.
func TestQueueFallsBackBeforeAnyChange(t *testing.T) {
	for name, answer := range map[string]func(codexTestRequest) any{
		"a daemon that does not answer": func(codexTestRequest) any { return nil },
		"a daemon without queue calls": func(r codexTestRequest) any {
			return []byte(fmt.Sprintf(`{"id":%d,"error":{"code":-32601,"message":"unknown method"}}`, r.ID))
		},
	} {
		t.Run(name, func(t *testing.T) {
			child, calls := queueBoth(t, answer)
			if added, err := EnqueueOnce(t.Context(), "t1", "poke", ours); !added || err != nil {
				t.Fatalf("EnqueueOnce = %v, %v; want the child to add it", added, err)
			}
			if n := inChild(t, child); n != 1 {
				t.Errorf("the child queued %d, want 1", n)
			}
			if got := calls(); !slices.Equal(got, []string{"list"}) {
				t.Errorf("daemon calls = %v, want the list alone", got)
			}
		})
	}
}

// An add whose answer never came may have been made. Asking the child too could
// wake the session twice for one message.
func TestALostAddIsNotRepeated(t *testing.T) {
	child, calls := queueBoth(t, func(r codexTestRequest) any {
		if r.Method == "thread/queue/list" {
			return submissions()
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*observeTimeout)
	defer cancel()
	start := time.Now()
	if added, err := EnqueueOnce(ctx, "t1", "poke", ours); added || err == nil {
		t.Fatalf("EnqueueOnce = %v, %v; want an error", added, err)
	}
	// The limit on reaching the daemon must not cut a change short.
	if took := time.Since(start); took < 2*observeTimeout {
		t.Errorf("gave up after %v, want the caller's own deadline", took)
	}
	if got := calls(); !slices.Equal(got, []string{"list", "add"}) {
		t.Errorf("daemon calls = %v, want one add", got)
	}
	if n := inChild(t, child); n != 0 {
		t.Errorf("the child queued %d for an add that may have been made", n)
	}
}
