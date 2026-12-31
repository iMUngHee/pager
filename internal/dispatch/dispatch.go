// Package dispatch is the one send path the CLI and the MCP server share:
// classify the target, write the message, then say what is behind the name.
//
// It exists because the two used to carry their own copies of that sequence,
// and the copies drifted — the presence note was once worded differently on
// each side precisely because nobody read both. It is where deliver, which
// only knows the store, and wake, which only knows hosts, meet.
package dispatch

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/display"
	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/sessionref"
	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/wake"
)

// Request is one send as the sender expressed it.
type Request struct {
	deliver.Metadata
	Target     string // alias, session id, pm ref, fragment, or name@peer
	Body       string
	Sender     string // resolved sending session; "" when unattributed
	Label      string // how the recipient sees the sender; "" for the default
	Human      bool   // operator assertion; never set by the MCP server
	Automation string // local send-only producer
	// ExpectSession is deliver.SendRequest's: the session that must still hold
	// the target, or "" when any holder will do.
	ExpectSession string
	// ApprovalWanted, Reply and Keys are deliver.SendRequest's.
	ApprovalWanted bool
	Reply          deliver.Reply
	Keys           approval.Source
}

// Result is what was written and what the sender should be told about it.
type Result struct {
	Sent deliver.Sent
	// Address is the alias, or name@peer, the message was written to.
	Address string
	// Lines are the notes that follow Head, in order. Empty when there is
	// nothing to add.
	Lines []string
	// Writing advice belongs to the sender, outside the machine-readable notes.
	advice string
}

// Head is the first line both front ends print for a send.
func (r Result) Head() string {
	return fmt.Sprintf("sent #%d to %s (hop %d, %s)", r.Sent.ID, display.Line(r.Address), r.Sent.Hop, display.Line(r.Sent.Origin))
}

// Report renders a text send result for the CLI and MCP.
func (r Result) Report() string {
	out := r.Head()
	for _, line := range r.Lines {
		out += "\n" + line
	}
	if r.advice != "" {
		out += "\n" + r.advice
	}
	return out
}

// AgentWritingGuide is shown at composition time, before a message is stored.
const AgentWritingGuide = "For agent mail, put one request or result on the first line (aim for 50 chars). " +
	"Skip recaps. Link shared evidence. Keep numbers, uncertainty and exact quotes."

func writingAdvice(body string) string {
	const longBody = 500
	if len(body) <= longBody {
		return ""
	}
	n := utf8.RuneCountInString(body)
	if n <= longBody {
		return ""
	}
	lead := strings.TrimSpace(display.BodyLines(body)[0])
	if lead != "" && utf8.RuneCountInString(lead) <= 50 {
		return ""
	}
	return fmt.Sprintf("%d chars. Next time put the request or result in the first 50.", n)
}

// Send resolves req.Target, writes the message and reports on it.
//
// Once the message is stored, a failure in the steps that only report on it —
// who is behind the name, the poke — is returned together with the Result, so
// a caller can still say what was sent: res.Sent.ID is non-zero exactly when
// the message exists. Dropping that would invite a retry that sends it twice.
//
// The target is resolved before anything is written, so an unknown or
// ambiguous name fails with the candidates rather than queueing mail nobody
// will read. A remote address is never poked: the recipient is in another
// store, and nothing here can reach it — the relay carries the message, and
// the receiving store wakes its own session when it imports it.
func Send(ctx context.Context, st *store.Store, req Request) (Result, error) {
	return send(ctx, st, req, hosts{observe: presence.NewProbe(), observeProcess: presence.ObserveHost, wake: wake.Wake})
}

// hosts is what a send asks of the machine rather than of the store.
type hosts struct {
	// observe may wait on the Codex daemon, so only a fragment that matches a
	// session gone quiet spends it.
	observe presence.Probe
	// observeProcess looks at the recorded process alone, which is all that
	// can show a holder is gone.
	observeProcess presence.Probe
	wake           func(ctx context.Context, session, body string) wake.Result
}

func send(ctx context.Context, st *store.Store, req Request, on hosts) (Result, error) {
	addr, err := deliver.ParseAddress(ctx, st, req.Target)
	if err != nil {
		return Result{}, err
	}

	label, err := senderLabel(ctx, st, req)
	if err != nil {
		return Result{}, err
	}
	msg := deliver.SendRequest{
		Metadata: req.Metadata, Body: req.Body, Sender: req.Sender, Label: label,
		Human: req.Human, Automation: req.Automation, ExpectSession: req.ExpectSession,
		ApprovalWanted: req.ApprovalWanted, Reply: req.Reply, Keys: req.Keys,
	}

	if addr.Remote() {
		msg.Alias, msg.Peer = addr.Ref+"@"+addr.Peer, addr.Peer
		sent, err := deliver.Send(ctx, st, msg)
		if err != nil {
			return Result{}, err
		}
		note := "queued for peer " + addr.Peer + "; it leaves when the relay next runs"
		if sent.Existing {
			note = "note: event retry kept its original message ID and relay status"
		}
		return Result{Sent: sent, Address: msg.Alias, Lines: []string{note}}, nil
	}

	var found registry.Target
	if addr.Exact {
		found, err = registry.ResolveExact(ctx, st, addr.Ref)
	} else {
		found, err = registry.ResolveTarget(ctx, st, addr.Ref, store.DefaultStale, on.observe)
	}
	if err != nil {
		return Result{}, err
	}
	msg.Alias = found.Alias
	sent, err := deliver.Send(ctx, st, msg)
	if err != nil {
		return Result{}, err
	}
	res := Result{Sent: sent, Address: found.Alias}
	// For whoever answered. It is not worded like the line a session trusts,
	// because after a retry it is only what the store holds.
	if v := sent.Verdict; req.Reply.Store != "" && v.State != "" {
		note := "note: this answer was judged on arrival: " + display.Line(string(v.State))
		if v.Reason != "" {
			note += " (" + display.Line(v.Reason) + ")"
		}
		res.Lines = append(res.Lines, note)
	}
	if sent.Warning != "" {
		res.Lines = append(res.Lines, "note: "+display.Line(sent.Warning))
	}
	if sent.PauseReason != "" {
		res.Lines = append(res.Lines, deliver.PauseSummary(sent.PauseReason)+"; report the pause to your operator rather than retrying")
		return res, nil
	}
	if sent.Existing && sent.AlreadyRead {
		res.Lines = append(res.Lines, "note: event was already recorded as read; no additional notification")
		return res, nil
	}

	// Who is behind the name decides what the sender is told. With nobody
	// holding it there is nothing to poke; a stranded holder is still tried,
	// for the reason given where the poke's outcome is read.
	behind, err := registry.PresenceOf(ctx, st, found, on.observeProcess)
	if err != nil {
		return res, err
	}
	note := behind.Note(found.Alias)
	if behind == registry.PresenceUnheld || behind == registry.PresenceHuman {
		res.Lines = append(res.Lines, note)
		return res, nil
	}

	// The message is already stored, so nothing below can cost a delivery. A
	// poke only decides whether the recipient reads it now or the next time it
	// runs, which is why wake reports an outcome instead of returning an error.
	tool, err := registry.ToolOf(ctx, st, req.Sender)
	if err != nil {
		return res, err
	}
	if req.Human {
		// The poke names the person even when they borrow a session or a label,
		// so that no reader takes their mail for that session's.
		tool = store.ToolHuman
	}
	if !sent.Existing && !req.ApprovalWanted && req.Reply.Store == "" && (tool == sessionref.Claude || tool == sessionref.Codex) {
		res.advice = writingAdvice(req.Body)
	}
	woke := on.wake(ctx, found.SessionID, wake.PokeBody(found.Alias, label, tool))

	// A delivered poke or a live endpoint's refusal is stronger evidence than
	// the recorded host observation. Keep that diagnosis without promising a
	// next activity; only an unresponsive endpoint retains the stranded note.
	if behind == registry.PresenceStranded {
		switch woke.Outcome {
		case wake.Woken, wake.Coalesced:
		case wake.Refused:
			res.Lines = append(res.Lines, "note: "+display.Line(found.Alias)+" has a live inbox but refused the poke ("+woke.Via+
				") and its recorded host is gone — the message waits. This usually means the host's messaging contract changed.")
			return res, nil
		default:
			res.Lines = append(res.Lines, note)
			return res, nil
		}
	}
	if line := wake.Describe(woke, found.Alias); line != "" {
		res.Lines = append(res.Lines, line)
	}
	return res, nil
}

// ClearWakes drops the wake notifications still queued for a session once none
// of its mail is unread. Every path that records mail as read calls it, and
// only Codex queues notifications, so it does nothing for other sessions.
func ClearWakes(ctx context.Context, st *store.Store, session string) error {
	if !wake.Enabled() {
		return nil
	}
	tool, err := registry.ToolOf(ctx, st, session)
	if err != nil || tool != sessionref.Codex {
		return err
	}
	return wake.ClearQueue(ctx, session, func(ctx context.Context) (bool, error) {
		waiting, err := deliver.List(ctx, st, session, deliver.FilterWaiting, deliver.LimitsFromEnv())
		return len(waiting) > 0, err
	})
}

// senderLabel fixes automation provenance and otherwise uses the requested
// label or the session's default.
func senderLabel(ctx context.Context, st *store.Store, req Request) (string, error) {
	if req.Automation != "" {
		return "automation:" + req.Automation, nil
	}
	if req.Label != "" {
		return req.Label, nil
	}
	return registry.SenderLabel(ctx, st, req.Sender)
}
