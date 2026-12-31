# Platform validation

## Session presence policy

- Linux: Go unit/integration tests, race detector, static analysis and managed
  Codex daemon read-only WebSocket observation are exercised locally.
- The runtime observer connects only to the canonical existing local control
  socket. Missing or unsupported endpoints produce unknown thread evidence.
- macOS arm64 and Windows amd64: `CGO_ENABLED=0 go build ./cmd/pager`
  cross-compilation succeeds; native runtime checks remain pending below.
- Caller identity remains subject to the existing hook freshness and host-key
  rules. Runtime observations do not authorize a caller.

## Automation and archive paths (0.8.0)

- Linux: timer CLI send/export/hook flows and schema 5-to-6 preservation were
  exercised with isolated databases. Literal URI punctuation paths, concurrent
  archive separation and prompt recognition have regression coverage.
- macOS 26.4 arm64 (APFS), Go 1.27.4, 2026-11-16: `make test` passes natively
  (race detector, every package), including the custom archive path, literal
  URI punctuation and schema 5-to-6 tests. Gaebu 0.9.0's real-pager
  automation test (`real_pager_delivers_an_automation_report`) passes against
  this build with a scratch database. A send from launchd has not been run.
- Windows amd64: pure-Go cross-builds succeeded. Native timer execution and
  filesystem behavior remain pending below.
- Windows filename rules exclude `?`; its path regression runs on other systems.
  Literal `#` and `%` filenames are covered on every platform by the test suite.

## Store opening and layers (0.9.1)

- Linux, Go 1.27.4, 2026-12-24: `make check` passes (race detector, every
  package), and so does the pre-push hook against a scratch repository.
- macOS arm64 and Windows amd64: `go vet` passes on the sources and tests.
  Nothing was run there.

## Continuous checks (0.9.2)

- `.github/workflows/check.yml` runs `make check` natively on GitHub's current
  Linux, macOS arm64 and Windows amd64 images, with the Go version `go.mod` asks
  for. The first runs, on 2026-12-24, passed on Linux and macOS and found the
  startup credit race on Windows. 0.9.2 fixed it only in part; 0.9.3 ends it by
  keeping the credit in the database.
- The suite stands in for the hosts: no real Claude Code or Codex is reached on
  those machines.

## Codex wakes through the daemon (0.9.3)

- Linux, Codex 0.180.0, 2026-12-24: queue list, add and delete over the managed
  daemon's socket, and `pager send` to the resulting model request, run against
  an isolated `CODEX_HOME` with a stand-in model.
- macOS: only the test suite's stand-in daemon has been used.
- Windows: see the native run below.

## Waiting for new mail (0.12.0)

- Linux, 2026-12-24: 20 sends, 54 ms median and 104 ms at most from the start of
  the send to `ready`; about 10 ms of CPU for ten seconds of waiting.
- macOS, 2026-12-24, reported by the pager-box side from a build of `767dd7a`:
  75 ms median and 114 ms at most, about 50 ms of CPU for ten seconds, and the wait
  gone 13 ms after its app was killed.
- Windows: see the native run below.

## Peer relay versions (schema 7)

- Linux, 2026-12-24: schema 6 upgrade, relay results and sequence rollback
  passed under `make check`. With a scratch store and a simulated v1 result,
  the CLI refused an extended event and sent the next basic message at seq 2.
- macOS: only the test suite has run it. Windows also ran the round trip below.

## Signed approvals (0.14.0)

- Linux, 2026-12-24: the test suite runs the attack the design is about, a sender in
  a user and mount namespace whose `/etc/pager/approval-keys` is its own file. The
  answer is stored as approved there, and the session that asked is told it could not
  be checked. The bytes of `internal/approval/testdata/vector.json` were built a second
  time by an independent Python script.
- macOS and Windows: only the test suite has run it. On Windows no signature is
  checked, because pager does not read access control lists.

## Native Windows run (after 0.14.0)

Windows 11 26300 x64, Go 1.27.5, 2026-12-26, on scratch stores and an isolated
`CODEX_HOME`:

- `go test ./...`, vet, cross-vet, staticcheck and the source rules pass. `make` is
  not installed on this machine, so the steps were run one by one, without the race
  detector.
- Codex 0.180.0's managed daemon starts on Windows and listens on its Unix socket.
  Against it, with a stand-in model: loaded threads and their states, one queued
  wake for three sends, and the queue cleared once read, each in under 10 ms.
- With the daemon stopped, the wake goes through npm's `codex.cmd` in about 100 ms.
  When the caller's deadline ends first, no app-server is left behind.
- `pager wait`: 20 sends, 88 ms median and 119 ms at most from the start of the send
  to `ready`; gone 2 ms after its stdin closed.
- Automation sends, a hook delivery with Korean text and paths, and a relay round trip
  to a store in a folder named `b#1 나` came out intact. `pager approval` says that no
  signature can be checked here and exits 1.

## Pending checks

- macOS: a real key in the Secure Enclave, with `/etc` a link to `/private/etc`, from
  `sudo` to the line in a session.

- macOS and Windows: `make hooks` followed by a push. The hook needs `sh` and
  `make`, and the Makefile bash.
- macOS/Windows: run an automation send from an OS
  timer (launchd, Task Scheduler); on Windows it was run from a shell only.
  Consistent database path spelling (including case) is required; aliases of the
  same underlying file are outside the archive naming contract.


- macOS: native control-socket runtime observation and end-to-end process probes
  were not run locally; cross-compilation is checked separately.
- Linux and macOS: a Codex app-server that never answers behind npm's wrapper script.
  Only the test suite's stand-in has been used there.

## Inbox lookup and hook previews (0.15.0)

- Linux amd64: exercised the CLI, the MCP stdio protocol, read state, hook
  rendering and concurrent writes on isolated stores. Replayed delivery
  sizes with synthetic text. No live session was used as a test recipient.
- macOS arm64 and Windows amd64: local cross-vet only. Native checks run in CI.

## Delivery and relay costs (0.15.1)

- Linux amd64: compared CLI send, hook delivery, inbox counts and relay output
  on isolated database copies with a concurrent writer and wake disabled.
  Compared exported messages and outgoing relay bytes against 0.15.0. No live
  peer was contacted. Timings cover local processing only.
- macOS arm64 and Windows amd64: local cross-vet only. Native tests run in CI.

## Agent writing guidance (0.15.2)

- Linux amd64: exercised the CLI and MCP over stdio on an isolated database.
  Checked Unicode counts, full delivery, retries and machine-readable output.
- macOS arm64 and Windows amd64: local cross-vet only. Native tests run in CI.

## Relay wake-up (0.15.3)

On Linux, a second connection wrote to a watched database and two separate
pager processes relayed mail both ways between temporary homes, including
an older peer. Native macOS and Windows watcher checks run in CI. This did
not exercise network filesystems or a sleeping laptop.

## Windows relay rechecks (0.15.4)

With both database connections open, the Windows CI runner received
no log write event within three seconds. The same test passed on
Linux and macOS. Windows now uses a periodic recheck in that test and
in relay wait. This does not measure idle CPU on Windows.

## Terminal previews (0.15.5)

Linux, Go 1.27.5. In a pseudo-terminal at 40, 60, 76, 80 and 120 columns,
the command list, send synopsis and 206-message inbox fit the width. At 80
columns the longest help line went from 301 cells to 74. Piped listings,
JSON listings, exports and individual messages matched the previous build
byte for byte on the same sample. Windows and macOS received cross-vet
checks. Native terminal rendering there remains untested.
