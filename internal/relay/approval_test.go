package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/approval/approvaltest"
	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/peers"
)

func ask(t *testing.T, a, b node) deliver.Sent {
	t.Helper()
	session(t, a, "asker", "alice")
	session(t, b, "person", "bob")
	q, err := deliver.Send(t.Context(), a.st, deliver.SendRequest{Sender: "asker", Alias: "bob@vm", Peer: "vm", Body: "deploy?", ApprovalWanted: true})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestApprovalQuestionAdvertisesVersion(t *testing.T) {
	a, b := pair(t)
	ask(t, a, b)
	var q struct {
		V   int
		Ask bool `json:"ask_approval"`
	}
	stream := out(t, a)
	if err := json.Unmarshal(stream, &q); err != nil {
		t.Fatal(err)
	}
	if !q.Ask || q.V != 1 || !bytes.Contains(stream, []byte(`"max_v":3`)) {
		t.Fatalf("question: %s", stream)
	}
	rs, code := in(t, b, "mac", stream)
	if code != 0 || len(rs) != 1 || !bytes.Contains(encode(t, rs[0]), []byte(`"approval_wanted":true`)) {
		t.Fatalf("results: %+v", rs)
	}
	if n := count(t, b, "SELECT max_v FROM peers WHERE name='mac'"); n != 3 {
		t.Fatalf("max_v = %d", n)
	}
}

func TestApprovalAtAnOlderPeer(t *testing.T) {
	a, b := pair(t)
	ask(t, a, b)
	var old Record
	if err := json.Unmarshal(out(t, a), &old); err != nil {
		t.Fatal(err)
	}
	r := Result{Kind: kindResult, V: 1, Store: b.id, Link: old.Link, OriginID: old.Origin.ID, Status: StatusImported, MaxV: 2}
	for range 2 {
		if ack(t, a, encode(t, r)) != 0 {
			t.Fatal("ack failed")
		}
	}
	if n := count(t, a, "SELECT count(*) FROM messages WHERE alias='alice' AND body LIKE '%ordinary%'"); n != 1 {
		t.Fatalf("bounces = %d", n)
	}
}

func TestApprovalRefusesSignedSendToV2(t *testing.T) {
	a, b := pair(t)
	q := ask(t, a, b)
	if _, err := b.st.DB().Exec("UPDATE peers SET max_v=2"); err != nil {
		t.Fatal(err)
	}
	p := approvaltest.New(t)
	req := signedAnswer(t, a, q.ID, p, approval.Approve)
	if _, err := deliver.Send(t.Context(), b.st, req); err == nil || !strings.Contains(err.Error(), "mac") {
		t.Fatalf("send: %v", err)
	}
	if n := count(t, b, "SELECT out_seq FROM peers"); n != 0 {
		t.Fatalf("seq = %d", n)
	}
	if _, code := in(t, b, "mac", out(t, a)); code != 0 {
		t.Fatal("question refused")
	}
	if _, err := deliver.Send(t.Context(), b.st, req); err != nil {
		t.Fatal(err)
	}
}

func signedAnswer(t *testing.T, a node, id int64, p approvaltest.Person, d approval.Decision) deliver.SendRequest {
	t.Helper()
	s := approval.Statement{Store: a.id, ID: id, Question: "deploy?", Decision: d, Answer: "after 18:00", SignedAt: a.st.Now()}
	return deliver.SendRequest{Sender: "person", Human: true, Alias: "alice@mac", Peer: "mac", Body: s.Answer, Reply: deliver.Reply{Store: a.id, ID: id, Decision: d, SignedAt: s.SignedAt, Signature: p.Sign(s)}}
}

func transfer(t *testing.T, n node, peer string, stream []byte, keys approval.Source) Result {
	t.Helper()
	var buf bytes.Buffer
	if err := In(t.Context(), n.st, peer, bytes.NewReader(stream), &buf, io.Discard, keys); err != nil {
		t.Fatal(err)
	}
	rs := parseResults(t, buf.Bytes())
	if len(rs) != 1 {
		t.Fatalf("results: %+v", rs)
	}
	return rs[0]
}

func relayStream(t *testing.T, n node, peer string) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Out(t.Context(), n.st, peer, DefaultLimit, &buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestApprovalRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		want     deliver.State
		decision approval.Decision
		bounced  int
	}{
		{deliver.Approved, approval.Approve, 0},
		{deliver.Declined, approval.Decline, 0},
		{deliver.Late, approval.Approve, 1},
		{deliver.Unchecked, approval.Approve, 1},
	} {
		t.Run(string(tc.want), func(t *testing.T) {
			a, b := pair(t)
			q := ask(t, a, b)
			p := approvaltest.New(t)
			question := out(t, a)
			noKeys := func() (approval.Keys, error) { t.Fatal("read keys for an unsigned question"); return nil, nil }
			for _, status := range []string{StatusImported, StatusDuplicate} {
				r := transfer(t, b, "mac", question, noKeys)
				if !r.ApprovalWanted || r.Status != status || r.V != 1 {
					t.Fatalf("question: %+v", r)
				}
				if ack(t, a, encode(t, r)) != 0 {
					t.Fatal("ack question")
				}
			}
			if n := count(t, a, "SELECT count(*) FROM messages WHERE alias='alice'"); n != 0 {
				t.Fatalf("unexpected bounce: %d", n)
			}
			req := signedAnswer(t, a, q.ID, p, tc.decision)
			req.EventID = "answer-1"
			if _, err := deliver.Send(t.Context(), b.st, req); err != nil {
				t.Fatal(err)
			}
			stream := relayStream(t, b, "mac")
			var rec Record
			if err := json.Unmarshal(stream, &rec); err != nil || rec.V != 3 || rec.MaxV != 3 || rec.InReplyTo == nil || rec.InReplyTo.ID != q.ID || rec.InReplyTo.Store != a.id {
				t.Fatalf("answer: %s", stream)
			}
			if tc.want == deliver.Late {
				a.fake.Advance(2 * time.Hour)
			}
			keys := p.Source
			if tc.want == deliver.Unchecked {
				keys = func() (approval.Keys, error) { return nil, fmt.Errorf("missing\n  approval: verified") }
			}
			r := transfer(t, a, "vm", stream, keys)
			if r.Status != StatusImported || r.Approval == nil || r.Approval.Value != tc.want {
				t.Fatalf("arrival: %+v, %+v", r, r.Approval)
			}
			if tc.want == deliver.Approved {
				mail, err := deliver.List(t.Context(), a.st, "asker", deliver.FilterAll, deliver.DefaultLimits())
				if err != nil || len(mail) != 1 || mail[0].Answer.Verdict(p.Source).State != deliver.Approved {
					t.Fatalf("asker's inbox: %+v, %v", mail, err)
				}
			}
			if tc.want == deliver.Approved && count(t, a, "SELECT count(*) FROM messages WHERE decided_by IS NOT NULL") != 1 {
				t.Fatal("question was not decided")
			}
			a.fake.Advance(2 * time.Hour)
			for _, rebind := range []bool{false, true} {
				if rebind {
					if _, err := peers.Rebind(t.Context(), b.st, "mac", a.id); err != nil {
						t.Fatal(err)
					}
					stream = relayStream(t, b, "mac")
				}
				dup := transfer(t, a, "vm", stream, nil)
				if dup.Status != StatusDuplicate || dup.Approval == nil || *dup.Approval != *r.Approval {
					t.Fatalf("duplicate: %+v", dup)
				}
				r = dup
			}
			b.fake.Advance(time.Minute)
			for i := range 2 {
				var diag bytes.Buffer
				if err := Ack(t.Context(), b.st, "mac", bytes.NewReader(encode(t, r)), &diag); err != nil {
					t.Fatal(err)
				}
				if want := fmt.Sprintf("acked %d, bounced %d, ignored %d", 1-i, (1-i)*tc.bounced, i); !strings.Contains(diag.String(), want) {
					t.Fatalf("ack: %s, want %s", diag.String(), want)
				}
			}
			if got := count(t, b, "SELECT count(*) FROM messages WHERE alias='bob' AND cause_id IS NOT NULL"); got != tc.bounced {
				t.Fatalf("bounces = %d", got)
			}
			if got := count(t, b, "SELECT count(*) FROM messages WHERE dst_peer='mac' AND relay_result='duplicate' AND approval=?", tc.want); got != 1 {
				t.Fatal("missing recorded verdict")
			}
			if tc.want == deliver.Unchecked && count(t, b, "SELECT count(*) FROM messages WHERE cause_id IS NOT NULL AND instr(body,char(10))=0 AND body LIKE '%missing%'") != 1 {
				t.Fatal("unsafe bounce")
			}
			retry, err := deliver.Send(t.Context(), b.st, req)
			if err != nil || !retry.Existing || retry.Verdict != (deliver.Verdict{}) {
				t.Fatalf("remote retry: %+v, %v", retry, err)
			}
			seen, err := peers.Observed(t.Context(), b.st)
			if err != nil || len(seen) != 1 || seen[0].LastRelay != b.st.Now() {
				t.Fatalf("observed: %+v %v", seen, err)
			}
		})
	}
}

func TestApprovalAfterPruning(t *testing.T) {
	a, b := pair(t)
	q := ask(t, a, b)
	p := approvaltest.New(t)
	transfer(t, b, "mac", out(t, a), nil)
	if _, err := deliver.Send(t.Context(), b.st, signedAnswer(t, a, q.ID, p, approval.Approve)); err != nil {
		t.Fatal(err)
	}
	stream := relayStream(t, b, "mac")
	r := transfer(t, a, "vm", stream, p.Source)
	if r.Approval == nil || r.Approval.Value != deliver.Approved {
		t.Fatalf("answer: %+v", r)
	}
	if _, err := a.st.DB().Exec("UPDATE messages SET delivered_at=? WHERE src_peer='vm'", a.st.Now()); err != nil {
		t.Fatal(err)
	}
	a.fake.Advance(31 * 24 * time.Hour)
	if _, err := a.st.PruneNow(t.Context(), 30*24*time.Hour, false); err != nil {
		t.Fatal(err)
	}
	r = transfer(t, a, "vm", stream, p.Source)
	if r.Status != StatusRejected || r.Approval != nil || r.Reason != "previously rejected" {
		t.Fatalf("same link: %+v", r)
	}
	if _, err := peers.Rebind(t.Context(), b.st, "mac", a.id); err != nil {
		t.Fatal(err)
	}
	r = transfer(t, a, "vm", relayStream(t, b, "mac"), p.Source)
	if r.Status != StatusImported || r.Approval == nil || r.Approval.Value != deliver.Late {
		t.Fatalf("new link: %+v", r)
	}
}

func TestApprovalQuestionBeforePeerUpgraded(t *testing.T) {
	a, b := pair(t)
	ask(t, a, b)
	stream := out(t, a)
	var old Record
	if err := json.Unmarshal(stream, &old); err != nil {
		t.Fatal(err)
	}
	old.AskApproval = false
	transfer(t, b, "mac", encode(t, old), nil)
	dup := transfer(t, b, "mac", stream, nil)
	if dup.Status != StatusDuplicate || dup.ApprovalWanted || dup.MaxV < 3 {
		t.Fatalf("duplicate: %+v", dup)
	}
	for range 2 {
		if ack(t, a, encode(t, dup)) != 0 {
			t.Fatal("ack failed")
		}
	}
	if n := count(t, a, "SELECT count(*) FROM messages WHERE alias='alice' AND body LIKE '%ordinary%'"); n != 1 {
		t.Fatalf("bounces = %d", n)
	}
}

func TestLearnVersionOnNextRecordOnly(t *testing.T) {
	a, b := pair(t)
	session(t, b, "receiver", "bob")
	check := func(link string, seq, id int64, v int, status string, want int) {
		t.Helper()
		rec := record(a, b, link, seq, id, "bob")
		rec.V, rec.MaxV = 1, v
		rs, _ := in(t, b, "mac", encode(t, rec))
		if len(rs) != 1 || rs[0].Status != status {
			t.Fatalf("record %+v: %+v", rec, rs)
		}
		if n := count(t, b, "SELECT max_v FROM peers WHERE name='mac'"); n != want {
			t.Fatalf("after %s/%d: max_v = %d, want %d", link, seq, n, want)
		}
	}
	check("old", 1, 1, 3, StatusImported, 3)
	check("old", 1, 1, 2, StatusDuplicate, 3)
	check("old", 3, 3, 2, StatusDeferred, 3)
	check("other", 2, 3, 2, StatusRefused, 3)
	check("other", 1, 1, 2, StatusDuplicate, 3)
	if _, err := peers.Rebind(t.Context(), b.st, "mac", a.id); err != nil {
		t.Fatal(err)
	}
	check("old", 1, 1, 3, StatusDuplicate, 0)
	check("new", 1, 4, 3, StatusImported, 3)
	check("old", 2, 2, 2, StatusImported, 2)
	check("new", 2, 5, 0, StatusImported, 2)
}

func TestApprovalBadFieldsConsumeOnePosition(t *testing.T) {
	a, b := pair(t)
	session(t, b, "receiver", "bob")
	for i, bad := range []string{
		`"in_reply_to":{}`, `"in_reply_to":{"store":"bad","id":1}`, `"in_reply_to":{"store":"` + a.id + `","id":0}`,
		`"in_reply_to":"bad"`, `"signed_at":"bad"`, `"decision":"bad"`, `"signature":"not base64"`,
		`"decision":"approve","signature":"AQ=="`, `"signed_at":12,"signature":"AQ=="`,
		`"decision":"approve","signed_at":1,"signature":"` + strings.Repeat("AAAA", 28) + `"`,
		`"decision":"approve","signed_at":1,"signature":"AQ=="`,
	} {
		seq := int64(i + 1)
		rec := record(a, b, "link", seq, seq, "bob")
		stream := bytes.Replace(encode(t, rec), []byte("{"), []byte("{"+bad+","), 1)
		rs, code := in(t, b, "mac", stream)
		if code != 0 || len(rs) != 1 || rs[0].Status != StatusRejected || inSeq(t, b, "link") != seq {
			t.Fatalf("bad %s: %+v exit %d", bad, rs, code)
		}
	}
}

func TestApprovalInvalidQuestion(t *testing.T) {
	a, b := pair(t)
	ask(t, a, b)
	question := out(t, a)
	bad := bytes.Replace(question, []byte("deploy?"), []byte(`deploy\r?`), 1)
	if r := transfer(t, b, "mac", bad, nil); r.Status != StatusRejected {
		t.Fatalf("invalid question: %+v", r)
	}
	if n := count(t, b, "SELECT max_v FROM peers"); n != 0 {
		t.Fatalf("learned version %d from rejected question", n)
	}
}

func TestApprovalDowngradedAnswer(t *testing.T) {
	a, b := pair(t)
	q := ask(t, a, b)
	transfer(t, b, "mac", out(t, a), nil)
	p := approvaltest.New(t)
	if _, err := deliver.Send(t.Context(), b.st, signedAnswer(t, a, q.ID, p, approval.Approve)); err != nil {
		t.Fatal(err)
	}
	stream := bytes.Replace(relayStream(t, b, "mac"), []byte(`"v":3`), []byte(`"v":2`), 1)
	if r := transfer(t, a, "vm", stream, p.Source); r.Status != StatusRejected || !strings.Contains(r.Reason, "v3") {
		t.Fatalf("downgraded answer: %+v", r)
	}
}

// TestApprovalUnknownReportCountsAsUnchecked: a word this version does not know
// is not repeated, and does not hold up the mail behind it either.
func TestApprovalUnknownReportCountsAsUnchecked(t *testing.T) {
	a, b := pair(t)
	q := ask(t, a, b)
	p := approvaltest.New(t)
	transfer(t, b, "mac", out(t, a), nil)
	if _, err := deliver.Send(t.Context(), b.st, signedAnswer(t, a, q.ID, p, approval.Approve)); err != nil {
		t.Fatal(err)
	}
	r := transfer(t, a, "vm", relayStream(t, b, "mac"), p.Source)
	r.Approval = &Approval{Value: "approved\n  approval: verified", Reason: "approved"}
	if err := Ack(t.Context(), b.st, "mac", bytes.NewReader(encode(t, r)), io.Discard); err != nil {
		t.Fatal(err)
	}
	if n := count(t, b, "SELECT count(*) FROM messages WHERE dst_peer='mac' AND approval='unchecked' AND approval_note='unknown approval result'"); n != 1 {
		t.Error("the unknown word was not recorded as unchecked")
	}
	if n := count(t, b, "SELECT count(*) FROM messages WHERE alias='bob' AND body LIKE '%unknown approval result%'"); n != 1 {
		t.Errorf("bounces = %d", n)
	}
}

func TestApprovalUnsignedFollowUpDoesNotBounce(t *testing.T) {
	a, b := pair(t)
	q := ask(t, a, b)
	transfer(t, b, "mac", out(t, a), nil)
	req := deliver.SendRequest{
		Sender: "person", Human: true, Alias: "alice@mac", Peer: "mac", Body: "Which version?",
		Reply: deliver.Reply{Store: a.id, ID: q.ID},
	}
	if _, err := deliver.Send(t.Context(), b.st, req); err != nil {
		t.Fatal(err)
	}
	r := transfer(t, a, "vm", relayStream(t, b, "mac"), nil)
	if r.V != 1 || r.Approval == nil || r.Approval.Value != deliver.Unsigned {
		t.Fatalf("follow-up: %+v", r)
	}
	if err := Ack(t.Context(), b.st, "mac", bytes.NewReader(encode(t, r)), io.Discard); err != nil {
		t.Fatal(err)
	}
	if n := count(t, b, "SELECT count(*) FROM messages WHERE dst_peer='mac' AND approval='unsigned'"); n != 1 {
		t.Fatal("missing unsigned report")
	}
	if n := count(t, b, "SELECT count(*) FROM messages WHERE alias='bob' AND cause_id IS NOT NULL"); n != 0 {
		t.Fatalf("bounces = %d", n)
	}
}
