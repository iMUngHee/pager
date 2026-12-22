package deliver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/iMUngHee/pager/internal/presence"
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
	ReplyTo   string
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
		                            ` + primaryAliasOrder + ` LIMIT 1), '')
		            ELSE COALESCE((SELECT m.src_from || '@' || name FROM peers WHERE name = m.src_peer), '')
		       END
		  FROM messages m JOIN aliases a ON a.alias = m.alias AND m.dst_peer IS NULL
		 WHERE a.session_id = ?`
	args := []any{windowStart, session}
	switch f {
	case FilterWaiting:
		query += " AND " + undealtWith
	case FilterExpired:
		query += " AND " + undealtWith + " AND m.created_at < ?"
		args = append(args, windowStart)
	}
	query += " ORDER BY m.id"

	rows, err := st.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer rows.Close()

	var out []Listed
	for rows.Next() {
		var l Listed
		if err := rows.Scan(&l.ID, &l.Alias, &l.Sender, &l.SrcPeer, &l.SrcFrom, &l.Body, &l.Hop, &l.CreatedAt,
			&l.Delivered, &l.Seen, &l.Expired, &l.Task, &l.Kind, &l.Activity, &l.Progress, &l.EventID, &l.PauseReason,
			&l.OriginStore, &l.OriginID, &l.SenderSession, &l.ReplyTo); err != nil {
			return nil, fmt.Errorf("list messages: %w", err)
		}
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
// came into view, and keeping it makes the column monotone. delivered_at IS NULL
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
	ids := make([]string, len(e.IDs))
	for i, id := range e.IDs {
		ids[i] = fmt.Sprintf("#%d", id)
	}
	return "not in this session's inbox: " + strings.Join(ids, ", ") + " — nothing was marked"
}

// MarkRead records that session has read these messages, and reports how many
// were not already recorded as dealt with.
//
// The ids come from outside, so ownership is checked in the same transaction
// that marks: one id that is not in the session's inboxes refuses the whole
// call. An id already read or delivered is accepted and left as it is, which
// makes a repeated call safe.
func MarkRead(ctx context.Context, st *store.Store, session string, ids []int64) (int64, error) {
	var marked int64
	err := st.WriteTx(ctx, func(ctx context.Context, c *sql.Conn) error {
		marked = 0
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

// SenderLabel is how a sender is shown to its recipient.
//
// An alias when it has one, its session id otherwise, and "human" only when
// there is no session at all. Falling back to "human" for a session that simply
// has no alias would be a lie the recipient acts on: --human is a meaningful
// claim in this system, and an agent's message must never wear it.
func SenderLabel(ctx context.Context, st *store.Store, session string) (string, error) {
	if session == "" {
		return "human", nil
	}
	alias, err := PrimaryAlias(ctx, st, session)
	if err != nil {
		return "", err
	}
	if alias != "" {
		return alias, nil
	}
	return session, nil
}

// SenderTool is the host a sending session runs under ("claude" or "codex"),
// or "" for a human sender or a session the store has never seen. The poke
// names it because the receiving host frames every injected message as coming
// from a peer of its own kind: Claude Code shows "another Claude session sent a
// message" even when the sender is Codex.
func SenderTool(ctx context.Context, st *store.Store, session string) (string, error) {
	if session == "" {
		return "", nil
	}
	var tool string
	err := st.DB().QueryRowContext(ctx, "SELECT tool FROM sessions WHERE session_id = ?", session).Scan(&tool)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read sender tool: %w", err)
	}
	return tool, nil
}

// RosterEntry is one session as `pager who` shows it.
type RosterEntry struct {
	State     presence.State
	SessionID string
	// Name is what the session is addressed by: the name it is known by, or
	// its session id when it has none yet. The fallback matches SenderLabel,
	// so the roster never shows an address that would not work.
	Name string
	Tool string
	Root string
	// LastSeen is the last heartbeat, which is not liveness. It advances only
	// when a hook runs, so it answers "have I heard from this session lately"
	// and nothing more.
	LastSeen int64
	// HostPid and HostStart identify the recorded process, which may host
	// multiple Codex threads. Missing identity is unknown, not gone.
	HostPid   int
	HostStart int64
	// Purpose is the last thing a person asked this session to do, folded to
	// one line by Purpose. It is empty for a session that has not been prompted
	// since the column shipped, and for one whose only prompts were pokes.
	//
	// Root says where a session is and this says what it is on: two sessions in
	// one repository are indistinguishable without it, which is the case that
	// stops an agent from working out who owns the thing it just changed.
	Purpose string
}

// RosterView includes the visible rows and a count of old unknown sessions.
type RosterView struct {
	Entries       []RosterEntry
	HiddenUnknown int
}

type RosterOptions struct {
	All   bool
	Probe presence.Probe
}

// Roster separates recorded hook age from runtime evidence. All retains history;
// otherwise old unknown rows are counted, never described as terminated.
func Roster(ctx context.Context, st *store.Store, staleAfter time.Duration, options ...RosterOptions) (RosterView, error) {
	var opts RosterOptions
	if len(options) > 0 {
		opts = options[0]
	}
	if opts.Probe == nil {
		opts.Probe = presence.NewProbe()
	}
	rows, err := st.DB().QueryContext(ctx, `
  SELECT s.session_id,
         COALESCE((SELECT a.alias FROM aliases a WHERE a.session_id = s.session_id
                    `+primaryAliasOrder+` LIMIT 1), s.session_id),
         s.tool, s.root, s.heartbeat_at,
         COALESCE(s.host_pid, 0), COALESCE(s.host_start, 0),
         COALESCE(s.purpose, '')
    FROM sessions s
   ORDER BY s.heartbeat_at DESC, s.session_id`)
	if err != nil {
		return RosterView{}, fmt.Errorf("list sessions: %w", err)
	}
	var entries []RosterEntry
	for rows.Next() {
		var e RosterEntry
		if err := rows.Scan(&e.SessionID, &e.Name, &e.Tool, &e.Root, &e.LastSeen, &e.HostPid, &e.HostStart, &e.Purpose); err != nil {
			rows.Close()
			return RosterView{}, fmt.Errorf("list sessions: %w", err)
		}
		entries = append(entries, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return RosterView{}, err
	}
	var view RosterView
	for _, e := range entries {
		session := presence.Session{ID: e.SessionID, Tool: e.Tool, Heartbeat: e.LastSeen, HostPID: e.HostPid, HostStart: e.HostStart}
		e.State = presence.Classify(session, opts.Probe(ctx, session), st.Now(), staleAfter)
		if opts.All || e.State.Visible() {
			view.Entries = append(view.Entries, e)
		} else if !e.State.Gone {
			view.HiddenUnknown++
		}
	}
	return view, nil
}

// FormatRoster is shared by CLI and MCP. Existing HOST/LAST positions are kept;
// THREAD describes the observed Codex thread, independently of its host process.
func FormatRoster(view RosterView, now int64, withPurpose bool) string {
	var sb strings.Builder
	if len(view.Entries) == 0 {
		sb.WriteString("no recent or confirmed available sessions\n")
	} else {
		tw := tabwriter.NewWriter(&sb, 0, 0, 2, ' ', 0)
		header := "NAME\tTOOL\tROOT\tHOST\tLAST\tTHREAD"
		if withPurpose {
			header += "\tPURPOSE"
		}
		fmt.Fprintln(tw, header)
		for _, e := range view.Entries {
			row := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s", CleanLine(e.Name), e.Tool, e.Root, e.State.Host, ago(now, e.LastSeen), e.State.Thread)
			if withPurpose {
				row += "\t" + e.Purpose
			}
			fmt.Fprintln(tw, row)
		}
		tw.Flush()
	}
	if view.HiddenUnknown > 0 {
		fmt.Fprintf(&sb, "%d older session(s) have unknown presence; use pager who --all or an exact alias. Old hooks do not prove termination.\n", view.HiddenUnknown)
	}
	return sb.String()
}

// ago renders a heartbeat's age coarsely.
//
// The exact time is not a question the roster answers, and the age is not the
// question HOST answers either: this says how long ago a hook last ran for the
// session, which is how recently anyone heard from it.
func ago(now, then int64) string {
	d := time.Duration(now-then) * time.Millisecond
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
}

// HostState names what a liveness probe found, in the one word the HOST column
// prints.
//
// It takes the probe's answer rather than making the call itself so that every
// branch is reachable from a test: "live" needs a process that really is running
// under the exact start token recorded for it, which a unit test cannot conjure
// but a caller can hand over.
//
// It reports; it does not filter. Whether to hide an inbox nobody is behind is
// a policy of whatever is displaying this — a notification drops it, an audit
// wants exactly those — and answering the question is all pager can do that its
// callers cannot.
//
// "unknown" is a third answer, not a soft "gone". It covers a session with no
// recorded host process at all, which happens when detection failed at attach
// time or when the alias has outlived its session; nothing has been learned
// about that mail, so calling it abandoned would tell a caller to hide a live
// notification.
//
// Note what this deliberately does not use: heartbeat_at. It only advances when
// a hook runs, and hooks run at turn boundaries, so a session in the middle of a
// long turn looks stale while it is working fine — measured at 7 minutes stale
// on a live session. RosterEntry.LastSeen is that heartbeat and answers the
// other question, "have I heard from this session lately".
//
// This switch used to live in cmd/pager, with a note that it would move here as
// soon as a second consumer appeared and that an MCP tool asking the same thing
// would be it. That happened: `pager inbox` and FormatRoster — which msg_roster
// renders through — now both name their column from here.
func HostState(alive, known bool) string {
	switch {
	case !known:
		return "unknown"
	case alive:
		return "live"
	default:
		return "gone"
	}
}

// primaryAliasOrder ranks the names a session holds: the most recently set one
// is the one it is known by.
//
// That rule is what lets an automatic name be a plain alias row. A session is
// named when it first runs a hook, and any name a person sets afterwards is
// newer, so it wins without the schema having to record which name was chosen
// by whom. SetAlias and ClaimAlias therefore guarantee a strictly increasing
// timestamp rather than merely writing the clock — see their statements.
const primaryAliasOrder = "ORDER BY updated_at DESC, alias"

// PrimaryAlias returns the alias a session is best known by, or "" when it has
// none.
func PrimaryAlias(ctx context.Context, st *store.Store, session string) (string, error) {
	var alias string
	err := st.DB().QueryRowContext(ctx,
		"SELECT alias FROM aliases WHERE session_id = ? "+primaryAliasOrder+" LIMIT 1", session).Scan(&alias)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read primary alias: %w", err)
	}
	return alias, nil
}

// LiveNames lists the names a sender on another store could have meant: for
// each session that ran a hook at or after since, the one name it is best known
// by, in name order and at most limit of them. A session holding an automatic
// name and a chosen one is offered once. Legacy names holding '@' are left
// out — quoted in a bounce, one would read as an address on another store.
func LiveNames(ctx context.Context, c *sql.Conn, since int64, limit int) ([]string, error) {
	rows, err := c.QueryContext(ctx, `
		SELECT name FROM (
		  SELECT (SELECT a.alias FROM aliases a
		           WHERE a.session_id = s.session_id AND instr(a.alias, '@') = 0
		           `+primaryAliasOrder+` LIMIT 1) AS name
		    FROM sessions s
		   WHERE s.heartbeat_at >= ?)
		 WHERE name IS NOT NULL
		 ORDER BY name LIMIT ?`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("list live names: %w", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}
