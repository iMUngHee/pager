# pager reference

[English](reference.md) · [한국어](reference.ko.md)

> Installing and sending your first message are in [../README.md](../README.md).
> This document covers what you need after that: the conditions delivery
> depends on, configuration, what each column means, and why each choice was
> made.
>
> See also: [hooks.md](hooks.md), [session-binding.md](session-binding.md)

## When it arrives — two paths

Sending is always immediate. What varies is when the other side looks, and
there are two ways that happens.

```
if the recipient is alive and its host exposes a way in
    send knocks on the spot → it takes a turn shortly, and that turn's hook delivers
    measured: claude UDS 0.8s, codex 0.02s through its daemon, up to 10s without

otherwise (nobody there, the gate is off, or the knock failed)
    the original behaviour → its next activity runs a hook, and that hook delivers
```

**The knock carries no content.** A poke is one line saying "you have mail";
delivery is always the hook's job. Rendering, budgeting and read-tracking
therefore live in exactly one place, and a failed knock costs latency and
nothing else.

`pager send` tells you which path it took.

A queued wake can arrive after a hook or `msg_list` already handled its mail.
On `UserPromptSubmit`, pager blocks a standalone wake prompt when a successful
inbox check finds no waiting messages. This prevents an empty model turn and
preserves message history. Ordinary prompts, quoted markers and appended user
text are not blocked. A failed inbox check remains fail-open. Normal user turns
retain the existing re-injection of polled messages.

After reinstalling, hooks launch the replacement executable, but existing
`pager mcp` processes keep running their old code. Reconnect those MCP servers
or restart their shared app-server. Closing and reopening a desktop window can
leave that server running; verify that the MCP process was actually replaced.
Restarting a shared server can interrupt other connected chats.

```
poked <name> (uds) — written to its inbox; its own hook is what delivers
note: <name> was not poked — it will be delivered on its next activity
```

`woken` means **the kernel accepted the frame**, not that the recipient ran.
That path has no read step. Whether it actually landed is answered by
`delivered_at` on the receiving side.

### When nobody is behind the name

Before reporting the knock result, pager checks whether the alias is unheld or
its dedicated host is confirmed gone. A shared Codex daemon's process state
cannot establish that its individual thread ended.

```
note: <name>'s session is gone — the message waits, but nothing will read it
      until a session in that workspace claims the name; pager who lists who can answer now
```

An alias outlives its session — that is the property that makes handover
possible. So a dead inbox still resolves cleanly by name, and the sender
believes somebody is there. Reporting only the knock result would print `was
not poked — it will be delivered on its next activity`, and **there is no next
activity.** That sentence is true about the queue and false about the reader,
so it reassures at exactly the moment nobody is home.

The verdict uses **pid plus a process start token** (`sessionref.Alive`), not a
heartbeat — the same reason the `HOST` column in `pager inbox` does. And
**pager does not claim absence when it cannot check the host.** A session whose
host detection failed at attach time is unknown, not dead, and asserting
absence without grounds would hide a live notification. The line applies only
to a confirmed-gone dedicated holder; Codex thread absence is not inferred from a shared host probe.

A gone dedicated host still gets the knock. A knock that lands (`woken`,
`coalesced`) is stronger evidence and is reported as the knock. A refusal from a
live endpoint keeps its diagnosis without promising another activity; other
outcomes retain the line above. Codex host disappearance stays unknown at the
thread level, so it never creates that stranded diagnosis on its own.

The CLI and MCP `msg_send` print the **same sentence**, from one place
(`registry.Presence.Note`).

## The guarantee

There is a reason this is not called "at-least-once". If the premises below
break, **the number of output attempts can be zero.**

```
guaranteed:  if the recipient's hook runs within PAGER_INJECT_TTL and the stdout
             write succeeds, then even if the process dies before confirming,
             the message is retried once the lease expires.

premises:    the recipient's hook runs at least once within the TTL  ← a landed knock
                                                                      satisfies this at once;
                                                                      without one, an idle
                                                                      session breaks it
             the hook can reach the database                         ← fail-open, so it
                                                                      fails silently
             the host adopts additionalContext                        ← the hook contract has
                                                                      no ack, so this is
                                                                      unverifiable

not guaranteed: if the host discards the output after confirmation, there is no redelivery.
stops:          automatic retry stops once the TTL has passed.
```

**The knock does not change this guarantee.** It only makes the first premise
hold far more often.

**Seeing a message twice is the price of retry.** The message id in the
injected text is an observability aid, not durable dedup.

## Which hook events to register

The registration snippets are in [../README.md](../README.md#install). What
follows is why they look the way they do.

**Prefer the form with no event name argument (`pager hook`).** It reads
`hook_event_name` from the payload, so it cannot be misspelled. If you want it
explicit, `pager hook UserPromptSubmit` works, and **case does not matter** —
these entries commonly sit next to other tools' config that spells the same
events in lowercase.

The inner timeout is fixed at 5 seconds. Give the outer timeout more room than
that (Claude uses milliseconds, Codex uses seconds).

| Event | Grade | If you leave it out |
| --- | --- | --- |
| `UserPromptSubmit` | **required** | Causality never resets, so hop depth accumulates forever. Session recording and delivery also depend on it |
| `SessionStart` | recommended | A new session does not see waiting mail or the orphan-inbox hint until its first prompt |
| `Stop` | retired | Its only reason to exist was "deliver right after a turn ends", and the knock does that instead. It still works if registered, but there is no reason to add it now |

> **Do not register Stop on Codex.** Whether the Codex Stop hook adopts
> `additionalContext` is unverified. The path verified on both tools is
> `UserPromptSubmit`.

## `PURPOSE` in the MCP roster

Registration commands are in
[../README.md](../README.md#using-it-from-inside-an-agent-optional). Of the
three tools, `msg_roster` is the only one that shows something the CLI does
not: the same columns as `pager who` plus **one more, `PURPOSE`**.

```
NAME  TOOL    ROOT       HOST  LAST      THREAD   PURPOSE
gupa  claude  ~/.config  live  just now  unknown  rebuild the tmux badge
suzu  claude  ~/.config  live  4m ago    unknown  add zsh completions
```

- **`PURPOSE` is the last human instruction that session received.** The
  `UserPromptSubmit` hook folds the prompt to one line, stores up to 80
  characters, and refreshes it on every prompt. If `ROOT` is "where it is",
  this is "what it is doing" — and **when two sessions share a repository,
  there is nothing else to tell them apart.**
- **Messages pager sends to wake a session do not become `PURPOSE`.**
  Otherwise the busiest inboxes would all read "check the pager message".
- A session where nobody has typed a prompt yet shows blank.
- **Every agent session on this machine can read this value.** If you call
  `msg_roster`, you will see instructions typed in other projects too. And
  since no code deletes `sessions` rows (`prune` only touches messages), values
  from dead sessions stay in the file. This is a deliberate choice, resting on
  the premise that a local database's trust model is the same one
  `pager ls --session` already assumes.
- It does not appear in `pager who`. That table already wraps at 80 columns,
  and one more column costs the human reader more than it gives.

## Every command

`pager --help` lists commands and `pager help <command>` shows the arguments.
A terminal fits `pager ls` previews to its width. An ellipsis can mean a
shortened name, a shortened line or more lines. Use `pager show <id>` for
the full message. A pipe keeps the full first line. JSON keeps the full body.

The README table covers the common ones. This is all of them.

```bash
pager who                          # sessions you can call + whether each host is alive
pager send hica "parser is yours"  # send
pager ls                           # what came to me (including already-read)
pager show 12                      # one whole inbox message, even after delivery
pager ls --after 12                # local numbers greater than 12
pager ls --waiting                 # only what nobody has picked up — for mid-task checks
pager ls --expired                 # past the automatic delivery window and still untouched
pager ls --json                    # whole messages as JSON, for an app (also: who, whoami, peer ls, send)
pager read 12 13                   # mark messages in my inbox as read
pager read --undo 12               # mark one as unread again
pager wait --after 12              # hold on until newer mail comes, for an app
pager inbox                        # every inbox with mail waiting (session-independent)
pager whoami                       # my session and my name
pager alias review-box             # choose a name (in place of the automatic one)
pager claim review-box             # take over an unheld/proven-gone inbox
pager prune --dry-run              # what is past retention
pager export > backup.jsonl        # the whole store as JSONL
pager approval                     # whose signature counts as the person's approval
pager version                      # release, and the commit or module version it was built from

pager send kipa@vm "…"             # a session in another store (see Relaying between stores)
pager relay id                     # this store's id, for a peer to enrol
pager peer add vm --store <id>     # enrol another store under a name
pager peer ls                      # peers, and how much mail is waiting to leave for each
pager peer rm vm [--force]         # forget a peer (--force cancels its pending mail)
pager peer rebind vm --store <id>  # point a peer at another store id, or re-pair it
pager relay new-id [--force]       # give this store a new id (after a restore from backup)
pager relay out --peer vm          # transport side: records waiting to leave
pager relay in --peer laptop       # transport side: import records, print results
pager relay ack --peer vm          # transport side: apply results
pager relay wait --peer vm         # transport side: wait until mail is ready to leave
```

**"Picked up" means two things at once.** Either a hook injected the message
into a session's context (STATE `delivered`), or an agent looked at it directly
through MCP `msg_list` or marked it with `pager read` (STATE `seen`). `--waiting` and `--expired` list only
what has neither. So `--waiting` is not "what **I** haven't seen" but "what
**nobody** has touched yet". `pager ls` records nothing — reading someone
else's inbox with `ls --session` does not consume their mail — so the list a
human reads is unaffected by this distinction.

Use the number shown by the receiving hook, even for relayed mail. `pager show`
and `pager ls --after` use the same inbox as `ls`, accept `--session` and leave
read state alone. Both accept a number or a quoted `'#12'`. With `--json` they
use the array format of `ls --json`. A missing number or a message outside
that inbox makes `show` fail. Zero is valid only as an `--after` starting point.

MCP `msg_list` accepts either `id` or `after` as a number. Both work with
`waiting` and `expired`. Only returned messages are marked as seen.
For a truncated message use `id` alone, since the hook already delivered it.
If the MCP server still advertises only the older filters, use `pager show`
until the next reconnect.

A message read by polling is **injected again by the hook on the next turn.**
That is intent, not a bug: context may have been compacted in between, so "who
saw it" and "it is in context now" are not the same statement.

### `pager who` — who you can send to

```
NAME  TOOL    ROOT                      HOST     LAST      THREAD
gupa  claude  ~/Projects/portal/main    live     just now  unknown
suzu  codex   ~/.config                 unknown  27h ago   idle
hica  claude  ~/Projects/pager          unknown  21m ago   unknown
```

This is the **same table** MCP `msg_roster` produces. Rendering comes from one
place, so the two surfaces cannot answer the same question differently.

- Membership includes recent hooks (12 hours by default) and older sessions
  positively observed available. Recent rows still show HOST diagnostics.
- `LAST` is only hook age. For Codex, `THREAD=active/idle` confirms a loaded
  thread; a shared `HOST=live/gone` cannot establish an individual thread's
  presence. `notLoaded`, missing results and failed lookups remain unknown.
- Old unknown rows are counted separately. `pager who --all` or MCP
  `msg_roster(all=true)` includes history; exact aliases stay addressable.
- `pager claim` requires unheld/proven-gone. `--allow-unknown` deliberately
  permits only stale unknown holders; recent or available holders are refused.

### `pager inbox` — what is waiting, everywhere

If `ls` answers "what came to **me**", `inbox` answers "who is waiting on mail
**right now**". It resolves no session and looks at the whole store. Inboxes
with zero waiting are omitted; if there are none, it prints `nothing waiting`.

```
INBOX  WAITING  HOST
gupa   3        live
suzu   1        gone
hica   2        unknown
```

**These three columns are the contract external consumers may parse.** They
exist so that something needing a global view — a tmux status badge, say —
does not have to read the SQLite schema directly. Keeping the column count low
is how that contract stays keepable.

- `WAITING` is **by definition** the number `ls --waiting` counts for that
  inbox. They share the same predicate. Something past the automatic delivery
  window is still waiting (`expired ⊂ waiting`).
- `HOST` is decided by **pid and process start token**. `live` means the
  recorded process is still running, `gone` means it is definitely not, and
  `unknown` means there is no pid to ask about (host detection failed at attach
  time, or the alias outlived its session). **Do not treat `unknown` as
  `gone`** — that hides mail nobody has abandoned.
- `HOST` is **not a heartbeat.** `heartbeat_at` only advances when a hook runs,
  and hooks run at turn boundaries, so a session in a long turn looks stale
  while working perfectly (measured: 7 minutes). "Have we heard from this
  session recently" is a different question, and `who`'s `LAST` column answers
  it.
- **Whether to hide dead inboxes is the consumer's call.** pager only reports:
  a notifier wants to drop them, but an audit wants exactly those.

### Output for programs

An app should read these forms. A test holds each of them; new fields may be
added, so ignore the ones you do not know.

| Command | Prints |
| --- | --- |
| `pager who --json` | One object, below. `--all` works as it does for the table. |
| `pager whoami --json` | One object, below. |
| `pager peer ls --json` | An array of `name`, `store`, `pending`, `seq`; `[]` without peers. |
| `pager ls --json`, `pager send --json` | See [A person's inbox](#a-persons-inbox). |
| `pager wait` | One line, `ready` or `timeout`. See [A person's inbox](#a-persons-inbox). |
| `pager export` | JSONL, in the [archive's format](#retention-and-archive). |
| `pager relay …` | See [the transport contract](#the-transport-contract). |

A pager older than 0.10 refuses `--json` on the first three with a non-zero
exit. Names, folders and bodies come from other sessions: they are exact, and
untrusted text.

`pager who --json` prints `sessions`, latest hook first, and `hidden_unknown`,
the number of old sessions left out because nothing is known about them.

| Field | Meaning |
| --- | --- |
| `name` | What to pass to `pager send`; the session id when it has no name yet. |
| `session` | The session id. A name can move to another session, this cannot. |
| `tool`, `root` | The host tool, and the folder the session was recorded in. |
| `presence` | `available`, `gone` or `unknown`. **Decide on this one.** `gone` is said only when it is proven, and `unknown` is not `gone`. |
| `host`, `thread` | What `presence` was concluded from, as in the table. A Codex host serves many threads, so its `gone` does not mean the session is. |
| `last_seen` | RFC 3339, UTC: when a hook last ran, not whether the session is alive. |

`pager whoami --json` prints `session`, `via`, `name` and `client`. `via` says
how the session was found: `flag`, `env`, `native` or `host`. `client` is the
detected host tool, or null. With no session the other three are null and the
exit code is still 0; `name` alone is null until the session has one.

### A person's inbox

An app can give a person an inbox that sessions write to like any other:

```bash
pager attach --session <id> --tool human --root <dir>
pager alias me --session <id>
```

`<id>` is any stable id the app chooses, and `--session` is required. The session has no host process, so it
is never woken, and no agent session can claim its name. Run `attach` again from
time to time: like any session, it leaves the default `pager who` list 12 hours
after it was last recorded. The name stays addressable either way.

`pager ls --json --session <id>` prints a JSON array, `[]` when there is
nothing. **These fields are a contract**; new ones may be added.

| Field | Meaning |
| --- | --- |
| `id` | The message in this store. Pass it to `pager read`. |
| `origin_store`, `origin_id` | Where it was first written. Relaying keeps it. After `relay new-id`, this store lists its own mail under the new id. |
| `alias`, `sender_label` | The inbox it came to, and how the sender is shown. The label is chosen by the sender: untrusted text. |
| `created_at` | RFC 3339, UTC. For relayed mail, when it arrived here. |
| `state` | `waiting`, `expired`, `seen` or `delivered`. |
| `event_kind` | `update`, `result`, `failure` or `release`. |
| `src_peer` | The peer it was relayed from, or null. |
| `reply_to` | A target for `pager send` that reaches the sender, or null when nothing does. |
| `reply_session` | The local session behind `reply_to`, or null. |
| `body` | The whole body, exactly as sent. Treat it as untrusted text. |
| `approval_wanted` | The sender asks for a [signed answer](#signed-approvals). |
| `in_reply_to` | The question this answers, as `{"store", "id"}` in the sense of `origin_store` and `origin_id`, or null. |
| `approval`, `approval_reason` | What the answer is worth as an approval, or null. See [Signed approvals](#signed-approvals). |
| `question`, `signed_at` | The whole question that an `approved` or `declined` answer covers, and when the person signed it (RFC 3339, UTC). Otherwise null. |

`pager read <id>... --session <id>` marks messages as read. If any id is not in
that inbox, nothing is marked. Repeating a call is safe.

`pager read --undo <id>... --session <id>` marks them as unread, so
`ls --waiting` lists them again. Mail a hook has delivered cannot be undone, and
one such id refuses the whole call. Undoing never makes a hook deliver mail
twice. A pager older than 0.11 refuses `--undo` and changes nothing.

`pager wait --after <id> --session <id>` lets an app show new mail at once
without starting pager every few seconds. `--after` is the highest message `id`
the app has listed so far, or 0. It looks ten times a second and prints one line:

- `ready` as soon as unread mail with a higher id is in the inbox. Mail the app
  already listed does not count, so unanswered mail does not end the wait.
- `timeout` once `--timeout` has passed (a Go duration, 1s–1h, default 5m).

After either answer list the inbox and wait again: a timeout is also the moment
to notice what is not new mail, such as a name that moved here with its older
messages. **Keep stdin open** for as long as you want the answer. Once it is
closed, or when it was closed or `/dev/null` from the start, the wait stops
waiting, so it never outlives an app that died. It still prints `ready` if it
finds such mail in that moment, and otherwise ends with no output.

Only the two words are answers. No output with exit 0 means the wait was ended,
and any other exit that waiting is not available, as in a pager older than 0.12.
Go back to polling in both cases: an app that waits again at once would loop
without a pause.

To answer:

```bash
pager send <reply_to> --session <id> --human --json \
  --event <uuid> --expect-session <reply_session> -- "…"
```

- Put the body after `--`, so a body that looks like a flag stays a body.
- The result has `id`, `to`, `existing` and `notes`, and for
  [signed answers](#signed-approvals) `approval` and `approval_reason`. **A printed result means the
  message is stored**, even if the exit code is not 0.
- `--event` makes a retry safe: the same id with the same content returns the
  first message with `existing` true, and different content is refused.
- `--expect-session` exits 4 and stores nothing when another session holds the
  name by then. A retry of a stored message is found first, so it still
  succeeds. It covers storing, not reading: a stored message follows the name if
  another session claims it before reading. Leave the flag out for `name@peer`: only the other store knows who
  holds a name there.

`--human` is a claim, not proof. Any local process can make it. The poke says
`from <label> (human session)`, also when `--session` or `--label` names an agent.
The relay does not carry the claim: a peer's poke says `from <label> on <peer>` and
the sending session's tool.

`pager attach` is handled by the hook — you need it only when writing by hand
without registering hooks.

**For agent mail**, aim for one request or result in the first 50 characters.
“Please review the 2 failed login tests.” works as a first line. Put a shared
path on the next line. Keep numbers, uncertainties and exact quotes. Use
`task` and `kind` without repeating those labels in the body.

For local agent mail over 500 characters with a blank first line or one longer
than 50 characters, the sender's text result includes the character count and
a suggestion for next time. Counts use Unicode code points. This never blocks
a send or changes the body. The tip is absent for personal mail, automation,
signed approvals, relay traffic, retries of stored events and `--json` output.

**Flags may come before or after.** `pager send hica "body" --human` and
`pager send --human hica "body"` are the same. To put a word identical to a
flag name in the body, cut with `--`:
`pager send hica -- "--human is what I want to write"`. Everything after `--`
is body. An undeclared word starting with `-` is body already, so it needs no
cut.

A session **is addressed by alias.** No alias, no inbox.

### Signed approvals

`--human` proves nothing: any session on the machine can send "yes, delete it" in
the person's name. A session that must not act on another agent's word asks for an
answer that the person signed with a key only they can use.

**The session asks**, in the person's inbox, with `ask_approval: true` in MCP
`msg_send` or with `pager send me "…" --ask-approval`. It needs a session, because
the answer counts only for the session that asked.

**The answer arrives with one line that pager writes**, directly under the header
and above the quoted body:

```
[#57] from me
  approval: verified — the person approved your #12 "Deploy 1.4.2 to production?", signed 2026-12-24 05:10 UTC
> Yes, but after 18:00.
```

What a session should know about that line:

- **Only `approval: verified` is a yes**, and only when it says `approved`. It can
  also say that the person `declined`. Every other text of the line starts with `no`
  and says why.
- **Only pager's own line counts.** It starts with two spaces. A quoted line that
  says the same is something another session wrote.
- **Compare the question with the one you remember asking.** The signature proves
  what the person answered, not who asked. When the line shows only part of it, read
  the question and the answer whole with `msg_list` first: there the lines of the
  question start with `? `, the lines of the answer with `> `.
- **Check the time it was signed.** An old answer that someone put back into the store
  shows its old time.
- **Verified is not permission for more** than the question said.

A signature is good for one hour after it was made, and a question is decided once:
the first answer that fits decides it, and later ones are `repeated`.

**The person's key** is one line in `/etc/pager/approval-keys`, a name and the public
key. pager never writes this file, because a session could then add a key of its own:

```bash
sudo install -d -m 755 /etc/pager
echo "<name> <public key>" | sudo tee /etc/pager/approval-keys
sudo chmod 644 /etc/pager/approval-keys
pager approval        # shows the keys that count, or what is wrong with the file
```

The public key is the base64 of the 65-byte uncompressed P-256 point. The file and
every folder above it must belong to root and be writable by nobody else, and a
mistake in one line refuses the whole file. Compare the fingerprint that
`pager approval` prints with the one your app shows. The path is fixed: no flag or
variable changes it. Each store judges with the file of its own machine, so the key
has to be on the machine of the session that asks. On Windows pager checks no
signatures yet, and every signed answer is `unchecked`.

**An app that signs** finds the question in `pager ls --json` by `approval_wanted`
and answers it like any other mail, with four more flags:

```bash
pager send <reply_to> --session <id> --human --json \
  --event <uuid> --expect-session <reply_session> \
  --in-reply-to <origin_store>/<origin_id> --decision approve \
  --signed-at <unix ms> --signature <base64> -- "…"
```

`--decision` is `approve` or `decline`. The last three flags go together;
`--in-reply-to` alone only names the question. The signature is ECDSA P-256 with
SHA-256, in DER, over these bytes. Integers are 8 bytes, big-endian. A text is its
length in bytes as such an integer, and then its UTF-8 bytes:

| Part | Form |
| --- | --- |
| `pager approval v1` | text |
| `origin_store` of the question | text |
| `origin_id` of the question | integer |
| SHA-256 of the question's `body` | 32 bytes, without a length |
| `approve` or `decline` | text |
| The body of the answer | text |
| `--signed-at` | integer |

[`internal/approval/testdata/vector.json`](../internal/approval/testdata/vector.json)
holds one example with its bytes. Sign the `body` exactly as listed, and show the
person exactly that. Neither text may contain a line break other than `\n`, so that
two different texts never look the same.

`send --json` prints what this store made of the answer when it arrived: `approval`,
with one of the words below, and `approval_reason`. `ls --json` prints the same two
for each answer, checked again at that moment, with `question` and `signed_at`.

| `approval` | Meaning |
| --- | --- |
| `approved`, `declined` | The person signed this decision, this answer and this question. |
| `unsigned` | It answers a question that asked for approval, without a signature. |
| `invalid` | The signature does not fit the answer, the question or any key in the file. |
| `late` | It arrived more than an hour after it was signed, or more than two minutes before. |
| `repeated` | An earlier answer decided the question. |
| `not_yours` | Another session asked the question. That includes a session that took the name over. |
| `unchecked` | pager could not check it. `approval_reason` says why. |

**What is proof, and what is not.** The hook's text, `msg_list` and
`pager ls --json`, run by the session that asked, check the signature with the key
file of the machine. `send --json`, `pager export` and the archive only record what
was found when the answer arrived, in a process of the sender. Another process of the
same user can still hide an answer, change when it seems to have arrived, put an old one
back for the same question under the same id, or show it to a session that did not ask. It cannot make up a decision, an answer, a question or a
signing time that the person signed. That holds as long as the asking session runs the real `pager`;
pager does not defend against root or against a process that replaces the binary, and it
cannot know whether the app showed the person the text they signed.

An MCP server that was started before 0.14.0 checks nothing. Restart the session
before relying on an approval.

### Names are assigned automatically

After one hook run, a session gets a **four-letter name** like `hica`. It
alternates consonants and vowels so it is pronounceable, and it **means
nothing** — there is no reason for it to mean anything, and giving it meaning
would require choosing what to derive it from, a choice that silently points at
the wrong session when wrong.

Without a name, the sender label becomes a session UUID and the recipient has no
way to tell who sent it. So names are assigned without being asked for. Use
`pager who` for other names and `pager whoami` for your own.

Two syllables give 8,100 names, which is plenty for the handful of sessions one
person has open. But names are never reclaimed, so the space fills up over
years — after eight consecutive collisions the generator moves to three
syllables (six letters, 729,000 names) rather than quietly giving up and
leaving a session showing a UUID.

- **A chosen name wins.** After `pager alias review-box`, that session is
  `review-box`. The automatic name still works as an address — the session
  simply has more than one.
- **No name is issued when the host cannot be detected.** An alias copies and
  pins the workspace it was created in, so attaching one while unknown binds
  that name to the wrong workspace forever. Staying nameless and waiting for
  the next chance is better.
- **Names are never reclaimed automatically.** A name given is that session's,
  and the system will not take it away for someone else. A human taking it with
  `pager claim` works as always.

A target resolves in this order:
`exact alias → session id → pm_ref suffix → unique substring among live → unique substring overall`

**Calling by session id or pm_ref is unambiguous** even when the session has
several names — there is no wrong session to reach, so they fold to a
representative name. It does fail if different sessions match (two sessions
holding the same pm_ref). **If several substrings match**, there is no way to
know which name you meant, so it shows the candidates and fails.

**Abbreviations look at live names first.** Since names are never reclaimed,
finished sessions keep piling names up, and taking them all on at once would
make it impossible to abbreviate a name you just read from `pager who`. If it
is unique among live names, that settles it; only when none match does the
search widen to everything — which is why **you can still call a departed
session's name.** Mail you leave for a handover does not lose its destination.

### Aliases do not transfer automatically

If today's session inherited yesterday's alias in the same repository, that is
a misdelivery. Handover is **explicit**, via `pager claim`. When there is an
inbox proven available to take over, the hook mentions it once per session.
Hook age alone never makes an alias abandoned. Claims compare holder, lease
generation, heartbeat and host identity again in the UPDATE, rejecting recorded
changes during the runtime probe. This does not lock the external runtime.

## Relaying between stores

Each machine keeps its own store, and everything above stays local to it. To
reach a session on another machine, the two stores are paired as **peers** and
something you run — a **transport** — carries mail between them. pager never
opens a connection to a remote peer; the transport reads and writes relay lines.

### Addresses

`name@peer` addresses a session in the store registered as `peer`. A target
containing `@` resolves in a fixed order: an existing local alias spelled
exactly that way (names created before this rule); otherwise `name@peer` for a
registered peer; otherwise `unknown peer`. It never falls through to the
substring tiers, because `kipa@vm` quietly matching a local `kipa@vm2` would be
mail delivered to the wrong machine. New aliases may not contain `@`. A target
without `@` resolves exactly as before.

A remote send is checked and written like any other — hop and rate limits
included — and is then queued: `sent #12 to kipa@vm (hop 0, human)` / `queued
for peer vm; it leaves when the relay next runs`. It is never poked; the
receiving store wakes its own session when it imports the message. A remote
body is limited to 64 KiB.

### Pairing two stores

```bash
laptop$ pager relay id                          # → a1b2…
vm$     pager relay id                          # → c3d4…
laptop$ pager peer add vm --store c3d4…
vm$     pager peer add laptop --store a1b2…
```

Enrolling the other store's id explicitly is what makes a transport that lands
on the wrong database fail instead of delivering there. Peer names are 1–32
characters of `a-z`, `0-9` and `-`, starting with a letter or digit; upper case
is folded to lower case wherever pager takes one, so `VM` is the peer `vm`. A
name an existing alias already ends with as `@name` is refused, so it can never
be shadowed.

### The transport contract

Three commands, connected by pipes. One round in each direction:

```bash
# laptop → vm
pager relay out --peer vm | ssh vm pager relay in --peer laptop | pager relay ack --peer vm
# vm → laptop
ssh vm pager relay out --peer laptop | pager relay in --peer vm | ssh vm pager relay ack --peer laptop
```

ssh is only an example; anything that moves lines will do. What pager
guarantees holds for a transport that may **lose, repeat or cut** lines, as
long as it does not reorder them:

- `relay out` is a pure read. Until a final result is acknowledged it emits the
  same pending records in the same order every run (`--limit`, 1–1000, default
  100).
- `relay in` decides and commits each record on its own and prints one result
  line per record. A repeated record is answered as the first copy was —
  `duplicate`, or `rejected: previously rejected` — and a missing one stops the
  run (`deferred`, `gap`) until it arrives. Blank lines are skipped.
- `relay ack` validates the whole batch before changing anything, then closes
  each message that got a final result. Applying the same results twice changes
  nothing.

| Status | Final | Meaning |
| --- | --- | --- |
| `imported` | yes | Written to the recipient's inbox; the recipient is poked |
| `duplicate` | yes | Already here — a resend, or one already imported |
| `rejected` | yes | Cannot be delivered (no such alias, out-of-range hop, …); the sender gets a bounce |
| `deferred` | no | Not now: an earlier link record is missing — the run stops; resend after filling the gap |
| `refused` | no | The stream is wrong: wrong store, unknown or mismatched link, unsupported version, malformed line — the run stops |

| Exit | Meaning | Transport should |
| --- | --- | --- |
| 0 | Input consumed, or stopped on `deferred` | Carry on; retry deferred mail later |
| 1 | Database or I/O failure | Retry later |
| 2 | Protocol or configuration problem (`refused`, a `--peer` that is not registered, usage) | Stop and tell a person |
| 3 | Input ended inside a line (cut stream) | Retry the round; the cut line had no effect |

These codes belong to `relay out`, `relay in` and `relay ack`; `relay wait` has
its own, below. The other `peer` and `relay` commands exit 2 only for a usage
mistake; a refusal such as `relay new-id` with mail still waiting exits 1.

A transport should also:

- run the **same pager binary the hooks use** — under ssh, `PATH` may find a
  different one: an older binary refuses the newer database, a newer one
  migrates it underneath the hooks;
- read the commands' stdout while writing their stdin, so a pipe buffer — small
  on Windows — cannot deadlock;
- not count it as a failure when `relay out` exits with a write error because
  `relay in` stopped reading early.

### Waiting for mail

A transport that reaches the other store only by running commands on it, as
over ssh, would otherwise run `relay out` there every poll interval to learn
whether anything is waiting. `relay wait` lets it hold one command open instead:

```bash
ssh vm pager relay wait --peer laptop    # prints ready, or timeout
```

It checks for outgoing mail with one indexed lookup at startup. On Windows
it checks again every 50 ms. On macOS and Linux it watches for writes to
SQLite's write-ahead log and checks once a second even if notifications
are unavailable. It prints one LF-terminated line: `ready` as soon as some is,
or `timeout` once `--timeout` has passed (a Go duration, 1s–1h, default 5m,
counted from the start). The answer is advisory: `relay out` still decides what
is sent.

| Exit | Meaning | Transport should |
| --- | --- | --- |
| 0 | `ready` or `timeout` — or nothing, when stdin closed or SIGINT/SIGTERM came and no mail was ready | Run a round after either answer |
| 1 | The store could not be read | Retry later |
| 2 | Usage, or a `--peer` that is not registered, including one removed during the wait | Keep polling with `relay out` (below) |

A transport that uses it should:

- keep **stdin open** for as long as it wants the answer. stdin closing — ssh
  gone, transport stopped — is how wait learns nobody is listening, and it ends
  quietly. A wait started with stdin already at end of file (`</dev/null`,
  `ssh -n`) looks once and ends without waiting;
- wait only **after a round that left nothing behind**: `relay out` emitted
  nothing, or every record it emitted got a final result that `relay ack`
  applied. Mail the other store deferred is still waiting to leave, so wait
  answers `ready` for it at once, and waiting after such a round would spin;
- read **exit 2 from wait as "not available here"** and keep polling. A pager
  older than wait exits 2 for it — `unknown relay subcommand`, or `flag provided
  but not defined` for `--timeout` — and a real configuration problem still
  shows up in the rounds.

### Records

One JSON object per line, LF-terminated. pager writes pure ASCII — every
non-ASCII character as `\uXXXX` — so no console or pipe re-encoding can corrupt
it, and it reads UTF-8 with CRLF line endings and skips up to four byte-order
marks at the very start (Windows PowerShell 5.1 writes two). A line may be at
most 1 MiB; a line without its LF is incomplete and has no effect. A stream that
holds only those marks is empty, not cut.

```json
{"v":1,"kind":"msg","link":{"store":"<sender store>","id":"<link id>","seq":17},
 "origin":{"store":"<store>","id":4211},"dst_store":"<receiver store>",
 "to":"kipa","from":"sape","label":"sape","tool":"claude","hop":1,
 "sent_at":"2026-10-26T06:12:01.123Z","body":"…"}
{"v":1,"kind":"result","store":"<receiver store>","max_v":1,
 "link":{"store":"…","id":"…","seq":17},"origin_id":4211,"status":"imported"}
```

A result adds `reason` when there is something to say and `retry_after_ms` to
a `deferred` that has a time to wait for.

`link` places the record in a gap-free sequence; `origin` is the message's
identity in the store that wrote it. `from` is the sender's reply name, or
`null`; `label` and `tool` are display only, and `sent_at` is informational —
the receiver dates the message by its own clock. On a remote send the body is
limited to 64 KiB, the label to 1 KiB and the name before `@` to 128 bytes, and
`relay out` leaves out a reply name (`from`) or host name (`tool`) longer than
the receiver keeps, so no record can outgrow the line bound and block its link.
`v` is the protocol version. A field that changes what a receiver must do bumps
it even when it is only added (a receiver that ignored it would act wrongly);
purely descriptive fields may be added without a bump, and receivers ignore
fields they do not know. A sender writes the lowest version that can express a
record.

Every record says the highest version its sender can read (`max_v`). `relay in`
remembers it from each message that it imports, and `relay ack` from a matching
result for pending mail, even a refusal. A message that was repeated, rejected or held
back teaches `relay in` nothing. What is remembered is the
last thing the peer said, in either direction, so a delayed record can make it stale
until the next one.

If a message needs a higher version, `pager send` names the peer to upgrade and
leaves the queue and its sequence unchanged. After upgrading the peer, relay a basic
message in either direction to refresh the version.

[Signed approvals](#signed-approvals) add these fields to a message:

| Field | Meaning |
| --- | --- |
| `ask_approval` | `true` on a question that asks for a signed answer. |
| `in_reply_to` | `{"store", "id"}`, the question an answer belongs to. |
| `decision`, `signed_at`, `signature` | Together, on a signed answer. Only this needs v3, because a receiver that ignored it would deliver the person's decision as ordinary mail. |

and these to a result:

| Field | Meaning |
| --- | --- |
| `approval_wanted` | `true` when the stored question kept the request for approval. |
| `approval` | `{"value", "reason"}`: what the receiver made of an answer when it arrived, in the words of [the table](#signed-approvals). `reason` only with `unchecked`. It is a report, not proof. |

A repeated message is answered with the verdict of its first arrival for as long as
the message is stored.

A fresh link, including one made by `peer rebind` or `relay new-id`, starts
with the version unknown. It accepts v1 and v2 mail. A peer that has yet to
report its version or has since downgraded can still refuse a queued record.
That record and those behind it wait until the peer can read it.

### What crosses, and what is capped

- **Causal attribution crosses with the message.** Hop depth is trace data,
  not a three-reply budget. Extended events and long chains require v2 peers.
- **Transport bounds remain structural.** Payload size, framing and outbound
  batch limits remain; imports have no hourly traffic quota. Unknown remote
  work signals never establish an idle loop.
- **The recipient sees where it came from**, on a line pager writes itself —
  no label can produce or imitate it:

  ```
  [#12] from sape
    relayed from peer laptop — reply to sape@laptop
  > the parser work is yours
  ```

  Without a reply name it says `no reply address; answer in your own output`.
- **An approval that did not work comes back too**, as a bounce, once: when the other
  store took a question for ordinary mail because its pager is too old, and when a
  signed answer did not count, for example because it came late.
- **A rejection comes back as a bounce** to a name the sending session still
  holds — `your message #12 to ghost@vm was not delivered: no such alias ghost;
  live names here: kipa`. A send with no session, or from a session that holds
  no name, gets no bounce; the outcome stays on the message, in the
  `relay_result` field export shows. A bounce follows its alias like any local
  mail.

### Peer lifecycle

- `pager peer ls` shows each peer's `NAME`, the `STORE` id it was enrolled
  with, `PENDING` — mail to it that has no final result yet — and `SEQ`, the
  last sequence number used on the current link. `SEQ` is not a count of mail
  sent: `peer add`, `peer rebind` and `relay new-id` each start a new link, and
  a rebind numbers the pending mail on it from 1.
- `pager peer rm vm` is refused while mail to `vm` has no final result.
  `--force` cancels that mail and tells each sender it **may still arrive** — a
  transport may already have carried it. Cancelled mail is never sent again.
- `pager peer rebind vm --store <id>` re-pairs a peer — after the other store
  was recreated, say. Pending mail moves to a new link, renumbered from 1, and a
  result still in flight for the old link changes nothing. What was already
  carried to the old store cannot be recalled: if that store is still alive it
  may receive those messages too.
- `pager relay new-id` gives this store a new id, which **a store restored from
  a backup needs**: the restore rolls sequence numbers and message ids back
  while keeping the id, so a peer would take genuinely new mail for mail it has
  already seen. It is refused while mail is pending, because a message re-sent
  under a new id would look new to a peer that already imported it; `--force`
  cancels that mail first, telling each sender. Each peer must then
  `pager peer rebind <name> --store <new id>`.

### Limits

- A record resent after the receiving side has already pruned it — more than
  30 days after import, which needs its result to have been lost and no later
  round to have got through — is answered `rejected: previously rejected`, and
  may bounce a message that was in fact delivered.
- Relaying is one hop: a store does not forward mail it imported to a third
  store (`via` is reserved for that; a version 1 receiver rejects it).
- The roster does not list sessions in other stores; their names are learned
  from mail they send. When peers are registered, `pager who` and `msg_roster`
  end with a line naming them and when this store last saw each link work
  (`no relay seen` if never) — a local observation, not a claim that the other
  store is up.

## Environment variables

| Variable | Default | Meaning |
| --- | --- | --- |
| `PAGER_DB` | `~/.pager/msg.db` | Store location. For isolated experiments |
| `PAGER_SESSION` | — | Session resolution tier 2. Planted by the hook, inherited by child processes |
| `PAGER_CLIENT` | auto-detected | Pin the host tool (`claude`/`codex`). **An unrecognized value means "no host"** |
| `PAGER_MAX_INJECT_BYTES` | `2000` | UTF-8 bytes for the whole injected text |
| `PAGER_MAX_BATCH` | `5` | Most messages injected at once |
| `PAGER_MAX_BODY_RUNES` | adaptive | Set a positive number to cap every body at that many characters |
| `PAGER_INJECT_TTL` | `72h` | Automatic delivery window. Past it, retry stops (nothing is deleted) |
| `PAGER_LEASE` | `2m` | How long a claim is held |
| `PAGER_ARCHIVE` | on | `off` deletes without archiving. **Any value other than `off` is on** |
| `PAGER_WAKE` | on | `off` does not knock — delivery depends on hooks alone, the older behaviour. **Any value other than `off` is on** |
| `PAGER_LOOP_IDLE` | `2m` | Unchanged exchange duration before a confirmed-idle wake pause |
| `PAGER_LOOP_SIGNAL_TTL` | `2m` | Maximum age of the peer's explicit idle signal; older is unknown |

Leaving `PAGER_WAKE` on costs one directory read when no surface is available.

**Knocking claude requires the receiving session to be running with
`CLAUDE_CODE_HARBOR_KITE=1`.** pager neither sets nor requires this value; it
only observes whether the socket is registered. Without it, delivery falls back
to the hook path. Putting it in the `env` block of `~/.claude/settings.json`
applies it to every new session. It is an unannounced flag, so it may disappear
in a release — and if it does, only knocking stops, silently.

**Codex needs its CLI on PATH and the native app-server queue methods.** A thread
must have a persisted rollout, so **a session that has never run a turn cannot
be knocked.** `CODEX_HOME` selects both rollout discovery and queue state.

Pager asks the Codex daemon first, over its local control socket, when one is
already running; it never starts one. An idle thread that daemon has loaded takes
its turn at once. Without a daemon that answers within 250 ms, pager runs
`codex app-server` for the edit, and a Codex that is already open notices the
notification only when it next checks its queue, up to about 10 seconds later.

Pager keeps at most one pending notification per thread, serializing concurrent
senders with a pager-owned SQLite lock. It merges old duplicate notifications
through native queue list/delete/add APIs without editing Codex's queue database.
Every mail remains stored. Reading mail through MCP or delivering it through a
hook removes obsolete queued notifications; ordinary queued user inputs remain.
Unread mail takes priority over previously polled mail within the hook batch.
An already-consumed notification is blocked before a model request.

These queue APIs are experimental. Unsupported responses, lock failures or a
missing CLI defer the wake and preserve mail rather than adding blindly. After
upgrading pager, restart persistent MCP clients before testing the new behavior.

By default the hook reserves up to 80 characters per body and spends spare
bytes on whole messages, starting with those that need the fewest extra bytes.
Order stays the same. A preview carries the original length and a command
to read that message alone. A message marked `already read` was previously
listed by MCP or marked read. Check the ID before acting again.

## Retention and archive

Retention is 30 days, after which messages are deleted. One hook run performs
this once every 24 hours; `pager prune` runs it directly.

Mail addressed to another store is done once that store gives it a final
result. Until then it is kept however old it is: deleting it would lose it with
nobody told.

No hook delivers to [a person's inbox](#a-persons-inbox), so mail there is done
once it is read, and the 30 days count from the reading. Mail the person has not
read, or has marked as unread again, is kept.

**Nothing is deleted before it is on disk.** prune appends each row it is about
to delete to `~/.pager/archive.jsonl` and `fsync`s **before** deleting. If the
file cannot be written, nothing is deleted — a full disk turning into permanent
data loss is precisely what this is guarding against. The cost is that
**prune stops making progress while the write keeps failing, so the database
grows**, and that was judged better than silent loss. The symptom is
`pager prune` exiting with an error; the escape hatch is `PAGER_ARCHIVE=off`.

The archive file and `pager export` use the **same record format**, so
filtering is `jq`'s job and saving is the shell's — `pager export` has no
flags.

```bash
pager export | jq 'select(.alias == "hica")'
cat ~/.pager/archive.jsonl <(pager export) | awk '!seen[$0]++'   # full history, deduped
```

**Duplication is the contract — at-least-once.** Two paths can put the same
message in more than once: the process dying between fsync and delete, and a
row skipped by that delete because a reply referenced it being written again on
the next pass.

The `awk` above folds **only byte-identical lines**. A duplicate from retry is
the same row re-encoded, so its bytes match, while two different messages differ
in time and body and both survive. This is **a convenience, not a guarantee** —
delete and recreate the database and ids restart from 1, so two records
identical in every field could in principle fold into one. The archive file
itself always preserves every line.

**Two prunes serialize against each other.** The prune gate holds two things:
the once-per-24-hours interval, and the exclusion that stops two from running
at once. A manual `pager prune` bypasses only the interval and keeps the
exclusion. If a prune is already running, it does nothing and says so.

When the interval was bypassed too, two prunes **computed the same offset in
the archive file and overwrote each other.** The archive append is a file write
outside the transaction, and it writes at an absolute offset rather than with
`O_APPEND`. The result then was not a corrupt line but **silent loss** — the
file parses perfectly, records are simply gone, and those rows are deleted from
the database. A failed manual prune releases the lease immediately, so you can
fix the cause and run it again right away.

**The format is a contract.** Each line carries `"v":1`. Adding fields leaves
it alone; removing, renaming or changing the meaning of a field bumps `v`.
Nullable fields are written as `null` rather than omitted, and times are UTC
RFC3339 with milliseconds fixed at three digits. Delivery-lease bookkeeping
(`claim_*`) is not included.

One limitation: bodies are text other agents wrote, and SQLite does not
validate UTF-8. Invalid byte sequences are replaced with U+FFFD during
encoding, so **losslessness holds only for valid UTF-8 bodies.**

## Cooperative loops and important events

Pager has no default hourly send quota or three-hop conversation cutoff. Hop
and cause IDs remain attribution data; representation overflow or unreadable
causal state is still an explicit error. `--human` is the caller's declaration
of operator initiation, not authentication or a way to force a paused wake.

Mail is stored before the wake decision. An ordinary update pauses automatic
waking only when both local peers explicitly report `activity=idle`, the peer's
signal is fresh, and the same two-way bodies and progress checkpoints remain
unchanged for `PAGER_LOOP_IDLE` (default 2 minutes). A changed body/checkpoint,
working or unknown activity, a different task, stale signals, or a new human
causal epoch resets suspicion. There is no total-message counter.

Signals are optional reports, not verified semantic progress. Omitted activity
means unknown and never establishes a stalled job. Existing wrappers keep
working unchanged. Use `working` while a real job is running; only affirm `idle`
when it is not. A progress checkpoint can describe a changed test result or an
artifact revision; do not fabricate a new token or timestamp on every send.
This conservative guard cannot detect every loop, especially without signals;
the calling workflow still owns its goal and termination conditions.

`kind=result`, `failure`, and `release` are important state events. They bypass
wake pauses and take priority over ordinary updates in the next hook batch,
so a resource release is not buried behind a paused backlog. Acknowledgements
remain ordinary `update` messages. Optional stable `event_id` (`--event` in the
CLI) makes retries return the original ID, while conflicting reuse is refused.
A retry of an unread event can repair its wake; one recorded as read is not
woken again. Event IDs and priority declarations are not authentication.

```sh
pager send vige "GPU released after application exit" --session "$SESSION_ID" \
  --task gpu-job --kind release --activity idle --event gpu-job-release
```

MCP `msg_send` accepts the same optional `task`, `kind`, `activity`, `progress`
and `event_id` fields. A paused receipt explicitly says the mail is stored but
the recipient was not automatically woken: report it to the operator rather
than retrying the same exchange. The recipient sees the recorded pause reason
on its next read or normal hook delivery; manual reads remain available. A
pause never deletes mail or claims that the recipient acted.

Relay v2 carries these semantic event fields and long causal chains. Basic
messages with default metadata and hop 0..3 still use v1, and replies use the
request's compatible version. Upgrade both peers for extended events/long
chains; an older peer refuses unsupported v2 while the sender retains pending
mail. Remote work state is not inferred: unknown observation fails open. The
old 60-imports/hour quota is removed; payload/framing and outbound batch bounds
remain.

## Trust boundary

A message body is **text another agent wrote entering your context** — a
prompt-injection path. It is fundamentally data crossing a trust boundary,
which cannot be removed, only reduced:

- the sender is always shown
- the body is wrapped as a quote block and marked data, not instructions
- length is capped

Text cannot prove who wrote it. When an action needs the person's own word, ask for a
[signed approval](#signed-approvals).

pager never opens a network connection, and a store is local to one user
account. Anything that can run `pager relay in` as that user can add mail to
the store — the same authority `pager send --human` already has. A relay
transport extends the boundary to wherever it runs, so run it as the same user
and over an authenticated channel. Mail from another store is marked as such
on a line pager writes; beyond the sender's name and reply name, each cleaned
to one line, and a host name of at most 16 letters in the poke, its text stays
inside the quoted body.

## When it breaks

**Every hook path is fail-open** — exit 0, no stdout. A hook failure blocking a
session is worse than a delivery failure. The cost is that **breakage is
invisible from inside the session.**

```bash
pager whoami     # is the host detected, is a session bound, what is my name
pager who        # are other sessions visible
pager ls         # what is in the queue
pager inbox      # which inboxes have mail piling up, and is a process alive behind them
pager prune      # is the archive write failing (it fails silently in hooks)
```

`session: unattributed` means the hook has not recorded this session yet, or
host detection failed. `name: none` means the session is recorded but got no
name, usually for the same reason — failed host detection. Name issuance is
fail-open too, so it says nothing when it fails, and **these two commands are
the only window onto that.** Details in
[session-binding.md](session-binding.md).

## Out of scope

**pager does not build interrupts.** What it automates is "a human copying text
across", not "a human noticing". FIFO blocking, tmux send-keys and transcript
editing were all considered and dropped: all three have to touch the recipient
session's in-progress turn.

A tmux status badge and an overlay TUI are later steps.

## Other documents

- [../README.md](../README.md) — install and first use
- [session-binding.md](session-binding.md) — CLI resolution tiers, MCP request identity, host
  detection, isolation rules
- [hooks.md](hooks.md) — event / input / output matrix, the fail-open contract

### Native loop regression smoke test

Run `python scripts/codex-loop-smoke.py --pager /path/to/pager --codex /path/to/codex`.
It creates two persisted native Codex threads in an isolated temporary home, uses
a local deterministic Responses provider, and exercises real shell/MCP tools and
queue execution without cloud model calls. Normal work changes an actual file;
idle exchanges stop waking; a resource-release event bypasses the pause and is
deduplicated on retry. The script requires experimental queue APIs and namespaced
MCP calls (tested with Codex 0.165.0-alpha.1.2). It retains its temporary evidence.
Windows was run natively; macOS/Linux execution remains pending.

## Timer notifications and reminder rounds

Since 0.8.0, a timer can send without a sender session or a registration step:

```sh
pager send "$RECIPIENT" "$BODY" --automation gaebu-stalled \
  --task "$TEAM_KEY" --kind failure --event "$FINDING_KEY-r$ROUND"
```

Run as the same OS user as the recipients, or explicitly set `PAGER_DB` to their
store. No `PAGER_SESSION` or `CODEX_THREAD_ID` is needed; automation ignores them.
Names are 1–48 lowercase ASCII letters, digits, dots, underscores or hyphens.
Do not combine `--automation` with `--human`, `--session` or `--label`. Remote
`name@peer` targets are not supported for automation. Its fixed visible name is
`automation:<name>`, a send-only producer with no inbox or reply address. The
normal `pager: new mail for ... [pager-poke]` wake format remains unchanged.
Labels are not authenticated; use exported automation provenance when inspecting
records. The legacy `origin=human` column means no local cause, not human proof.

Event identity includes producer, resolved recipient alias, task and event ID.
For a retry, preserve body, kind, activity and progress exactly. The same event
returns its original message ID; changing those fields is refused. A read event
is not woken again. A later reminder is a new event, for example `finding-r2`.
Persist the round and its payload before retrying; give a recurrent finding a
new occurrence key after it was resolved. Event IDs allow at most 256 UTF-8 bytes
and tasks 128. Deduplication lasts while the row exists in this database, not
forever after pruning. Omitting `--event` means every send creates new mail.

Use `--kind failure` only for a genuine unresolved failure. Acknowledgements use
`update`. Timers own bounded backoff and stop conditions; pager does not schedule
reminders or apply the two-session idle-exchange guard to a send-only producer.
Automation starts hop 0; normal recipient replies still inherit their cause.

### Archives with custom database paths

The default `~/.pager/msg.db` retains `~/.pager/archive.jsonl`. Any database named
`msg.db` retains that sibling archive name. Other paths use
`<database path>.archive.jsonl`; for example `/tmp/team.db.archive.jsonl`.
Use a consistent path spelling, including case. Symlink/hardlink aliases and
case aliases to the same underlying database are outside this naming contract.

Before 0.8.0 all databases in one directory shared `archive.jsonl`. Keep that
legacy file; pager cannot safely separate its records by original database.
For full custom-DB history, include that legacy archive, the new per-DB archive
and `pager export` with the same `PAGER_DB`. Legacy history may contain records
from other databases. Upgrade every writer before relying on this separation.
Schema 7 adds the peer's relay version. Older binaries cannot open the
upgraded store. Upgrade all local clients and restart running MCP servers.
No live database downgrade is provided.
