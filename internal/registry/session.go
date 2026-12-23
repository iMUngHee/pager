package registry

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/sessionref"
	"github.com/iMUngHee/pager/internal/store"
)

// SenderLabel is how a sender is shown to its recipient.
//
// An alias when it has one, its session id otherwise, and "human" only when
// there is no session at all. Falling back to "human" for a session that simply
// has no alias would be a lie the recipient acts on: --human is a meaningful
// claim in this system, and an agent's message must never wear it.
func SenderLabel(ctx context.Context, q store.Querier, session string) (string, error) {
	if session == "" {
		return "human", nil
	}
	alias, err := PrimaryAlias(ctx, q, session)
	if err != nil {
		return "", err
	}
	if alias != "" {
		return alias, nil
	}
	return session, nil
}

// ToolOf is the host a session runs under ("claude", "codex"), ToolHuman for a
// person's inbox, or "" for no session or one the store has never seen.
//
// It reads the stored row. A hook whose own host detection just failed carries
// an empty tool while the row still holds what an earlier one recorded.
func ToolOf(ctx context.Context, q store.Querier, session string) (string, error) {
	if session == "" {
		return "", nil
	}
	var tool string
	err := q.QueryRowContext(ctx, "SELECT tool FROM sessions WHERE session_id = ?", session).Scan(&tool)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read tool of session %s: %w", session, err)
	}
	return tool, nil
}

// FreshCodex reports whether a hook has recorded this Codex thread within
// staleAfter. The id comes from the client, so it counts only once one has.
func FreshCodex(ctx context.Context, st *store.Store, thread string, staleAfter time.Duration) (bool, error) {
	s, ok, err := readSession(ctx, st, thread)
	return ok && s.Tool == sessionref.Codex && s.Heartbeat >= st.Now()-staleAfter.Milliseconds(), err
}

// readSession reads what presence judges a session by. A session the store has
// never seen is not an error; ok is false.
func readSession(ctx context.Context, q store.Querier, session string) (s presence.Session, ok bool, err error) {
	if session == "" {
		return presence.Session{}, false, nil
	}
	err = q.QueryRowContext(ctx, `
		SELECT session_id, tool, heartbeat_at, COALESCE(host_pid, 0), COALESCE(host_start, 0)
		  FROM sessions WHERE session_id = ?`, session).Scan(&s.ID, &s.Tool, &s.Heartbeat, &s.HostPID, &s.HostStart)
	if errors.Is(err, sql.ErrNoRows) {
		return presence.Session{}, false, nil
	}
	if err != nil {
		return presence.Session{}, false, fmt.Errorf("read session %s: %w", session, err)
	}
	return s, true, nil
}
