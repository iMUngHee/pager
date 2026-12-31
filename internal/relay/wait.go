package relay

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/store"
)

// waitTick is the fallback when a write goes unnoticed.
const waitTick = time.Second

// waitQuery answers, in one statement, whether peer is registered and whether
// mail for it is waiting to leave. The second half asks for the rows relay out
// would emit, and is answered from the same partial index.
const waitQuery = `SELECT EXISTS(SELECT 1 FROM peers WHERE name = ?1),
       EXISTS(SELECT 1 FROM messages WHERE dst_peer = ?1 AND relayed_at IS NULL)`

// Wait prints "ready" once mail for peer is waiting to leave, or "timeout"
// when deadline passes first. It is advisory: relay out decides what is sent,
// and mail that is only deferred on the other side still counts as waiting.
// When ctx ends first (the transport hung up) it prints nothing.
func Wait(ctx context.Context, st *store.Store, peer string, deadline time.Time, w io.Writer) error {
	return wait(ctx, st, peer, deadline, waitTick, w)
}

func wait(ctx context.Context, st *store.Store, peer string, deadline time.Time, tick time.Duration, w io.Writer) error {
	name, err := peers.NormalizeName(peer)
	if err != nil {
		return &ExitError{Code: 2, Err: err}
	}
	hints, stop := st.WatchWrites()
	defer stop()
	answer, err := deliver.Await(ctx, deadline, tick, hints, func(ctx context.Context) (bool, error) {
		var known, waiting bool
		if err := st.QueryRowContext(ctx, waitQuery, name).Scan(&known, &waiting); err != nil {
			return false, &ExitError{Code: 1, Err: fmt.Errorf("read outbound mail: %w", err)}
		}
		if !known {
			return false, exitf(2, "%w %q (pager peer ls)", peers.ErrUnknown, name)
		}
		return waiting, nil
	})
	if err != nil || answer == "" {
		return err
	}
	if _, err := fmt.Fprintln(w, answer); err != nil {
		return &ExitError{Code: 1, Err: fmt.Errorf("write answer: %w", err)}
	}
	return nil
}
