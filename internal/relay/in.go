package relay

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/display"
	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/store"
)

// maxTool bounds the sender's host name, which is display text in the poke.
const maxTool = 16

// In imports records from peer and answers each one on out.
//
// Every record is decided and committed on its own, so a run cut short keeps
// what it already took. Results are written after each commit, never under
// the write lock; the recipients are poked once, after the last commit,
// whichever way the run ends.
func In(ctx context.Context, st *store.Store, peer string, in io.Reader, out, diag io.Writer, source approval.Source) error {
	keys := approval.Once(source)
	name, err := peers.NormalizeName(peer)
	if err != nil {
		return &ExitError{Code: 2, Err: err}
	}

	// Answered before reading anything, so a transport pointed at the wrong
	// peer name learns it even from an empty stream, and every refusal below
	// can say which store is answering.
	own, err := store.ID(ctx, st)
	if err != nil {
		return &ExitError{Code: 1, Err: err}
	}
	if _, err := readPeer(ctx, st, name); err != nil {
		var ee *ExitError
		if errors.As(err, &ee) {
			return err
		}
		return &ExitError{Code: 1, Err: err}
	}

	var woken []recipient
	defer func() { pokeAll(context.WithoutCancel(ctx), woken, diag) }()

	lr := newLineReader(in)
	for {
		if err := ctx.Err(); err != nil {
			return &ExitError{Code: 1, Err: fmt.Errorf("interrupted: %w", err)}
		}
		line, err := lr.next()
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case errors.Is(err, errTruncated):
			return &ExitError{Code: 3, Err: errors.New("input ended inside a record; it was not applied — resend")}
		case errors.Is(err, errLineTooLong):
			return refuse(out, Result{Store: own}, "malformed: "+err.Error())
		case err != nil:
			return &ExitError{Code: 1, Err: fmt.Errorf("read records: %w", err)}
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue // a blank line carries no record; a transport may add one
		}

		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			// Bad reply fields reject one position. Only trust the rest of
			// the record if it decodes independently of those fields.
			var bare struct {
				Record
				InReplyTo   json.RawMessage `json:"in_reply_to"`
				Decision    json.RawMessage `json:"decision"`
				SignedAt    json.RawMessage `json:"signed_at"`
				Signature   json.RawMessage `json:"signature"`
				AskApproval json.RawMessage `json:"ask_approval"`
			}
			if json.Unmarshal(line, &bare) != nil {
				return refuse(out, Result{Store: own}, "malformed: "+err.Error())
			}
			rec = bare.Record
			rec.badApproval = true
		}

		if rec.Decision != "" {
			_, _ = keys() // Cache the result, including any error, before taking the write lock.
		}
		res, to, stop, err := importOne(ctx, st, name, rec, keys)
		if err != nil {
			return err
		}
		if to.session != "" {
			woken = append(woken, to)
		}
		if err := writeLine(out, res); err != nil {
			return &ExitError{Code: 1, Err: fmt.Errorf("write result: %w", err)}
		}
		if res.Status == StatusRefused {
			return exitf(2, "refused: %s", res.Reason)
		}
		if stop {
			return nil
		}
	}
}

// refuse answers a line that cannot even be placed in a link, then stops.
func refuse(out io.Writer, res Result, reason string) error {
	res.V, res.Kind, res.MaxV = Version, kindResult, Version
	res.Status, res.Reason = StatusRefused, reason
	if err := writeLine(out, res); err != nil {
		return &ExitError{Code: 1, Err: fmt.Errorf("write result: %w", err)}
	}
	return exitf(2, "refused: %s", reason)
}

// importOne decides one record inside one write transaction, following the
// placement table and then the per-position table in the order written there:
// an earlier row always wins over a later one.
func importOne(ctx context.Context, st *store.Store, peer string, rec Record, keys approval.Source) (Result, recipient, bool, error) {
	var res Result
	var to recipient
	var stop bool
	err := st.WriteTx(ctx, func(ctx context.Context, c *sql.Conn) error {
		to, stop = recipient{}, false
		own, err := store.ID(ctx, c)
		if err != nil {
			return err
		}
		res = Result{V: min(max(rec.V, 1), Version), Kind: kindResult, Store: own, MaxV: Version, Link: rec.Link, OriginID: rec.Origin.ID}
		answer := func(status, reason string) error {
			res.Status, res.Reason = status, reason
			return nil
		}

		// Placement: can this record be put in a link at all?
		p, err := readPeer(ctx, c, peer)
		if err != nil {
			var ee *ExitError
			if errors.As(err, &ee) {
				return answer(StatusRefused, "unknown peer "+peer)
			}
			return err
		}
		switch {
		case rec.V < 1 || rec.Kind == "":
			return answer(StatusRefused, "malformed: missing version or kind")
		case rec.V > Version:
			return answer(StatusRefused, fmt.Sprintf("unsupported version %d (this store reads up to %d)", rec.V, Version))
		case rec.Kind != kindMsg:
			return answer(StatusRefused, "unsupported kind "+cleanReason(rec.Kind))
		// Both reasons name the id the record carries: after a `relay new-id`
		// on the sender, its link store is the id to rebind to.
		case rec.DstStore != own:
			return answer(StatusRefused, "wrong store: the record is for store "+cleanReason(rec.DstStore)+", and this is "+own)
		case rec.Link.Store != p.StoreID:
			return answer(StatusRefused, "wrong store: the record comes from store "+cleanReason(rec.Link.Store)+", but peer "+peer+" is enrolled as "+p.StoreID)
		case rec.Link.ID == "" || rec.Link.Seq < 1:
			return answer(StatusRefused, "malformed link")
		}

		var linkPeer, linkSrc, linkDst string
		var inSeq int64
		known := true
		err = c.QueryRowContext(ctx,
			"SELECT peer, src_store, dst_store, in_seq FROM peer_links WHERE link_id = ?",
			rec.Link.ID).Scan(&linkPeer, &linkSrc, &linkDst, &inSeq)
		if errors.Is(err, sql.ErrNoRows) {
			known = false
		} else if err != nil {
			return fmt.Errorf("read link: %w", err)
		}
		if known && (linkPeer != peer || linkSrc != rec.Link.Store || linkDst != rec.DstStore) {
			return answer(StatusRefused, "link mismatch: link "+cleanReason(rec.Link.ID)+" belongs to another pairing")
		}
		if !known && rec.Link.Seq != 1 {
			return answer(StatusRefused, fmt.Sprintf("unknown link %s starting at %d, not 1", cleanReason(rec.Link.ID), rec.Link.Seq))
		}

		originOK := rec.Origin.Store == rec.Link.Store && rec.Origin.ID > 0
		loadPrevious := func() (bool, error) {
			var v deliver.Verdict
			err := c.QueryRowContext(ctx, `
				SELECT approval_wanted, COALESCE(approval,''), COALESCE(approval_note,'')
				  FROM messages WHERE src_store = ? AND src_id = ?`, rec.Origin.Store, rec.Origin.ID).Scan(&res.ApprovalWanted, &v.State, &v.Reason)
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			res.setApproval(v)
			return err == nil, err
		}
		advance := func() error {
			_, err := c.ExecContext(ctx, `
				INSERT INTO peer_links(link_id, peer, src_store, dst_store, in_seq) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(link_id) DO UPDATE SET in_seq = excluded.in_seq`,
				rec.Link.ID, peer, rec.Link.Store, rec.DstStore, rec.Link.Seq)
			if err != nil {
				return fmt.Errorf("advance link: %w", err)
			}
			return nil
		}

		// Already consumed: answer from what is stored, change nothing.
		if rec.Link.Seq <= inSeq {
			if !originOK {
				return answer(StatusRejected, "previously rejected")
			}
			found, err := loadPrevious()
			if err != nil {
				return fmt.Errorf("look up origin: %w", err)
			}
			if found {
				return answer(StatusDuplicate, "")
			}
			return answer(StatusRejected, "previously rejected")
		}
		if rec.Link.Seq > inSeq+1 {
			stop = true
			return answer(StatusDeferred, fmt.Sprintf("gap: expected %d, got %d", inSeq+1, rec.Link.Seq))
		}

		// The next record of the link. Content failures consume it.
		reject := func(reason string) error {
			if err := advance(); err != nil {
				return err
			}
			return answer(StatusRejected, reason)
		}
		switch {
		case !originOK:
			return reject("malformed origin")
		case len(rec.Via) > 0:
			return reject("forwarding unsupported")
		case rec.Hop < 0 || rec.Hop > deliver.MaxHop:
			return reject(fmt.Sprintf("hop %d out of range 0..%d", rec.Hop, deliver.MaxHop))
		case !utf8.ValidString(rec.Body) || len(rec.Body) > deliver.MaxRelayBody:
			return reject("body too large")
		}
		found, err := loadPrevious()
		if err != nil {
			return fmt.Errorf("look up origin: %w", err)
		}
		if found {
			if err := advance(); err != nil {
				return err
			}
			return answer(StatusDuplicate, "")
		}

		now := st.Now()

		var holder string
		target := strings.TrimSpace(rec.To)
		if target != "" && !strings.Contains(target, "@") {
			err := c.QueryRowContext(ctx,
				"SELECT COALESCE(session_id, '') FROM aliases WHERE alias = ?", target).Scan(&holder)
			if errors.Is(err, sql.ErrNoRows) {
				target = ""
			} else if err != nil {
				return fmt.Errorf("resolve %q: %w", rec.To, err)
			}
		} else {
			target = ""
		}
		if target == "" {
			names, err := registry.LiveNames(ctx, c, now-store.DefaultStale.Milliseconds(), maxLiveNames)
			if err != nil {
				return err
			}
			reason := "no such alias " + cleanReason(rec.To)
			if len(names) > 0 {
				reason += "; live names here: " + strings.Join(names, ", ")
			}
			return reject(reason)
		}

		meta, metaErr := rec.Metadata.Normalized()
		if metaErr != nil {
			return reject(metaErr.Error())
		}
		reply, err := rec.reply()
		if err != nil {
			return reject(cleanReason(err.Error()))
		}
		if rec.V < meta.RelayVersion(rec.Hop, reply.Signed()) {
			if reply.Signed() {
				return reject("signed answers require protocol v3")
			}
			return reject("extended event metadata or hop depth requires protocol v2")
		}
		label := display.Label(rec.Label)
		verdict, err := deliver.Import(ctx, c, now, deliver.Imported{
			ApprovalWanted: rec.AskApproval, Reply: reply, Keys: keys,
			Metadata: meta, Alias: target, Recipient: holder, Label: label, Body: rec.Body, Hop: rec.Hop,
			Peer: peer, OriginStore: rec.Origin.Store, OriginID: rec.Origin.ID, From: normalizeFrom(rec.From),
		})
		if err != nil {
			return err
		}
		res.ApprovalWanted = rec.AskApproval
		res.setApproval(verdict)
		if rec.MaxV >= rec.V {
			if err := peers.LearnVersion(ctx, c, peer, rec.MaxV); err != nil {
				return err
			}
		}
		if err := advance(); err != nil {
			return err
		}
		holderTool, err := registry.ToolOf(ctx, c, holder)
		if err != nil {
			return fmt.Errorf("read recipient tool: %w", err)
		}
		if holderTool == store.ToolHuman {
			return answer(StatusImported, "") // nothing to poke
		}
		to = recipient{session: holder, alias: target, label: label + " on " + peer, tool: normalizeTool(rec.Tool)}
		return answer(StatusImported, "")
	})
	return res, to, stop, err
}

// normalizeFrom keeps a reply address only when it could be one: 1–128 bytes
// of UTF-8 with no whitespace, control character or '@'. Anything else is
// dropped rather than rejected — the message is still worth delivering, it
// just cannot be answered by name.
func normalizeFrom(from *string) string {
	if from == nil {
		return ""
	}
	f := *from
	if f == "" || len(f) > maxFrom || !utf8.ValidString(f) || strings.Contains(f, "@") {
		return ""
	}
	for _, r := range f {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ""
		}
	}
	return f
}

// normalizeTool keeps a host name only when it looks like one; it is display
// text in the poke and nothing else.
func normalizeTool(tool string) string {
	if tool == "" || len(tool) > maxTool {
		return ""
	}
	for _, r := range tool {
		if r < 'a' || r > 'z' {
			return ""
		}
	}
	return tool
}

func (res *Result) setApproval(v deliver.Verdict) {
	if v.State != "" {
		res.Approval = &Approval{Value: v.State, Reason: v.Reason}
	}
}

func (rec Record) reply() (deliver.Reply, error) {
	var r deliver.Reply
	if rec.badApproval {
		return r, errors.New("malformed approval fields")
	}
	if rec.AskApproval {
		if err := approval.CheckText(rec.Body); err != nil {
			return r, err
		}
	}
	if rec.InReplyTo != nil {
		r.Store, r.ID = rec.InReplyTo.Store, rec.InReplyTo.ID
		if !peers.ValidStoreID(r.Store) || r.ID < 1 {
			return r, errors.New("invalid in_reply_to")
		}
	}
	if rec.Decision != "" || rec.SignedAt != 0 || rec.Signature != "" {
		var err error
		r.Decision, err = approval.ParseDecision(rec.Decision)
		if err != nil {
			return r, err
		}
		r.SignedAt = rec.SignedAt
		r.Signature, err = approval.ParseSignature(rec.Signature)
		if err != nil {
			return r, err
		}
	}
	return r, r.Check(rec.Body)
}
