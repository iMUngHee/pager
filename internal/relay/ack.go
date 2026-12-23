package relay

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/store"
)

// Ack applies result lines from peer's store to the mail that left for it.
//
// The batch is validated whole before anything changes: a result from the
// wrong store, or in a version this binary cannot read, refuses all of it.
// Each line then matches at most one outbound row — by message id, link and
// sequence, and only while it has no final result — so a stale result from a
// link that has since been renumbered, or a result applied twice, changes
// nothing.
func Ack(ctx context.Context, st *store.Store, peer string, in io.Reader, diag io.Writer) error {
	name, err := peers.NormalizeName(peer)
	if err != nil {
		return &ExitError{Code: 2, Err: err}
	}

	var results []Result
	truncated := false
	lr := newLineReader(in)
	for {
		line, err := lr.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if errors.Is(err, errTruncated) {
			truncated = true
			break
		}
		if errors.Is(err, errLineTooLong) {
			return exitf(2, "refused: %v", err)
		}
		if err != nil {
			return &ExitError{Code: 1, Err: fmt.Errorf("read results: %w", err)}
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var r Result
		if err := json.Unmarshal(line, &r); err != nil {
			return exitf(2, "refused: malformed result: %v", err)
		}
		results = append(results, r)
	}

	var bounced []recipient
	var acked, ignored int
	err = st.WriteTx(ctx, func(ctx context.Context, c *sql.Conn) error {
		bounced, acked, ignored = bounced[:0], 0, 0
		p, err := readPeer(ctx, c, name)
		if err != nil {
			return err
		}
		own, err := store.ID(ctx, c)
		if err != nil {
			return err
		}
		for _, r := range results {
			switch {
			case r.Kind != kindResult:
				return exitf(2, "refused: not a result line (kind %q)", r.Kind)
			case r.V < 1 || r.V > Version:
				return exitf(2, "refused: unsupported result version %d", r.V)
			case r.Store != p.StoreID:
				return exitf(2, "refused: results come from store %s, but %s is enrolled as %s", cleanReason(r.Store), name, p.StoreID)
			}
		}

		now := st.Now()
		for _, r := range results {
			if r.Link.Store != own {
				ignored++
				continue
			}
			var final string
			switch r.Status {
			case StatusImported, StatusDuplicate:
				final = r.Status
			case StatusRejected:
				final = StatusRejected + ": " + cleanReason(r.Reason)
			case StatusDeferred, StatusRefused:
				// The version is useful even though the mail stays pending.
			default:
				ignored++
				continue
			}
			if r.MaxV >= r.V {
				if err := peers.RememberVersion(ctx, c, name, r.Link.ID, r.Link.Seq, r.OriginID, r.MaxV); err != nil {
					return err
				}
			}
			if final == "" {
				ignored++
				continue
			}
			var value deliver.State
			var note string
			if r.Approval != nil && r.Status != StatusRejected {
				switch r.Approval.Value {
				case deliver.Approved, deliver.Declined, deliver.Late, deliver.Invalid, deliver.NotYours, deliver.Repeated, deliver.Unsigned:
					value = r.Approval.Value
				case deliver.Unchecked:
					value, note = deliver.Unchecked, cleanReason(r.Approval.Reason)
				default:
					// Refusing the result would hold up the link for a word
					// that a later version added.
					value, note = deliver.Unchecked, "unknown approval result"
				}
			}

			// Keep relay_result in the vocabulary peers.Observed counts. The
			// verdict is the receiver's report, not proof of approval here.
			var wanted, signed bool
			err := c.QueryRowContext(ctx, `
				UPDATE messages SET relayed_at = ?, relay_result = ?,
				       approval = CASE WHEN reply_store IS NOT NULL THEN NULLIF(?, '') END,
				       approval_note = CASE WHEN reply_store IS NOT NULL THEN NULLIF(?, '') END
				 WHERE id = ? AND dst_peer = ? AND dst_link = ? AND dst_seq = ? AND relayed_at IS NULL
				 RETURNING approval_wanted, decision IS NOT NULL, COALESCE(approval, '')`,
				now, final, value, note, r.OriginID, name, r.Link.ID, r.Link.Seq).Scan(&wanted, &signed, &value)
			if errors.Is(err, sql.ErrNoRows) {
				ignored++
				continue
			}
			if err != nil {
				return fmt.Errorf("apply result: %w", err)
			}
			acked++
			var what string
			switch {
			case r.Status == StatusRejected:
				what = "was not delivered: " + cleanReason(r.Reason)
			case wanted && !r.ApprovalWanted:
				what = "arrived as ordinary mail. Upgrade pager on " + name + " and ask for approval again"
			case signed && value == "":
				what = "arrived without an approval result"
			case signed && value != deliver.Approved && value != deliver.Declined:
				what = "did not count as a decision: " + string(value)
				if note != "" {
					what += " (" + note + ")"
				}
			}
			if what != "" {
				to, err := bounce(ctx, c, now, r.OriginID, what)
				if err != nil {
					return err
				}
				if to.alias != "" {
					bounced = append(bounced, to)
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	fmt.Fprintf(diag, "acked %d, bounced %d, ignored %d\n", acked, len(bounced), ignored)
	pokeAll(context.WithoutCancel(ctx), bounced, diag) // committed: tell them even if interrupted
	if truncated {
		return &ExitError{Code: 3, Err: errors.New("input ended inside a result line; the complete lines were applied")}
	}
	return nil
}

// bounce writes the bounce for outbound message id on c and returns who to
// poke for it once the transaction commits.
func bounce(ctx context.Context, c *sql.Conn, now, id int64, what string) (recipient, error) {
	b, err := deliver.Bounce(ctx, c, now, id, what)
	return recipient{session: b.Session, alias: b.Alias, label: deliver.BounceLabel}, err
}
