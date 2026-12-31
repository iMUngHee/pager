# pager

[English](README.md) · [한국어](README.ko.md)

Send messages between coding-agent sessions. Works across tools and across
projects.

It behaves like a pager, not a phone. You send; the other session reads it
**the next time it does anything**. Nothing polls, and nothing interrupts a
session mid-thought.

```
codex session                     claude session
    │                                 │
    │  pager send review-box "…"      │
    ├────────────► ~/.pager/msg.db    │
    │                                 │
    │                        (on its next hook run)
    │                                 │◄── injected into its context
```

## What it's for

You have two agent sessions open: one in the API repo, one in the web repo.
The API one changes a response shape, and the web one needs to know. Today you
read that off one terminal and retype it into the other.

That retyping is what pager automates. It does not try to automate *noticing* —
see [Out of scope](docs/reference.md#out-of-scope).

## Install

```bash
make build     # builds to ~/.local/bin/pager
```

No C toolchain needed: the SQLite driver is pure Go, so it cross-compiles too.
Everything lives in one file, `~/.pager/msg.db`, created as `0600` in a `0700`
directory on macOS and Linux. Windows has no mode bits for that to mean
anything, and pager does not set ACLs, so there the file is only as private as
the directory it sits in.

Then register a hook, because **the hook is what delivers**. Sending writes to
the database; only a hook can put text into a session's context.

**Claude Code** — `~/.claude/settings.json`:

```json
{
  "hooks": {
    "UserPromptSubmit": [
      { "matcher": "", "hooks": [
        { "type": "command", "command": "pager hook", "timeout": 10000 }
      ]}
    ],
    "SessionStart": [
      { "matcher": "", "hooks": [
        { "type": "command", "command": "pager hook", "timeout": 10000 }
      ]}
    ]
  }
}
```

**Codex CLI** — `~/.codex/config.toml`:

```toml
[[hooks.UserPromptSubmit]]
[[hooks.UserPromptSubmit.hooks]]
type = "command"
command = "pager hook"
timeout = 10
```

`UserPromptSubmit` is the one you cannot skip. `SessionStart` is recommended so
a fresh session sees waiting mail right away. Pass no event name — `pager hook`
reads it from the payload, so it cannot be misspelled.

## Send your first message

```bash
pager who                          # who can I reach?
pager send hica "parser is yours"  # send
pager ls                           # what came to me
pager whoami                       # my session, my name
```

Sessions get a four-letter name like `hica` on their first hook run. The name
is pronounceable and means nothing on purpose. Pick your own with
`pager alias review-box` if you prefer.

## When does it arrive?

Sending is always immediate. What varies is when the other side looks.

- **If it's reachable, right away.** `send` knocks on the recipient's host and
  it takes a turn within a few seconds; that turn's hook delivers.
- **Otherwise, on its next activity.** No knock, no loss — the message waits in
  the inbox until a hook runs.

The knock carries no content. It only says "you have mail"; delivery is always
the hook's job, so a failed knock costs you latency and nothing else. `pager
send` tells you which path it took.

## The one caveat

**Delivery is conditional, not guaranteed.** If the recipient's hook never
runs, pager never gets a chance to output anything, and it will not tell you —
every hook path exits quietly rather than blocking a session.

You may also see the same message twice: retry is what makes delivery
survivable, and duplication is its price. [reference.md](docs/reference.md#the-guarantee)
states the exact terms.

## Everyday commands

| Command | What it answers |
| --- | --- |
| `pager who` | Recent sessions and older sessions confirmed available by the runtime. |
| `pager who --all` | Include session history whose current presence is unknown. |
| `pager send <name> "…"` | Send. |
| `pager send <name>@<peer> "…"` | Send to a session in another store, carried by a relay. |
| `pager --help` | List commands. Use `pager help send` for the arguments to a command. |
| `pager ls` | Preview incoming mail. A terminal may shorten names and first lines to fit. |
| `pager show 12` | Read one whole message in my inbox without marking it read. |
| `pager ls --after 12` | List messages with a higher local number. |
| `pager ls --waiting` | What nobody has picked up yet. |
| `pager ls --json` | The same, whole, for an app to read. |
| `pager read <id>` | Mark a message in my inbox as read. |
| `pager inbox` | Which inboxes have mail waiting, across all sessions. |
| `pager whoami` | Which session am I, and what is my name? |
| `pager alias <name>` | Choose my own name. |
| `pager claim <name>` | Take over an unheld inbox or one whose dedicated host is confirmed gone. |
| `pager claim <name> --allow-unknown` | Deliberately take over a stale unknown holder; a recent or available holder is still refused. |
| `pager approval` | Whose signature counts as the person's approval. |
| `pager export` | Dump the whole store as JSONL. |

`LAST` is the time since a hook ran, not a session timeout. `HOST` describes the
recorded process; several Codex threads can share one daemon. `THREAD` reports a
read-only observation from the existing Codex managed daemon: `active` and `idle`
keep even old sessions visible. `notLoaded`, missing results and failed runtime
queries do not prove termination. The default list counts old unknown sessions;
use `--all` or address an exact alias to reach their history. MCP `msg_roster`
uses the same policy and accepts `all: true`.

Presence checks never start a daemon, resume/archive threads, or change the
hook-based caller-authentication rules. The runtime snapshot and SQLite are not
one transaction: alias claims compare the recorded holder, lease generation,
heartbeat and host key again when writing, rejecting changes during the probe.
An old unknown holder requires the explicit override; it is never an automatic
orphan hint. The Codex observer uses its canonical local control socket under
`CODEX_HOME` (default `~/.codex`), with a one-second budget. If unavailable, its
thread evidence stays unknown. See PLATFORMS.md for validation limits.

## Using it from inside an agent (optional)

The CLI is enough. If you want tool calls instead:

```bash
claude mcp add pager -s user -- pager mcp
codex  mcp add pager       -- pager mcp
```

Three tools: `msg_send` to send, `msg_list` to read your own mail, `msg_roster`
to see who you could send to. An agent learns its own name from the hook, but
learns other names only from mail it receives — hence the roster.

For a cut message, use `msg_list(id=12)` with its number. Use
`msg_list(after=12)` to catch up or `msg_list(waiting=true)` to poll.
A call without filters returns the whole inbox.

## Sessions on another machine (optional)

Each machine keeps its own store. To reach a session on another one, pair the
two stores and let a transport you run carry mail between them — pager itself
does not open a connection to the remote machine:

```bash
laptop$ pager peer add vm --store "$(ssh vm pager relay id)"
vm$     pager peer add laptop --store <id from `pager relay id` on the laptop>
laptop$ pager send kipa@vm "the parser work is yours"
laptop$ pager relay out --peer vm | ssh vm pager relay in --peer laptop | pager relay ack --peer vm
```

Causal attribution and versioned event metadata cross with the message.
Unknown remote work signals never trigger a loop pause. The full contract — statuses, exit codes, record format, peer
lifecycle — is in [reference.md](docs/reference.md#relaying-between-stores).

## One safety note

A message body is text another agent wrote, landing in your context. That is a
prompt-injection path, and it cannot be designed away — only reduced. pager
always shows the sender, wraps the body as data rather than instructions, and
caps its length.

When an agent must not act on another agent's word, it can ask for an answer that the
person signed with their own key, and pager says whether the signature is theirs. See
[Signed approvals](docs/reference.md#signed-approvals).

The store is local to your user account, and pager never opens a network
connection. Mail relayed from another store is marked as such on a line pager
writes itself.

## Documentation

- [reference.md](docs/reference.md) — configuration, retention, idle-loop protection,
  column meanings, troubleshooting
- [hooks.md](docs/hooks.md) — hook contract: events, inputs, outputs, fail-open
- [session-binding.md](docs/session-binding.md) — how a session is identified

Korean versions of all four are alongside them as `*.ko.md`.
[CHANGELOG.md](CHANGELOG.md) has the patch notes for every release.

To change pager itself, start from [AGENTS.md](AGENTS.md): it has the commands
and links to the architecture and the conventions.

## Releasing

Every version bump comes with patch notes, in the same commit:

1. Set `Version` in `internal/version/version.go`.
2. Add `## <version> — <date>` at the top of [CHANGELOG.md](CHANGELOG.md):
   what changed for someone running pager, with commit ids, and an Upgrading
   note on the store schema, the relay protocol and what to restart.

`TestChangelogHasCurrentVersion` fails `go test ./...`, and so
`make reinstall`, while the entry is missing. Versions are not git tags, so
`go install …@latest` keeps installing the newest `main`.

## License

MIT — see [LICENSE](LICENSE).
