// Package registry knows who is on this machine: the sessions pager has seen,
// the names they are addressed by, and what is behind a name now.
//
// Most of the correctness here lives in exact SQL conditions rather than in Go
// control flow. A takeover that checks its evidence before updating instead of
// inside the update is a race, not a style preference, so the statements live
// beside the rules they enforce.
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

// Target is a resolved delivery address. Messages are addressed to an alias;
// SessionID is empty when the alias exists but no session currently holds it,
// which is exactly the orphan case.
type Target struct {
	Alias     string
	SessionID string
}

// ErrNoTarget reports a reference that matched nothing.
var ErrNoTarget = errors.New("no alias matches")

// ErrAliasHasAt refuses a new alias containing '@', which addresses a peer.
var ErrAliasHasAt = errors.New("an alias cannot contain '@' — name@peer addresses a session in another store")

// ErrAliasUnprintable refuses a new alias that could not be shown as itself on
// one line.
var ErrAliasUnprintable = errors.New("an alias cannot contain control, line-breaking or invisible formatting characters")

// AmbiguousError reports a reference that matched several aliases. Picking one
// would deliver to the wrong session, so resolution fails and hands back the
// candidates for the sender to choose from.
type AmbiguousError struct {
	Ref        string
	Candidates []string
}

func (e *AmbiguousError) Error() string {
	names := make([]string, len(e.Candidates))
	for i, name := range e.Candidates {
		names[i] = display.Line(name)
	}
	return fmt.Sprintf("%q matches %d aliases: %s", e.Ref, len(names), strings.Join(names, ", "))
}

// targetTiers are tried in order. Exact matches come before fuzzy ones so that
// a short alias can never be captured by the substring tier just because it is
// contained in a longer name.
//
// namesASession marks the tiers that address a session rather than a name.
// Since every session now carries an automatic name, a session that is also
// given one by hand answers those tiers with two rows — and two names for one
// session is not an ambiguity, because there is no second session a message
// could go to by mistake. The substring tiers are deliberately not among them:
// they match a pattern, so several hits mean the person has to say which name
// they meant.
//
// livesOnly marks the tier filtered through the same presence policy as the
// default roster. Names are never reclaimed: a name outlives the session that
// held it, and every session that ever ran leaves one behind. Without this tier the set a person picks from —
// what `pager who` lists — keeps shrinking away from the set a reference is
// resolved against, and abbreviations that were unique when they were learned
// start colliding with the names of sessions that ended long ago.
//
// The wider substring tier still follows it, so a name whose session is gone
// remains addressable; it just no longer competes with one that is not.
var targetTiers = []struct {
	name          string
	query         string
	namesASession bool
	livesOnly     bool
}{
	{"alias", exactAliasQuery, false, false},
	{"session", `SELECT alias, COALESCE(session_id, '') FROM aliases WHERE session_id = ?1`, true, false},
	// pm_ref is "KEY/id", so addressing by the bare id is a suffix match.
	// substr with a negative offset counts from the end; LIKE is avoided
	// because the reference itself could contain % or _.
	{"pm_ref", `SELECT a.alias, COALESCE(a.session_id, '')
	              FROM aliases a JOIN sessions s ON s.session_id = a.session_id
	             WHERE s.pm_ref = ?1 OR substr(s.pm_ref, -(length(?1) + 1)) = '/' || ?1`, true, false},
	{"live substring", substringQuery, false, true},
	{"substring", substringQuery, false, false},
}

// substringQuery uses instr rather than LIKE, for the same wildcard reason.
const substringQuery = `SELECT alias, COALESCE(session_id, '') FROM aliases WHERE instr(alias, ?1) > 0`

// ResolveTarget maps a sender-supplied reference onto an alias.
//
// A tier that matches several aliases fails rather than falling through to the
// next one: several matches means the reference is genuinely ambiguous at that
// level of precision, and continuing would answer a less precise question. That
// is also why the live substring tier does not fall through when it finds
// several — names that live sessions answer to are the ones a person is
// choosing between, and widening the search would only add names to the list
// that nobody is waiting behind.
//
// staleAfter controls recent unknown sessions; positive runtime evidence can
// keep an older session competing for a short reference. It is passed in rather
// than read from a package constant so that this matches ClaimAlias,
// OrphanAliases and Roster, which take the same threshold from their caller.
func ResolveTarget(ctx context.Context, st *store.Store, ref string, staleAfter time.Duration, probe presence.Probe) (Target, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Target{}, errors.New("empty target reference")
	}

	for _, tier := range targetTiers {
		found, err := matchTargets(ctx, st, tier.query, ref)
		if err == nil && tier.livesOnly {
			found, err = visibleTargets(ctx, st, found, staleAfter, probe)
		}
		if err != nil {
			return Target{}, fmt.Errorf("resolve target by %s: %w", tier.name, err)
		}
		switch {
		case len(found) == 0:
			continue
		case len(found) == 1:
			return found[0], nil
		case tier.namesASession && oneSession(found):
			return primaryTarget(ctx, st, ref, found[0].SessionID)
		default:
			names := make([]string, len(found))
			for i, t := range found {
				names[i] = t.Alias
			}
			return Target{}, &AmbiguousError{Ref: ref, Candidates: names}
		}
	}
	return Target{}, fmt.Errorf("%w: %q", ErrNoTarget, ref)
}

// exactAliasQuery is the first tier: a reference that is an alias's own name.
const exactAliasQuery = `SELECT alias, COALESCE(session_id, '') FROM aliases WHERE alias = ?1`

// ResolveExact resolves a reference by its exact alias spelling and nothing
// else. It is what a legacy alias containing '@' gets: through the wider tiers
// such a name could match a different one.
func ResolveExact(ctx context.Context, st *store.Store, alias string) (Target, error) {
	found, err := matchTargets(ctx, st, exactAliasQuery, alias)
	if err != nil {
		return Target{}, fmt.Errorf("resolve target by alias: %w", err)
	}
	if len(found) == 0 {
		return Target{}, fmt.Errorf("%w: %q", ErrNoTarget, alias)
	}
	return found[0], nil
}

// visibleTargets keeps the targets whose session the default roster would show.
// Only a session that has gone quiet is observed: a recent one is shown
// whatever the observation says, and observing can wait on a daemon.
func visibleTargets(ctx context.Context, st *store.Store, found []Target, staleAfter time.Duration, probe presence.Probe) ([]Target, error) {
	var visible []Target
	now := st.Now() // once: a slow probe must not age the candidates after it
	for _, t := range found {
		s, ok, err := readSession(ctx, st, t.SessionID)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		state := presence.Classify(s, presence.Evidence{}, now, staleAfter)
		if !state.Recent {
			state = presence.Classify(s, probe(ctx, s), now, staleAfter)
		}
		if state.Visible() {
			visible = append(visible, t)
		}
	}
	return visible, nil
}

// oneSession reports whether every match belongs to the same, known session.
//
// The empty check is what keeps orphans out of it: an alias whose holder is
// gone carries no session, and two of those are genuinely different inboxes
// even though their session ids compare equal.
func oneSession(found []Target) bool {
	if found[0].SessionID == "" {
		return false
	}
	for _, t := range found[1:] {
		if t.SessionID != found[0].SessionID {
			return false
		}
	}
	return true
}

// primaryTarget resolves a session to the one name it is known by, so that a
// message addressed to the session is addressed to the same inbox a person
// would name.
func primaryTarget(ctx context.Context, st *store.Store, ref, session string) (Target, error) {
	alias, err := PrimaryAlias(ctx, st, session)
	if err != nil {
		return Target{}, err
	}
	if alias == "" {
		return Target{}, fmt.Errorf("%w: %q", ErrNoTarget, ref)
	}
	return Target{Alias: alias, SessionID: session}, nil
}

// matchTargets runs one address tier's query.
func matchTargets(ctx context.Context, st *store.Store, query string, args ...any) ([]Target, error) {
	rows, err := st.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var found []Target
	for rows.Next() {
		var t Target
		if err := rows.Scan(&t.Alias, &t.SessionID); err != nil {
			return nil, err
		}
		found = append(found, t)
	}
	return found, rows.Err()
}

// SetAlias points alias at session, creating it in that session's workspace.
//
// It refuses to move an alias another session holds; ClaimAlias checks runtime
// evidence and a recorded snapshot before a takeover. Re-running it for the
// alias's own session is a no-op that succeeds.
//
// Reports false when the alias belongs to someone else or when session does not
// exist — in both cases nothing was written.
//
// The timestamp is not simply the clock. A session is named automatically when
// it first runs a hook, and the label rule picks a session's most recent name,
// so a name set here has to outrank the one already there. The clock alone
// cannot promise that: it has millisecond resolution, and under a test clock
// that is not advanced the two writes land on the same value, at which point
// the tie-break falls to alphabetical order and the automatic name wins. Taking
// the maximum of the clock and one past the session's newest name makes the
// rule hold regardless of how coarse or frozen the clock is.
//
// The subquery correlates on s.session_id, the row the SELECT is building from;
// excluded.session_id is not available there. The ON CONFLICT predicate is what
// keeps this from moving an alias another session holds, and must survive any
// change to the value above it.
//
// A name containing '@' is refused: name@peer is how a sender addresses a
// session in another store, and a local alias spelled the same way would make
// that address mean two things. Aliases created before this rule keep working —
// ClaimAlias still takes them over — but no new one can be made.
//
// So is a name that could break the line it is printed on: aliases stand in
// lines pager writes itself, next to text it marks as someone else's.
func SetAlias(ctx context.Context, st *store.Store, alias, session string) (bool, error) {
	alias = strings.TrimSpace(alias)
	if strings.Contains(alias, "@") {
		return false, fmt.Errorf("%w: %q", ErrAliasHasAt, alias)
	}
	if strings.ContainsFunc(alias, display.ReshapesLine) {
		return false, fmt.Errorf("%w: %q", ErrAliasUnprintable, alias)
	}
	res, err := st.Exec(ctx, `
		INSERT INTO aliases(alias, session_id, root, tool, updated_at)
		SELECT ?, s.session_id, s.root, s.tool,
		       max(?, COALESCE((SELECT max(a.updated_at) FROM aliases a
		                         WHERE a.session_id = s.session_id), 0) + 1)
		  FROM sessions s WHERE s.session_id = ?
		ON CONFLICT(alias) DO UPDATE SET updated_at = excluded.updated_at
		 WHERE aliases.session_id = excluded.session_id`,
		alias, st.Now(), session)
	if err != nil {
		return false, fmt.Errorf("set alias: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("set alias: %w", err)
	}
	return n > 0, nil
}

// ClaimOptions adjusts what ClaimAlias accepts.
type ClaimOptions struct {
	// AllowUnknown permits a deliberate takeover of a stale unknown holder. A
	// positive runtime observation or a recent hook cannot be overridden.
	AllowUnknown bool
}

// ClaimAlias probes the incumbent, then compares its recorded snapshot in the
// UPDATE. Runtime observations are not atomic with SQLite, but a hook refresh,
// host rebind or lease transfer recorded during the probe refuses the claim.
func ClaimAlias(ctx context.Context, st *store.Store, alias, newSession string, staleAfter time.Duration, probe presence.Probe, opts ClaimOptions) (bool, error) {
	var holder, id, tool, root, hostClient sql.NullString
	var heartbeat, pid, start sql.NullInt64
	var generation int64
	err := st.QueryRowContext(ctx, `
  SELECT a.session_id,a.lease_generation,s.session_id,s.tool,s.root,
         s.heartbeat_at,s.host_client,s.host_pid,s.host_start
    FROM aliases a LEFT JOIN sessions s ON s.session_id=a.session_id WHERE a.alias=?`, strings.TrimSpace(alias)).Scan(
		&holder, &generation, &id, &tool, &root, &heartbeat, &hostClient, &pid, &start)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read claim holder: %w", err)
	}
	if id.Valid {
		session := presence.Session{ID: id.String, Tool: tool.String, Heartbeat: heartbeat.Int64, HostPID: int(pid.Int64), HostStart: start.Int64}
		state := presence.Classify(session, probe(ctx, session), st.Now(), staleAfter)
		if !state.Gone && !(opts.AllowUnknown && !state.Recent && !state.Available) {
			return false, nil
		}
	}
	res, err := st.Exec(ctx, `
  UPDATE aliases
     SET session_id=?1,lease_generation=lease_generation+1,
         updated_at=max(?2,COALESCE((SELECT max(a.updated_at) FROM aliases a WHERE a.session_id=?1),0)+1)
   WHERE alias=?3 AND session_id IS ?4 AND lease_generation=?5
     AND EXISTS (SELECT 1 FROM sessions n WHERE n.session_id=?1
                 AND n.root=aliases.root AND n.tool=aliases.tool AND n.heartbeat_at>=?6)
     AND ((?7 IS NULL AND NOT EXISTS (SELECT 1 FROM sessions o WHERE o.session_id=aliases.session_id))
          OR EXISTS (SELECT 1 FROM sessions o WHERE o.session_id=?7 AND o.session_id=aliases.session_id
                      AND o.heartbeat_at IS ?8 AND o.host_client IS ?9
                      AND o.host_pid IS ?10 AND o.host_start IS ?11
                      AND o.tool IS ?12 AND o.root IS ?13))`,
		newSession, st.Now(), strings.TrimSpace(alias), holder, generation, st.Now()-staleAfter.Milliseconds(),
		id, heartbeat, hostClient, pid, start, tool, root)
	if err != nil {
		return false, fmt.Errorf("claim alias: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("claim alias: %w", err)
	}
	return n > 0, nil
}

// PrimaryAliasOrder ranks the names a session holds: the most recently set one
// is the one it is known by.
//
// That rule is what lets an automatic name be a plain alias row. A session is
// named when it first runs a hook, and any name a person sets afterwards is
// newer, so it wins without the schema having to record which name was chosen
// by whom. SetAlias and ClaimAlias therefore guarantee a strictly increasing
// timestamp rather than merely writing the clock — see their statements.
//
// It is exported for statements elsewhere that name a session from inside a
// larger query.
const PrimaryAliasOrder = "ORDER BY updated_at DESC, alias"

// PrimaryAlias returns the alias a session is best known by, or "" when it has
// none.
func PrimaryAlias(ctx context.Context, q store.Querier, session string) (string, error) {
	var alias string
	err := q.QueryRowContext(ctx,
		"SELECT alias FROM aliases WHERE session_id = ? "+PrimaryAliasOrder+" LIMIT 1", session).Scan(&alias)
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
func LiveNames(ctx context.Context, q store.Querier, since int64, limit int) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT name FROM (
		  SELECT (SELECT a.alias FROM aliases a
		           WHERE a.session_id = s.session_id AND instr(a.alias, '@') = 0
		           `+PrimaryAliasOrder+` LIMIT 1) AS name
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
