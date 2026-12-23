package main

import (
	"encoding/json"
	"os"
	"time"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/dispatch"
	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/sessionref"
)

// listedJSON is one message as `ls --json` prints it. The names follow
// `pager export` where the two show the same thing.
type listedJSON struct {
	ID           int64   `json:"id"`
	OriginStore  string  `json:"origin_store"`
	OriginID     int64   `json:"origin_id"`
	Alias        string  `json:"alias"`
	SenderLabel  string  `json:"sender_label"`
	CreatedAt    string  `json:"created_at"`
	State        string  `json:"state"`
	EventKind    string  `json:"event_kind"`
	SrcPeer      *string `json:"src_peer"`
	ReplyTo      *string `json:"reply_to"`
	ReplySession *string `json:"reply_session"`
	Body         string  `json:"body"`
	// What follows is null for mail that has nothing to do with an approval.
	ApprovalWanted bool       `json:"approval_wanted"`
	InReplyTo      *replyJSON `json:"in_reply_to"`
	Approval       *string    `json:"approval"`
	ApprovalReason *string    `json:"approval_reason"`
	Question       *string    `json:"question"`
	SignedAt       *string    `json:"signed_at"`
}

// replyJSON names a question by where it was first written.
type replyJSON struct {
	Store string `json:"store"`
	ID    int64  `json:"id"`
}

func newListedJSON(messages []deliver.Listed) []listedJSON {
	out := make([]listedJSON, len(messages))
	keys := approval.Once(approvalKeys)
	for i, m := range messages {
		if m.ReplyTo == "" {
			m.SenderSession = "" // recorded, but nothing reaches it
		}
		out[i] = listedJSON{
			ID: m.ID, OriginStore: m.OriginStore, OriginID: m.OriginID,
			Alias: m.Alias, SenderLabel: m.Sender,
			CreatedAt: jsonTime(m.CreatedAt),
			State:     m.State(), EventKind: m.Kind,
			SrcPeer: orNull(m.SrcPeer), ReplyTo: orNull(m.ReplyTo), ReplySession: orNull(m.SenderSession),
			Body: m.Body, ApprovalWanted: m.ApprovalWanted,
		}
		if m.Reply.Store != "" {
			out[i].InReplyTo = &replyJSON{Store: m.Reply.Store, ID: m.Reply.ID}
		}
		verdict := m.Answer.Verdict(keys)
		out[i].Approval, out[i].ApprovalReason = orNull(string(verdict.State)), orNull(verdict.Reason)
		if out[i].Question = orNull(verdict.Question); verdict.SignedAt != 0 {
			out[i].SignedAt = orNull(jsonTime(verdict.SignedAt))
		}
	}
	return out
}

// sentJSON is what `send --json` prints once a message is stored.
type sentJSON struct {
	ID       int64    `json:"id"`
	To       string   `json:"to"`
	Existing bool     `json:"existing"`
	Notes    []string `json:"notes"`
	// What this store made of an answer as it arrived, null for other mail and
	// for mail to another store.
	Approval       *string `json:"approval"`
	ApprovalReason *string `json:"approval_reason"`
}

func newSentJSON(res dispatch.Result) sentJSON {
	return sentJSON{ID: res.Sent.ID, To: res.Address, Existing: res.Sent.Existing, Notes: append([]string{}, res.Lines...),
		Approval: orNull(string(res.Sent.Verdict.State)), ApprovalReason: orNull(res.Sent.Verdict.Reason)}
}

// rosterJSON is what `who --json` prints.
type rosterJSON struct {
	Sessions      []sessionJSON `json:"sessions"`
	HiddenUnknown int           `json:"hidden_unknown"`
}

// sessionJSON is one session. Host and Thread are the observations the table
// shows; Presence is what they prove, so that a reader does not have to know
// that a Codex host serves many threads.
type sessionJSON struct {
	Name     string `json:"name"`
	Session  string `json:"session"`
	Tool     string `json:"tool"`
	Root     string `json:"root"`
	Presence string `json:"presence"`
	Host     string `json:"host"`
	Thread   string `json:"thread"`
	LastSeen string `json:"last_seen"`
}

func newRosterJSON(view registry.RosterView) rosterJSON {
	out := rosterJSON{Sessions: make([]sessionJSON, len(view.Entries)), HiddenUnknown: view.HiddenUnknown}
	for i, e := range view.Entries {
		presence := "unknown"
		switch {
		case e.State.Available:
			presence = "available"
		case e.State.Gone:
			presence = "gone"
		}
		out.Sessions[i] = sessionJSON{
			Name: e.Name, Session: e.SessionID, Tool: e.Tool, Root: e.Root,
			Presence: presence, Host: e.State.Host, Thread: e.State.Thread,
			LastSeen: jsonTime(e.LastSeen),
		}
	}
	return out
}

// whoamiJSON is what `whoami --json` prints. Session, Via and Name are null
// together with what they describe.
type whoamiJSON struct {
	Session *string `json:"session"`
	Via     *string `json:"via"`
	Name    *string `json:"name"`
	Client  *string `json:"client"`
}

func newWhoamiJSON(ref sessionref.Ref, name string) whoamiJSON {
	var out whoamiJSON
	if ref.Host.Valid() {
		out.Client = orNull(ref.Client)
	}
	if ref.Attributed() {
		out.Session, out.Via, out.Name = &ref.SessionID, orNull(string(ref.Source)), orNull(name)
	}
	return out
}

// peerJSON is one peer as `peer ls --json` prints it.
type peerJSON struct {
	Name    string `json:"name"`
	Store   string `json:"store"`
	Pending int    `json:"pending"`
	Seq     int64  `json:"seq"`
}

func newPeersJSON(registered []peers.Peer) []peerJSON {
	out := make([]peerJSON, len(registered))
	for i, p := range registered {
		out[i] = peerJSON{Name: p.Name, Store: p.StoreID, Pending: p.Pending, Seq: p.OutSeq}
	}
	return out
}

func jsonTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
