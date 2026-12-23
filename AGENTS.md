# Working on pager

pager delivers messages between coding-agent sessions on one machine through a
SQLite file. [README.md](README.md) says what it does for its users.

Read before changing code:

- [ARCHITECTURE.md](ARCHITECTURE.md): which package owns what, the layers, how to
  extend each part, open decisions
- [CONVENTIONS.md](CONVENTIONS.md): the rules, and what enforces each

```bash
make hooks       # once per clone: run the full gate before every push
make check-fast  # while working: format, vet, staticcheck, source rules
make check       # before handing over: also other systems and every test
make fmt         # fix formatting
```

The hook checks the commit that is checked out and refuses to push another one, so
push a branch from its own checkout. A checkout older than the hook has no file to
run and pushes unchecked. After a push, `.github/workflows/check.yml` runs the same
gate on Linux, macOS and Windows.

The tests need a C toolchain on Linux, for the race detector. The first
staticcheck run downloads it.

Your own session may be using the installed pager. Try a build on a scratch
store, with pokes off:

```bash
PAGER_DB="$(mktemp -d)/msg.db" PAGER_WAKE=off go run ./cmd/pager who
```

`make build` and `make reinstall` replace the binary that live sessions run; use
them only when asked to install.

When a check fails, its message names the fix. When a reviewer corrects something
no check caught, follow "Keeping the rules" in CONVENTIONS.md: a check if one can
decide it, otherwise an entry in LESSONS.md.
