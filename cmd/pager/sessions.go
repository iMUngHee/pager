package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/iMUngHee/pager/internal/display"
	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/sessionref"
	"github.com/iMUngHee/pager/internal/store"
)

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
		fmt.Printf("warning: this session has no name yet: %s\n", display.Line(err.Error()))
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
// Membership and liveness are separate answers here — see registry.Roster. The
// rendering is shared with the msg_roster MCP tool so the two surfaces
// cannot answer the same question differently.
func who(args []string) error {
	fs := flag.NewFlagSet("who", flag.ContinueOnError)
	all := fs.Bool("all", false, "include historical sessions whose presence is unconfirmed")
	asJSON := fs.Bool("json", false, "print the sessions as one JSON object")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	view, err := registry.Roster(ctx, st, store.DefaultStale, presence.NewProbe(), registry.RosterOptions{All: *all})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(newRosterJSON(view))
	}
	seen, err := peers.Observed(ctx, st)
	if err != nil {
		return err
	}
	fmt.Print(registry.FormatRoster(view, st.Now(), false))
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
	asJSON := fs.Bool("json", false, "print the answer as one JSON object")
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

	// The name is separate from the session id because it is the part a person
	// uses, and because its absence is the symptom worth seeing: a session with
	// no name is one whose hooks have not run, or whose host was never detected.
	var name string
	if ref.Attributed() {
		if name, err = registry.PrimaryAlias(ctx, st, ref.SessionID); err != nil {
			return err
		}
	}
	if *asJSON {
		return printJSON(newWhoamiJSON(ref, name))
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
	fmt.Printf("session: %s (via %s)\n", display.Line(ref.SessionID), ref.Source)
	if name == "" {
		fmt.Println("name:    none — it is assigned once a hook runs with the host detected")
		return nil
	}
	fmt.Printf("name:    %s\n", display.Line(name))
	return nil
}
