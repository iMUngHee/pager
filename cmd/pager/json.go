package main

import (
	"encoding/json"
	"os"
	"time"

	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/dispatch"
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
}

func newListedJSON(messages []deliver.Listed) []listedJSON {
	out := make([]listedJSON, len(messages))
	for i, m := range messages {
		if m.ReplyTo == "" {
			m.SenderSession = "" // recorded, but nothing reaches it
		}
		out[i] = listedJSON{
			ID: m.ID, OriginStore: m.OriginStore, OriginID: m.OriginID,
			Alias: m.Alias, SenderLabel: m.Sender,
			CreatedAt: time.UnixMilli(m.CreatedAt).UTC().Format("2006-01-02T15:04:05.000Z"),
			State:     m.State(), EventKind: m.Kind,
			SrcPeer: orNull(m.SrcPeer), ReplyTo: orNull(m.ReplyTo), ReplySession: orNull(m.SenderSession),
			Body: m.Body,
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
}

func newSentJSON(res dispatch.Result) sentJSON {
	return sentJSON{ID: res.Sent.ID, To: res.Address, Existing: res.Sent.Existing, Notes: append([]string{}, res.Lines...)}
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
