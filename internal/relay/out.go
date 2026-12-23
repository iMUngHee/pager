package relay

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/store"
)

// Out writes the records waiting to leave for peer, in sequence order.
//
// It is a pure read: nothing is marked when a line is written, so until a
// final result is acknowledged every run emits the same pending records in the
// same order. Everything a record says is read inside one read transaction, so
// a concurrent rebind or new-id is seen entirely before or entirely after, and
// is written out once that transaction has ended.
func Out(ctx context.Context, st *store.Store, peer string, limit int, w io.Writer) error {
	name, err := peers.NormalizeName(peer)
	if err != nil {
		return &ExitError{Code: 2, Err: err}
	}
	if limit < 1 || limit > MaxLimit {
		return exitf(2, "--limit must be between 1 and %d (got %d)", MaxLimit, limit)
	}

	var records []Record
	err = st.ReadTx(ctx, func(ctx context.Context, c store.Querier) error {
		p, err := readPeer(ctx, c, name)
		if err != nil {
			return err
		}
		own, err := store.ID(ctx, c)
		if err != nil {
			return err
		}

		rows, err := c.QueryContext(ctx, `
			SELECT id, alias, COALESCE(sender_session, ''), sender_label, body, hop, created_at, dst_link, dst_seq,
			       task, event_kind, activity, progress, COALESCE(event_id,''),
			       approval_wanted, COALESCE(reply_store,''), COALESCE(reply_id,0), COALESCE(decision,''), COALESCE(signed_at,0), signature
			  FROM messages
			 WHERE dst_peer = ? AND relayed_at IS NULL
			 ORDER BY dst_seq
			 LIMIT ?`, name, limit)
		if err != nil {
			return fmt.Errorf("read outbound mail: %w", err)
		}
		type row struct {
			rec    Record
			sender string
		}
		var pending []row
		for rows.Next() {
			var r row
			var alias string
			var created int64
			var question Ident
			var signature []byte
			if err := rows.Scan(&r.rec.Origin.ID, &alias, &r.sender, &r.rec.Label, &r.rec.Body,
				&r.rec.Hop, &created, &r.rec.Link.ID, &r.rec.Link.Seq, &r.rec.Task, &r.rec.Metadata.Kind, &r.rec.Activity, &r.rec.Progress, &r.rec.EventID,
				&r.rec.AskApproval, &question.Store, &question.ID, &r.rec.Decision, &r.rec.SignedAt, &signature); err != nil {
				rows.Close()
				return fmt.Errorf("read outbound mail: %w", err)
			}
			if question.Store != "" {
				r.rec.InReplyTo = &question
			}
			r.rec.Signature = base64.StdEncoding.EncodeToString(signature)
			r.rec.MaxV = Version
			r.rec.V, r.rec.Kind = r.rec.Metadata.RelayVersion(r.rec.Hop, r.rec.Decision != ""), kindMsg
			if r.rec.Metadata.Kind == "update" {
				r.rec.Metadata.Kind = ""
			}
			if r.rec.Activity == "unknown" {
				r.rec.Activity = ""
			}
			r.rec.Link.Store, r.rec.Origin.Store, r.rec.DstStore = own, own, p.StoreID
			r.rec.To = strings.TrimSuffix(alias, "@"+name)
			r.rec.SentAt = time.UnixMilli(created).UTC().Format(relayTime)
			pending = append(pending, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("read outbound mail: %w", err)
		}

		// The reply address is the name the sender holds now, else its
		// session id, which the sending store can still resolve. A send with
		// no session has no reply address at all.
		for _, r := range pending {
			if r.sender != "" {
				from, err := registry.PrimaryAlias(ctx, c, r.sender)
				if err != nil {
					return fmt.Errorf("read sender alias: %w", err)
				}
				if from == "" {
					from = r.sender
				}
				// A name the receiver would drop anyway is not sent, which also
				// keeps an overlong alias from swelling the record.
				if len(from) <= maxFrom {
					r.rec.From = &from
				}
				tool, err := registry.ToolOf(ctx, c, r.sender)
				if err != nil {
					return fmt.Errorf("read sender tool: %w", err)
				}
				// Bounded like every other field, so no record can outgrow
				// the reader's line bound: a host name longer than the
				// receiver keeps is not sent.
				if len(tool) <= maxTool {
					r.rec.Tool = tool
				}
			}
			records = append(records, r.rec)
		}
		return nil
	})
	if err != nil {
		return err
	}

	for _, rec := range records {
		if err := writeLine(w, rec); err != nil {
			return &ExitError{Code: 1, Err: fmt.Errorf("write record: %w", err)}
		}
	}
	return nil
}
