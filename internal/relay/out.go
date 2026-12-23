package relay

import (
	"context"
	"database/sql"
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
// same order. Everything a record says is read inside one transaction and only
// written out after it ends, so a concurrent rebind or new-id is seen entirely
// before or entirely after, and no output happens under the write lock.
func Out(ctx context.Context, st *store.Store, peer string, limit int, w io.Writer) error {
	name, err := peers.NormalizeName(peer)
	if err != nil {
		return &ExitError{Code: 2, Err: err}
	}
	if limit < 1 || limit > MaxLimit {
		return exitf(2, "--limit must be between 1 and %d (got %d)", MaxLimit, limit)
	}

	var records []Record
	err = st.WriteTx(ctx, func(ctx context.Context, c *sql.Conn) error {
		records = records[:0]
		p, err := readPeer(ctx, c, name)
		if err != nil {
			return err
		}
		own, err := store.ID(ctx, c)
		if err != nil {
			return err
		}

		rows, err := c.QueryContext(ctx, `
			SELECT id, alias, COALESCE(sender_session, ''), sender_label, body, hop, created_at, dst_link, dst_seq,task,event_kind,activity,progress,COALESCE(event_id,'')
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
			if err := rows.Scan(&r.rec.Origin.ID, &alias, &r.sender, &r.rec.Label, &r.rec.Body,
				&r.rec.Hop, &created, &r.rec.Link.ID, &r.rec.Link.Seq, &r.rec.Task, &r.rec.Metadata.Kind, &r.rec.Activity, &r.rec.Progress, &r.rec.EventID); err != nil {
				rows.Close()
				return fmt.Errorf("read outbound mail: %w", err)
			}
			r.rec.V, r.rec.Kind = 1, kindMsg
			if r.rec.Metadata.IsPagerMetadata() || r.rec.Hop > 3 {
				r.rec.V = Version
			}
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
