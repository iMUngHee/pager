// Package relay moves mail between two pager stores without knowing how.
//
// pager never reaches another machine. Something outside it — the transport —
// runs `pager relay out` against one store, carries the lines to the other,
// feeds them to `pager relay in` there, and carries the result lines back to
// `pager relay ack`. Everything pager promises holds for any transport that
// moves lines in order and may lose, repeat or cut them: ssh, a file, a queue.
//
// Each direction between two stores is a link with its own gap-free sequence.
// The receiving store keeps one high-water mark per link, which is what makes
// a repeated line a duplicate rather than a second copy, and a missing one a
// gap the receiver waits on rather than skips. The causal hop a message
// carried in its own store comes along as trace data, not a reply quota.
// Unknown remote work state never establishes an idle loop.
package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/display"
	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/wake"
)

// Version is the highest protocol version this binary reads. Writers use the
// lowest version that expresses the record. A field that changes what a receiver must do is a new version, even
// when it is only added; purely descriptive additions are not.
const Version = 3

// Kinds of line. "roster" is reserved for a later version.
const (
	kindMsg    = "msg"
	kindResult = "result"
)

// Result statuses. The first three are final: the sender may stop resending.
const (
	StatusImported  = "imported"
	StatusDuplicate = "duplicate"
	StatusRejected  = "rejected"
	StatusDeferred  = "deferred"
	StatusRefused   = "refused"
)

// Limits on what relay out emits per run.
const (
	DefaultLimit = 100
	MaxLimit     = 1000
)

// maxFrom bounds a reply address taken from another store.
const maxFrom = 128

// maxLiveNames bounds the alias names a "no such alias" rejection lists.
const maxLiveNames = 10

// relayTime renders timestamps the way the archive does: RFC 3339 in UTC with
// exactly three fractional digits.
const relayTime = "2006-01-02T15:04:05.000Z07:00"

// Link identifies one line's place in a link.
type Link struct {
	Store string `json:"store"`
	ID    string `json:"id"`
	Seq   int64  `json:"seq"`
}

// Ident is a message's original identity: the store that first wrote it and
// its id there.
type Ident struct {
	Store string `json:"store"`
	ID    int64  `json:"id"`
}

// Record is one message on its way to another store.
type Record struct {
	deliver.Metadata
	V        int     `json:"v"`
	Kind     string  `json:"kind"`
	Link     Link    `json:"link"`
	Origin   Ident   `json:"origin"`
	DstStore string  `json:"dst_store"`
	To       string  `json:"to"`
	From     *string `json:"from"`
	Label    string  `json:"label"`
	Tool     string  `json:"tool,omitempty"`
	Hop      int     `json:"hop"`
	SentAt   string  `json:"sent_at"`
	Body     string  `json:"body"`
	MaxV     int     `json:"max_v,omitempty"`

	AskApproval bool   `json:"ask_approval,omitempty"`
	InReplyTo   *Ident `json:"in_reply_to,omitempty"`
	Decision    string `json:"decision,omitempty"`
	SignedAt    int64  `json:"signed_at,omitempty"`
	Signature   string `json:"signature,omitempty"`
	badApproval bool

	// Via is reserved for forwarding. A version 1 receiver rejects a record
	// that carries it rather than importing mail it cannot route correctly.
	Via json.RawMessage `json:"via,omitempty"`
}

// Approval reports the outcome at arrival. Only the asking store can verify it.
type Approval struct {
	Value  deliver.State `json:"value"`
	Reason string        `json:"reason,omitempty"`
}

// Result is a receiving store's answer to one record.
type Result struct {
	V            int    `json:"v"`
	Kind         string `json:"kind"`
	Store        string `json:"store"`
	MaxV         int    `json:"max_v"`
	Link         Link   `json:"link"`
	OriginID     int64  `json:"origin_id"`
	Status       string `json:"status"`
	Reason       string `json:"reason,omitempty"`
	RetryAfterMS int64  `json:"retry_after_ms,omitempty"`

	ApprovalWanted bool      `json:"approval_wanted,omitempty"`
	Approval       *Approval `json:"approval,omitempty"`
}

// ExitError carries the process exit status a relay command ends with.
//
// 1 is a database or I/O failure, 2 a protocol or configuration problem that
// needs a person (a refused stream, a usage error), 3 input that ended inside
// a line — the transport was cut and may simply retry.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string { return e.Err.Error() }
func (e *ExitError) Unwrap() error { return e.Err }

func exitf(code int, format string, args ...any) error {
	return &ExitError{Code: code, Err: fmt.Errorf(format, args...)}
}

// readPeer is the registration a relay command runs against. An unknown peer
// needs a person, so it carries that exit status.
func readPeer(ctx context.Context, q store.Querier, name string) (peers.Peer, error) {
	p, err := peers.Lookup(ctx, q, name)
	if errors.Is(err, peers.ErrUnknown) {
		return peers.Peer{}, exitf(2, "%w (pager peer ls)", err)
	}
	return p, err
}

// recipient is a session to poke once a run's commits are done.
type recipient struct {
	session, alias, label, tool string
}

// pokeAll wakes each distinct recipient once and reports on diag.
func pokeAll(ctx context.Context, rs []recipient, diag io.Writer) {
	seen := map[string]bool{}
	for _, r := range rs {
		if r.session == "" || seen[r.session] {
			continue
		}
		seen[r.session] = true
		if line := wake.Describe(wake.Wake(ctx, r.session, wake.PokeBody(r.alias, r.label, r.tool)), r.alias); line != "" {
			fmt.Fprintln(diag, line)
		}
	}
}

// cleanReason folds a reason — text another store wrote — to one line fit to
// quote in a result or a bounce.
func cleanReason(reason string) string { return display.Clip(reason, 300) }
