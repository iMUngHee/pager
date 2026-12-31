package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/dispatch"
	"github.com/iMUngHee/pager/internal/display"
	"github.com/iMUngHee/pager/internal/presence"
)

// send leaves a message for another session, in this store or, addressed as
// name@peer, in another one. The sequence itself — resolve, write, report on
// who is behind the name — is dispatch.Send, shared with the MCP server.
func send(args []string) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: pager send <target> <body> [flags]")
		fmt.Fprintln(fs.Output(), dispatch.AgentWritingGuide)
		fs.PrintDefaults()
	}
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
	ask := fs.Bool("ask-approval", false, "ask the person for a signed answer; needs a session")
	inReplyTo := fs.String("in-reply-to", "", "the question this answers, as <origin_store>/<origin_id>")
	decision := fs.String("decision", "", "approve or decline; with --signed-at and --signature")
	signedAt := fs.Int64("signed-at", 0, "when the answer was signed, in Unix milliseconds")
	signature := fs.String("signature", "", "the person's signature over the answer, in base64")
	asJSON := fs.Bool("json", false, "print the result as one JSON object")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return errors.New("usage: pager send <target> <body>")
	}
	target, body := fs.Arg(0), strings.Join(fs.Args()[1:], " ")
	reply, err := parseReply(*inReplyTo, *decision, *signedAt, *signature)
	if err != nil {
		return err
	}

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
		ExpectSession: *expect, ApprovalWanted: *ask, Reply: reply, Keys: approvalKeys,
	})
	if res.Sent.ID != 0 { // stored, even if reporting on it failed
		if *asJSON {
			return errors.Join(printJSON(newSentJSON(res)), err)
		}
		fmt.Println(res.Report())
	}
	return err
}

// parseReply reads the flags that tie an answer to its question. Whether they
// belong together is deliver's to say.
func parseReply(question, decision string, signedAt int64, signature string) (deliver.Reply, error) {
	r := deliver.Reply{SignedAt: signedAt}
	var err error
	if question != "" {
		store, id, _ := strings.Cut(question, "/")
		r.Store = store
		if r.ID, err = strconv.ParseInt(id, 10, 64); err != nil {
			return r, fmt.Errorf("--in-reply-to %q is not <origin_store>/<origin_id>", question)
		}
	}
	if decision != "" {
		if r.Decision, err = approval.ParseDecision(decision); err != nil {
			return r, err
		}
	}
	if signature != "" {
		if r.Signature, err = approval.ParseSignature(signature); err != nil {
			return r, err
		}
	}
	return r, nil
}

func messageID(raw string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimPrefix(raw, "#"), 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%q is not a message id", raw)
	}
	return id, nil
}

func show(args []string) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	session := fs.String("session", "", "session id to list for")
	asJSON := fs.Bool("json", false, "print a one-message JSON array")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: pager show <id> [--json] [--session <id>]")
	}
	id, err := messageID(fs.Arg(0))
	if err != nil {
		return err
	}
	return printMail(*session, deliver.Selection{ID: id}, *asJSON)
}

// list shows what is addressed to this session.
func list(args []string) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	session := fs.String("session", "", "session id to list for")
	waiting := fs.Bool("waiting", false, "show only messages not delivered yet")
	expired := fs.Bool("expired", false, "show only messages past the automatic delivery window")
	asJSON := fs.Bool("json", false, "print whole messages as a JSON array")
	var after int64
	fs.Func("after", "show messages newer than this local id", func(raw string) error {
		n, err := strconv.ParseInt(strings.TrimPrefix(raw, "#"), 10, 64)
		if err != nil || n < 0 {
			return fmt.Errorf("expected a non-negative message number, got %q", raw)
		}
		after = n
		return nil
	})
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}

	if fs.NArg() != 0 {
		return errors.New("use pager show <id> for a single message")
	}
	return printMail(*session, deliver.Selection{Filter: deliver.FilterFrom(*waiting, *expired), After: after}, *asJSON)
}

func printMail(session string, sel deliver.Selection, asJSON bool) error {
	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	id, err := resolveSession(ctx, st, session)
	if err != nil {
		return err
	}
	messages, err := deliver.ListMatching(ctx, st, id, sel, deliver.LimitsFromEnv())
	if err != nil {
		return err
	}
	if sel.ID != 0 && len(messages) == 0 {
		return fmt.Errorf("message #%d not found in this inbox", sel.ID)
	}
	if asJSON {
		return printJSON(newListedJSON(messages))
	}
	if len(messages) == 0 {
		fmt.Println("nothing here")
		return nil
	}

	if sel.ID != 0 {
		var sb strings.Builder
		deliver.WriteListing(&sb, messages, approvalKeys)
		for line := range strings.SplitSeq(strings.TrimSuffix(sb.String(), "\n"), "\n") {
			if _, err := fmt.Println(display.Line(line)); err != nil {
				return err
			}
		}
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
	undo := fs.Bool("undo", false, "mark the messages as unread again")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("usage: pager read <id>... [--undo] [--session <id>]")
	}
	ids := make([]int64, fs.NArg())
	for i, arg := range fs.Args() {
		id, err := messageID(arg)
		if err != nil {
			return err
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
	if *undo {
		n, err := deliver.MarkUnread(ctx, st, owner, ids)
		if err != nil {
			return err
		}
		fmt.Printf("%d message(s) marked as unread\n", n)
		return nil
	}
	n, err := deliver.MarkRead(ctx, st, owner, ids)
	if err != nil {
		return err
	}
	fmt.Printf("%d message(s) marked as read\n", n)
	if err := dispatch.ClearWakes(ctx, st, owner); err != nil {
		fmt.Printf("note: pending wake cleanup was deferred (%s)\n", display.Line(err.Error()))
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

// waitCmd holds on until there is mail an app has not listed yet, so that the
// app does not have to start pager again and again to find out.
func waitCmd(args []string) error {
	start := time.Now()
	fs := flag.NewFlagSet("wait", flag.ContinueOnError)
	session := fs.String("session", "", "session id whose inbox to watch")
	after := fs.Int64("after", -1, "the highest message id already listed, or 0")
	timeout := fs.Duration("timeout", deliver.DefaultWait, fmt.Sprintf("longest to wait (%v-%v)", deliver.MinWait, deliver.MaxWait))
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() != 0 || *after < 0 {
		return errors.New("usage: pager wait --after <id> [--timeout d] [--session <id>]")
	}
	if *timeout < deliver.MinWait || *timeout > deliver.MaxWait {
		return fmt.Errorf("--timeout must be between %v and %v (got %v)", deliver.MinWait, deliver.MaxWait, *timeout)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	id, err := resolveSession(ctx, st, *session)
	if err != nil {
		return err
	}
	ctx, cancel := whileStdinOpen(ctx)
	defer cancel()
	answer, err := deliver.WaitNew(ctx, st, id, *after, start.Add(*timeout))
	if err != nil || answer == "" {
		return err
	}
	fmt.Println(answer)
	return nil
}
