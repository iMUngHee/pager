package wake

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/iMUngHee/pager/internal/codex"
)

// Codex's queue subcommand always adds a new submission. Its native
// experimental thread/queue protocol also exposes list and delete, which
// lets pager coalesce notifications before adding another submission.
//
// The catch is that it only accepts a thread the store already knows, and a
// thread only enters the store once it has run a turn. A session opened but
// never used has nothing to queue against, and the command fails with "no
// rollout found for thread id".
const (
	// codexQueueTimeout bounds one queue edit, whether the daemon or a child
	// process makes it. It is well inside the wake deadline so a wedged codex
	// cannot eat the whole budget.
	codexQueueTimeout = 2 * time.Second

	codexRolloutPrefix = "rollout-"
	codexRolloutSuffix = ".jsonl"

	// codexRolloutStampLen is the width of the timestamp between the prefix
	// and the thread id: 2026-08-21T14-29-03.
	//
	// Reading the id by position rather than by suffix is what keeps one
	// thread from matching another whose id ends the same way. Should the
	// stamp ever change width, this stops matching and every codex target
	// falls back to Queued — the hook still delivers.
	codexRolloutStampLen = len("2026-08-21T14-29-03")
)

// codexWaker reaches a codex session through its queue.
//
// Both fields exist to be replaced in tests: one so the rollout scan reads a
// synthetic tree, the other so no test ever runs the real binary.
type codexWaker struct {
	sessionsDir string
	queue       func(ctx context.Context, thread, body string) error
}

func newCodexWaker() *codexWaker {
	w := &codexWaker{queue: runCodexQueue}
	if home, err := codex.Home(); err == nil {
		w.sessionsDir = filepath.Join(home, "sessions")
	}
	return w
}

func (c *codexWaker) name() string { return "codex-queue" }

// reach reports whether this thread has a rollout, which is the precondition
// the queue command enforces.
//
// Observing it beforehand is what keeps a socketless Claude session from
// spawning a subprocess on every send: without this check reach would always
// say yes, and every target that the UDS adapter could not take would pay for a
// codex process that then failed.
//
// The observation is the filename. Rollouts are stored as
// sessions/YYYY/MM/DD/rollout-<timestamp>-<thread-id>.jsonl, so the id is
// readable without opening anything. The scan walks names only and stops at the
// first match; the tree on the machine this was written against held 355 files.
func (c *codexWaker) reach(sessionID string) bool {
	if c.sessionsDir == "" || sessionID == "" {
		return false
	}
	found := false
	_ = filepath.WalkDir(c.sessionsDir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // an unreadable corner is not an answer, just a gap
		}
		if d.IsDir() {
			return nil
		}
		if threadIDFromRollout(d.Name()) == sessionID {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// threadIDFromRollout pulls the thread id out of a rollout filename, or returns
// "" when the name is not one.
func threadIDFromRollout(name string) string {
	if !strings.HasPrefix(name, codexRolloutPrefix) || !strings.HasSuffix(name, codexRolloutSuffix) {
		return ""
	}
	core := name[len(codexRolloutPrefix) : len(name)-len(codexRolloutSuffix)]
	if len(core) <= codexRolloutStampLen+1 || core[codexRolloutStampLen] != '-' {
		return ""
	}
	return core[codexRolloutStampLen+1:]
}

func (c *codexWaker) poke(ctx context.Context, sessionID, body string) error {
	ctx, cancel := context.WithTimeout(ctx, codexQueueTimeout)
	defer cancel()
	return c.queue(ctx, sessionID, body)
}

// runCodexQueue queues one notification, or reports that an earlier one is
// still waiting and covers this mail too.
func runCodexQueue(ctx context.Context, thread, body string) error {
	added, err := codex.EnqueueOnce(ctx, thread, body, IsPokePrompt)
	if err == nil && !added {
		return errAlreadyQueued
	}
	return err
}

// ClearQueue drops the notifications still queued for a Codex thread whose
// mail has been read, so they do not each cost it a turn. unread is asked
// under the lock that queueing takes, and keeps them while it answers true.
func ClearQueue(ctx context.Context, thread string, unread func(context.Context) (bool, error)) error {
	if !Enabled() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, codexQueueTimeout)
	defer cancel()
	return codex.RemoveQueued(ctx, thread, IsPokePrompt, unread)
}
