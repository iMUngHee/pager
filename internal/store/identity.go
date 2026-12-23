package store

import (
	"context"
	"fmt"
)

// ID returns this database's own store id: the random value a peer enrols so
// that a relay landing on a different database is refused rather than
// delivered. It is created by the migration that introduced relaying, so every
// opened store has exactly one. Inside WriteTx, pass the transaction's
// connection, so the id is not one another connection is about to replace.
func ID(ctx context.Context, q Querier) (string, error) {
	var id string
	if err := q.QueryRowContext(ctx, "SELECT id FROM store_identity WHERE singleton = 1").Scan(&id); err != nil {
		return "", fmt.Errorf("read store id: %w", err)
	}
	return id, nil
}
