package store

import (
	"context"
	"fmt"
)

// startupKey names a session's row in meta. The key alone is the record.
func startupKey(session string) string { return "startup:" + session }

// GrantStartupCredit records that session's startup hook delivered mail the
// model has not seen yet. A session holds one such credit at most.
//
// It is a row rather than a file beside the database because one hook alone may
// take it: how renames and removals of one path that run together turn out
// differs between systems, and a statement's row count does not.
func (s *Store) GrantStartupCredit(ctx context.Context, session string) error {
	if _, err := s.Exec(ctx, "INSERT INTO meta(key) VALUES (?) ON CONFLICT(key) DO NOTHING", startupKey(session)); err != nil {
		return fmt.Errorf("record startup delivery: %w", err)
	}
	return nil
}

// TakeStartupCredit consumes session's credit and reports whether this call got
// it. Almost every prompt finds none, so that is settled by a read, which waits
// for no writer; the DELETE decides between calls that both saw it.
func (s *Store) TakeStartupCredit(ctx context.Context, session string) (bool, error) {
	var held bool
	if err := s.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM meta WHERE key = ?)", startupKey(session)).Scan(&held); err != nil {
		return false, fmt.Errorf("read startup delivery: %w", err)
	}
	if !held {
		return false, nil
	}
	res, err := s.Exec(ctx, "DELETE FROM meta WHERE key = ?", startupKey(session))
	if err != nil {
		return false, fmt.Errorf("take startup delivery: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("take startup delivery: %w", err)
	}
	return n == 1, nil
}
