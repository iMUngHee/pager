# Architecture

How pager is put together and why. What it promises its users is in
[README.md](README.md) and [docs/](docs/reference.md); the rules for changing it
are in [CONVENTIONS.md](CONVENTIONS.md).

pager has no server. Every command, hook and MCP call is a short process, or one
MCP process per session, that opens the same SQLite file, does its work and lets
go. Different versions of the binary can have that file open at once.

## Components

| Package | Owns |
| --- | --- |
| `cmd/pager` | The CLI: arguments, exit codes, what a terminal or `--json` prints. `main.go` lists the commands; each group has its own file |
| `internal/hookio` | The hook contract: JSON in, one JSON object out, silence on failure. The only automatic delivery path |
| `internal/mcpsrv` | The MCP tools and the caller identity they accept |
| `internal/dispatch` | One send from start to finish: resolve, store, look at who is there, poke |
| `internal/relay` | Mail between two stores as lines of JSON: `Out`, `In`, `Ack`, `Wait`, and the `--force` cancellations |
| `internal/approval` | What a person signs to approve something, and the key file that says whose signature counts. It reads no database |
| `internal/deliver` | Messages: the only insert, what an answer is worth as an approval, causal depth, the delivery lease, what reading records, waiting for new mail, the loop breaker |
| `internal/registry` | Who is on this machine: aliases, resolving a target to one, the roster, stranded names |
| `internal/peers` | The other stores mail is relayed with, their links and their sequence numbers |
| `internal/presence` | What a recorded session's hook age and runtime say about it. It reads no database |
| `internal/sessionref` | Which session a caller is: host process detection and the order of the tiers |
| `internal/wake` | Poking a session through its host. It reads no database |
| `internal/codex` | Talking to the user's Codex installation: the wake queue and the managed daemon |
| `internal/store` | The file: connections, transactions, schema, session records, prune and archive |
| `internal/display` | Making text from another session safe to print, and shared wording |
| `internal/clock`, `internal/version` | The time source; the release name |

`internal/policy` is tests only: it reads the source and enforces what this
document and the conventions say. `internal/approval/approvaltest`,
`internal/codex/codextest` and `internal/store/storetest` support the tests of other packages.

### Rows

A table has one package that decides what its rows mean, and the exceptions are
these.

| Rows | Decided by | Also written by |
| --- | --- | --- |
| `messages` | `deliver` | `peers` renumbers `dst_*` when a link is replaced; `relay` records `relayed_at`, `relay_result` and, on an answer it sent, the peer's `approval`; `store` prunes |
| `sessions` | `store` (`RecordSession`) | `deliver` moves the causal epoch; `registry` spends the orphan hint |
| `aliases` | `registry` | `store` keeps a live session's aliases fresh in `RecordSession` |
| `peers`, `store_identity` | `peers` | the first migration that has them creates the identity |
| `peer_links` | `relay`, which advances the received mark with the import | |
| `loop_guard` | `deliver` | `store` prunes |
| `meta` | `store` | |

## Layers and dependencies

From the bottom: base, store, host, domain, flow, entry. A layer uses the ones
below it. Store and host do not know each other: store is about the file, host
is about the programs around it. Domain decides from rows, so it never pokes or
starts anything; the one thing it may ask of a host is whether a session is
alive, through a `presence.Probe` its caller hands it. Flow is where the two
halves meet.

The allowed edges, with the few inside a layer, are the `layers` table in
[internal/policy/policy_test.go](internal/policy/policy_test.go). That table is
the policy; this section only explains it. The same file lists the packages that
may import SQL, sockets, HTTP or `os/exec`.

## Boundaries

**Text from another session.** Bodies, labels, aliases and purposes were written
by someone else's agent and end up beside text pager writes. They are stored as
they came and made safe where they are shown, by `display.Line`, `Label`, `Clip`
and `BodyLines`, so a row older than a rule is covered too. A new place that
prints stored text goes through one of them.

**Who is calling.** `sessionref.Resolver` answers for the CLI. MCP takes the
session from the call's `_meta.threadId` when Codex supplies it and requires a
hook to have recorded it recently (`registry.FreshCodex`); there is no tool
argument for it. No identity means the send is refused.
[docs/session-binding.md](docs/session-binding.md) is the contract.

**Whether the person said it.** Every session runs as the same user, so nothing in
the store proves who wrote a row, and a sender can run pager where `/etc` is its own
(a mount namespace needs no privileges). So `deliver` judges a signed answer twice.
On arrival, `receive` decides what only that moment can: in time, first, for the
session that asked. When shown, in the process of the session that asked,
`Answer.Verdict` checks the signature against the root-owned key file, and only that
can say approved. The stored verdict is unexported, so other packages cannot show it by
mistake. What it does not cover is in
[docs/reference.md](docs/reference.md#signed-approvals).

**Lines from another store.** `relay.lineReader` bounds a line and `importOne`
validates it before anything is stored. Import, the received mark and a
rejection's record commit together, which is what makes a repeated line a
duplicate. The wire contract is in
[docs/reference.md](docs/reference.md#relaying-between-stores).

**Hosts.** `wake` checks with the kernel that the endpoint belongs to the
recorded process before it writes to a Claude inbox, where the system can say.
`codex` serialises pager's queue edits with a lock file of its own in the Codex
home and never opens Codex's database.

**The file.** The store directory is 0700 and the database 0600. Nothing in
pager listens on or connects to a network address; the sockets are local.

### Resources

| Resource | Taken by | Released or bounded by |
| --- | --- | --- |
| Write lock | `Store.WriteTx`, `Store.Exec`, a migration | The end of the call; no host is asked while it is held |
| Delivery lease | `deliver.Claim` | `ConfirmDelivery` with its token, or expiry, after which the mail is offered again |
| Prune gate | `Store.PruneOpportunistic`, `PruneNow` | Its token, or a 10-minute lease |
| Codex queue lock | `codex.withQueue` | The end of the conversation; a dead process releases it |
| Codex daemon connection | `codex.dialDaemon` | Its caller, on return; the daemon itself is never started or stopped |
| `codex app-server` child | `codex.withAppServer` | Killed and waited for before the call returns. Behind npm's wrapper it is told to exit by closing its stdin, and waited for up to `exitGrace` |
| Hook run, poke | `hookio.Deadline`, `wake.Deadline` | 5 seconds each |

## Extension paths

**A command.** A `func(args []string) error` in the `cmd/pager` file of its group
and its line in the `commands` table, calling a domain or flow function that
returns values. `inbox` over `deliver.Inboxes` is a small one. Rules a second
front end would need do not belong in the command.

**An MCP tool.** Register it in `mcpsrv.register`; take the caller from
`Server.session`.

**A column.** Append a migration in `internal/store/schema.go` and its digest in
`TestMigrationsAreAppendOnly`. If messages carry it, extend the `message` struct
in `internal/deliver/message.go`, the archive's `Record` and, when it crosses
stores, the relay record.

**A question about the database.** A function taking `store.Querier` in the
package that decides those rows. It then works inside a transaction too:
`registry.ToolOf` and `store.ID` are used both ways.

**A host to wake.** Implement `waker` in `internal/wake` and add it to
`adapters`. Its conversation with the host lives beside it, or in its own host
package once something else needs it too, as with `internal/codex`.

**A package.** Place it in the `layers` table and in Components above.

## Decisions

- **Mail is stored before anyone is told.** A poke or a lookup that fails
  afterwards is reported beside the message id, never as a failed send, because
  a retry would send it twice (`dispatch.Send`).
- **A hook prints, then confirms.** Dying in between repeats a message; the
  other order would lose it (`hookio.Run`).
- **Hooks fail open, everything else fails closed.** A hook that breaks a
  session is worse than late mail; a send from an unknown caller is worse than
  no send.
- **The schema only grows.** An MCP server started before an upgrade keeps
  running its old statements on the migrated file. A binary refuses to open a
  store newer than itself.
- **An open that has nothing to migrate takes no write lock.** Every hook opens the
  store, and used to queue behind whichever session was writing (`store.migrate`).
- **The Codex daemon is asked late, and not for long.** One that hangs costs its
  caller the whole time limit, so a send asks only for a name fragment that
  matches a session gone quiet, and a hook asks nothing once the orphan hint is
  spent. The limit is 250 ms; a daemon with two loaded threads answered 200
  requests in at most 1.6 ms (`codex.observeTimeout`).
- **A read that takes several queries uses `Store.ReadTx`.** It sees one state of
  the store, as under the write lock, without waiting for whoever holds it. It
  hands out a `Querier`, so nothing can be written through it.
- **Every candidate is judged at one time.** `ResolveTarget`, `Roster` and
  `OrphanAliases` read the clock once, so two sessions with the same heartbeat
  cannot fall on different sides of the staleness limit.
- **The person's keys are in a file, not in the store.** The store is writable by
  every session the approval protects against. The path is a constant for the same
  reason, and `pager approval` shows the file and never writes it.
- **The first decision is written on the question.** Answers are pruned 30 days after
  they were read, and an unread question stays longer; an index over the answers would
  let it be decided again (`deliver.receive`).
- **Lookups live with their rows, not in one data layer.** The correctness of
  delivery is in exact SQL conditions, and a repository layer would separate
  them from the rule each enforces.
- **Queue edits hold their lock through the conversation.** Two pagers that both
  saw no poke would both add one (`codex.EnqueueOnce`).
- **Queue edits go to the Codex daemon first.** The daemon runs the thread, so it
  starts a turn at once for a poke it queued itself, and finds one that another
  process queued only when it next looks. Measured on Linux with Codex 0.180.0
  and an idle loaded thread, three sends each: about 9.7 s from send to model
  request through a `codex app-server` child, about 18 ms through the daemon. The
  child remains for when no daemon lists the queue within 250 ms. After the first
  change has begun nothing is sent again elsewhere, because a change whose answer
  was lost may have been made (`codex.onDaemon`).

## Debt

- `RecordSession` and `SessionByHost` are session rules living in `store`. They
  stay because `registry` would gain nothing but the move, and most tests set
  themselves up through them.
- `store` renews aliases in `RecordSession`, so two packages know what an alias
  heartbeat means.

## Open decisions

None at the moment.
