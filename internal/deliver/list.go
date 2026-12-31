package deliver

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/store"
)

// Listed is one row of `pager ls`.
type Listed struct {
	Metadata
	PauseReason string
	ID          int64
	Alias       string
	Sender      string
	// SrcPeer and SrcFrom mark mail imported from another store, as on Pending.
	SrcPeer string
	SrcFrom string
	// OriginStore and OriginID name the message by where it was first written,
	// which is the same in every store it is relayed to. ID is this store's own.
	OriginStore string
	OriginID    int64
	// SenderSession is the local session that sent it, "" for anything else.
	SenderSession string
	// ReplyTo is a target that reaches the sender now — an alias, or name@peer —
	// or "" when nothing does.
	ReplyTo string
	// ApprovalWanted asks this inbox for a signed answer.
	ApprovalWanted bool
	// Reply names the question this message answers, if any.
	Reply Reply
	// Answer says what that is worth as an approval.
	Answer    Answer
	Body      string
	Hop       int
	CreatedAt int64
	// Delivered means a hook has injected this message into its recipient's
	// context.
	Delivered bool
	// Seen means the message was read without a hook: an agent pulled it up in a
	// listing of its own inbox, or `pager read` marked it.
	//
	// It is the other axis of having been read, and the two are independent:
	// Delivered is what a hook pushed into a context, Seen is what an agent went
	// and looked at. A message can be either, both, or neither.
	Seen bool
	// Expired means the message is past the injection window: it is still
	// here, but it will not be delivered automatically again.
	Expired bool
}

// State is the one word a listing prints for this message.
//
// The vocabulary lives here rather than in each caller because the flag names
// are derived from it: `--waiting` and `--expired` are meant to be the value a
// person just read in the STATE column. Two copies of this switch would let the
// CLI and the MCP tool drift apart, and a drift is a broken promise rather than
// a cosmetic difference.
//
// The order is the strength of the fact. delivered wins over seen because it is
// the stronger claim — the message reached a context, not merely a listing — so
// a row that is both prints delivered and the poll is only visible in the
// column. That loses nothing a filter needs: both narrowing filters exclude the
// row on either axis alone. Whether anyone has dealt with the message is the
// question the labels answer, and both of the first two mean yes.
func (l Listed) State() string {
	switch {
	case l.Delivered:
		return "delivered"
	case l.Seen:
		return "seen"
	case l.Expired:
		return "expired"
	default:
		return "waiting"
	}
}

// Filter narrows what List returns.
//
// The three values nest rather than partition: an expired message is one that
// is still waiting and has also aged out, so expired ⊂ waiting ⊂ all. That is
// why this is one value and not two booleans — there is no combination for the
// query to reconcile, only a choice of how far to narrow.
type Filter int

const (
	// FilterAll returns every message addressed to the session, delivered ones
	// included.
	FilterAll Filter = iota
	// FilterWaiting returns only what nobody has dealt with yet — neither
	// injected by a hook nor looked at in a listing. This is what a poll during a
	// long turn wants: the answer is usually empty, and the cost of asking should
	// match what it finds rather than what has accumulated.
	FilterWaiting
	// FilterExpired returns exactly what automatic delivery has given up on and
	// nobody has since looked at: those messages are not lost, and listing them
	// is how they get noticed and resent. One that has been read by a poll needs
	// no resending, so it is not here.
	FilterExpired
)

// undealtWith is what everything that says "waiting" means by it.
//
// The two axes are independent — delivered_at is set only by a hook confirming
// an injection, listed_at only by MarkListed and MarkRead, for a recipient that
// looked for itself — so neither alone answers "has anyone dealt with this". Both
// filters share this one clause rather than spelling it twice, because the
// sharing IS the nesting invariant the Filter doc above states: narrow expired
// with the same condition and expired ⊂ waiting holds by construction.
//
// Inboxes counts with it too, which is why it is a bare predicate rather than a
// clause carrying its own " AND ": there it is the first condition in the WHERE.
// Every caller therefore joins it explicitly. A whole-store count that drifted
// from `ls --waiting` would be two answers to one question.
const undealtWith = "m.delivered_at IS NULL AND m.listed_at IS NULL"

// FilterFrom resolves the two narrowing flags the CLI and the MCP server each
// expose.
//
// Expired wins when both are set. The two are not in conflict — expired is the
// intersection — so applying the narrower one is what honours both, and there
// is nothing to reject.
func FilterFrom(waiting, expired bool) Filter {
	switch {
	case expired:
		return FilterExpired
	case waiting:
		return FilterWaiting
	}
	return FilterAll
}

// List returns the messages addressed to a session's inboxes, narrowed by f.
func List(ctx context.Context, st *store.Store, session string, f Filter, lim Limits) ([]Listed, error) {
	return ListMatching(ctx, st, session, Selection{Filter: f}, lim)
}

// Selection narrows a session's mail by state and local message number.
// Zero leaves the corresponding number unrestricted.
type Selection struct {
	Filter Filter
	ID     int64
	After  int64
}

// ListMatching keeps the session and relay boundaries in the same query as
// the number check, even when a caller knows another inbox's message ID.
func ListMatching(ctx context.Context, st *store.Store, session string, sel Selection, lim Limits) ([]Listed, error) {
	windowStart := st.Now() - lim.InjectTTL.Milliseconds()

	query := `
		SELECT m.id, m.alias, COALESCE(m.sender_label, ''), COALESCE(m.src_peer, ''), COALESCE(m.src_from, ''),
		       m.body, m.hop, m.created_at,
		       m.delivered_at IS NOT NULL, m.listed_at IS NOT NULL, m.created_at < ?,
		       m.task,m.event_kind,m.activity,m.progress,COALESCE(m.event_id,''),m.wake_note,
		       COALESCE(m.src_store, (SELECT id FROM store_identity)), COALESCE(m.src_id, m.id),
		       COALESCE(m.sender_session, ''),
		       CASE WHEN m.src_peer IS NULL
		            THEN COALESCE((SELECT alias FROM aliases WHERE session_id = m.sender_session
		                            ` + registry.PrimaryAliasOrder + ` LIMIT 1), '')
		            ELSE COALESCE((SELECT m.src_from || '@' || name FROM peers WHERE name = m.src_peer), '')
		       END,
		       ` + answerColumns + `
		  FROM messages m JOIN aliases a ON a.alias = m.alias AND m.dst_peer IS NULL
		       ` + answerJoin + `
		 WHERE a.session_id = ?`
	args := []any{windowStart, session}
	if sel.ID != 0 {
		query += " AND m.id = ?"
		args = append(args, sel.ID)
	}
	if sel.After != 0 {
		query += " AND m.id > ?"
		args = append(args, sel.After)
	}
	switch sel.Filter {
	case FilterWaiting:
		query += " AND " + undealtWith
	case FilterExpired:
		query += " AND " + undealtWith + " AND m.created_at < ?"
		args = append(args, windowStart)
	}
	query += " ORDER BY m.id"

	rows, err := st.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer rows.Close()

	var out []Listed
	for rows.Next() {
		var l Listed
		var a answerScan
		if err := rows.Scan(append([]any{&l.ID, &l.Alias, &l.Sender, &l.SrcPeer, &l.SrcFrom, &l.Body, &l.Hop, &l.CreatedAt,
			&l.Delivered, &l.Seen, &l.Expired, &l.Task, &l.Kind, &l.Activity, &l.Progress, &l.EventID, &l.PauseReason,
			&l.OriginStore, &l.OriginID, &l.SenderSession, &l.ReplyTo}, a.dest()...)...); err != nil {
			return nil, fmt.Errorf("list messages: %w", err)
		}
		l.ApprovalWanted, l.Reply, l.Answer = a.wanted, a.answer.reply, a.of(l.ID, l.Body, session)
		out = append(out, l)
	}
	return out, rows.Err()
}

// MarkListed records that an agent pulled these messages up in a listing of its
// own inbox, and reports how many rows that changed.
//
// MarkRead is its counterpart for a caller that names the messages; this one
// trusts its ids to come from the caller's own listing.
//
// Only the MCP handler calls this, and the boundary is deliberate rather than a
// convention to remember: `pager ls --session <id>` can list another session's
// inbox, so marking from the shared listing path would let a person glancing at
// a queue consume an agent's mail. msg_list has no target argument at all — it
// resolves its own session — so the MCP path can only ever stamp its own inbox.
// List therefore stays a pure read.
//
// Two clauses shape what gets written. listed_at IS NULL keeps the first
// sighting rather than the latest: the meaningful fact is when a message first
// came into view, and only MarkUnread takes it back. delivered_at IS NULL
// gives the column one crisp meaning — listed_at is set exactly when its
// recipient looked at a row that was still undelivered — and a row already delivered when
// it was listed has no reader for the fact, since both narrowing filters exclude
// it on delivered_at alone.
//
// Note what this does NOT promise: a row stamped here can still be delivered
// afterwards, because the hook's candidate selection deliberately ignores
// listed_at so a polled message is re-injected in case the context compacted.
// Such a row carries both columns, and archives it with both.
func MarkListed(ctx context.Context, st *store.Store, ids []int64) (int64, error) {
	// SQLite accepts IN () and matches nothing, so this guard changes no
	// observable behaviour — measured, not assumed. It is here to skip a round
	// trip on the path this whole column exists for: a poll during a long turn
	// whose inbox is already fully stamped. Claim guards the same way, so a
	// caller does not have to know which of the two it is calling.
	if len(ids) == 0 {
		return 0, nil
	}

	args := make([]any, 0, len(ids)+1)
	args = append(args, st.Now())
	for _, id := range ids {
		args = append(args, id)
	}

	res, err := st.Exec(ctx, `
		UPDATE messages SET listed_at = ?
		 WHERE id IN (`+placeholders(len(ids))+`)
		   AND listed_at IS NULL
		   AND delivered_at IS NULL`, args...)
	if err != nil {
		return 0, fmt.Errorf("mark listed: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("mark listed: %w", err)
	}
	return n, nil
}

// NotYoursError reports ids a caller tried to mark that are not in its inbox.
// It does not say whether they exist elsewhere.
type NotYoursError struct{ IDs []int64 }

func (e *NotYoursError) Error() string {
	return "not in this session's inbox: " + idList(e.IDs) + " — nothing was marked"
}

// DeliveredError reports ids that cannot be marked as unread, because a hook
// already put them into the session's context.
type DeliveredError struct{ IDs []int64 }

func (e *DeliveredError) Error() string {
	return "already delivered by a hook: " + idList(e.IDs) + " — nothing was marked"
}

func idList(ids []int64) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = fmt.Sprintf("#%d", id)
	}
	return strings.Join(out, ", ")
}

// checkOwned refuses ids that are not in session's inboxes. The ids come from
// outside, so it runs in the transaction that acts on them.
func checkOwned(ctx context.Context, c *sql.Conn, session string, ids []int64) error {
	var foreign []int64
	for _, id := range ids {
		var mine bool
		if err := c.QueryRowContext(ctx, `
			SELECT EXISTS(SELECT 1 FROM messages m JOIN aliases a ON a.alias = m.alias AND m.dst_peer IS NULL
			               WHERE m.id = ? AND a.session_id = ?)`, id, session).Scan(&mine); err != nil {
			return fmt.Errorf("check message owner: %w", err)
		}
		if !mine {
			foreign = append(foreign, id)
		}
	}
	if len(foreign) > 0 {
		return &NotYoursError{IDs: foreign}
	}
	return nil
}

// MarkRead records that session has read these messages, and reports how many
// were not already recorded as dealt with.
//
// One id that is not in the session's inboxes refuses the whole call. An id
// already read or delivered is accepted and left as it is, which makes a
// repeated call safe.
func MarkRead(ctx context.Context, st *store.Store, session string, ids []int64) (int64, error) {
	var marked int64
	err := st.WriteTx(ctx, func(ctx context.Context, c *sql.Conn) error {
		marked = 0
		if err := checkOwned(ctx, c, session, ids); err != nil {
			return err
		}
		for _, id := range ids {
			res, err := c.ExecContext(ctx, `
				UPDATE messages SET listed_at = ?
				 WHERE id = ? AND listed_at IS NULL AND delivered_at IS NULL`, st.Now(), id)
			if err != nil {
				return fmt.Errorf("mark read: %w", err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("mark read: %w", err)
			}
			marked += n
		}
		return nil
	})
	return marked, err
}

// MarkUnread takes back what MarkRead or a poll recorded, and reports how many
// messages wait again. It never makes a hook repeat one: a delivered message
// refuses the whole call, as an id from another inbox does. One that is not
// read is left as it is, which makes a repeated call safe.
func MarkUnread(ctx context.Context, st *store.Store, session string, ids []int64) (int64, error) {
	var marked int64
	err := st.WriteTx(ctx, func(ctx context.Context, c *sql.Conn) error {
		marked = 0
		if err := checkOwned(ctx, c, session, ids); err != nil {
			return err
		}
		var delivered []int64
		for _, id := range ids {
			var done bool
			if err := c.QueryRowContext(ctx, "SELECT delivered_at IS NOT NULL FROM messages WHERE id = ?", id).Scan(&done); err != nil {
				return fmt.Errorf("check delivery: %w", err)
			}
			if done {
				delivered = append(delivered, id)
			}
		}
		if len(delivered) > 0 {
			return &DeliveredError{IDs: delivered}
		}
		for _, id := range ids {
			res, err := c.ExecContext(ctx, "UPDATE messages SET listed_at = NULL WHERE id = ? AND listed_at IS NOT NULL", id)
			if err != nil {
				return fmt.Errorf("mark unread: %w", err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("mark unread: %w", err)
			}
			marked += n
		}
		return nil
	})
	return marked, err
}
