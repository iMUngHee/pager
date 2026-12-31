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
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/iMUngHee/pager/internal/clock"
	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/display"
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
	{"send", "<target> <body> [--human | --automation <name>] [--session <id>] [--label <name>] [--expect-session <id>] [--ask-approval] [--in-reply-to <store>/<id> [--decision approve|decline --signed-at <ms> --signature <base64>]] [--json]", "Leave a message for another session", send},
	{"attach", "[--session <id>] [--tool <tool>] [--root <dir>] [--pm-ref <ref>]", "Register this session as a delivery target", attach},
	{"alias", "<name> [--session <id>]", "Point a short name at a session", alias},
	{"claim", "<name> [--session <id>] [--allow-unknown]", "Take over an unheld or proven-gone inbox", claim},
	{"show", "<id> [--json] [--session <id>]", "Show one whole inbox message without marking it read", show},
	{"ls", "[--after <id>] [--waiting] [--expired] [--json] [--session <id>]", "List messages addressed to this session", list},
	{"read", "<id>... [--undo] [--session <id>]", "Mark messages in this session's inbox as read, or as unread again", read},
	{"wait", "--after <id> [--timeout d] [--session <id>]", "Wait until new mail comes to this session, for an app", waitCmd},
	{"approval", "", "Show whose signed answers count as an approval on this machine", approvalCmd},
	{"inbox", "", "List every inbox with mail waiting in it", inbox},
	{"who", "[--all] [--json]", "List recent or runtime-confirmed sessions; --all includes history", who},
	{"whoami", "[--session <id>] [--json]", "Show the session this invocation resolves to", whoami},
	{"export", "", "Write every stored message to stdout as JSONL", export},
	{"prune", "[--dry-run]", "Delete messages past the retention window", prune},
	{"hook", "<event>", "Hook adapter: deliver pending messages on stdout", hookCmd},
	{"mcp", "", "Serve the MCP stdio server", serveMCP},
	{"peer", "add <name> --store <id> | ls [--json] | rm <name> [--force] | rebind <name> --store <id>", "Manage the stores this one relays with", peerCmd},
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
		// Agents read this too, and it may quote what another session stored.
		fmt.Fprintf(os.Stderr, "pager: %s\n", display.Line(err.Error()))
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
