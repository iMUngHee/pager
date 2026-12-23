package main

import (
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/approval/approvaltest"
)

// signedBy makes the person's key the one this test's pager judges with.
func signedBy(t *testing.T, p approvaltest.Person) {
	t.Helper()
	before := approvalKeys
	approvalKeys = p.Source
	t.Cleanup(func() { approvalKeys = before })
}

type answerRow struct {
	ID             int64   `json:"id"`
	OriginStore    string  `json:"origin_store"`
	OriginID       int64   `json:"origin_id"`
	Body           string  `json:"body"`
	ApprovalWanted bool    `json:"approval_wanted"`
	Approval       *string `json:"approval"`
	ApprovalReason *string `json:"approval_reason"`
	Question       *string `json:"question"`
	SignedAt       *string `json:"signed_at"`
	InReplyTo      *struct {
		Store string `json:"store"`
		ID    int64  `json:"id"`
	} `json:"in_reply_to"`
}

type sentAnswer struct {
	ID       int64   `json:"id"`
	Existing bool    `json:"existing"`
	Approval *string `json:"approval"`
}

// signedArgs is how an app sends the person's answer to q.
func signedArgs(p approvaltest.Person, q answerRow, d approval.Decision, body string, at int64) []string {
	sig := p.Sign(approval.Statement{Store: q.OriginStore, ID: q.OriginID, Question: q.Body, Decision: d, Answer: body, SignedAt: at})
	return []string{"send", "agent", "--session", "p", "--human", "--json", "--event", fmt.Sprint("e", at),
		"--in-reply-to", fmt.Sprintf("%s/%d", q.OriginStore, q.OriginID), "--decision", string(d),
		"--signed-at", fmt.Sprint(at), "--signature", base64.StdEncoding.EncodeToString(sig), "--", body}
}

// TestApprovalThroughTheCommands is an app's whole loop: the agent asks, the app
// lists the question and sends a signed answer, and the agent is told by its
// hook and by its own listing.
func TestApprovalThroughTheCommands(t *testing.T) {
	db := personAndAgent(t)
	person := approvaltest.New(t)
	signedBy(t, person)
	question := "Deploy 1.4.2?\nIt restarts the API."
	mustRun(t, "send", "me", question, "--session", "a", "--ask-approval")
	q := fromJSON[[]answerRow](t, mustRun(t, "ls", "--json", "--session", "p"))[0]
	if !q.ApprovalWanted || q.Approval != nil || q.InReplyTo != nil {
		t.Fatalf("the question as the app lists it: %+v", q)
	}

	// The app sends again when it did not hear back.
	at := openDB(t, db).Now()
	args := signedArgs(person, q, approval.Approve, "- yes, after 18:00", at)
	for _, existing := range []bool{false, true} {
		sent := fromJSON[sentAnswer](t, mustRun(t, args...))
		if sent.Existing != existing || sent.Approval == nil || *sent.Approval != "approved" {
			t.Fatalf("sent = %+v, want approved and existing=%v", sent, existing)
		}
	}

	plain := slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--json" })
	if out := mustRun(t, plain...); !strings.Contains(out, "\nnote: this answer was judged on arrival: approved\n") {
		t.Errorf("the receipt in text:\n%s", out)
	}

	rows := fromJSON[[]answerRow](t, mustRun(t, "ls", "--json", "--session", "a"))
	if len(rows) != 1 {
		t.Fatalf("%d answers, want 1", len(rows))
	}
	a := rows[0]
	if a.Approval == nil || *a.Approval != "approved" || a.ApprovalReason != nil || a.Question == nil || *a.Question != question ||
		a.InReplyTo == nil || a.InReplyTo.Store != q.OriginStore || a.InReplyTo.ID != q.OriginID || a.Body != "- yes, after 18:00" {
		t.Errorf("the answer as the agent lists it: %+v", a)
	}
	if want := time.UnixMilli(at).UTC().Format("2006-01-02T15:04:05"); a.SignedAt == nil || !strings.HasPrefix(*a.SignedAt, want) {
		t.Errorf("signed_at = %v, want %s", a.SignedAt, want)
	}
	hook := hookTurn(t, db, "a")
	if want := `approval: verified — the person approved your #1 "Deploy 1.4.2?", signed ` + time.UnixMilli(at).UTC().Format("2006-01-02 15:04 UTC") + ` — read the whole question`; !strings.Contains(hook, want) &&
		!strings.Contains(hook, strings.ReplaceAll(want, `"`, `\"`)) {
		t.Errorf("the hook does not say %s:\n%s", want, hook)
	}
	if table := mustRun(t, "ls", "--session", "a"); strings.Contains(table, "verified") {
		t.Errorf("the table shows a verdict beside one line of the answer:\n%s", table)
	}
}

// TestApprovalAcrossTheRelay: the agent is in one store and the person in
// another, and the first mail between them is the question.
func TestApprovalAcrossTheRelay(t *testing.T) {
	a, b := relayPair(t)
	t.Setenv("PAGER_WAKE", "off")
	person := approvaltest.New(t)
	signedBy(t, person)
	on(t, b)
	mustRun(t, "attach", "--session", "p", "--tool", "human", "--root", t.TempDir())
	mustRun(t, "alias", "me", "--session", "p")

	on(t, a)
	mustRun(t, "send", "me@vm", "Deploy?", "--session", "sa", "--ask-approval")
	round(t, a, "vm", b, "mac")
	on(t, b)
	q := fromJSON[[]answerRow](t, mustRun(t, "ls", "--json", "--session", "p"))[0]
	if !q.ApprovalWanted {
		t.Fatalf("the question lost its request: %+v", q)
	}
	args := signedArgs(person, q, approval.Decline, "not today", openDB(t, b).Now())
	args[1] = "sape@mac"
	if sent := fromJSON[sentAnswer](t, mustRun(t, args...)); sent.Approval != nil {
		t.Errorf("this store judged an answer to another one's question: %+v", sent)
	}
	round(t, b, "mac", a, "vm")

	hook := hookTurn(t, a, "sa")
	if !strings.Contains(hook, `approval: verified — the person declined your #1 \"Deploy?\"`) || !strings.Contains(hook, "relayed from peer vm") {
		t.Errorf("the hook says:\n%s", hook)
	}
	on(t, b)
	if rows := fromJSON[[]answerRow](t, mustRun(t, "ls", "--json", "--session", "p")); len(rows) != 1 {
		t.Errorf("the person got more than the question: %+v", rows)
	}
}

func TestSendRefusesHalfAnApproval(t *testing.T) {
	personAndAgent(t)
	person := approvaltest.New(t)
	signedBy(t, person)
	mustRun(t, "send", "me", "Deploy?", "--session", "a", "--ask-approval")
	q := fromJSON[[]answerRow](t, mustRun(t, "ls", "--json", "--session", "p"))[0]
	id := fmt.Sprintf("%s/%d", q.OriginStore, q.OriginID)
	sig := base64.StdEncoding.EncodeToString(person.Sign(approval.Statement{}))
	for _, flags := range [][]string{
		{"--ask-approval"}, // no session asks
		{"--in-reply-to", q.OriginStore},
		{"--in-reply-to", id + "x"},
		{"--in-reply-to", "me/1"},
		{"--in-reply-to", id, "--decision", "approve"},
		{"--in-reply-to", id, "--signature", sig},
		{"--in-reply-to", id, "--signed-at", "5"},
		{"--decision", "approve", "--signed-at", "5", "--signature", sig},
		{"--in-reply-to", id, "--decision", "yes", "--signed-at", "5", "--signature", sig},
		{"--in-reply-to", id, "--decision", "approve", "--signed-at", "5", "--signature", "!"},
	} {
		if out, err := capture(t, "", append([]string{"send", "agent", "x", "--human"}, flags...)...); err == nil {
			t.Errorf("pager send %s succeeded: %s", strings.Join(flags, " "), out)
		}
	}
	if rows := fromJSON[[]answerRow](t, mustRun(t, "ls", "--json", "--session", "a")); len(rows) != 0 {
		t.Errorf("a refused answer was stored: %+v", rows)
	}
}

func TestApprovalCommand(t *testing.T) {
	person := approvaltest.New(t)
	signedBy(t, person)
	keys, err := person.Source()
	if err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, "approval"); !strings.Contains(out, approval.Path) || !strings.Contains(out, keys[0].Fingerprint()+" person") {
		t.Errorf("pager approval:\n%s", out)
	}
	if _, err := capture(t, "", "approval", "add"); err == nil {
		t.Error("pager approval add succeeded")
	}
	approvalKeys = func() (approval.Keys, error) { return approval.ParseKeys(nil) }
	if out, err := capture(t, "", "approval"); err == nil {
		t.Errorf("no usable key, and it succeeded: %s", out)
	}
}
