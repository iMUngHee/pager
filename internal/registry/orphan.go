package registry

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/iMUngHee/pager/internal/display"
	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/store"
)

// Orphan is an alias whose holder is gone while mail is still waiting for it.
type Orphan struct {
	Alias   string
	Pending int
}

// OrphanHint returns the orphans to offer session for takeover, and spends the
// one hint a session gets when it returns any.
//
// The hint is checked first: a session that has shown it has nothing more to
// learn here, and hooks ask on every prompt. A session whose workspace is not
// known yet gets no orphans, because none can be matched to it.
func OrphanHint(ctx context.Context, st *store.Store, session string, staleAfter time.Duration) ([]Orphan, error) {
	var root, tool string
	var unspent bool
	err := st.QueryRowContext(ctx,
		"SELECT root, tool, claim_hint_at IS NULL FROM sessions WHERE session_id = ?", session).Scan(&root, &tool, &unspent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read claim hint: %w", err)
	}
	if !unspent || root == "" || tool == "" {
		return nil, nil
	}
	orphans, err := OrphanAliases(ctx, st, root, tool, staleAfter, presence.ObserveHost)
	if err != nil || len(orphans) == 0 {
		return nil, err
	}
	// Reserved rather than trusted from the read above, so concurrent hooks
	// cannot each decide they are the first.
	mine, err := TakeClaimHint(ctx, st, session)
	if err != nil || !mine {
		return nil, err
	}
	return orphans, nil
}

// OrphanAliases lists the orphans in one workspace.
//
// Undelivered mail is part of the definition on purpose. An alias whose session
// simply ended, with nothing waiting, is not a problem to solve and suggesting
// a takeover for it would be noise.
func OrphanAliases(ctx context.Context, st *store.Store, root, tool string, staleAfter time.Duration, probe presence.Probe) ([]Orphan, error) {
	rows, err := st.QueryContext(ctx, `
  SELECT a.alias,count(m.id),COALESCE(s.session_id,''),COALESCE(s.tool,''),
         COALESCE(s.heartbeat_at,0),COALESCE(s.host_pid,0),COALESCE(s.host_start,0)
    FROM aliases a
    JOIN messages m ON m.alias=a.alias AND m.delivered_at IS NULL AND m.dst_peer IS NULL
    LEFT JOIN sessions s ON s.session_id=a.session_id
   WHERE a.root=? AND a.tool=? GROUP BY a.alias ORDER BY a.alias`, root, tool)
	if err != nil {
		return nil, fmt.Errorf("list orphan aliases: %w", err)
	}
	type candidate struct {
		orphan  Orphan
		session presence.Session
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.orphan.Alias, &c.orphan.Pending, &c.session.ID, &c.session.Tool, &c.session.Heartbeat, &c.session.HostPID, &c.session.HostStart); err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var orphans []Orphan
	now := st.Now()
	for _, c := range candidates {
		if c.session.ID == "" || presence.Classify(c.session, probe(ctx, c.session), now, staleAfter).Gone {
			orphans = append(orphans, c.orphan)
		}
	}
	return orphans, nil
}

// TakeClaimHint reserves the single orphan hint a session is allowed to show,
// reporting whether this caller got it.
//
// Reserving it with a conditional update rather than reading the column and
// then writing it is what keeps concurrent hooks in one session from each
// deciding they are the first.
func TakeClaimHint(ctx context.Context, st *store.Store, session string) (bool, error) {
	res, err := st.Exec(ctx,
		"UPDATE sessions SET claim_hint_at = ? WHERE session_id = ? AND claim_hint_at IS NULL",
		st.Now(), session)
	if err != nil {
		return false, fmt.Errorf("take claim hint: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("take claim hint: %w", err)
	}
	return n > 0, nil
}

// RenderOrphanHint describes inboxes in this workspace whose session is gone
// while mail is still waiting for them.
//
// This is the only way a takeover gets suggested. Requiring an explicit claim
// removed the automatic handover that used to misdeliver, but it also meant a
// fresh session had no alias, therefore no messages, therefore no injection —
// and so no way to learn the inbox was there.
func RenderOrphanHint(orphans []Orphan) string {
	if len(orphans) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("pager: an inbox in this workspace is offline with mail waiting.\n")
	for _, o := range orphans {
		name := display.Line(o.Alias)
		// A name is whatever the store holds, so it does not begin the line.
		fmt.Fprintf(&sb, "  inbox %s — %s undelivered. To take it over: pager claim %s\n",
			name, display.Count(o.Pending, "message"), name)
	}
	return sb.String()
}
