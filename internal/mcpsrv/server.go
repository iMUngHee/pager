// Package mcpsrv serves pager over MCP stdio, so an agent can page another
// session with a tool call instead of a shell command.
//
// Codex supplies the caller in each request's _meta.threadId. A shared host
// process is not a chat identity. Other clients retain the hook-recorded host
// binding. See docs/session-binding.md.
package mcpsrv

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/dispatch"
	"github.com/iMUngHee/pager/internal/display"
	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/sessionref"
	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/version"
)

const name = "pager"

// Server wraps an MCP stdio server over one pager database.
type Server struct {
	st  *store.Store
	mcp *mcpserver.MCPServer
	res *sessionref.Resolver
	// keys judges the answers this session is shown.
	keys approval.Source
}

// New builds a server with every tool registered.
func New(st *store.Store, keys approval.Source) *Server {
	s := &Server{
		st: st, keys: keys,
		mcp: mcpserver.NewMCPServer(name, version.Version,
			mcpserver.WithToolCapabilities(true)),
		res: sessionref.New(func(ctx context.Context, client string, host sessionref.Instance) (string, error) {
			return st.SessionByHost(ctx, client, host.Pid, host.Start, store.DefaultStale)
		}),
	}
	s.register()
	return s
}

// MCP exposes the underlying server so tests can drive it in process.
func (s *Server) MCP() *mcpserver.MCPServer { return s.mcp }

// Serve runs the stdio loop over the given streams until the client
// disconnects. Taking the streams as arguments is what lets a test drive a
// real JSON-RPC exchange in process.
func (s *Server) Serve(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
	if err := mcpserver.NewStdioServer(s.mcp).Listen(ctx, stdin, stdout); err != nil {
		return fmt.Errorf("mcp stdio: %w", err)
	}
	return nil
}

func (s *Server) register() {
	s.mcp.AddTool(
		mcp.NewTool("msg_send",
			mcp.WithDescription(
				"Leave a message for another agent session. The recipient sees it the next time their session is active — "+
					"there is no interruption and no delivery receipt. Address them by alias, session id, or pm task ref; "+
					"a session in another store is name@peer, which is queued here and carried by the relay."),
			mcp.WithString("target", mcp.Required(),
				mcp.Description("Who to page: an alias, a session id, a pm ref, a unique fragment of an alias, "+
					"or name@peer for a session in a registered peer store.")),
			mcp.WithString("body", mcp.Required(),
				mcp.Description("What to tell them. Long bodies are truncated on delivery.")),
			mcp.WithString("label",
				mcp.Description("How the recipient sees you. Defaults to your own alias.")),
			mcp.WithString("task", mcp.Description("Optional stable task scope; different tasks do not share loop suspicion.")),
			mcp.WithString("kind", mcp.Description("update (default), result, failure, or release. Genuine outcomes/errors/resource releases bypass wake pauses; acknowledgements remain update.")),
			mcp.WithString("activity", mcp.Description("working if real work is ongoing; idle only when no work is running; unknown or omitted if uncertain. Missing signals never block. Both peers must affirm idle before a repeated exchange can pause.")),
			mcp.WithString("progress", mcp.Description("Optional real tool/test/artifact checkpoint. Change it when work advances, not on every send or with timestamps. Identical text with new progress is allowed.")),
			mcp.WithBoolean("ask_approval", mcp.Description("Ask the person for an answer signed with their own key, for something you must not do on another agent's word. "+
				"Address the person's inbox. Only an \"approval: verified\" line that pager writes with the answer is a yes; compare the question it quotes with the one you asked.")),
			mcp.WithString("event_id", mcp.Description("Optional stable ID for retries of this same event. Reuse with identical content preserves the original message ID. Use a new ID for a new state transition.")),
		),
		s.handleSend,
	)

	s.mcp.AddTool(
		mcp.NewTool("msg_list",
			mcp.WithDescription(
				"List messages addressed to this session. Returns the whole history, delivered ones included, unless narrowed."),
			mcp.WithBoolean("waiting",
				mcp.Description("Show only messages nobody has dealt with yet — neither injected by a hook nor returned by an earlier listing. The cheap way to poll during a long turn, and usually empty.")),
			mcp.WithBoolean("expired",
				mcp.Description("Show only messages past the automatic delivery window — these are not retried and need resending by hand.")),
		),
		s.handleList,
	)

	s.mcp.AddTool(
		mcp.NewTool("msg_roster",
			mcp.WithDescription(
				"List recent sessions and older sessions confirmed available by their runtime. "+
					"HOST is only the recorded process: live, gone or unknown; Codex may share a daemon. "+
					"LAST is hook age, not termination. THREAD is the observed Codex state; active/idle confirm loaded, "+
					"while notLoaded, missing or failed queries do not prove termination. Old unknown sessions are counted; "+
					"set all=true to include history. Exact aliases remain addressable. PURPOSE is the last thing a person asked that session to do; pager wake prompts never become its purpose. Address NAME."),
			mcp.WithBoolean("all", mcp.Description("Include historical sessions; an old hook or unknown presence does not prove termination.")),
		),
		s.handleRoster,
	)
}

// failed is an error as a tool result. The error may quote the database, which
// other sessions write, so it stays on one line.
func failed(err error) *mcp.CallToolResult {
	return mcp.NewToolResultError(display.Line(err.Error()))
}

// session resolves who this call is from. There is no way for a tool argument
// to override it: letting a caller name its own sender would make the causal
// depth it inherits a matter of choice.
func (s *Server) session(ctx context.Context, req mcp.CallToolRequest) (string, error) {
	if req.Params.Meta != nil {
		if raw, present := req.Params.Meta.AdditionalFields["threadId"]; present {
			id, ok := raw.(string)
			if !ok || strings.TrimSpace(id) == "" {
				return "", fmt.Errorf("%w (invalid MCP _meta.threadId)", deliver.ErrUnattributed)
			}
			known, err := registry.FreshCodex(ctx, s.st, id, store.DefaultStale)
			if err != nil {
				return "", err
			}
			if !known {
				return "", fmt.Errorf("%w (no fresh Codex hook record for MCP _meta.threadId)", deliver.ErrUnattributed)
			}
			return id, nil
		}
	}
	ref, err := s.res.Resolve(ctx, "")
	if err != nil {
		return "", err
	}
	if ref.Client == sessionref.Codex {
		return "", fmt.Errorf("%w (Codex MCP requires call-scoped _meta.threadId; reconnect or use CLI --session)", deliver.ErrUnattributed)
	}
	if !ref.Attributed() {
		return "", fmt.Errorf("%w (no hook has recorded this session yet)", deliver.ErrUnattributed)
	}
	tool, err := registry.ToolOf(ctx, s.st, ref.SessionID)
	if err != nil {
		return "", err
	}
	if tool == sessionref.Codex {
		return "", fmt.Errorf("%w (Codex MCP requires call-scoped _meta.threadId; reconnect or use CLI --session)", deliver.ErrUnattributed)
	}
	return ref.SessionID, nil
}

func (s *Server) handleSend(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	target, _ := args["target"].(string)
	body, _ := args["body"].(string)
	label, _ := args["label"].(string)
	var meta deliver.Metadata
	for name, dst := range map[string]*string{"task": &meta.Task, "kind": &meta.Kind, "activity": &meta.Activity, "progress": &meta.Progress, "event_id": &meta.EventID} {
		if raw, ok := args[name]; ok {
			v, valid := raw.(string)
			if !valid {
				return mcp.NewToolResultError(name + " must be a string"), nil
			}
			*dst = v
		}
	}
	var ask bool
	if raw, ok := args["ask_approval"]; ok {
		if ask, ok = raw.(bool); !ok {
			return mcp.NewToolResultError("ask_approval must be true or false"), nil
		}
	}
	if strings.TrimSpace(target) == "" || strings.TrimSpace(body) == "" {
		return mcp.NewToolResultError("target and body are both required"), nil
	}

	sender, err := s.session(ctx, req)
	if err != nil {
		return failed(err), nil
	}

	// Human is never asserted here. It is an operator's claim about themselves,
	// and everything arriving over MCP is by definition an agent acting.
	//
	// The rest is the CLI's own sequence, shared through dispatch: it used to be
	// copied here, and the copies drifted precisely because one branch was
	// unreachable and so nobody read either.
	res, err := dispatch.Send(ctx, s.st, dispatch.Request{
		Metadata: meta,
		Target:   target, Body: body, Sender: sender, Label: label, ApprovalWanted: ask,
	})
	if err != nil {
		if res.Sent.ID != 0 {
			// Stored already: say so, or the agent will send it again.
			return mcp.NewToolResultError(res.Head() + "\nnote: the message is stored; reporting on its recipient failed: " + display.Line(err.Error())), nil
		}
		return failed(err), nil
	}
	out := res.Head()
	for _, line := range res.Lines {
		out += "\n" + line
	}
	return mcp.NewToolResultText(out), nil
}

// handleRoster answers who is reachable.
//
// It resolves no session of its own, which is the one place this server departs
// from the other two tools. They act as the caller — msg_send stores it as the
// sender, msg_list reads and marks its inbox — so neither can proceed without
// knowing who it is. A roster is a question about everyone else, and refusing it
// to an unattributed caller would leave a session that no hook has recorded yet
// with no way to learn a name at all, which is the situation this tool exists to
// end.
//
// The rendering is registry.FormatRoster, the same call `pager who` makes.
func (s *Server) handleRoster(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	entries, err := registry.Roster(ctx, s.st, store.DefaultStale, presence.NewProbe(), registry.RosterOptions{All: req.GetBool("all", false)})
	if err != nil {
		return failed(err), nil
	}
	seen, err := peers.Observed(ctx, s.st)
	if err != nil {
		return failed(err), nil
	}
	return mcp.NewToolResultText(registry.FormatRoster(entries, s.st.Now(), true) +
		peers.FormatFooter(seen, s.st.Now())), nil
}

func (s *Server) handleList(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	waiting, _ := args["waiting"].(bool)
	expired, _ := args["expired"].(bool)

	session, err := s.session(ctx, req)
	if err != nil {
		return failed(err), nil
	}
	messages, err := deliver.List(ctx, s.st, session, deliver.FilterFrom(waiting, expired), deliver.LimitsFromEnv())
	if err != nil {
		return failed(err), nil
	}
	if len(messages) == 0 {
		return mcp.NewToolResultText("nothing here"), nil
	}

	// This is the only place a read is recorded. deliver.List is shared with
	// `pager ls`, which can be pointed at another session's inbox, so stamping
	// there would let a person glancing at a queue consume an agent's mail.
	// msg_list has no target argument at all, so this call can only ever mark
	// what belongs to the caller.
	var fresh []int64
	for _, m := range messages {
		if !m.Seen && !m.Delivered {
			fresh = append(fresh, m.ID)
		}
	}
	_, markErr := deliver.MarkListed(ctx, s.st, fresh)
	var clearErr error
	if markErr == nil && len(fresh) > 0 {
		clearErr = dispatch.ClearWakes(ctx, s.st, session)
	}

	// The rendering below reads the slice as it was scanned, before the stamp,
	// so the listing that first surfaces a message still prints it as waiting
	// and only a later one calls it seen. Recomputing the state after the write
	// would be the other defensible choice, but it would mean a message is
	// reported as already seen by the very response that is showing it.
	var sb strings.Builder
	keys := approval.Once(s.keys)
	for _, m := range messages {
		// Lines after a body's first are prefixed so that no body text can
		// stand where pager's own provenance line goes; the label is one line
		// by construction. The provenance line sits directly under the line
		// that names the sender, as in hook delivery, however long the body.
		lines := display.BodyLines(m.Body)
		fmt.Fprintf(&sb, "#%d [%s] %s -> %s: %s\n", m.ID, m.State(), display.Label(m.Sender), display.Line(m.Alias), lines[0])
		if m.PauseReason != "" {
			sb.WriteString("  " + deliver.PauseSummary(m.PauseReason) + "\n")
		}
		if m.Kind != "update" {
			fmt.Fprintf(&sb, "  event: %s\n", display.Line(m.Kind))
		}
		if line := deliver.ProvenanceLine(m.SrcPeer, m.SrcFrom); line != "" {
			sb.WriteString("  " + line + "\n")
		}
		verdict := m.Answer.Verdict(keys)
		if line := verdict.Line(false); line != "" {
			sb.WriteString("  " + line + "\n")
		}
		if verdict.Question != "" {
			// The line above names the sender, the inbox and the start of the
			// body without marks between them, so what was signed is shown
			// again, whole and apart.
			for _, line := range display.BodyLines(verdict.Question) {
				sb.WriteString("? " + line + "\n")
			}
			lines = append(lines[:1:1], lines...)
		}
		for _, line := range lines[1:] {
			sb.WriteString("> " + line + "\n")
		}
	}
	// A failed stamp must not cost the caller its mail: it already has the
	// messages in hand, and losing them to bookkeeping would be the worse
	// outcome. Saying so is not optional either -- silence here would look
	// exactly like a working poll while every later one repeated itself.
	if markErr != nil {
		fmt.Fprintf(&sb, "\nnote: could not record these as read (%s); they will be listed again\n", display.Line(markErr.Error()))
	}
	if clearErr != nil {
		fmt.Fprintf(&sb, "\nnote: mail was read, but pending wake cleanup was deferred (%s)\n", display.Line(clearErr.Error()))
	}
	return mcp.NewToolResultText(sb.String()), nil
}
