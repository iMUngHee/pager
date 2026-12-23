package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iMUngHee/pager/internal/deliver"
)

type listedRow struct {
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

type sentRow struct {
	ID       int64    `json:"id"`
	To       string   `json:"to"`
	Existing bool     `json:"existing"`
	Notes    []string `json:"notes"`
}

func fromJSON[T any](t *testing.T, out string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	return v
}

// personAndAgent sets up the inbox an app serves and one agent to talk to.
func personAndAgent(t *testing.T) (db string) {
	t.Helper()
	dir := t.TempDir()
	db = filepath.Join(dir, "msg.db")
	t.Setenv("PAGER_DB", db)
	t.Setenv("PAGER_WAKE", "off")
	mustRun(t, "attach", "--session", "p", "--tool", "human", "--root", dir)
	mustRun(t, "alias", "me", "--session", "p")
	mustRun(t, "attach", "--session", "a", "--tool", "claude", "--root", dir)
	mustRun(t, "alias", "agent", "--session", "a")
	return db
}

// TestPersonReadsAndAnswers is the app's whole loop: list, read, answer, and
// the agent's hook receives the answer.
func TestPersonReadsAndAnswers(t *testing.T) {
	personAndAgent(t)
	if got := strings.TrimSpace(mustRun(t, "ls", "--json", "--session", "p")); got != "[]" {
		t.Errorf("empty inbox = %q, want []", got)
	}
	body := "첫 줄 <b>&\n" + strings.Repeat("길다", 300)
	mustRun(t, "send", "me", body, "--session", "a", "--kind", "result")

	raw := mustRun(t, "ls", "--json", "--waiting", "--session", "p")
	if !strings.Contains(raw, "<b>&") {
		t.Errorf("the body was HTML-escaped:\n%.200s", raw)
	}
	rows := fromJSON[[]listedRow](t, raw)
	if len(rows) != 1 {
		t.Fatalf("listed %d, want 1", len(rows))
	}
	m := rows[0]
	if m.Body != body || m.State != "waiting" || m.Alias != "me" || m.SenderLabel != "agent" || m.CreatedAt == "" {
		t.Errorf("row = %+v", m)
	}
	if m.EventKind != "result" || m.SrcPeer != nil {
		t.Errorf("kind = %q, src_peer = %v; want result and null", m.EventKind, m.SrcPeer)
	}
	if m.OriginID != m.ID || len(m.OriginStore) != 32 {
		t.Errorf("origin = %s/%d, want this store and #%d", m.OriginStore, m.OriginID, m.ID)
	}
	if m.ReplyTo == nil || *m.ReplyTo != "agent" || m.ReplySession == nil || *m.ReplySession != "a" {
		t.Fatalf("reply address = %v / %v", m.ReplyTo, m.ReplySession)
	}

	mustRun(t, "read", fmt.Sprintf("#%d", m.ID), "--session", "p")
	if got := strings.TrimSpace(mustRun(t, "ls", "--json", "--waiting", "--session", "p")); got != "[]" {
		t.Errorf("still waiting after read: %s", got)
	}
	if rows := fromJSON[[]listedRow](t, mustRun(t, "ls", "--json", "--session", "p")); rows[0].State != "seen" {
		t.Errorf("state after read = %q, want seen", rows[0].State)
	}
	mustRun(t, "read", "--undo", fmt.Sprint(m.ID), "--session", "p")
	if rows := fromJSON[[]listedRow](t, mustRun(t, "ls", "--json", "--waiting", "--session", "p")); len(rows) != 1 || rows[0].State != "waiting" {
		t.Errorf("waiting after undo = %+v, want the message again", rows)
	}
	mustRun(t, "read", fmt.Sprint(m.ID), "--session", "p")

	answer := []string{"send", *m.ReplyTo, "그렇게 하세요", "--session", "p", "--human", "--json",
		"--expect-session", *m.ReplySession, "--event", "answer-1"}
	first := fromJSON[sentRow](t, mustRun(t, answer...))
	again := fromJSON[sentRow](t, mustRun(t, answer...))
	if first.ID == 0 || first.Existing || first.To != "agent" || first.Notes == nil {
		t.Errorf("first answer = %+v", first)
	}
	if again.ID != first.ID || !again.Existing {
		t.Errorf("retried answer = %+v, want the first one", again)
	}

	hook, err := capture(t, `{"session_id":"a","hook_event_name":"UserPromptSubmit","prompt":"go"}`, "hook", "UserPromptSubmit")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(hook, "그렇게 하세요"); n != 1 || !strings.Contains(hook, "from me") {
		t.Errorf("the agent received the answer %d times:\n%s", n, hook)
	}
}

// TestAnswerDoesNotFollowAMovedName drives the exit code an app branches on.
func TestAnswerDoesNotFollowAMovedName(t *testing.T) {
	db := personAndAgent(t)
	out, err := capture(t, "", "send", "agent", "yes", "--session", "p", "--human", "--json", "--expect-session", "someone-else")
	if !errors.Is(err, deliver.ErrHolderChanged) || exitCode(err) != 4 {
		t.Errorf("err = %v (exit %d), want ErrHolderChanged and 4", err, exitCode(err))
	}
	if out != "" {
		t.Errorf("a refused send printed %q", out)
	}
	if n := countRows(t, db, "SELECT count(*) FROM messages"); n != 0 {
		t.Errorf("%d messages stored", n)
	}
}

func TestReadRefusesBadArguments(t *testing.T) {
	personAndAgent(t)
	mustRun(t, "send", "agent", "x", "--session", "p", "--human")
	for _, args := range [][]string{{"read", "--session", "p"}, {"read", "x", "--session", "p"}, {"read", "0", "--session", "p"}, {"read", "1", "--session", "p"}} {
		if out, err := capture(t, "", args...); err == nil {
			t.Errorf("pager %s succeeded: %s", strings.Join(args, " "), out)
		}
	}
}

// TestPersonAnswersAcrossStores sends a question over the relay, answers it at
// the address the listing gives, and carries the answer back.
func TestPersonAnswersAcrossStores(t *testing.T) {
	a, b := relayPair(t)
	on(t, b)
	mustRun(t, "attach", "--session", "p", "--tool", "human", "--root", t.TempDir())
	mustRun(t, "alias", "me", "--session", "p")
	on(t, a)
	mustRun(t, "send", "--session", "sa", "me@vm", "배포할까요?")
	storeA := strings.TrimSpace(mustRun(t, "relay", "id"))
	round(t, a, "vm", b, "mac")

	on(t, b)
	rows := fromJSON[[]listedRow](t, mustRun(t, "ls", "--json", "--session", "p"))
	if len(rows) != 1 || rows[0].ReplyTo == nil {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].SrcPeer == nil || *rows[0].SrcPeer != "mac" {
		t.Errorf("src_peer = %v, want mac", rows[0].SrcPeer)
	}
	if rows[0].ReplySession != nil || rows[0].OriginStore != storeA {
		t.Errorf("row = %+v, want origin store %s and no local session", rows[0], storeA)
	}
	mustRun(t, "send", *rows[0].ReplyTo, "네", "--session", "p", "--human", "--json", "--event", "r1")
	round(t, b, "mac", a, "vm")
	if n := countRows(t, a, "SELECT count(*) FROM messages WHERE body = '네' AND src_peer IS NOT NULL"); n != 1 {
		t.Errorf("the answer arrived %d times, want 1", n)
	}
}

// TestEmptyExpectedSessionIsRefused: an app that turns a null reply_session
// into "" must not lose the check it asked for.
func TestEmptyExpectedSessionIsRefused(t *testing.T) {
	db := personAndAgent(t)
	if out, err := capture(t, "", "send", "agent", "yes", "--session", "p", "--human", "--expect-session", ""); err == nil {
		t.Errorf("an empty expected session was accepted: %s", out)
	}
	if n := countRows(t, db, "SELECT count(*) FROM messages"); n != 0 {
		t.Errorf("%d messages stored", n)
	}
}

// TestUnanswerableSenderHasNoReplySession: --session is taken at its word, so a
// message can name a session nothing can reach.
func TestUnanswerableSenderHasNoReplySession(t *testing.T) {
	personAndAgent(t)
	mustRun(t, "send", "me", "hello", "--session", "never-attached", "--human")
	m := fromJSON[[]listedRow](t, mustRun(t, "ls", "--json", "--session", "p"))[0]
	if m.ReplyTo != nil || m.ReplySession != nil {
		t.Errorf("reply address = %v / %v, want both null", m.ReplyTo, m.ReplySession)
	}
}

// TestPersonNeedsAnExplicitSession: hooks plant PAGER_SESSION in what an agent
// runs, and taking it would turn that agent's session into a person's inbox.
func TestPersonNeedsAnExplicitSession(t *testing.T) {
	db := personAndAgent(t)
	t.Setenv("PAGER_SESSION", "a")
	if out, err := capture(t, "", "attach", "--tool", "human"); err == nil {
		t.Errorf("the agent's session was taken: %s", out)
	}
	if n := countRows(t, db, "SELECT count(*) FROM sessions WHERE session_id = 'a' AND tool = 'claude'"); n != 1 {
		t.Error("the agent's session changed")
	}
}

// TestWaitProcess runs pager wait the way an app does: as a process whose stdin
// the app holds open, with the mail sent by another one.
func TestWaitProcess(t *testing.T) {
	db := personAndAgent(t)
	mustRun(t, "send", "me", "already shown", "--session", "a")
	shown := fromJSON[[]listedRow](t, mustRun(t, "ls", "--json", "--session", "p"))[0].ID

	start := func(args ...string) *pagerProc {
		return startPager(t, db, append([]string{"wait", "--session", "p", "--after"}, args...)...)
	}
	atOnce, mail, closed, late := start("0"), start(fmt.Sprint(shown)), start(fmt.Sprint(shown)), start("999", "--timeout", "1s")
	if got, code := atOnce.result(t, 10*time.Second); got != "ready\n" || code != 0 {
		t.Errorf("mail never listed: %q, exit %d", got, code)
	}
	mail.running(t)
	closed.running(t)
	closed.stdin.Close()
	if got, code := closed.result(t, 10*time.Second); got != "" || code != 0 {
		t.Errorf("after the app left: %q, exit %d; want nothing", got, code)
	}
	mustRun(t, "send", "me", "new", "--session", "a")
	if got, code := mail.result(t, 10*time.Second); got != "ready\n" || code != 0 {
		t.Errorf("new mail: %q, exit %d", got, code)
	}
	if got, code := late.result(t, 10*time.Second); got != "timeout\n" || code != 0 {
		t.Errorf("no mail: %q, exit %d", got, code)
	}
}

// TestWaitWithStdinAtEndOfFile: mail that is already there is reported even
// when nothing holds stdin open, and every time, not only when the look wins a
// race against the end of file.
func TestWaitWithStdinAtEndOfFile(t *testing.T) {
	personAndAgent(t)
	if out := mustRun(t, "wait", "--session", "p", "--after", "0"); out != "" {
		t.Errorf("no mail: %q, want nothing", out)
	}
	mustRun(t, "send", "me", "hello", "--session", "a")
	for range 20 {
		if out := mustRun(t, "wait", "--session", "p", "--after", "0"); out != "ready\n" {
			t.Fatalf("mail is waiting: %q, want ready", out)
		}
	}
}

func TestWaitRefusesBadArguments(t *testing.T) {
	personAndAgent(t)
	for _, args := range [][]string{{}, {"--after", "-1"}, {"--after", "0", "x"}, {"--after", "0", "--timeout", "2h"}} {
		if out, err := capture(t, "", append([]string{"wait", "--session", "p"}, args...)...); err == nil {
			t.Errorf("pager wait %s succeeded: %s", strings.Join(args, " "), out)
		}
	}
}
