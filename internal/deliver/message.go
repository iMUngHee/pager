package deliver

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/registry"
)

// message is one row as it is first written, whichever way it came to be. An
// empty string or a zero number means the column holds nothing.
type message struct {
	alias, senderSession, label, body string
	hop                               int
	origin                            string
	cause                             int64
	createdAt                         int64
	metadata                          Metadata // normalized
	recipientSession, automation      string

	// Mail on its way to another store.
	dstPeer, dstLink string
	dstSeq           int64
	// Mail that came from one.
	srcPeer, srcStore string
	srcID             int64
	srcFrom           string

	approvalWanted bool
	reply          Reply
	verdict        Verdict
}

// insert is the only statement that writes a new message.
func insert(ctx context.Context, c *sql.Conn, m message) (int64, error) {
	res, err := c.ExecContext(ctx, `
		INSERT INTO messages(alias, sender_session, sender_label, body, hop, origin, cause_id, created_at,
		                     task, event_kind, activity, progress, event_id, recipient_session, automation,
		                     dst_peer, dst_link, dst_seq, src_peer, src_store, src_id, src_from,
		                     approval_wanted, reply_store, reply_id, decision, signed_at, signature,
		                     approval, approval_note)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.alias, orNull(m.senderSession), m.label, m.body, m.hop, m.origin, orNull(m.cause), m.createdAt,
		m.metadata.Task, m.metadata.Kind, m.metadata.Activity, m.metadata.Progress, orNull(m.metadata.EventID),
		orNull(m.recipientSession), m.automation,
		orNull(m.dstPeer), orNull(m.dstLink), orNull(m.dstSeq),
		orNull(m.srcPeer), orNull(m.srcStore), orNull(m.srcID), orNull(m.srcFrom),
		m.approvalWanted, orNull(m.reply.Store), orNull(m.reply.ID), orNull(string(m.reply.Decision)),
		orNull(m.reply.SignedAt), m.reply.signature(), orNull(string(m.verdict.State)), orNull(m.verdict.Reason))
	if err != nil {
		return 0, fmt.Errorf("insert message: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("insert message: %w", err)
	}
	return id, nil
}

// orNull stores a zero value as absent rather than as "" or 0.
func orNull[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

// Imported is a message another store wrote, already validated by the relay.
type Imported struct {
	Metadata  // normalized
	Alias     string
	Recipient string // the session holding Alias, "" for none
	Label     string
	Body      string
	Hop       int
	Peer      string // the local name of the store it came through
	// OriginStore and OriginID name the message where it was first written.
	OriginStore string
	OriginID    int64
	From        string // the sender's reply name there, "" for none

	ApprovalWanted bool
	Reply          Reply // checked
	// Keys judges a signed answer. Ask it once before the transaction begins:
	// what it reads must not hold up every other writer.
	Keys approval.Source
}

// Import stores a relayed message on the caller's write transaction. It starts
// a chain here: its hop is trace data from a causal state this store cannot see.
// The verdict is what this store makes of an answer to one of its questions.
func Import(ctx context.Context, c *sql.Conn, now int64, m Imported) (Verdict, error) {
	_, verdict, err := receive(ctx, c, message{
		alias: m.Alias, recipientSession: m.Recipient, label: m.Label, body: m.Body,
		hop: m.Hop, origin: OriginHuman, createdAt: now, metadata: m.Metadata,
		srcPeer: m.Peer, srcStore: m.OriginStore, srcID: m.OriginID, srcFrom: m.From,
		approvalWanted: m.ApprovalWanted, reply: m.Reply,
	}, m.Keys)
	return verdict, err
}

// Bounced is who a bounce was written to. Alias is "" when there was nobody to
// tell.
type Bounced struct{ Session, Alias string }

// Bounce tells the sender of outbound message id what became of it, on the
// caller's write transaction.
//
// The recipient is a name the sending session holds as this transaction
// commits. A send with no session, or a session that holds no name any more,
// gets no bounce — the outcome stays on the row, in its relay_result, which
// export shows. Like any local mail, the bounce follows its alias: if that
// name passes to another session before it is delivered, the new holder reads
// it.
//
// It is caused by the message it reports on and carries that message's hop,
// so it can never be used to restart a chain: a reply to a bounce sits one
// deeper than the message that bounced.
func Bounce(ctx context.Context, c *sql.Conn, now, id int64, what string) (Bounced, error) {
	var session, alias string
	var hop int
	if err := c.QueryRowContext(ctx,
		"SELECT COALESCE(sender_session, ''), alias, hop FROM messages WHERE id = ?", id).Scan(&session, &alias, &hop); err != nil {
		return Bounced{}, fmt.Errorf("read bounced message: %w", err)
	}
	if session == "" {
		return Bounced{}, nil
	}
	holder, err := registry.PrimaryAlias(ctx, c, session)
	if err != nil || holder == "" {
		return Bounced{}, err
	}
	meta, err := Metadata{}.Normalized()
	if err != nil {
		return Bounced{}, err
	}
	if _, err := insert(ctx, c, message{
		alias: holder, label: BounceLabel, body: fmt.Sprintf("your message #%d to %s %s", id, alias, what),
		hop: hop, origin: OriginCaused, cause: id, createdAt: now, metadata: meta,
	}); err != nil {
		return Bounced{}, err
	}
	return Bounced{Session: session, Alias: holder}, nil
}

// BounceLabel is the sender a bounce shows.
const BounceLabel = "pager"
