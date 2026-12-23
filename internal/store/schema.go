package store

import (
	"context"
	"database/sql"
	"fmt"
)

// migrations[i] brings a database at version i to version i+1, so a database at
// any version between 0 and schemaVersion is brought current by replaying the
// tail of this array.
//
// It is a replay log, not a picture of the current schema. Every entry is
// frozen once it ships: a fresh database runs all of them in order, so a column
// added to ddl AND to a later ALTER collides on the fresh path, while one added
// to ddl alone leaves every already-created database behind — and the resulting
// "no such column" is swallowed in a hook. Changes are appended, never edited.
// TestMigrationsAreAppendOnly is what says so when someone tries.
//
// A migration that has to rebuild a table cannot be written naively here.
// PRAGMA foreign_keys = OFF is a silent no-op inside the transaction migrate
// holds, and ALTER TABLE ... RENAME with enforcement on rewrites the
// REFERENCES messages(id) clauses the comment on ddl calls load-bearing.
var migrations = [...]string{
	ddl, // 0 -> 1
	`ALTER TABLE messages ADD COLUMN listed_at INTEGER`, // 1 -> 2
	`ALTER TABLE sessions ADD COLUMN purpose TEXT`,      // 2 -> 3
	relayDDL, // 3 -> 4
	`ALTER TABLE messages ADD COLUMN task TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN event_kind TEXT NOT NULL DEFAULT 'update';
ALTER TABLE messages ADD COLUMN activity TEXT NOT NULL DEFAULT 'unknown';
ALTER TABLE messages ADD COLUMN progress TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN event_id TEXT;
ALTER TABLE messages ADD COLUMN recipient_session TEXT;
ALTER TABLE messages ADD COLUMN wake_note TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX messages_event ON messages(COALESCE(sender_session, ''), alias, task, event_id)
  WHERE event_id IS NOT NULL AND src_peer IS NULL;
CREATE INDEX messages_exchange ON messages(sender_session, recipient_session, task, id);
CREATE TABLE loop_guard (
  a TEXT NOT NULL, b TEXT NOT NULL, task TEXT NOT NULL,
  fingerprint TEXT NOT NULL, unchanged_since INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY(a, b, task)
);
CREATE INDEX loop_guard_updated ON loop_guard(updated_at);`, // 4 -> 5
	`ALTER TABLE messages ADD COLUMN automation TEXT NOT NULL DEFAULT '';
DROP INDEX messages_event;
CREATE UNIQUE INDEX messages_event ON messages(automation, COALESCE(sender_session, ''), alias, task, event_id)
  WHERE event_id IS NOT NULL AND src_peer IS NULL;`, // 5 -> 6
	`ALTER TABLE peers ADD COLUMN max_v INTEGER NOT NULL DEFAULT 0 CHECK (max_v >= 0)`, // 6 -> 7
	// decided_by names an answer without a foreign key: a decided question keeps
	// saying so after prune has taken the answer away.
	`ALTER TABLE messages ADD COLUMN approval_wanted INTEGER NOT NULL DEFAULT 0;
ALTER TABLE messages ADD COLUMN reply_store TEXT;
ALTER TABLE messages ADD COLUMN reply_id INTEGER;
ALTER TABLE messages ADD COLUMN decision TEXT;
ALTER TABLE messages ADD COLUMN signed_at INTEGER;
ALTER TABLE messages ADD COLUMN signature BLOB;
ALTER TABLE messages ADD COLUMN approval TEXT;
ALTER TABLE messages ADD COLUMN approval_note TEXT;
ALTER TABLE messages ADD COLUMN decided_by INTEGER;`, // 7 -> 8
}

// schemaVersion is the user_version this binary expects. len of an array is a
// compile-time constant, so this cannot drift from the log above — and a
// refactor to a slice breaks the build rather than the invariant.
const schemaVersion = len(migrations)

// ddl creates the v1 schema, and is frozen at that: see migrations. Table order
// matters: a foreign key must name a table that already exists, so messages
// (self-referential only) comes first, then sessions (→ messages), then
// aliases (→ sessions).
//
// The two foreign keys are not decoration — prune is required to skip rows that
// are still referenced, and foreign_keys=ON is what makes a mistake there fail
// loudly instead of silently corrupting a causal chain.
const ddl = `
CREATE TABLE messages (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  alias            TEXT    NOT NULL,           -- addressee at send time
  sender_session   TEXT,                       -- NULL for a --human send
  sender_label     TEXT    NOT NULL DEFAULT '',
  body             TEXT    NOT NULL,
  hop              INTEGER NOT NULL,           -- immutable causal depth, fixed at INSERT
  origin           TEXT    NOT NULL CHECK (origin IN ('human','caused')),
  cause_id         INTEGER REFERENCES messages(id),
  created_at       INTEGER NOT NULL,
  claim_token      TEXT,
  claim_epoch      INTEGER,                    -- recipient causal_epoch at claim time
  claimed_at       INTEGER,
  claim_expires_at INTEGER,
  delivery_seq     INTEGER,                    -- per-session arrival order, not depth
  delivered_at     INTEGER,
  CHECK ((origin = 'human') = (cause_id IS NULL))
);

CREATE INDEX messages_pending  ON messages(alias, delivered_at);
CREATE INDEX messages_lease    ON messages(claim_expires_at) WHERE delivered_at IS NULL;
CREATE INDEX messages_created  ON messages(created_at);
CREATE INDEX messages_cause    ON messages(cause_id) WHERE cause_id IS NOT NULL;

CREATE TABLE sessions (
  session_id       TEXT PRIMARY KEY,
  tool             TEXT    NOT NULL,           -- 'claude' | 'codex'
  root             TEXT    NOT NULL,           -- workspace; alias isolation axis with tool
  pm_ref           TEXT,                       -- optional KEY/id convenience
  heartbeat_at     INTEGER NOT NULL,           -- refreshed by every hook invocation
  causal_epoch     INTEGER NOT NULL DEFAULT 0, -- +1 on each verified user prompt
  seq_cursor       INTEGER NOT NULL DEFAULT 0, -- delivery_seq allocator
  last_inbound_id  INTEGER REFERENCES messages(id),
  last_inbound_seq INTEGER NOT NULL DEFAULT 0,
  claim_hint_at    INTEGER,                    -- orphan-alias hint, once per session
  host_client      TEXT,                       -- host identity: see docs/session-binding.md
  host_pid         INTEGER,
  host_start       INTEGER
);

-- The session-binding contract states that at most one row may hold a given
-- host key. Enforce it in the schema rather than trusting the hook's transfer
-- UPDATE: if that invariant ever broke, priority-3 resolution would silently
-- attribute a send to an arbitrary one of the matching sessions.
CREATE UNIQUE INDEX sessions_host_key
  ON sessions(host_client, host_pid, host_start)
  WHERE host_pid IS NOT NULL;

CREATE INDEX sessions_workspace ON sessions(root, tool);

CREATE TABLE aliases (
  alias            TEXT PRIMARY KEY,
  session_id       TEXT REFERENCES sessions(session_id),
  root             TEXT    NOT NULL,
  tool             TEXT    NOT NULL,
  lease_generation INTEGER NOT NULL DEFAULT 0, -- +1 on every successful claim
  updated_at       INTEGER NOT NULL
);

CREATE INDEX aliases_workspace ON aliases(root, tool);
CREATE INDEX aliases_session   ON aliases(session_id);

-- Single-row-per-key coordination table. The 'prune' row carries the gate that
-- keeps concurrent hooks from each deleting a batch.
CREATE TABLE meta (
  key              TEXT PRIMARY KEY,
  lease_token      TEXT,
  prune_started_at INTEGER,
  prune_done_at    INTEGER
);

INSERT INTO meta(key) VALUES ('prune');
`

// relayDDL adds what relaying between stores needs, and is frozen like every
// other entry.
//
// Everything is additive so that no existing row can make it fail: a rebuild of
// messages would have to change two CHECK constraints, which is exactly the
// migration the comment on migrations warns about. So a relayed message keeps
// origin='human' with cause_id NULL — origin means "has no local cause row" —
// and its provenance lives in the src_* columns beside it.
//
// The src_* columns describe a message that arrived from another store, keyed
// by the store and id it was ORIGINALLY written under; the dst_* columns
// describe one waiting to leave. peers holds the stores this one relays with,
// each with the sequence allocator of its current outbound link, and
// peer_links holds the high-water mark of every inbound link — a link is the
// pair of stores plus the link_id minted when the pairing was (re)made.
// store_identity is this database's own random id, which is what a peer
// enrols.
const relayDDL = `
ALTER TABLE messages ADD COLUMN src_peer     TEXT;
ALTER TABLE messages ADD COLUMN src_store    TEXT;
ALTER TABLE messages ADD COLUMN src_id       INTEGER;
ALTER TABLE messages ADD COLUMN src_from     TEXT;
ALTER TABLE messages ADD COLUMN dst_peer     TEXT;
ALTER TABLE messages ADD COLUMN dst_link     TEXT;
ALTER TABLE messages ADD COLUMN dst_seq      INTEGER;
ALTER TABLE messages ADD COLUMN relayed_at   INTEGER;
ALTER TABLE messages ADD COLUMN relay_result TEXT;

CREATE UNIQUE INDEX messages_src ON messages(src_store, src_id) WHERE src_store IS NOT NULL;
CREATE INDEX messages_outbound ON messages(dst_peer, dst_seq) WHERE dst_peer IS NOT NULL AND relayed_at IS NULL;

CREATE TABLE peers (
  name     TEXT PRIMARY KEY,
  store_id TEXT    NOT NULL,
  link_id  TEXT    NOT NULL,
  out_seq  INTEGER NOT NULL DEFAULT 0,
  added_at INTEGER NOT NULL
);

CREATE TABLE peer_links (
  link_id   TEXT PRIMARY KEY,
  peer      TEXT    NOT NULL,
  src_store TEXT    NOT NULL,
  dst_store TEXT    NOT NULL,
  in_seq    INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE store_identity (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  id        TEXT NOT NULL
);

INSERT INTO store_identity(singleton, id) VALUES (1, lower(hex(randomblob(16))));
`

// migrate brings an open database up to schemaVersion.
//
// The transaction is driven with explicit statements on a dedicated connection
// rather than through database/sql's Begin, because database/sql offers no way
// to ask for EXCLUSIVE and issuing BEGIN inside an already-begun Tx is an
// error.
//
// EXCLUSIVE is what makes concurrent first-run processes safe: the loser blocks
// on the write lock until the winner commits, then reads the already-bumped
// user_version and does nothing.
//
// The read before the lock decides only one thing: a database already at
// schemaVersion has nothing to replay. The version is bumped by the commit that
// makes the schema match it and is never lowered, so that answer cannot go
// stale. Any other version is read again under the lock, because two processes
// can both see 0.
//
// An older binary can pass this check just before a newer one commits its
// migration, and then works on the newer schema. An MCP server that was already
// running when the newer binary arrived is in the same position, so migrations
// have to stay additive for the previous release's statements to keep working.
//
// Without the early return every command and every hook would
// queue behind whichever session is writing, just to learn there is no work.
func migrate(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migration conn: %w", err)
	}
	defer conn.Close() //nolint:errcheck // returning the conn to the pool

	version, err := readUserVersion(ctx, conn)
	if err != nil {
		return err
	}
	if version == schemaVersion {
		return nil
	}

	if _, err := conn.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		return fmt.Errorf("acquire exclusive: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			rollbackTx(ctx, conn)
		}
	}()

	if version, err = readUserVersion(ctx, conn); err != nil {
		return err
	}
	// Out of range is refused rather than replayed. Above schemaVersion a
	// downgrade cannot know what changed; below zero there is no such version at
	// all, and user_version is a signed field an outside writer can set, so this
	// bound is what keeps a corrupt header out of migrations[-1] — a panic in a
	// hook exits non-zero with a stack trace on a session's stderr.
	if version < 0 || version > schemaVersion {
		return fmt.Errorf("database schema version %d is not in the range this binary supports (0..%d)", version, schemaVersion)
	}
	if err := applyMigrations(ctx, conn, version, migrations[:]); err != nil {
		return err
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit migration: %w", err)
	}
	committed = true
	return nil
}

func readUserVersion(ctx context.Context, conn *sql.Conn) (int, error) {
	var version int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("read user_version: %w", err)
	}
	return version, nil
}

// applyMigrations replays list from the version a database is already at, then
// records the version it reached.
//
// Both halves run inside the caller's transaction, which is what makes the pair
// all-or-nothing. Recording a version whose statements did not all succeed is
// the one outcome nothing recovers from on its own: the next open would skip
// the entries it believes already ran. It is a separate function so a test can
// hand it a failing entry and check exactly that — see
// TestAFailedMigrationLeavesTheVersionAlone.
func applyMigrations(ctx context.Context, conn *sql.Conn, from int, list []string) error {
	if from == len(list) {
		return nil // already current — another process won the race
	}
	for v := from; v < len(list); v++ {
		if _, err := conn.ExecContext(ctx, list[v]); err != nil {
			return fmt.Errorf("migrate %d -> %d: %w", v, v+1, err)
		}
	}
	// PRAGMA takes no bound parameters, hence the format; the operand is a
	// length, so there is nothing to inject.
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(list))); err != nil {
		return fmt.Errorf("set user_version: %w", err)
	}
	return nil
}
