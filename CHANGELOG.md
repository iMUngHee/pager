# Changelog

Every release has an entry here, newest first, written in the commit that
bumps `Version` in `internal/version/version.go`.
`TestChangelogHasCurrentVersion` fails while that version has no
`## <version>` heading at the top, so a bump without patch notes fails
`go test ./...` and therefore `make reinstall`.

Each entry says what changed for someone running pager: commands, MCP tools,
delivery and wake behaviour, environment variables, the store schema, and the
relay protocol. Its Upgrading note says whether an older binary can still open
the store, and what to restart.

Versions are not git tags. `go install …@latest` keeps installing the newest
commit on `main`; `pager version` names both the release and the build.

Entries 0.1.0 to 0.5.0 were written on 2026-11-04 from the commit history.
pager had no versions then, so their boundaries were drawn afterwards along
the history's natural stages. The MCP server reported `0.1.0` throughout.

## 0.15.5 — 2026-12-31

### Changed

- `pager --help` lists commands and descriptions in 80 columns. Run
  `pager help send` or `pager help <command>` to see the arguments.
- In a terminal, `pager ls` fits names and first lines to the available
  columns. Use `pager show <id>` for the full message. Piped listings and
  JSON retain their full content.

### Upgrading

The store and relay protocol are unchanged. Older binaries can open the
same store. The next invocation uses the new output without a restart.

## 0.15.4 — 2026-12-31

### Fixed

- On Windows, `pager relay wait` checks every 50 ms. File notifications
  could be delayed while the SQLite log stayed open, leaving mail to wait
  for the one-second fallback.

### Upgrading

No database, protocol or configuration changes. The next relay wait uses
the new interval. Existing sessions can keep running.

## 0.15.3 — 2026-12-31

### Changed

- `pager relay wait` now checks for outgoing mail when the operating system
  reports writes to the SQLite log. The one-second check remains in place
  when notifications are missing or unavailable.

### Upgrading

The database and relay format are unchanged. Running sessions can stay
open. Each side picks up faster notifications on its next relay wait.

## 0.15.2 — 2026-12-31

### Changed

- `pager send --help` and MCP `msg_send` suggest leading agent mail with
  one short request or result. When a long local message lacks a short
  first line, only the sender sees a character count and a writing tip.
  The full text is stored as written. No extra round trip is required.

### Upgrading

The database, relay, JSON output and tool arguments are unchanged. Existing
sessions can keep running. Reconnect an MCP server to see the new guidance.

## 0.15.1 — 2026-12-31

### Changed

- Hooks confirm a delivery by looking only at stamped leases. Unclaimed
  mail in other inboxes no longer adds two scans to each confirmation.
  An expired lease still works until another hook claims the message.
- `pager inbox` counts from the index of undelivered messages. A local
  send reads the recipient's tool and presence in one lookup.
- `pager relay out` resolves each sender once per batch and writes Unicode
  escapes directly. The ASCII JSON lines are byte-for-byte compatible.
- Update the SQLite driver to 1.64.0, mcp-go to 1.10.0 and the platform
  libraries. The module recommends Go 1.27.5 for builds and retains its
  Go 1.26.5 minimum.

### Upgrading

Schema 8 and the relay protocol are unchanged. Running sessions can keep
using the same database. Restart long-running MCP servers to pick up the
updated send path.

## 0.15.0 — 2026-12-31

### Added

- `pager show <id>` prints one whole inbox message. `pager ls --after <id>`
  lists only newer mail. Both accept `--session` and `--json` and leave read
  state alone. MCP `msg_list` accepts `id` or `after` and marks only results.
- Hooks mark mail already read by a poll or an app as `already read`.

### Changed

- Within the existing byte and batch limits, hooks now fit as many whole
  messages as possible after reserving an 80-character preview per message.
  A cut carries the command to read that message. Set `PAGER_MAX_BODY_RUNES`
  to a positive number to keep a fixed cap, such as the previous 280.

### Upgrading

Hooks and the CLI pick up a replacement binary immediately. Reconnect an MCP
client before using the new filters. An older server may ignore them and
return the whole inbox. The store, export format and relay are unchanged.

## 0.14.1 — 2026-12-31

### Fixed

- The poke for mail sent with `--human` to a session on this machine ends the sender
  with `(human session)`, whatever session or `--label` it was sent with. Before, it named the session it was
  sent from, so a "stop" the person sent from inside an agent's session looked like
  that agent's own mail. Gaebu 0.11.2 passes over an agent's poke and not a person's.

### Upgrading

The store and the relay protocol are unchanged. Nothing has to be restarted: only
`pager send` takes `--human`, and it runs the installed binary each time.

## 0.14.0 — 2026-12-24

A session can ask for an answer that only the person can give. Until now any session
could send "yes" in the person's name.

### Added

- Signed approvals. A session asks with `ask_approval` in MCP `msg_send` or with
  `pager send --ask-approval`. An app such as pager-box answers with the person's
  signature (`--in-reply-to`, `--decision`, `--signed-at`, `--signature`), and the
  session's hook text and `msg_list` say `approval: verified` or why not. The signature
  is checked where it is shown, against a key file that only root can change:
  `/etc/pager/approval-keys`. Until that file exists every signed answer is
  `unchecked`. See "Signed approvals" in docs/reference.md. (c13b0b3, 5e97663)
- `pager approval` shows whose signature counts on this machine.
- `ls --json` has `approval_wanted`, `in_reply_to`, `approval`, `approval_reason`,
  `question` and `signed_at`; `send --json` has `approval` and `approval_reason`.
- Approvals cross the relay. A signed answer needs relay protocol v3, so `pager send`
  refuses one for a peer that is not known to read it. A session is told when the
  other side was too old to show its question as a request for approval. (e5e2a1d)

### Fixed

- Some values were printed as stored, such as event kinds, notes, purposes, folders,
  peer names and database errors. A session that edited the database could write lines
  in hook text, `msg_list`, `msg_send`, `msg_roster` or a command's output that looked
  like pager's own. Every stored value now stays on one line. (8bc6df2)

### Upgrading

**The store moves to schema 8, and an older binary cannot open it.** Copy
`~/.pager/msg.db` first if you may want to go back (`sqlite3 ~/.pager/msg.db ".backup
<file>"`): `make rollback` restores the binary, not the store. Upgrade every client on
the machine together, and **restart sessions**: an MCP server that is already running
does not check signatures and has no `ask_approval`.

Every relay record now carries `max_v`, so a store learns what its peer reads from
mail in either direction. Older peers ignore it, and can be upgraded one at a time.

## 0.13.0 — 2026-12-24

Mail that a peer is known not to read is refused when it is sent, instead of being
queued and stopping the mail behind it.

### Fixed

- `relay ack` remembers the highest relay version a peer says it reads. `pager send`
  refuses a message that needs a higher one and names the peer to upgrade. Before,
  the message was queued, the peer refused it, and everything sent after it waited
  until the peer was upgraded. A new link starts with the version unknown and takes
  the same mail as before. (f3ae6de)

### Upgrading

**The store moves to schema 7, and an older binary cannot open it.** Copy
`~/.pager/msg.db` first if you may want to go back (`sqlite3 ~/.pager/msg.db ".backup
<file>"`): `make rollback` restores the binary, not the store. Upgrade every client on
the machine together. An MCP server that is already running keeps working, but does
not check peer versions until it is restarted. The relay protocol is unchanged, so
peers can be upgraded one at a time.

## 0.12.0 — 2026-12-24

An app can show new mail at once instead of asking for it every few seconds.

### Added

- `pager wait --after <id>` holds on until mail newer than that id is in the inbox,
  then prints `ready`, or `timeout` after `--timeout`. In 20 sends the wait answered
  54 ms after the send began (median), 104 ms at most. It ends when its stdin closes,
  so it does not outlive the app. (2dff1d6)

### Upgrading

No schema or relay protocol change, so an older binary can still open the store and
relay with this one. An older `pager` refuses `wait`: an app should go on polling then.
MCP servers need no restart for this release.

## 0.11.0 — 2026-12-24

A person's inbox can take mail back, and no longer grows forever.

### Added

- `pager read --undo <id>...` marks mail as unread, so `pager ls --waiting` lists it
  again. Mail a hook has delivered is refused, and no hook delivers mail twice
  because of it. (d7a4c19)

### Fixed

- Mail in a person's inbox was never deleted, because only a hook marks mail as
  delivered and a person has none. It is now archived and deleted 30 days after it
  was read. Unread mail is kept. (d7a4c19)

### Upgrading

No schema or relay protocol change, so an older binary can still open the store and
relay with this one. An older `pager` refuses `--undo` and changes nothing. MCP servers
need no restart for this release.

## 0.10.0 — 2026-12-24

Programs can read pager's lists without taking a table apart.

### Added

- `pager who --json`, `pager whoami --json` and `pager peer ls --json`. `who --json`
  has a `presence` field for each session, `available`, `gone` or `unknown`: a Codex
  host serves many threads, so `HOST` alone does not say whether a session ended.
  The reference lists every output meant for programs under "Output for programs".
  (8e2c22c)

### Upgrading

The tables and lines these commands printed before are unchanged. No schema or relay
protocol change, so an older binary can still open the store and relay with this one.
MCP servers need no restart for this release.

## 0.9.3 — 2026-12-24

An idle Codex session takes its turn as soon as mail arrives, and the Windows
problem 0.9.2 claimed to fix is gone.

### Changed

- Pokes to Codex go through its running daemon when there is one. An idle session
  that daemon has loaded starts its turn about 18 ms after `pager send`, where it
  took about 9.7 s. Without a daemon the `codex` CLI is used as before. pager
  never starts a daemon. (da90bcc)

### Fixed

- On Windows, overlapping hooks of one Codex session could still fail on the
  record of mail delivered at startup; the 0.9.2 fix was incomplete. The record
  is now a row in the store instead of a file, so exactly one hook takes it on
  every system. No mail was lost. (2af1c12)

### Upgrading

No schema or relay protocol change, so an older binary can still open the store
and relay with this one. Restart MCP servers for the faster pokes. A Codex session
that starts on 0.9.2 and takes its first prompt on 0.9.3 may run one empty turn.

## 0.9.2 — 2026-12-24

The waits 0.9.1 left are shorter, and every push is now tested on Linux, macOS
and Windows.

### Changed

- A Codex daemon that does not answer is given 250 ms instead of a second, in
  `pager who`, `msg_roster` and a send to a name fragment that matches a quiet
  session. A healthy one answers in about a millisecond. (5a634b1)

### Fixed

- `pager relay out` took the write lock although it only reads, so it stayed
  blocked for as long as another session was writing. With the lock held it now
  finishes in 7 ms with 100 messages pending. (2129c99)
- On Windows, overlapping hooks of one Codex session could mistake each other for
  a failure while taking the record of mail delivered at startup, and let an
  already handled wake start an empty turn. No mail was lost. (1fcffa2)

### Upgrading

No schema or relay protocol change, so an older binary can still open the store
and relay with this one. Restart MCP servers to pick up the shorter wait.

## 0.9.1 — 2026-12-24

pager waits for less: a reader no longer queues behind a writer, and the Codex
daemon is asked only when its answer can matter.

Times below were measured on Linux with a store of 5769 messages and 771
sessions.

### Changed

- `make check` no longer formats the sources. It fails when they are not
  formatted, and also runs staticcheck, checks that `go.mod` is tidy and vets
  the Windows and macOS sources. `make check-fast` leaves out the behaviour
  tests; `make hooks` runs the full gate before each push. (7d82eaf)

### Fixed

- Commands and hooks opened the store under an exclusive lock even with nothing
  to migrate, and hooks took it again to ask whether to prune. `pager who` and
  `pager relay id` stayed blocked for as long as another session was writing;
  with the lock held they now finish in 15 ms and 3 ms. (54587ea)
- A Codex session that had already shown its orphaned-name hint still asked the
  Codex daemon on every prompt. A daemon that did not answer held each prompt
  for one second; that hook now takes 3 ms. (e0ccee6)
- Sending to a local name asked the Codex daemon even when the answer could not
  change anything, with the same one-second wait. It is now asked only when a
  name fragment matches a session that has gone quiet; that send can still wait
  the second. (299fec6, 2d376f3)
- A name fragment matching two sessions last heard from at the same moment could
  reach one of them instead of being refused as ambiguous. (30f9ba3)

### Upgrading

No schema or relay protocol change, so an older binary can still open the store
and relay with this one. Restart MCP servers to pick up the send fixes.

## 0.9.0 — 2026-12-22

A person can hold an inbox, and an app can serve it through the CLI.

### Added

- `pager attach --tool human` registers a person's inbox. It never binds a host
  process, so attaching it from inside an agent session leaves that session's
  binding alone. It requires an explicit `--session`.
- `pager ls --json` prints whole messages, with the address that answers each
  one and an identity (`origin_store`, `origin_id`) that relaying keeps.
- `pager read <id>...` marks messages in this session's inbox as read. One id
  from another inbox refuses the whole call.
- `pager send --json` prints the stored message's id. `--expect-session <id>`
  stores nothing and exits 4 when another session holds the name by then.

### Changed

- Mail for a person never triggers a wake, locally or over the relay. The sender
  is told that the inbox belongs to a person.
- When hook delivery truncates a body, it now says to read the original with
  `msg_list`.

### Fixed

- `pager alias` refuses control, line-breaking and invisible formatting
  characters. A name holding a line break could make `msg_list` and other
  listings print a line that looked like pager's own. Names saved earlier keep
  working and are escaped when shown.

### Upgrading

No schema or relay protocol change, so an older binary can still open the store
and relay with this one. An older binary still tries to wake a person's inbox,
which fails harmlessly. Restart MCP servers to pick up the `msg_list` fix.

## 0.8.1 — 2026-11-17

### Changed

- The wake notification ends with `If mail is missing, run msg_list.` instead
  of the longer sentence that also described `pager ls`. Every poke repeats
  this hint, and the hook normally renders the mail on the same turn. The
  `pager: new mail for ... [pager-poke]` prefix is unchanged. (b890527)

### Upgrading

No schema or relay protocol change. This binary recognizes both the new and
the 0.8.0 notification, so an MCP server still running 0.8.0 and a Codex queue
holding older notifications keep working.

The reverse does not hold: a 0.8.0 hook treats the new notification as a typed
prompt, which resets the recipient's causal state and lets an already-handled
wake start an empty turn. Mail is still delivered. Replace the binary the hooks
run before reconnecting MCP servers, and restart those servers before rolling
back to 0.8.0.

## 0.8.0 — 2026-11-16

### Added

- Local timer sends with `pager send <target> <body> --automation <name>`.
  No sender registration or session is required. The fixed display label is
  `automation:<name>` and exports preserve the automation identity. Event IDs
  are scoped to the producer, recipient alias and task; retrying a read event
  does not wake again. Use a new event for a scheduled reminder round.

### Fixed

- Databases sharing a directory have separate archives. `msg.db` keeps
  `archive.jsonl`; other database paths use `<database path>.archive.jsonl`.
- Database paths containing literal `#`, `?` or `%` preserve their filenames
  instead of becoming SQLite URI fragments or query options.
- Wake notifications escape control characters in displayed names. Generated
  notifications remain recognizable even when a sender label contains a newline.
- User prompts quoting `[pager-poke]` or appending instructions to a notification
  update purpose and causal state. Only complete generated notifications are
  excluded, using the same predicate as consumed-wake suppression.
- Session-resolution documentation and test labels agree with the five CLI
  sources. Four Codex queue error strings pass staticcheck ST1005.

### Upgrading

Schema 6 adds automation identity and extends the event uniqueness index. Older
binaries refuse this database after migration; upgrade all writers and restart
running MCP servers before using the upgraded store. Relay protocol remains 2;
automation sends to remote peers are explicitly refused. Ordinary peer sends
retain their protocol behavior. No automation registration or cleanup is needed.

Custom databases previously shared their directory's `archive.jsonl`. Keep that
historical file: it cannot reliably be split by source database. Full custom-DB
history may span that legacy file, the new archive and `pager export`; legacy
records may include other databases. Use one consistent DB path spelling.

If a configured path contained literal URI punctuation, an older binary may
have opened a truncated or decoded filename instead. Preserve that old file
and inspect its contents before moving it to the intended path; the upgrade
does not guess or automatically move such databases.

## 0.7.2 — 2026-11-09

### Fixed

- The startup-delivery credit is now taken exactly once on macOS too. Taking
  it relied on `os.Remove` succeeding for one caller only, but on APFS
  concurrent removals of one path can each report success, so overlapping
  hooks of one Codex session could all take it.
  `TestStartupCreditIsIsolatedAndConsumedAtomically` failed on every macOS run,
  which stopped `make reinstall` there. The hook now renames the sidecar to a
  name only it knows and removes that; a sidecar that cannot be removed is put
  back, so it still keeps the next startup from recording a credit. (50d7a0d)

### Upgrading

No store or relay change: schema 5 and relay protocol 2, as in 0.7.1. Hooks run
the new binary at their next invocation after reinstalling. A hook killed
between the rename and the removal leaves an empty
`<db>.startup-<session hash>.taken-<random>`; like the startup sidecar, it is
safe to remove when the session is not running. A running `pager mcp` reports
0.7.1 until restarted; this fix is in the per-event hook binary.

## 0.7.1 — 2026-11-08

### Fixed

- A Codex wake after loading a session now reaches the model when SessionStart
  already delivered its mail. Previously the following UserPromptSubmit hook
  saw no unread mail and blocked the very turn that needed to read the startup
  context. One startup-delivery credit permits that prompt once; later consumed
  wakes are still blocked. If the credit cannot be stored, the startup batch is
  left unconfirmed for retry, which can deliver it again after its lease expires.
  The native startup-wake smoke now registers both
  hooks and checks for a real model response. (aaab6dd)

### Upgrading

No store or relay change: schema 5 and relay protocol 2, as in 0.7.0. Hooks run
the new binary at their next invocation after reinstalling. The empty
`<db>.startup-<session hash>` sidecars are transient, contain no mail, and are
ignored by older binaries. They are consumed by the next prompt or discarded
at that session's next startup. If neither event happens after a crash, an empty
sidecar can remain; it is safe to remove when the session is not running.
A running `pager mcp` retains its old reported
version until restarted; this fix is in the per-event hook binary.

## 0.7.0 — 2026-11-07

### Added

- A Claude Code session is now named after its pager name. On
  `UserPromptSubmit`, `pager hook` sets `hookSpecificOutput.sessionTitle` when
  the title Claude Code reports differs, and Claude Code applies it as a
  rename: the title, the transcript's agent name and the live registry name
  that `ListAgents` and `SendMessage` address all become the pager name. A new
  session takes it on its first prompt, a resume keeps it, and `/rename`,
  which runs no hook, is undone on the next prompt. It is sent only when
  `AI_AGENT` names Claude Code (2.1.120 and later) and the session's stored
  tool is `claude`; SessionStart, Stop, Codex and every other host keep their
  output unchanged. If another live Claude session on the host holds the name,
  Claude Code suffixes it for the life of that process; resuming after the
  other session has let the name go puts it back. See [docs/hooks.md](docs/hooks.md#session-title-claude-code).
  (630405c)

### Upgrading

No store or relay change: schema 5 and relay protocol 2, as in 0.6.x, so 0.6.x
and 0.7.0 binaries can share a store. The hook binary is run per event, so the
new behaviour starts at the next prompt after reinstalling. A running
`pager mcp` behaves the same but reports 0.6.1 until it is restarted. Claude
Code older than 2.1.120 sets no `AI_AGENT` and is unaffected, unless it was
started inside a newer one and inherited it.

## 0.6.1 — 2026-11-07

### Fixed

- A send right after a Codex restart now wakes the session. The restarted Codex
  runs its sessions under a new app-server process, and the session record
  follows only at the session's first hook, so until then pager judged the
  holder gone and skipped wake, leaving the mail unread. A holder whose
  recorded host is gone is now poked too: a poke that lands is reported as
  `poked`, a refusal keeps its diagnosis without promising a next activity,
  and anything else prints the `session is gone` note as before. (85de90f)

### Upgrading

No store or relay change: schema 5 and relay protocol 2, as in 0.6.0, so 0.6.0
and 0.6.1 binaries can share a store. Restart running `pager mcp` processes
after reinstalling to get the new send behaviour from MCP `msg_send`.

## 0.6.0 — 2026-11-04

### Added

- `pager version` (also `--version`) prints the release and the build it came
  from: the commit of a checkout build, or the module version `go install`
  resolved. The MCP server and the Codex app-server client report the same
  release instead of a fixed `0.1.0`.
- `pager relay wait --peer <p> [--timeout d]` is a long poll that returns when
  mail is waiting for the peer, so a transport that reaches the other store by
  running commands there no longer has to run `relay out` every interval.
  (61038ad)
- `msg_send` takes optional `task`, `kind` (`update`, `result`, `failure`,
  `release`), `activity` (`working`, `idle`, `unknown`), `progress` and
  `event_id`. Retrying an `event_id` with the same content keeps the original
  message. (eec3e39)

### Changed

- Message quotas and the three-hop cutoff are gone. Hop and cause ids remain
  attribution data. Automatic waking pauses only when both local peers report
  `activity=idle` with a fresh signal and the same two-way bodies and progress
  stay unchanged for `PAGER_LOOP_IDLE` (default 2m). `PAGER_LOOP_SIGNAL_TTL`
  (default 2m) bounds the age of an idle signal. Imports from another store
  have no hourly cap. Results, failures and releases always wake. (eec3e39)
- Codex wakes coalesce: at most one pending pager notification per thread,
  merged through Codex's native queue APIs. Reading the mail removes queued
  notifications that are now obsolete. Unsupported responses defer the wake
  and keep the mail. (ed6b0d2)

### Upgrading

The store moves to schema 5 (event columns and the loop guard table); a 0.5.0
binary refuses to open it, so upgrade every pager on the machine together.
The relay protocol moves to version 2. Extended events and long chains need a
0.6.0 peer. Restart running `pager mcp` processes after reinstalling: hooks
pick up the new binary, an MCP server keeps its old code.

## 0.5.0 — 2026-10-28

### Added

- Relaying between stores over any transport. `pager peer add|ls|rm|rebind`
  registers the other stores. `name@peer` addresses a session there. `pager relay out`,
  `relay in` and `relay ack` move records as ASCII JSON Lines with exit
  codes a transport can act on (3 retry, 2 look at it). `relay id` and
  `relay new-id` name a store and give a restored one a new identity.
  (431cab0..1a11773)
- Relayed mail carries a provenance line ("relayed from peer mac — reply to
  sape@mac") in hook delivery, `msg_list` and `pager ls`, and stays until it
  has left. `pager who` and `msg_roster` name the peers and when each link
  last worked. (a50e40d, 1a11773)

### Changed

- The CLI's `send` and MCP `msg_send` share one send path. A stored send is
  reported even when the follow-up lookup fails. (96cd4d9, de70349)
- A busy Claude session is poked without interrupting its turn. (5809b7c)
- Rejections offer each live session once, and remote-send limits are worded
  alike. (b37b856, 68ac18a)

### Fixed

- Every line break inside a quoted body stays quoted, including carriage
  returns and Unicode separators. (20d0beb)
- Relay bounds found by review: label and name sizes, host name length, the
  store id named in a wrong-store refusal. (9b1c489, a2c5a20, dc77ad5)
- Windows PowerShell 5.1's doubled byte-order marks no longer make every
  relay round malformed. (cc0e844)
- Codex callers resolve to their own thread, and a stale queued wake prompt
  is blocked when a successful inbox check finds nothing waiting. (2c0f00a)

### Upgrading

The store moves to schema 4 (relay columns, peers and the store id); older
binaries refuse it. Relay protocol version 1.

## 0.4.0 — 2026-10-12

### Added

- Windows: host-process detection, so automatic names and session resolution
  work there, and Claude sessions are woken through their named pipe, after
  checking the pipe's server pid. (dc3f89f, 1fedfcf, df422c6)

### Changed

- Published: the module path is `github.com/iMUngHee/pager`, under the MIT
  license. The README leads with English and the reference moved to `docs/`.
  (25222ed, 1833758, 008a56c)
- A host whose start token cannot be read is refused, not matched with a token
  of 0. (a4ff9e1)

### Upgrading

No schema change (schema 3). Installs from the old `github.com/unghee/pager`
module path must reinstall from the new one.

## 0.3.0 — 2026-09-07

### Added

- Wake: after a send, pager pokes a recipient with a live session over the
  surface its host offers, so mail can arrive now instead of on the next
  activity. `send` says which happened. (da853bf, 6966c0c, 5d45e51)
- `pager inbox` lists every inbox with mail waiting in one call. (d1e5df5)
- `msg_roster` and `pager who` say who can be paged, whether each host is
  still there, and what each session is working on. (0ffa86b, c8e51ca)

### Changed

- pager's own poke no longer ends the recipient's exchange as if a user had
  typed it. The poke names the sender's tool, so a Codex sender does not read
  as Claude. (822d236, 25b0b2f)
- A blocked sender is told what to do about it, and a send to a name nobody is
  behind says so. (d124012, a2d3bc3)

### Upgrading

The store moves to schema 3 (`sessions.purpose`); older binaries refuse it.

## 0.2.0 — 2026-08-21

### Added

- Every session gets a name it can be called by. `pager who`, `whoami` and
  `attach` show it. A short reference finds a live session first.
  (9ec0034, afd1aae, bf5a1e1)
- `make reinstall` tests, smoke-checks that the new binary opens its store,
  swaps it in atomically and keeps the last three binaries; `make rollback`
  steps back through them. (ef41c42, 3b4d2da, 660c814)
- Prune writes the rows it removes to an append-only JSONL archive first.
  (fc6672f)
- `pager ls --waiting` and `msg_list` `waiting` return only unread mail; a
  poll records what it read (`listed_at`), and exports keep it.
  (3bfd656, 46f98c1, 6bb1162, 3c8a596)

### Fixed

- Flags written after a positional argument are parsed. (8ec1c1b)
- A cancelled write no longer poisons its connection, and two prunes never
  write the archive at once. (c7436d2, f3e416e)
- Migrations replay, so an existing database upgrades instead of refusing to
  open. (d972044)

### Upgrading

The store moves to schema 2 (`messages.listed_at`); older binaries refuse it.

## 0.1.0 — 2026-08-11

First working version.

- One SQLite store (pure Go, no CGO) with retention prune, and a four-tier
  session resolver shared by the CLI and MCP.
- Aliases with race-safe claiming, causal chains bounded by an immutable
  hop, epoch and sequence, and delivery of claimed batches under a lease, a
  budget and a window.
- One hook adapter for Claude Code and Codex, event names in any case.
- CLI `send`, `attach`, `alias`, `claim`, `ls`, `whoami`, `prune`, and MCP
  `msg_send` and `msg_list`. An agent's message is never labelled human.

### Upgrading

Schema 1.
