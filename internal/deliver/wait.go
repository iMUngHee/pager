package deliver

import (
	"context"
	"fmt"
	"time"

	"github.com/iMUngHee/pager/internal/store"
)

// The answers of a wait.
const (
	Ready   = "ready"
	Timeout = "timeout"
)

// Limits on how long a wait holds on.
const (
	DefaultWait = 5 * time.Minute
	MinWait     = time.Second
	MaxWait     = time.Hour
)

// newMailTick is how often WaitNew looks. A person is watching for the result.
const newMailTick = 100 * time.Millisecond

const newMailQuery = `
	SELECT EXISTS(SELECT 1 FROM messages m JOIN aliases a ON a.alias = m.alias AND m.dst_peer IS NULL
	               WHERE a.session_id = ? AND m.id > ? AND ` + undealtWith + `)`

// WaitNew answers Ready once unread mail with an id above after is in the
// session's inboxes, or Timeout when deadline passes first. The cursor is what
// lets an app wait while mail it already shows stays unanswered. Ids are given
// out in commit order and never reused, so none is passed over.
func WaitNew(ctx context.Context, st *store.Store, session string, after int64, deadline time.Time) (string, error) {
	return Await(ctx, deadline, newMailTick, nil, func(ctx context.Context) (bool, error) {
		var found bool
		if err := st.QueryRowContext(ctx, newMailQuery, session, after).Scan(&found); err != nil {
			return false, fmt.Errorf("look for new mail: %w", err)
		}
		return found, nil
	})
}

// Await calls look on a hint or every tick until it reports true (Ready) or deadline passes
// (Timeout). The first look comes before either. When ctx ends and there is
// nothing to report, nobody is listening any more: it answers "" without an error.
//
// SQLite tells a process nothing about what another one wrote, so looking again
// is the only way. Nothing is held between looks: a long wait keeps no
// transaction open.
func Await(ctx context.Context, deadline time.Time, tick time.Duration, hints <-chan time.Time, look func(context.Context) (bool, error)) (string, error) {
	for {
		// A hang-up does not cut a look short: whether it came just before or
		// just after the mail would otherwise decide the answer by chance.
		ready, err := look(context.WithoutCancel(ctx))
		if ready && err == nil {
			return Ready, nil
		}
		if ctx.Err() != nil {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return Timeout, nil
		}
		t := time.NewTimer(min(tick, left))
		select {
		case <-ctx.Done():
			t.Stop()
			return "", nil
		case <-hints:
			t.Stop()
		case <-t.C:
		}
	}
}
