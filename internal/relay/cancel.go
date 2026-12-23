package relay

import (
	"context"
	"database/sql"
	"fmt"
	"io"

	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/store"
)

// cancelPending closes mail that has no final result and tells each sender it
// may still arrive, because a transport may already have carried it. It covers
// one peer, or every peer when peer is "". The rows are kept, to age out like
// any other, and are never sent again.
func cancelPending(ctx context.Context, c *sql.Conn, now int64, peer, result string, what func(peer string) string) (cancelled int, bounced []recipient, err error) {
	rows, err := c.QueryContext(ctx, `
		SELECT id, dst_peer FROM messages
		 WHERE dst_peer IS NOT NULL AND (?1 = '' OR dst_peer = ?1) AND relayed_at IS NULL
		 ORDER BY id`, peer)
	if err != nil {
		return 0, nil, fmt.Errorf("read pending mail: %w", err)
	}
	type row struct {
		id   int64
		peer string
	}
	var pending []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.peer); err != nil {
			rows.Close()
			return 0, nil, err
		}
		pending = append(pending, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	for _, r := range pending {
		if _, err := c.ExecContext(ctx,
			"UPDATE messages SET relayed_at = ?, relay_result = ? WHERE id = ? AND relayed_at IS NULL",
			now, result, r.id); err != nil {
			return 0, nil, fmt.Errorf("cancel message %d: %w", r.id, err)
		}
		to, err := bounce(ctx, c, now, r.id, what(r.peer))
		if err != nil {
			return 0, nil, err
		}
		if to.alias != "" {
			bounced = append(bounced, to)
		}
	}
	return len(pending), bounced, nil
}

// ForceRemovePeer forgets a peer even though mail to it has no final result.
//
// Every such row is cancelled first: a peer added later under the same name
// starts a new link with nothing pending.
func ForceRemovePeer(ctx context.Context, st *store.Store, peer string, diag io.Writer) error {
	name, err := peers.NormalizeName(peer)
	if err != nil {
		return err
	}
	var bounced []recipient
	var cancelled int
	err = st.WriteTx(ctx, func(ctx context.Context, c *sql.Conn) error {
		var err error
		cancelled, bounced, err = cancelPending(ctx, c, st.Now(), name, "cancelled: peer removed (may still arrive)",
			func(peer string) string {
				return "was cancelled: peer " + peer + " was removed before it confirmed delivery, so it may still arrive"
			})
		if err != nil {
			return err
		}
		return peers.Drop(ctx, c, name)
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(diag, "removed peer %s; cancelled %d, bounced %d\n", name, cancelled, len(bounced))
	pokeAll(context.WithoutCancel(ctx), bounced, diag)
	return nil
}

// ForceRotateStoreID gives this store a new id after cancelling every message
// to every peer that has no final result. See peers.RotateStoreID for why
// pending mail cannot simply move to the new id.
func ForceRotateStoreID(ctx context.Context, st *store.Store, diag io.Writer) (string, error) {
	var id string
	var bounced []recipient
	var cancelled int
	err := st.WriteTx(ctx, func(ctx context.Context, c *sql.Conn) error {
		var err error
		cancelled, bounced, err = cancelPending(ctx, c, st.Now(), "", "cancelled: store id replaced (may still arrive)",
			func(peer string) string {
				return "was cancelled: this store took a new id before peer " + peer + " confirmed delivery, so it may still arrive"
			})
		if err != nil {
			return err
		}
		id, err = peers.RelinkAll(ctx, c)
		return err
	})
	if err != nil {
		return "", err
	}
	fmt.Fprintf(diag, "new store id %s; cancelled %d, bounced %d\n", id, cancelled, len(bounced))
	pokeAll(context.WithoutCancel(ctx), bounced, diag)
	return id, nil
}
