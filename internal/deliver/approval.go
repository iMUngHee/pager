package deliver

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/display"
	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/store"
)

// An answer is judged twice, because no single moment can decide everything.
//
// On arrival, inside the transaction that stores it, receive decides whether it
// came in time, came first and came to the session that asked. But arrival runs
// in the sender's process, which chooses its own environment: in a mount
// namespace it can see a key file of its own making. So the verdict stored then
// is never shown as an approval. Answer.Verdict checks the signature again in
// the process of the session that asked, and only that can say yes.
//
// An editor of the store can therefore hide an answer, misdate it, or show a
// real one to a session that did not ask, but cannot make one up.

// Reply names the question a message answers and carries the person's signature
// over the answer, when there is one.
type Reply struct {
	Store     string // the store that wrote the question
	ID        int64  // the question's id there
	Decision  approval.Decision
	SignedAt  int64 // Unix milliseconds
	Signature []byte
}

// Signed reports whether the answer claims to be signed.
func (r Reply) Signed() bool { return r.Decision != "" }

func (r Reply) equal(o Reply) bool {
	return r.Store == o.Store && r.ID == o.ID && r.Decision == o.Decision &&
		r.SignedAt == o.SignedAt && bytes.Equal(r.Signature, o.Signature)
}

// signature is what the column holds: absent rather than empty.
func (r Reply) signature() any {
	if len(r.Signature) == 0 {
		return nil
	}
	return r.Signature
}

// Check refuses a reply that is not whole. body is the message that carries it.
func (r Reply) Check(body string) error {
	if r.Store == "" && r.ID == 0 && !r.Signed() && r.SignedAt == 0 && len(r.Signature) == 0 {
		return nil
	}
	if !peers.ValidStoreID(r.Store) || r.ID < 1 {
		return errors.New("an answer names its question as <store id>/<message id>")
	}
	if !r.Signed() && r.SignedAt == 0 && len(r.Signature) == 0 {
		return nil
	}
	if !r.Signed() || r.SignedAt < 1 || len(r.Signature) == 0 {
		return errors.New("a signed answer needs its decision, its time and its signature together")
	}
	if err := approval.CheckText(body); err != nil {
		return fmt.Errorf("a signed answer cannot be sent: %w", err)
	}
	return nil
}

func (req SendRequest) checkApproval() error {
	if req.ApprovalWanted {
		if req.Sender == "" {
			return errors.New("asking for approval needs a session: the answer counts only for the one that asked")
		}
		if err := approval.CheckText(req.Body); err != nil {
			return fmt.Errorf("asking for approval: %w", err)
		}
	}
	return req.Reply.Check(req.Body)
}

// State is what an answer is worth as an approval, "" for other mail.
type State string

// Only Approved is a yes. The words are read by programs.
const (
	Approved  State = "approved"
	Declined  State = "declined"
	Unsigned  State = "unsigned"  // names a question that asked for approval, without a signature
	Invalid   State = "invalid"   // the signature does not fit the answer and its question
	Late      State = "late"      // signed too long before it arrived, or in the future
	Repeated  State = "repeated"  // the question was already decided
	NotYours  State = "not_yours" // another session asked the question
	Unchecked State = "unchecked" // see Reason
)

// Verdict is the judgment on one answer.
type Verdict struct {
	State  State
	Reason string // why it is Unchecked
	// Asked is the question's id, Question its whole body and SignedAt when the
	// person answered. The last two are empty unless the answer is Approved or
	// Declined, when the signature covers them.
	Asked    int64
	Question string
	SignedAt int64
}

const (
	// maxAnswerAge is how long a signature stays good: what it approved may be
	// a different matter later, however long relayed mail waited.
	maxAnswerAge = time.Hour
	// maxClockLead allows for another machine whose clock is ahead.
	maxClockLead = 2 * time.Minute
)

// question is the row an answer names, as this store holds it.
type question struct {
	body      string
	wanted    bool
	asker     string // the session that sent it
	decidedBy int64  // the answer that decided it, 0 for none
}

// readQuestion finds the question r names, nil when this store did not write it
// or no longer has it.
func readQuestion(ctx context.Context, q store.Querier, r Reply) (*question, error) {
	var found question
	err := q.QueryRowContext(ctx, `
		SELECT body, approval_wanted, COALESCE(sender_session, ''), COALESCE(decided_by, 0) FROM messages
		 WHERE id = ? AND src_store IS NULL AND ? = (SELECT id FROM store_identity)`,
		r.ID, r.Store).Scan(&found.body, &found.wanted, &found.asker, &found.decidedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read question: %w", err)
	}
	return &found, nil
}

// weigh judges what does not depend on when the answer came: that q asked, that
// session is the one that did, and that the signature covers both texts.
func weigh(r Reply, answer string, q *question, session string, keys approval.Source) Verdict {
	v := Verdict{Asked: r.ID}
	unchecked := func(why string) Verdict {
		v.State, v.Reason = Unchecked, why
		return v
	}
	switch {
	case q == nil && !r.Signed(), q != nil && !q.wanted && !r.Signed():
		return Verdict{}
	case q == nil:
		return unchecked("this store does not have the question")
	case !q.wanted:
		return unchecked("the question did not ask for approval")
	case !r.Signed():
		v.State = Unsigned
		return v
	case q.asker == "" || q.asker != session:
		v.State = NotYours
		return v
	}
	known, err := keys()
	if err != nil {
		return unchecked(err.Error())
	}
	signed := approval.Statement{Store: r.Store, ID: r.ID, Question: q.body, Decision: r.Decision, Answer: answer, SignedAt: r.SignedAt}
	switch {
	case approval.CheckText(q.body) != nil || approval.CheckText(answer) != nil || !known.Verify(signed, r.Signature):
		v.State = Invalid
	case r.Decision == approval.Approve:
		v.State, v.Question, v.SignedAt = Approved, q.body, r.SignedAt
	case r.Decision == approval.Decline:
		v.State, v.Question, v.SignedAt = Declined, q.body, r.SignedAt
	default:
		v.State = Invalid
	}
	return v
}

func (v Verdict) decides() bool { return v.State == Approved || v.State == Declined }

// receive stores a message and, when it answers a question of this store,
// judges it and records the first decision on the question.
//
// The decision is on the question's row so that it lives as long as the
// question: an answer that was read is deleted sooner than a question nobody
// has read.
func receive(ctx context.Context, c *sql.Conn, m message, keys approval.Source) (int64, Verdict, error) {
	if m.reply.Store != "" && m.dstPeer == "" {
		q, err := readQuestion(ctx, c, m.reply)
		if err != nil {
			return 0, Verdict{}, err
		}
		m.verdict = weigh(m.reply, m.body, q, m.recipientSession, keys)
		if m.verdict.decides() {
			age := m.createdAt - m.reply.SignedAt
			switch {
			case age > maxAnswerAge.Milliseconds() || -age > maxClockLead.Milliseconds():
				m.verdict = Verdict{State: Late, Asked: m.reply.ID}
			case q.decidedBy != 0:
				m.verdict = Verdict{State: Repeated, Asked: m.reply.ID}
			}
		}
	}
	id, err := insert(ctx, c, m)
	if err != nil {
		return 0, Verdict{}, err
	}
	if m.verdict.decides() {
		if _, err := c.ExecContext(ctx, "UPDATE messages SET decided_by = ? WHERE id = ?", id, m.reply.ID); err != nil {
			return 0, Verdict{}, fmt.Errorf("record decision: %w", err)
		}
	}
	return id, m.verdict, nil
}

// Answer is what the store holds about one message as an answer, read in one
// statement with the message itself. What was stored on arrival is not
// readable from outside this package, so that nothing can mistake it for proof.
type Answer struct {
	id      int64
	body    string // whole
	reply   Reply
	state   State
	asked   *question
	session string // whose inbox it is in
}

// Verdict judges the answer for the session that is being shown it. A stored
// yes or no is not repeated but found again from the signature; anything else
// that was stored can only make it less.
func (a Answer) Verdict(keys approval.Source) Verdict {
	switch a.state {
	case "":
		return Verdict{}
	case Unsigned, Invalid, Late, Repeated, NotYours:
		return Verdict{State: a.state, Asked: a.reply.ID}
	case Unchecked:
		// Why is found again too. The stored reason is somebody else's text, and
		// this one stands on the line that sessions trust.
		if v := weigh(a.reply, a.body, a.asked, a.session, keys); v.State == Unchecked {
			return v
		}
		return Verdict{State: Unchecked, Reason: "it could not be checked when it arrived; ask again", Asked: a.reply.ID}
	case Approved, Declined:
	default:
		return Verdict{State: Invalid, Asked: a.reply.ID}
	}
	v := weigh(a.reply, a.body, a.asked, a.session, keys)
	switch {
	case v.State == "":
		v = Verdict{State: Invalid, Asked: a.reply.ID} // stored as signed, and no signature is there
	case v.decides() && a.asked.decidedBy != a.id:
		v = Verdict{State: Repeated, Asked: a.reply.ID}
	}
	return v
}

// answerColumns and answerJoin add an Answer to a SELECT from messages m. The
// question is read by the same statement, so both are from one moment.
const (
	answerColumns = `m.approval_wanted, COALESCE(m.approval, ''),
		       COALESCE(m.reply_store, ''), COALESCE(m.reply_id, 0), COALESCE(m.decision, ''), COALESCE(m.signed_at, 0), m.signature,
		       q.id IS NOT NULL, COALESCE(q.body, ''), COALESCE(q.approval_wanted, 0), COALESCE(q.sender_session, ''), COALESCE(q.decided_by, 0)`
	answerJoin = `LEFT JOIN messages q ON q.id = m.reply_id AND q.src_store IS NULL
		       AND m.reply_store = (SELECT id FROM store_identity)`
)

// answerScan receives answerColumns.
type answerScan struct {
	wanted bool
	answer Answer
	has    bool
	asked  question
}

func (s *answerScan) dest() []any {
	r := &s.answer.reply
	return []any{&s.wanted, &s.answer.state,
		&r.Store, &r.ID, &r.Decision, &r.SignedAt, &r.Signature,
		&s.has, &s.asked.body, &s.asked.wanted, &s.asked.asker, &s.asked.decidedBy}
}

// of completes the answer with the message it was read from.
func (s *answerScan) of(id int64, body, session string) Answer {
	a := s.answer
	a.id, a.body, a.session = id, body, session
	if s.has {
		asked := s.asked
		a.asked = &asked
	}
	return a
}

// maxQuoted is how much of a question a hook quotes.
const maxQuoted = 80

// Line is the one line pager writes about an answer, "" for other mail. Nothing
// another session wrote can stand on a line that starts like it. cut says that
// the answer itself is not shown whole.
func (v Verdict) Line(cut bool) string {
	var said string
	switch v.State {
	case "":
		return ""
	case Approved, Declined:
		first, _, _ := strings.Cut(v.Question, "\n")
		quoted := display.Clip(first, maxQuoted)
		// The time is signed too. It tells an old answer, put back into the store
		// for the same question asked again, from a new one.
		said = fmt.Sprintf("verified — the person %s your #%d \"%s\", signed %s", v.State, v.Asked, quoted,
			time.UnixMilli(v.SignedAt).UTC().Format("2006-01-02 15:04 UTC"))
		if cut || quoted != v.Question {
			said += " — read the whole question and answer with msg_list before you act on it"
		}
	case Unsigned:
		said = fmt.Sprintf("no — this answer to your #%d is not signed", v.Asked)
	case Invalid:
		said = fmt.Sprintf("no — the signature on this answer to #%d is not the person's, or was made for another text", v.Asked)
	case Late:
		said = fmt.Sprintf("no — this answer to #%d was signed more than an hour before it arrived, or by a clock that is ahead; ask again", v.Asked)
	case Repeated:
		said = fmt.Sprintf("no — #%d was already decided by an earlier answer", v.Asked)
	case NotYours:
		said = fmt.Sprintf("no — another session asked #%d; ask yourself", v.Asked)
	case Unchecked:
		said = fmt.Sprintf("no — the signature on this answer to #%d could not be checked: %s", v.Asked, display.Line(v.Reason))
	}
	return "approval: " + said
}
