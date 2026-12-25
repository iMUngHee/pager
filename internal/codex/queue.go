package codex

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // the driver behind the queue lock
)

// EnqueueOnce queues text for thread unless a submission ours recognises is
// already waiting there, and reports whether it added one. Extra submissions
// of ours are removed on the way, down to one.
//
// The check and the add are serialised across pager processes; the queue
// itself is changed only through Codex's own methods. A Codex that cannot list
// its queue gets nothing added, because the add would be unconditional.
func EnqueueOnce(ctx context.Context, thread, text string, ours func(string) bool) (added bool, err error) {
	err = withQueue(ctx, thread, ours, nil, func(ctx context.Context, c *client, waiting []string) error {
		if len(waiting) > 0 {
			return c.dequeue(ctx, thread, waiting[1:])
		}
		_, err := c.call(ctx, "thread/queue/add", map[string]any{
			"threadId":            thread,
			"clientUserMessageId": "pager-" + rand.Text(),
			"input":               []map[string]string{{"type": "text", "text": text}},
		})
		added = err == nil
		return err
	})
	return added, err
}

// RemoveQueued takes every submission ours recognises out of thread's queue.
//
// wanted is asked first, under the lock EnqueueOnce takes. When it says the
// submissions are still needed nothing is removed, so a sender that queued one
// for newer mail does not lose it to a reader finishing with older mail.
func RemoveQueued(ctx context.Context, thread string, ours func(string) bool, wanted func(context.Context) (bool, error)) error {
	return withQueue(ctx, thread, ours, wanted, func(ctx context.Context, c *client, waiting []string) error {
		return c.dequeue(ctx, thread, waiting)
	})
}

// change edits a thread's queue on c, given the submissions of ours waiting in
// it. ctx is the conversation's own.
type change func(ctx context.Context, c *client, waiting []string) error

// withQueue lists what ours recognises in thread's queue and runs fn on the
// same conversation, holding the lock that serialises pager's queue changes.
// When skip is given and answers true under the lock, no conversation begins.
//
// The lock is a write transaction on an otherwise empty SQLite file: it works
// the same on every platform and a process that dies releases it.
func withQueue(ctx context.Context, thread string, ours func(string) bool, skip func(context.Context) (bool, error), fn change) error {
	home, err := Home()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	// As Path rather than Opaque, so that a # or % in the path is escaped.
	dsn := url.URL{Scheme: "file", OmitHost: true, Path: filepath.Join(home, "pager-wake-lock.sqlite"), RawQuery: "_pragma=busy_timeout(2000)"}
	gate, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return err
	}
	defer gate.Close()
	conn, err := gate.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("lock Codex wake queue: %w", err)
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK") //nolint:errcheck // closing the file releases the lock too

	if skip != nil {
		if yes, err := skip(ctx); err != nil || yes {
			return err
		}
	}
	if done, err := onDaemon(ctx, thread, ours, fn); done {
		return err
	}
	return withAppServer(ctx, func(c *client) error {
		waiting, err := c.queued(ctx, thread, ours)
		if err != nil {
			return err
		}
		return fn(ctx, c, waiting)
	})
}

// onDaemon runs fn on the managed daemon, and reports false when the daemon was
// not there, not able or not quick enough to list the queue. Nothing has been
// changed at that point, so a child process can be asked instead. Once fn has
// begun its outcome stands: a change whose answer was lost may have been made.
//
// The daemon comes first because it is what runs the thread. It starts a turn
// for a submission it queued itself at once, and finds one that another process
// queued only when it next looks, seconds later.
func onDaemon(ctx context.Context, thread string, ours func(string) bool, fn change) (done bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A deadline would cut fn short as well, so the limit is lifted before it.
	limit := time.AfterFunc(observeTimeout, cancel)
	defer limit.Stop()

	c, hangUp, err := dialDaemon(ctx)
	if err != nil {
		return false, nil
	}
	defer hangUp()
	waiting, err := c.queued(ctx, thread, ours)
	if err != nil || !limit.Stop() {
		return false, nil
	}
	return true, fn(ctx, c, waiting)
}

// exitGrace is how long an app-server that lost its caller may take to exit. With
// a queue edit's own limit it stays inside the deadline of a hook or a poke.
const exitGrace = time.Second

// withAppServer runs fn against a `codex app-server` child and ends the child
// afterwards.
func withAppServer(ctx context.Context, fn func(*client) error) error {
	cmd := exec.CommandContext(ctx, "codex", "app-server")
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		in.Close()
		return err
	}
	defer func() { in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	// Killing the child does not end a read that waits when the child is npm's
	// wrapper: the app-server it started holds the other ends of the pipes. It
	// exits when its stdin closes, and the read ends with it, so the queue stays
	// locked while it may still finish a change.
	defer context.AfterFunc(ctx, func() {
		in.Close()
		time.AfterFunc(exitGrace, func() { out.Close() })
	})()
	c, err := newClient(ctx, pipes{enc: json.NewEncoder(in), dec: json.NewDecoder(out)})
	if err != nil {
		return err
	}
	return fn(c)
}

// pipes is a child's stdin and stdout. Whoever opened them closes them when the
// context ends, which is what ends a read that waits.
type pipes struct {
	enc *json.Encoder
	dec *json.Decoder
}

func (p pipes) write(ctx context.Context, message []byte) error {
	return orEnded(ctx, p.enc.Encode(json.RawMessage(message)))
}

func (p pipes) read(ctx context.Context) ([]byte, error) {
	var raw json.RawMessage
	err := p.dec.Decode(&raw)
	return raw, orEnded(ctx, err)
}

// orEnded names the end of ctx instead of the closed pipe that follows from it.
func orEnded(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// queued returns the ids of the text submissions on thread that ours
// recognises, oldest first.
func (c *client) queued(ctx context.Context, thread string, ours func(string) bool) ([]string, error) {
	var ids []string
	var cursor *string
	for {
		raw, err := c.call(ctx, "thread/queue/list", map[string]any{"threadId": thread, "cursor": cursor, "limit": 100})
		if err != nil {
			return nil, err
		}
		var page struct {
			Data *[]struct {
				ID    string `json:"id"`
				Input []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"input"`
			} `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		if page.Data == nil {
			return nil, errors.New("codex queue/list response has no data array")
		}
		for _, item := range *page.Data {
			if len(item.Input) != 1 || item.Input[0].Type != "text" || !ours(item.Input[0].Text) {
				continue
			}
			if item.ID == "" {
				return nil, errors.New("codex queued notification has no id")
			}
			ids = append(ids, item.ID)
		}
		if page.NextCursor == nil {
			return ids, nil
		}
		cursor = page.NextCursor
	}
}

func (c *client) dequeue(ctx context.Context, thread string, ids []string) error {
	for _, id := range ids {
		if _, err := c.call(ctx, "thread/queue/delete", map[string]string{"threadId": thread, "queuedSubmissionId": id}); err != nil {
			return err
		}
	}
	return nil
}
