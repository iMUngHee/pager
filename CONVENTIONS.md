# Conventions

The rules for changing pager. [ARCHITECTURE.md](ARCHITECTURE.md) describes the
structure they protect.

When two sources disagree, the first one here wins: a decision with its reason in
ARCHITECTURE.md or in this file, a contract in docs/, then the guides below, then
what the toolchain does by default. Code that already does something else is not
an argument for doing it again.

Guides followed: [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments)
(CRC below), [Google Go best practices](https://google.github.io/styleguide/go/best-practices)
(GBP) and [SQLite transactions](https://www.sqlite.org/lang_transaction.html).
Not followed: GBP's option structs and variadic options as a default, for the
reason in the rule on parameters.

Each rule ends with what enforces it, or why nothing does.

## Structure

- A package imports only what the `layers` table allows. When a lower package
  needs something from above, pass it the value or a function.
  [check: TestLayers]
- SQL drivers, sockets, HTTP and child processes stay in the packages listed for
  them, and statements run only in the packages that own rows.
  [check: TestConfinedImports, TestStoreAccess]
- `deliver.insert` is the only place a message row is created. With several, a new
  column has to be remembered in each.
  [check: TestOneMessageInsert]
- A package is named for what it owns, never `util`, `common`, `helpers` or
  `types` (CRC, Package Names).
  [unchecked: a new package needs a layer, and the reviewer of that line judges its name]
- An interface is declared by the package that calls it, once there are two
  implementations; one function is passed as a function (CRC, Interfaces).
  [unchecked: whether a second implementation is real is a judgment]
- A parameter that changes what an operation does is required and visible at the
  call. Nothing public exists only for a test: `dispatch.Send` fixes its hosts
  and tests call `send`.
  [unchecked: only a reader can tell a test seam from a choice callers have]

## State

- Decide and write in the same step: a condition in the statement, or a check
  inside `Store.WriteTx`. Another process can change anything read before that.
  [unchecked: no tool can tell which earlier read a write depends on]
- A lookup takes a `store.Querier`, so that the same function answers inside a
  transaction.
  [unchecked: a lookup that also writes legitimately takes the store]
- No host is asked and nothing is printed while a write transaction is open.
  SQLite allows one writer, and every session shares the file.
  [unchecked: the call can be several functions away from the transaction]
- What a hook asks on every run and is mostly answered no takes no write lock:
  whether to migrate, to prune, or to take a startup credit.
  [check: TestOpeningACurrentDatabaseNeedsNoWriteLock, TestAClosedPruneGateNeedsNoWriteLock, TestAnAbsentStartupCreditNeedsNoWriteLock]
- A released migration is never edited, and a new one never drops or renames a
  table or a column. Old binaries keep running on the new schema.
  [check: TestMigrationsAreAppendOnly, TestMigrationsAreAdditive]
- Stored times come from `Store.Now`, and an operation that compares several rows
  reads it once.
  [check: TestWallClock, TestResolveTargetJudgesEveryCandidateAtOneTime]

## Failure

- Once a message is stored, whatever fails next is reported with its id.
  [check: TestSendReportsTheMessageWhenLaterLookupsFail, TestSendReportsTheMessageWhenSenderToolFails]
- A hook exits 0 and prints nothing when it cannot do its work.
  [check: TestFailsOpenOnBadInput, TestFailsOpenOnUnusableDatabase]
- An error says what was being done, starts in lower case and wraps its cause
  with `%w` when a caller may test for it (CRC, Error Strings; GBP, Error
  handling). An ignored error has its reason beside it.
  [unchecked: staticcheck covers the case, but the wording and the reason need a reader]
- Text that another session wrote is printed through `display`. That is every value
  read from the store, also one a CHECK clause seems to limit, and every error that may
  quote one. A new command, hook output or MCP tool that prints is added to the check.
  [check: TestNoStoredTextLooksLikeAnApproval, TestErrorsOfCommandsStayOnOneLine, TestErrorsStayOnOneLine]

## Output

- What another program reads has a `--json` form under "Output for programs" in
  docs/reference.md, and its fields are only ever added to. A table is for
  people, but apps written before that form still parse `who`, `whoami`,
  `inbox` and `peer ls`, so their columns and lines stay too.
  [check: TestJSONFieldsThatAppsRead, TestTextThatAppsRead, TestWhoPrintsTheColumnContract]

## Cost

- A host that can make pager wait is asked only when its answer can change the
  result.
  [check: TestSendObservesThreadsOnlyForAQuietFragment, TestOrphanHintDoesNotAskTheCodexDaemon]
- A change made for speed states the measurement before and after, on a store of
  realistic size and with another process writing. Without one it is a
  simplification or nothing.
  [unchecked: the numbers belong in the commit message, where a reviewer reads them]

## Tests

- A test never reaches a real session or the real inbox. A package that can wake
  a host sets `PAGER_WAKE=off` in its `TestMain`.
  [check: TestHostsPinned]
- A test of a race or a boundary moves the clock or takes the lock itself; it
  does not sleep and hope.
  [unchecked: some process tests must wait for a real timeout]
- A new check in `internal/policy` comes with a violation it rejects and the
  closest change it accepts, in `TestChecksCatchWhatTheyName`.
  [unchecked: a reviewer sees both in the same file as the check]

## Text

- Go sources are formatted and pass vet and staticcheck, on every supported
  system.
  [check: make check-format, make vet, make staticcheck, make cross-vet]
- A comment gives the constraint or the reason the code cannot show. It describes
  the code as it is, and never points at a local planning file.
  [check: TestNoWorkArtifacts]
- README.md and everything in docs/ have a Korean version that changes with
  them.
  [check: TestDocsHaveKorean]
- A version bump comes with its CHANGELOG.md entry.
  [check: TestChangelogHasCurrentVersion]
- What was run on which system, and what was only reasoned about, goes into
  PLATFORMS.md.
  [unchecked: only the person who ran it knows]
- A commit subject is imperative and says what changes; the body says why.
  [unchecked: judged by whoever reads the history]

## Keeping the rules

- When a change is corrected, make the mistake impossible at the first level that
  can: structure or a type, then a check whose message names the fix, then a test,
  then a sentence here. Show a new check failing on the real mistake first.
  [unchecked: which level fits is the judgment being asked for]
- Existing code is evidence, not precedent. New code follows these rules even
  where its neighbours do not.
  [unchecked: applies to rules a reviewer enforces]
- A correction the gate cannot catch yet goes into LESSONS.md, created with its
  first entry: what went wrong, why, the evidence, and what would catch it. The
  second time it happens it becomes a check or a rule, and the entry goes.
  [unchecked: recognising a repeat takes a reader]
- A rule, check or document whose mistake can no longer happen is removed. A
  decided entry in ARCHITECTURE.md's open decisions moves to Decisions, or to the
  check that carries it, in the same change.
  [unchecked: noticing that a rule is obsolete takes a reader]
