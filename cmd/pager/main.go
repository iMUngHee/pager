// Command pager delivers messages between coding-agent sessions, across
// projects and across tools.
//
// A sender leaves a message; the recipient reads it when its session next
// runs. Delivery happens inside the recipient's hook, so there is no polling
// and no forced interruption. When the recipient is live and its host offers a
// way in, the send also pokes it so that "next time" is now rather than
// whenever its user types.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/iMUngHee/pager/internal/clock"
	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/dispatch"
	"github.com/iMUngHee/pager/internal/display"
	"github.com/iMUngHee/pager/internal/hookio"
	"github.com/iMUngHee/pager/internal/mcpsrv"
	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/relay"
	"github.com/iMUngHee/pager/internal/sessionref"
	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/version"
)

// command is one pager subcommand. This table is the single source of truth
// for both dispatch and help output, so the two cannot drift apart.
type command struct {
	name    string
	args    string
	summary string
	run     func(args []string) error
}

var commands = []command{
	{"send", "<target> <body> [--human | --automation <name>] [--session <id>] [--label <name>] [--expect-session <id>] [--json]", "Leave a message for another session", send},
	{"attach", "[--session <id>] [--tool <tool>] [--root <dir>] [--pm-ref <ref>]", "Register this session as a delivery target", attach},
	{"alias", "<name> [--session <id>]", "Point a short name at a session", alias},
	{"claim", "<name> [--session <id>] [--allow-unknown]", "Take over an unheld or proven-gone inbox", claim},
	{"ls", "[--waiting] [--expired] [--json] [--session <id>]", "List messages addressed to this session", list},
	{"read", "<id>... [--session <id>]", "Mark messages in this session's inbox as read", read},
	{"inbox", "", "List every inbox with mail waiting in it", inbox},
	{"who", "[--all]", "List recent or runtime-confirmed sessions; --all includes history", who},
	{"whoami", "[--session <id>]", "Show the session this invocation resolves to", whoami},
	{"export", "", "Write every stored message to stdout as JSONL", export},
	{"prune", "[--dry-run]", "Delete messages past the retention window", prune},
	{"hook", "<event>", "Hook adapter: deliver pending messages on stdout", hookCmd},
	{"mcp", "", "Serve the MCP stdio server", serveMCP},
	{"peer", "add <name> --store <id> | ls | rm <name> [--force] | rebind <name> --store <id>", "Manage the stores this one relays with", peerCmd},
	{"version", "", "Print the pager version and the build it came from", versionCmd},
	{"relay", "id | new-id [--force] | out --peer <p> [--limit n] | in --peer <p> | ack --peer <p> | wait --peer <p> [--timeout d]", "Move messages between stores over any transport", relayCmd},
}

// openStore opens the standard database with the real clock.
func openStore(ctx context.Context) (*store.Store, error) {
	path, err := store.DefaultPath()
	if err != nil {
		return nil, err
	}
	return store.Open(ctx, path, clock.System{})
}

// resolver wires the shared session resolver to the database. Every sending
// path uses this one construction — see docs/session-binding.md.
func resolver(st *store.Store) *sessionref.Resolver {
	return sessionref.New(func(ctx context.Context, client string, host sessionref.Instance) (string, error) {
		return st.SessionByHost(ctx, client, host.Pid, host.Start, store.DefaultStale)
	})
}

// resolveSession applies the shared resolver and returns the session id, or an
// error naming what the caller can do about it.
func resolveSession(ctx context.Context, st *store.Store, flagValue string) (string, error) {
	ref, err := resolver(st).Resolve(ctx, flagValue)
	if err != nil {
		return "", err
	}
	if !ref.Attributed() {
		return "", deliver.ErrUnattributed
	}
	return ref.SessionID, nil
}

// send leaves a message for another session, in this store or, addressed as
// name@peer, in another one. The sequence itself — resolve, write, report on
// who is behind the name — is dispatch.Send, shared with the MCP server.
func send(args []string) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	session := fs.String("session", "", "sending session id")
	human := fs.Bool("human", false, "assert this send is operator-initiated, not agent-initiated")
	automation := fs.String("automation", "", "local send-only automation name; no session registration")
	label := fs.String("label", "", "how the recipient sees the sender")
	task := fs.String("task", "", "optional cooperative task scope")
	kind := fs.String("kind", "update", "update, result, failure, or release; important events bypass wake pauses")
	activity := fs.String("activity", "unknown", "working, idle, or unknown; only affirm idle when no work is running")
	progress := fs.String("progress", "", "real tool/test/artifact checkpoint, not a per-message counter")
	event := fs.String("event", "", "stable event ID for retry idempotency")
	expect := fs.String("expect-session", "", "send only if this session still holds the name; otherwise store nothing and exit 4")
	asJSON := fs.Bool("json", false, "print the result as one JSON object")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return errors.New("usage: pager send <target> <body>")
	}
	target, body := fs.Arg(0), strings.Join(fs.Args()[1:], " ")

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	var automationFlag, conflictingFlag, expectFlag bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "automation" {
			automationFlag = true
		}
		if f.Name == "expect-session" {
			expectFlag = true
		}
		if f.Name == "session" || f.Name == "human" || f.Name == "label" {
			conflictingFlag = true
		}
	})
	if expectFlag && *expect == "" {
		return errors.New("--expect-session needs a session id; leave it out to send to whoever holds the name")
	}
	var sender string
	if automationFlag {
		if *automation == "" || conflictingFlag {
			return errors.New("--automation needs a name and cannot be combined with --session, --human or --label")
		}
	} else {
		ref, err := resolver(st).Resolve(ctx, *session)
		if err != nil {
			return err
		}
		if !ref.Attributed() && !*human {
			return deliver.ErrUnattributed
		}
		sender = ref.SessionID
	}

	res, err := dispatch.Send(ctx, st, dispatch.Request{
		Metadata: deliver.Metadata{Task: *task, Kind: *kind, Activity: *activity, Progress: *progress, EventID: *event},
		Target:   target, Body: body, Sender: sender, Label: *label, Human: *human, Automation: *automation,
		ExpectSession: *expect,
	})
	if res.Sent.ID != 0 { // stored, even if reporting on it failed
		if *asJSON {
			return errors.Join(printJSON(newSentJSON(res)), err)
		}
		fmt.Println(res.Head())
		for _, line := range res.Lines {
			fmt.Println(line)
		}
	}
	return err
}

// alias points a name at this session.
func alias(args []string) error {
	fs := flag.NewFlagSet("alias", flag.ContinueOnError)
	session := fs.String("session", "", "session id to name")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: pager alias <name>")
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	id, err := resolveSession(ctx, st, *session)
	if err != nil {
		return err
	}
	ok, err := registry.SetAlias(ctx, st, fs.Arg(0), id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%q belongs to another session; take it over with: pager claim %s", fs.Arg(0), fs.Arg(0))
	}
	fmt.Printf("%s now points at %s\n", fs.Arg(0), id)
	return nil
}

// claim takes over an alias whose holder is gone.
func claim(args []string) error {
	fs := flag.NewFlagSet("claim", flag.ContinueOnError)
	allowUnknown := fs.Bool("allow-unknown", false, "deliberately take over a stale holder whose presence is unknown")
	session := fs.String("session", "", "session id taking over")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: pager claim <name>")
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	id, err := resolveSession(ctx, st, *session)
	if err != nil {
		return err
	}
	ok, err := registry.ClaimAlias(ctx, st, fs.Arg(0), id, store.DefaultStale, presence.NewProbe(), registry.ClaimOptions{AllowUnknown: *allowUnknown})
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("cannot take over %q: it does not exist, its holder is available/recent/unknown, the recorded holder changed, or it belongs to another workspace; --allow-unknown permits only stale unknown holders", fs.Arg(0))
	}
	fmt.Printf("%s is now yours\n", fs.Arg(0))
	return nil
}

// list shows what is addressed to this session.
func list(args []string) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	session := fs.String("session", "", "session id to list for")
	waiting := fs.Bool("waiting", false, "show only messages not delivered yet")
	expired := fs.Bool("expired", false, "show only messages past the automatic delivery window")
	asJSON := fs.Bool("json", false, "print whole messages as a JSON array")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	id, err := resolveSession(ctx, st, *session)
	if err != nil {
		return err
	}
	messages, err := deliver.List(ctx, st, id, deliver.FilterFrom(*waiting, *expired), deliver.LimitsFromEnv())
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(newListedJSON(messages))
	}
	if len(messages) == 0 {
		fmt.Println("nothing here")
		return nil
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tINBOX\tFROM\tSTATE\tBODY")
	for _, m := range messages {
		fmt.Fprintf(tw, "#%d\t%s\t%s\t%s\t%s\n", m.ID, display.Line(m.Alias), display.Label(m.Sender), m.State(), firstLine(m.Body))
		if m.PauseReason != "" {
			fmt.Fprintf(tw, "\t\t\t\t%s\n", deliver.PauseSummary(m.PauseReason))
		}
		// Under the BODY column, on a row with no id: a row pager did not write
		// cannot look like this one.
		if line := deliver.ProvenanceLine(m.SrcPeer, m.SrcFrom); line != "" {
			fmt.Fprintf(tw, "\t\t\t\t%s\n", line)
		}
	}
	return tw.Flush()
}

// read marks messages in this session's inbox as read.
//
// It is separate from ls so that looking never consumes mail: an app lists as
// often as it likes and marks only what a person opened.
func read(args []string) error {
	fs := flag.NewFlagSet("read", flag.ContinueOnError)
	session := fs.String("session", "", "session id whose inbox holds the messages")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("usage: pager read <id>... [--session <id>]")
	}
	ids := make([]int64, fs.NArg())
	for i, arg := range fs.Args() {
		id, err := strconv.ParseInt(strings.TrimPrefix(arg, "#"), 10, 64)
		if err != nil || id < 1 {
			return fmt.Errorf("%q is not a message id", arg)
		}
		ids[i] = id
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	owner, err := resolveSession(ctx, st, *session)
	if err != nil {
		return err
	}
	n, err := deliver.MarkRead(ctx, st, owner, ids)
	if err != nil {
		return err
	}
	fmt.Printf("%d message(s) marked as read\n", n)
	if err := dispatch.ClearWakes(ctx, st, owner); err != nil {
		fmt.Printf("note: pending wake cleanup was deferred (%v)\n", err)
	}
	return nil
}

// inbox shows every inbox with mail waiting in it, across the whole store.
//
// It resolves no session, and that is the point: `ls` answers "what is
// addressed to me", this answers "who is waiting on mail right now". Nothing
// did — List is scoped to one session, who counts nothing, and export dumps
// delivered mail too — so a caller wanting the global picture had to run one
// command per session, which is too expensive at the refresh rate a
// notification needs. The tmux status badge in ~/.config read pager's SQLite
// tables directly instead, which is a dependency on names this project is free
// to change. These three columns are what replaces it.
func inbox(args []string) error {
	fs := flag.NewFlagSet("inbox", flag.ContinueOnError)
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	// Refused rather than ignored, on export's reasoning: silently listing
	// everything in response to `pager inbox --live` would look like the flag
	// worked.
	if fs.NArg() > 0 {
		return fmt.Errorf("inbox takes no arguments (got %q)", fs.Arg(0))
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	boxes, err := deliver.Inboxes(ctx, st)
	if err != nil {
		return err
	}
	if len(boxes) == 0 {
		fmt.Println("nothing waiting")
		return nil
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "INBOX\tWAITING\tHOST")
	for _, b := range boxes {
		fmt.Fprintf(tw, "%s\t%d\t%s\n", display.Line(b.Alias), b.Waiting,
			presence.ObserveHost(ctx, presence.Session{HostPID: b.HostPid, HostStart: b.HostStart}).Host)
	}
	return tw.Flush()
}

func firstLine(body string) string {
	lines := display.BodyLines(body)
	line := display.Line(lines[0]) // a terminal acts on escapes; show them instead
	if len(lines) > 1 {
		return line + " …"
	}
	return line
}

// export writes the whole database to stdout as JSONL.
//
// It takes no flags on purpose. Prune's archive uses the same record shape, so
// filtering is jq's job and saving is the shell's:
//
//	pager export > backup.jsonl
//	pager export | jq 'select(.alias == "gupa")'
//	cat ~/.pager/archive.jsonl <(pager export) | awk '!seen[$0]++'
//
// Nor is there a session to resolve: this dumps one local user's database
// whole, so there is nobody to attribute the call to.
//
// Unknown arguments are refused rather than ignored. Quietly dumping everything
// in response to `pager export --since 3d` would look like the flag worked.
func export(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("export takes no arguments (got %q) — filter the output with jq instead", args[0])
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	_, err = st.ExportAll(ctx, os.Stdout)
	return err
}

// prune deletes messages past the retention window.
func prune(args []string) error {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "report what would be deleted, delete nothing")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	res, err := st.PruneNow(ctx, store.DefaultRetention, *dryRun)
	if err != nil {
		return err
	}
	if *dryRun {
		fmt.Printf("%d message(s) would be deleted\n", res.Deleted)
		return nil
	}
	// A prune under way holds the lease, and joining it would mean two processes
	// appending to the archive at the same offset. Saying so beats printing "0
	// message(s) deleted", which reads as "nothing was expired".
	if !res.Ran {
		fmt.Println("another prune is already running — nothing was deleted")
		return nil
	}
	fmt.Printf("%d message(s) deleted\n", res.Deleted)
	return nil
}

// serveMCP runs the MCP stdio server until the client disconnects.
func serveMCP([]string) error {
	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	return mcpsrv.New(st).Serve(ctx, os.Stdin, os.Stdout)
}

// hookCmd runs one hook invocation and always succeeds.
//
// Nothing it can encounter is worth failing over: a non-zero exit or a stray
// line on stderr reaches the host, and a paging system that disrupts the
// sessions it pages is worse than one that quietly delivers nothing. The
// timeout exists for the same reason — a wedged database must not hold the
// session open.
func hookCmd(args []string) error {
	var event string
	if len(args) > 0 {
		event = args[0]
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookio.Deadline)
	defer cancel()
	hookio.Run(ctx, event, os.Stdin, os.Stdout)
	return nil
}

// attach records the calling session and binds it to the host process, which
// is what every later host-based lookup reads. In normal operation the hook
// does this on every event; the command exists for setup and for verifying the
// binding by hand.
func attach(args []string) error {
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	session := fs.String("session", "", "session id (required unless PAGER_SESSION is set)")
	tool := fs.String("tool", "", "host tool: claude or codex, or human for a person's inbox (default: the detected host)")
	root := fs.String("root", "", "workspace root (default: the working directory)")
	pmRef := fs.String("pm-ref", "", "optional KEY/id to address this session by")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	ref, err := resolver(st).Resolve(ctx, *session)
	if err != nil {
		return err
	}
	// attach establishes the binding that the host tier reads, so it cannot
	// use that tier to learn its own identity.
	if ref.Source != sessionref.SourceFlag && ref.Source != sessionref.SourceEnv {
		return errors.New("attach needs an explicit session: pass --session or set PAGER_SESSION")
	}

	// Hooks plant PAGER_SESSION in what an agent runs. Taking a person's inbox
	// from it would turn that agent's own session into the inbox.
	if *tool == store.ToolHuman && ref.Source != sessionref.SourceFlag {
		return errors.New("--tool human needs an explicit --session")
	}

	rec := store.SessionRecord{
		ID: ref.SessionID, Tool: *tool, Root: *root, PMRef: *pmRef,
		HostClient: ref.Client, HostPid: ref.Host.Pid, HostStart: ref.Host.Start,
	}
	if rec.Tool == "" {
		if ref.Client == sessionref.Unknown {
			return errors.New("no host detected, so --tool is required")
		}
		rec.Tool = ref.Client
	}
	if rec.Root == "" {
		if rec.Root, err = os.Getwd(); err != nil {
			return fmt.Errorf("resolve working directory: %w", err)
		}
	}
	if err := st.RecordSession(ctx, rec); err != nil {
		return err
	}

	fmt.Printf("attached %s (%s) at %s\n", rec.ID, rec.Tool, rec.Root)

	// Name it here too. Hooks are the usual path, but setting a session up by
	// hand is a documented one, and a session that stays nameless is exactly
	// the situation this avoids — its messages would arrive signed with a UUID.
	//
	// Failing to name it does not fail the command, on the same judgement that
	// makes hookio drop this error: an unnamed session still works, it is only
	// harder to talk about. By this point RecordSession has already succeeded,
	// so returning here would report a completed attach as a failure — and it
	// would swallow the host warning below, which is the more actionable of the
	// two things that can be wrong.
	name, _, err := registry.EnsureAutoAlias(ctx, st, rec.ID)
	switch {
	case err != nil:
		fmt.Printf("warning: this session has no name yet: %v\n", err)
	case name != "":
		fmt.Printf("name:     %s\n", display.Line(name))
	}

	if !ref.Host.Valid() && rec.Tool != store.ToolHuman {
		fmt.Println("warning: no host process detected — this session is reachable only via --session or PAGER_SESSION")
	}
	return nil
}

// who lists the sessions to address, and says which of them anyone is still
// behind.
//
// This is how a person learns the names to address. A session is named without
// being asked, which is what makes paging possible at all, but a name nobody
// can see is a name nobody will use.
//
// Membership and liveness are separate answers here — see Roster and HostState.
// The rendering is shared with the msg_roster MCP tool so the two surfaces
// cannot answer the same question differently.
func who(args []string) error {
	fs := flag.NewFlagSet("who", flag.ContinueOnError)
	all := fs.Bool("all", false, "include historical sessions whose presence is unconfirmed")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	entries, err := registry.Roster(ctx, st, store.DefaultStale, presence.NewProbe(), registry.RosterOptions{All: *all})
	if err != nil {
		return err
	}
	seen, err := peers.Observed(ctx, st)
	if err != nil {
		return err
	}
	fmt.Print(registry.FormatRoster(entries, st.Now(), false))
	fmt.Print(peers.FormatFooter(seen, st.Now()))
	return nil
}

// whoami reports what this invocation resolves to. It prints the detected host
// separately from the session because the two fail independently: a detected
// host with no session means nothing has recorded one yet, while no detected
// host means the ancestry walk itself came up empty.
func whoami(args []string) error {
	fs := flag.NewFlagSet("whoami", flag.ContinueOnError)
	session := fs.String("session", "", "session id to attribute this invocation to")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	ref, err := resolver(st).Resolve(ctx, *session)
	if err != nil {
		return err
	}

	if ref.Host.Valid() {
		fmt.Printf("host:    %s pid=%d start=%d\n", ref.Client, ref.Host.Pid, ref.Host.Start)
	} else {
		fmt.Println("host:    not detected")
	}
	if !ref.Attributed() {
		fmt.Println("session: unattributed — sending needs --session, PAGER_SESSION, or --human")
		return nil
	}
	fmt.Printf("session: %s (via %s)\n", ref.SessionID, ref.Source)

	// The name is printed separately from the session id because it is the
	// part a person uses, and because its absence is the symptom worth seeing:
	// a session with no name is one whose hooks have not run, or whose host
	// was never detected.
	name, err := registry.PrimaryAlias(ctx, st, ref.SessionID)
	if err != nil {
		return err
	}
	if name == "" {
		fmt.Println("name:    none — it is assigned once a hook runs with the host detected")
		return nil
	}
	fmt.Printf("name:    %s\n", display.Line(name))
	return nil
}

// versionCmd prints the release version and, when the toolchain recorded it,
// the commit or module version the binary was built from.
func versionCmd(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("version takes no arguments")
	}
	fmt.Println("pager " + version.String())
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "pager: %v\n", err)
		os.Exit(exitCode(err))
	}
}

// exitCode is the status a failed command ends with.
//
// The relay commands are driven by a transport rather than a person, and it
// needs to tell a cut stream it may simply retry (3) from a refusal someone has
// to look at (2). An app answering for a person needs to tell a recipient that
// changed (4), which only the person can settle. Everything else is 1.
func exitCode(err error) int {
	var exit *relay.ExitError
	switch {
	case errors.As(err, &exit):
		return exit.Code
	case errors.Is(err, deliver.ErrHolderChanged):
		return 4
	default:
		return 1
	}
}

func run(argv []string) error {
	if len(argv) == 0 {
		usage(os.Stdout)
		return nil
	}
	switch argv[0] {
	case "-h", "--help", "help":
		usage(os.Stdout)
		return nil
	case "--version":
		return versionCmd(argv[1:])
	}
	for _, c := range commands {
		if c.name == argv[0] {
			return c.run(argv[1:])
		}
	}
	usage(os.Stderr)
	return fmt.Errorf("unknown command %q", argv[0])
}

func usage(w *os.File) {
	fmt.Fprint(w, "pager — message delivery between coding-agent sessions.\n\n"+
		"Usage:\n  pager <command> [flags]\n\nCommands:\n")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range commands {
		fmt.Fprintf(tw, "  %s %s\t%s\n", c.name, c.args, c.summary)
	}
	tw.Flush()
	fmt.Fprint(w, "\nSession binding: see docs/session-binding.md.\n"+
		"A send with no resolvable session is rejected unless --human or --automation is given.\n")
}
