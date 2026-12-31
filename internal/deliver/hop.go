package deliver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/display"
	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/store"
)

// MaxHop bounds representation and overflow, not legitimate conversation length.
const MaxHop = math.MaxInt32

// Message origin values. The column survives its cause being pruned, so the
// distinction outlives cause_id.
const (
	OriginHuman  = "human"
	OriginCaused = "caused"
)

// Send refusals. Each is a policy decision, not a failure.
var (
	// ErrUnattributed is the fail-closed default: a send that cannot say which
	// session it came from is refused rather than recorded anonymously.
	ErrUnattributed = errors.New("no session context: pass --session, set PAGER_SESSION, assert --human, or use --automation")
	// ErrHopExceeded rejects unavailable or overflowing causal state; it is
	// not a normal conversation-length quota.
	ErrHopExceeded = errors.New("causal depth is unavailable or out of range")
	// ErrBodyTooLarge refuses a remote send whose body would not fit the relay
	// protocol. It is decided when the message is sent rather than when it
	// leaves, because a message dropped after it had committed a sequence
	// number would leave a gap the other store waits on forever.
	ErrBodyTooLarge = errors.New("message body is too large to relay")
	// ErrHolderChanged refuses a send whose name is no longer held by the
	// session it was written for. Nothing is stored.
	ErrHolderChanged = errors.New("the name is held by a different session than expected; nothing was sent")
)

// Limits on what a remote send puts into its relay record. Every field the
// record carries is bounded at send time, so no record can outgrow the relay
// reader's line bound and block its link: the body here, the label and the
// recipient's name below, the sender's reply name and host name when the
// record is written.
const (
	MaxRelayLabel = 1 << 10 // bytes; delivery shows only the first 64 runes anyway
	MaxRelayName  = 128     // bytes, for the name before '@'
)

// MaxRelayBody is the largest body, in bytes of UTF-8, that may be addressed
// to another store. The relay stream escapes every non-ASCII character, which
// can make a line up to six times longer than its body, and a line must stay
// under the reader's 1 MiB bound. Delivery cuts bodies far shorter anyway.
const MaxRelayBody = 64 << 10

// SendRequest describes one outgoing message.
//
// There is deliberately no cause field. The cause is whatever the sending
// session most recently took delivery of, read inside the same transaction that
// writes the message, so a caller cannot understate its own depth.
type SendRequest struct {
	Metadata
	Alias      string // resolved target alias, or "name@peer" for a remote send
	Peer       string // registered peer for a remote send; empty for local mail
	Body       string
	Sender     string // sending session; empty when unattributed
	Label      string // how the recipient sees the sender
	Human      bool   // operator assertion: send as human-origin, breaking the chain
	Automation string // local send-only producer; independent of session identity
	// ExpectSession, when set, is the session that must still hold Alias. It is
	// compared inside the transaction that writes, so a name that moved between
	// reading a message and answering it stores nothing. Once stored, the
	// message belongs to the name like any other and follows a later claim.
	ExpectSession string
	// ApprovalWanted asks the recipient for a signed answer.
	ApprovalWanted bool
	// Reply names the question this answers, if any.
	Reply Reply
	// Keys judges a signed answer to a question of this store.
	Keys approval.Source
}

// Sent reports what was written.
type Sent struct {
	PauseReason string
	Warning     string
	Existing    bool
	AlreadyRead bool
	ID          int64
	Hop         int
	Origin      string
	// Verdict is what this store made of a local answer when it arrived.
	Verdict Verdict
}

// Send stores a validated message, its causal attribution and the optional
// wake decision under one write lock. Event retries and idle-loop state are
// serialized with the insert so concurrent requests observe one outcome.
func Send(ctx context.Context, st *store.Store, req SendRequest) (Sent, error) {
	if strings.TrimSpace(req.Alias) == "" {
		return Sent{}, errors.New("send: no target alias")
	}
	if req.Automation != "" {
		if req.Human || req.Sender != "" || req.Peer != "" {
			return Sent{}, errors.New("automation requires a local target and cannot use a session or human assertion")
		}
		invalid := strings.IndexFunc(req.Automation, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-')
		})
		if len(req.Automation) > 48 || invalid >= 0 {
			return Sent{}, errors.New("automation name must be 1..48 lowercase ASCII letters, digits, dots, underscores or hyphens")
		}
		req.Label = "automation:" + req.Automation
	}
	if !req.Human && req.Sender == "" && req.Automation == "" {
		return Sent{}, ErrUnattributed
	}
	if req.Peer != "" {
		if req.ExpectSession != "" {
			return Sent{}, errors.New("send: the expected session cannot be checked in another store")
		}
		if !strings.HasSuffix(req.Alias, "@"+req.Peer) {
			return Sent{}, fmt.Errorf("send: %q is not an address on peer %q", req.Alias, req.Peer)
		}
		if len(req.Body) > MaxRelayBody {
			return Sent{}, fmt.Errorf("send: %w: %d bytes, the limit for another store is %d", ErrBodyTooLarge, len(req.Body), MaxRelayBody)
		}
		if len(req.Label) > MaxRelayLabel {
			return Sent{}, fmt.Errorf("send: label is too large to relay: %d bytes, the limit for another store is %d", len(req.Label), MaxRelayLabel)
		}
		if name := strings.TrimSuffix(req.Alias, "@"+req.Peer); len(name) > MaxRelayName {
			return Sent{}, fmt.Errorf("send: name before @%s is too large to relay: %d bytes, the limit for another store is %d", req.Peer, len(name), MaxRelayName)
		}
	}

	var err error
	req.Metadata, err = req.Metadata.Normalized()
	if err != nil {
		return Sent{}, err
	}
	if err := req.checkApproval(); err != nil {
		return Sent{}, fmt.Errorf("send: %w", err)
	}
	keys := approval.Once(req.Keys)
	if req.Reply.Signed() && req.Peer == "" {
		_, _ = keys() // read the file before the write lock; the error is remembered
	}
	var out Sent
	err = st.WriteTx(ctx, func(ctx context.Context, c *sql.Conn) error {
		if req.EventID != "" {
			var body, kind, progress, activity string
			var wanted bool
			var reply Reply
			err := c.QueryRowContext(ctx, `SELECT id,hop,origin,wake_note,body,event_kind,progress,activity,
              delivered_at IS NOT NULL OR listed_at IS NOT NULL,
              approval_wanted, COALESCE(reply_store,''), COALESCE(reply_id,0), COALESCE(decision,''),
              COALESCE(signed_at,0), signature,
              COALESCE(CASE WHEN dst_peer IS NULL THEN approval END,''),
              COALESCE(CASE WHEN dst_peer IS NULL THEN approval_note END,'') FROM messages
              WHERE automation=? AND COALESCE(sender_session,'')=? AND alias=? AND task=? AND event_id=? AND src_peer IS NULL`, req.Automation, req.Sender, req.Alias, req.Task, req.EventID).Scan(&out.ID, &out.Hop, &out.Origin, &out.PauseReason, &body, &kind, &progress, &activity, &out.AlreadyRead,
				&wanted, &reply.Store, &reply.ID, &reply.Decision, &reply.SignedAt, &reply.Signature, &out.Verdict.State, &out.Verdict.Reason)
			if err == nil {
				if body != req.Body || kind != req.Kind || progress != req.Progress || activity != req.Activity ||
					wanted != req.ApprovalWanted || !reply.equal(req.Reply) {
					return fmt.Errorf("event_id %q was already used with different content", req.EventID)
				}
				out.Existing = true
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		hop, origin, cause, err := causalDepth(ctx, c, req)
		if err != nil {
			return err
		}
		if hop < 0 || hop > MaxHop {
			return fmt.Errorf("%w: cannot extend recorded hop %d (valid range 0..%d); report stale or damaged causal state to your user", ErrHopExceeded, hop, MaxHop)
		}
		var recipient string
		if req.Peer == "" {
			err := c.QueryRowContext(ctx, "SELECT COALESCE(session_id,'') FROM aliases WHERE alias=?", req.Alias).Scan(&recipient)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if req.ExpectSession != "" && recipient != req.ExpectSession {
			return fmt.Errorf("%w: %s", ErrHolderChanged, display.Line(req.Alias))
		}

		m := message{
			alias: req.Alias, senderSession: req.Sender, label: req.Label, body: req.Body,
			hop: hop, origin: origin, cause: cause, createdAt: st.Now(),
			metadata: req.Metadata, recipientSession: recipient, automation: req.Automation,
			approvalWanted: req.ApprovalWanted, reply: req.Reply,
		}
		// Taken last only so that nothing above does the work for nothing: any
		// refusal, before or after, rolls the number back with everything else.
		if req.Peer != "" {
			m.dstPeer = req.Peer
			if m.dstLink, m.dstSeq, err = peers.NextSeq(ctx, c, req.Peer, req.Metadata.RelayVersion(hop, req.Reply.Signed())); err != nil {
				return err
			}
		}
		id, verdict, err := receive(ctx, c, m, keys)
		if err != nil {
			return err
		}
		out = Sent{ID: id, Hop: hop, Origin: origin, Verdict: verdict}
		out.PauseReason, err = checkBreaker(ctx, c, st.Now(), req, recipient)
		if err != nil {
			out.PauseReason = ""
			out.Warning = "loop check unavailable; automatic wake remains enabled: " + err.Error()
		}
		if out.PauseReason != "" {
			if _, err := c.ExecContext(ctx, "UPDATE messages SET wake_note=? WHERE id=?", out.PauseReason, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && req.Automation != "" {
		out.Origin = "automation"
	}
	return out, err
}

// causalDepth decides how deep this send sits in a chain.
//
// A send is caused when the sending session is currently holding a delivered
// message as its causal representative. With none — either the session has
// received nothing this epoch, or a user prompt reset it — the send starts a
// fresh chain at zero. That reset is what keeps ordinary back-and-forth work
// from accumulating depth forever.
//
// When the recorded cause can no longer be read because retention removed it,
// the depth is treated as beyond the limit rather than as zero. Otherwise
// waiting for a prune would launder a chain back to the start.
func causalDepth(ctx context.Context, c *sql.Conn, req SendRequest) (hop int, origin string, cause int64, err error) {
	if req.Human || req.Automation != "" {
		return 0, OriginHuman, 0, nil
	}

	var causeID sql.NullInt64
	err = c.QueryRowContext(ctx,
		"SELECT last_inbound_id FROM sessions WHERE session_id = ?", req.Sender).Scan(&causeID)
	if errors.Is(err, sql.ErrNoRows) {
		// The sender never attached. Treat it as having no context at all
		// rather than as a fresh chain.
		return 0, "", 0, ErrUnattributed
	}
	if err != nil {
		return 0, "", 0, fmt.Errorf("read causal state: %w", err)
	}
	if !causeID.Valid {
		return 0, OriginHuman, 0, nil
	}

	var causeHop int
	err = c.QueryRowContext(ctx, "SELECT hop FROM messages WHERE id = ?", causeID.Int64).Scan(&causeHop)
	if errors.Is(err, sql.ErrNoRows) {
		return MaxHop + 1, OriginCaused, causeID.Int64, nil
	}
	if err != nil {
		return 0, "", 0, fmt.Errorf("read cause depth: %w", err)
	}
	return causeHop + 1, OriginCaused, causeID.Int64, nil
}

// Confirmation is the outcome of confirming one claimed batch.
type Confirmation struct {
	Delivered   int64 // messages marked delivered
	CausalMoved bool  // whether the recipient's causal representative advanced
}

// Claim stamps the token and expiration together. Seeking past NULL in
// messages_lease skips every unclaimed message, including outbound mail.
// An expired lease still counts until another claim replaces its token.
const claimed = "claim_expires_at IS NOT NULL AND claim_token = ? AND delivered_at IS NULL"

const representativeQuery = `
	SELECT id, COALESCE(delivery_seq, 0), COALESCE(claim_epoch, 0) FROM messages
	 WHERE ` + claimed + `
	 ORDER BY hop DESC, id DESC
	 LIMIT 1`

const confirmQuery = "UPDATE messages SET delivered_at = ? WHERE " + claimed

// ConfirmDelivery marks every message claimed under token as delivered and,
// when the claim is still causally current, advances the session's causal
// representative.
//
// The representative is the batch's deepest message, ties broken by id. Picking
// a shallower one would let a chain regress: the session would answer a hop-3
// message at depth 1 and the ping-pong guard would never engage. The tiebreak
// keeps a replay deterministic.
//
// Two conditions guard the causal update, and they catch different accidents.
// The epoch condition rejects a confirmation that was claimed before a user
// prompt reset the chain — that message went out, but the user has since taken
// the conversation somewhere else, so it has no business becoming the cause of
// what follows. The sequence condition rejects an out-of-order confirmation
// within one epoch.
//
// Notably hop takes no part in either. Depth is not arrival order: an earlier
// design compared (hop, id) and so refused to record a legitimate new chain
// starting at zero after a deep one had ended, which left the session computing
// its next send at hop 4 forever.
//
// When the causal update is rejected the messages are still marked delivered.
// They have already been written to the recipient; redelivering them would
// duplicate the instruction. The result is a message that was shown but caused
// nothing, which is the intended outcome.
func ConfirmDelivery(ctx context.Context, st *store.Store, session, token string) (Confirmation, error) {
	var out Confirmation
	err := st.WriteTx(ctx, func(ctx context.Context, c *sql.Conn) error {
		var repID, repSeq, epoch int64
		err := c.QueryRowContext(ctx, representativeQuery, token).Scan(&repID, &repSeq, &epoch)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // nothing outstanding under this token
		}
		if err != nil {
			return fmt.Errorf("read claimed batch: %w", err)
		}

		res, err := c.ExecContext(ctx, confirmQuery, st.Now(), token)
		if err != nil {
			return fmt.Errorf("mark delivered: %w", err)
		}
		if out.Delivered, err = res.RowsAffected(); err != nil {
			return fmt.Errorf("mark delivered: %w", err)
		}

		res, err = c.ExecContext(ctx, `
			UPDATE sessions
			   SET last_inbound_id = ?, last_inbound_seq = ?
			 WHERE session_id = ?
			   AND causal_epoch     = ?   -- not superseded by a user prompt
			   AND last_inbound_seq < ?`, // not an out-of-order confirmation
			repID, repSeq, session, epoch, repSeq)
		if err != nil {
			return fmt.Errorf("advance causal state: %w", err)
		}
		moved, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("advance causal state: %w", err)
		}
		out.CausalMoved = moved > 0
		return nil
	})
	return out, err
}

// ResetCausal breaks the causal chain for a session, which a structurally
// verified user prompt does.
//
// Bumping the epoch is what invalidates confirmations that were already in
// flight; clearing the representative is what makes the session's next send
// start a fresh chain at zero.
func ResetCausal(ctx context.Context, st *store.Store, session string) error {
	_, err := st.Exec(ctx, `
		UPDATE sessions
		   SET causal_epoch = causal_epoch + 1, last_inbound_id = NULL, last_inbound_seq = 0
		 WHERE session_id = ?`, session)
	if err != nil {
		return fmt.Errorf("reset causal state: %w", err)
	}
	return nil
}
