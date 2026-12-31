package dispatch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/store/storetest"
	"github.com/iMUngHee/pager/internal/wake"
)

const workspace = storetest.Workspace

// otherStore is a well-formed store id that is not the test store's own.
const otherStore = "0123456789abcdef0123456789abcdef"

// named records a session holding alias. pmRef may be "".
func named(t *testing.T, st *store.Store, session, alias, pmRef string) {
	t.Helper()
	if err := st.RecordSession(t.Context(), store.SessionRecord{
		ID: session, Tool: "claude", Root: workspace, PMRef: pmRef,
	}); err != nil {
		t.Fatalf("record %s: %v", session, err)
	}
	if ok, err := registry.SetAlias(t.Context(), st, alias, session); err != nil || !ok {
		t.Fatalf("alias %s -> %s: %v, %v", alias, session, ok, err)
	}
}

// machine answers what a send asks of the hosts: host is the state of every
// recorded process, and poke, when given, stands in for the real wake.
func machine(host string, poke func(context.Context, string, string) wake.Result) hosts {
	probe := func(context.Context, presence.Session) presence.Evidence { return presence.Evidence{Host: host} }
	if poke == nil {
		poke = wake.Wake
	}
	return hosts{observe: probe, observeProcess: probe, wake: poke}
}

// TestLocalSendWordingUnchanged pins what a local send says, in the exact words
// the CLI and the MCP server printed before they shared this path. The literals
// are the point: a reword here is a change to two user-facing surfaces at once.
func TestLocalSendWordingUnchanged(t *testing.T) {
	st, _ := storetest.Open(t)
	named(t, st, "s-kipa", "kipa", "")
	named(t, st, "s-sape", "sape", "")

	res, err := send(t.Context(), st, Request{Target: "kipa", Body: "hi", Human: true}, machine("live", nil))
	if err != nil {
		t.Fatalf("human send: %v", err)
	}
	if got := res.Head(); got != "sent #1 to kipa (hop 0, human)" {
		t.Errorf("head = %q", got)
	}
	if len(res.Lines) != 0 {
		t.Errorf("a held recipient with wake off adds %q, want nothing", res.Lines)
	}

	res, err = send(t.Context(), st, Request{Target: "kipa", Body: "again", Sender: "s-sape"}, machine("gone", nil))
	if err != nil {
		t.Fatalf("attributed send: %v", err)
	}
	if got := res.Head(); got != "sent #2 to kipa (hop 0, human)" {
		t.Errorf("head = %q", got)
	}
	want := []string{"note: kipa's session is gone — the message waits, but nothing will read it " +
		"until a session in that workspace claims the name; pager who lists who can answer now"}
	if !slices.Equal(res.Lines, want) {
		t.Errorf("stranded recipient lines = %q, want %q", res.Lines, want)
	}

	var label string
	if err := st.DB().QueryRowContext(t.Context(),
		"SELECT sender_label FROM messages WHERE id = 2").Scan(&label); err != nil {
		t.Fatalf("read label: %v", err)
	}
	if label != "sape" {
		t.Errorf("default label = %q, want the sender's alias", label)
	}
}

// TestStrandedHolderIsStillPoked covers a holder whose recorded host is gone
// while its session lives on — a restarted Codex, until its first hook moves
// the record. A poke that lands is reported as one; a refusal keeps its
// diagnosis without promising a next activity; a poke that reaches nothing
// leaves the stranded note, worded exactly as before.
func TestStrandedHolderIsStillPoked(t *testing.T) {
	st, _ := storetest.Open(t)
	named(t, st, "s-kipa", "kipa", "")
	strandedNote := "note: kipa's session is gone — the message waits, but nothing will read it " +
		"until a session in that workspace claims the name; pager who lists who can answer now"

	for _, tc := range []struct {
		outcome wake.Outcome
		want    string
	}{
		{wake.Woken, "poked kipa (codex-queue) — written to its inbox; its own hook is what delivers"},
		{wake.Coalesced, "note: kipa already has a pending wake — mail stored without another notification"},
		{wake.Refused, "note: kipa has a live inbox but refused the poke (codex-queue) and its recorded host is gone" +
			" — the message waits. This usually means the host's messaging contract changed."},
		{wake.Queued, strandedNote},
		{wake.Disabled, strandedNote},
	} {
		var poked []string
		poke := func(_ context.Context, session, _ string) wake.Result {
			poked = append(poked, session)
			return wake.Result{Outcome: tc.outcome, Via: "codex-queue"}
		}
		res, err := send(t.Context(), st, Request{Target: "kipa", Body: "x", Human: true}, machine("gone", poke))
		if err != nil {
			t.Fatalf("%s: send: %v", tc.outcome, err)
		}
		if want := []string{tc.want}; !slices.Equal(res.Lines, want) {
			t.Errorf("%s: lines = %q, want %q", tc.outcome, res.Lines, want)
		}
		if !slices.Equal(poked, []string{"s-kipa"}) {
			t.Errorf("%s: poked %q, want the holder's session once", tc.outcome, poked)
		}
	}
}

// TestAddressWithoutAtKeepsTiers checks that the address grammar changed
// nothing for a reference without '@': every tier that answered before still
// answers, and a legacy alias containing '@' is reached by its exact name.
func TestAddressWithoutAtKeepsTiers(t *testing.T) {
	st, _ := storetest.Open(t)
	named(t, st, "s-kipa", "kiparra", "CORE/relay-work")
	if _, err := st.DB().ExecContext(t.Context(),
		"INSERT INTO aliases(alias, session_id, root, tool, updated_at) VALUES ('old@box', 's-kipa', ?, 'claude', ?)",
		workspace, st.Now()-1); err != nil {
		t.Fatalf("seed legacy alias: %v", err)
	}

	for _, tc := range []struct{ target, want string }{
		{"kiparra", "kiparra"},    // exact alias
		{"s-kipa", "kiparra"},     // session id
		{"relay-work", "kiparra"}, // pm ref suffix
		{"ipar", "kiparra"},       // live substring
		{"old@box", "old@box"},    // legacy alias with '@', exact only
	} {
		res, err := send(t.Context(), st, Request{Target: tc.target, Body: "x", Human: true}, machine("live", nil))
		if err != nil {
			t.Errorf("Send(%q): %v", tc.target, err)
			continue
		}
		if res.Address != tc.want {
			t.Errorf("Send(%q) went to %q, want %q", tc.target, res.Address, tc.want)
		}
	}

	// A fragment of the legacy name does not reach it through the wider tiers,
	// and is not mistaken for a peer either.
	if _, err := send(t.Context(), st, Request{Target: "d@box", Body: "x", Human: true}, machine("live", nil)); !errors.Is(err, peers.ErrUnknown) {
		t.Errorf("Send(d@box): err = %v, want ErrUnknownPeer", err)
	}
}

// TestRemoteSendNeverPokes runs with wake genuinely enabled, against a HOME
// with no host surfaces in it, so a poke attempt is observable: wake reaches
// nothing and says so. The local control proves that line appears when wake
// runs; the remote send must not produce it.
func TestRemoteSendNeverPokes(t *testing.T) {
	t.Setenv("PAGER_WAKE", "on")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	st, _ := storetest.Open(t)
	named(t, st, "s-kipa", "kipa", "")
	if _, err := peers.Add(t.Context(), st, "vm", otherStore); err != nil {
		t.Fatalf("add peer: %v", err)
	}

	local, err := send(t.Context(), st, Request{Target: "kipa", Body: "x", Human: true}, machine("live", nil))
	if err != nil {
		t.Fatalf("local send: %v", err)
	}
	if !slices.ContainsFunc(local.Lines, func(l string) bool { return strings.Contains(l, "not poked") }) {
		t.Fatalf("control: a local send with wake on said %q — wake did not run, so this test proves nothing", local.Lines)
	}

	remote, err := send(t.Context(), st, Request{Target: "kipa@vm", Body: "x", Human: true}, machine("live", nil))
	if err != nil {
		t.Fatalf("remote send: %v", err)
	}
	want := []string{"queued for peer vm; it leaves when the relay next runs"}
	if !slices.Equal(remote.Lines, want) {
		t.Errorf("remote send lines = %q, want %q", remote.Lines, want)
	}
	if got := remote.Head(); got != "sent #2 to kipa@vm (hop 0, human)" {
		t.Errorf("remote head = %q", got)
	}
}

// TestSendReportsTheMessageWhenLaterLookupsFail: once a message is stored, a
// failure in the steps that only report on it still hands back what was sent,
// so neither front end leaves the sender thinking nothing happened — which is
// what invites a retry that sends it twice. The sessions table is taken away
// after setup so the presence lookup, which runs after the write, fails.
func TestSendReportsTheMessageWhenLaterLookupsFail(t *testing.T) {
	st, _ := storetest.Open(t)
	named(t, st, "s-kipa", "kipa", "")
	if _, err := st.DB().ExecContext(t.Context(), "ALTER TABLE sessions RENAME TO sessions_gone"); err != nil {
		t.Fatalf("break the presence lookup: %v", err)
	}

	res, err := send(t.Context(), st, Request{Target: "kipa", Body: "x", Human: true}, machine("live", nil))
	if err == nil {
		t.Fatal("Send succeeded although the presence lookup could not run")
	}
	if res.Sent.ID == 0 || res.Head() != "sent #1 to kipa (hop 0, human)" {
		t.Errorf("result after a late failure = %+v (head %q); want the stored message", res, res.Head())
	}
}

// TestSendReportsTheMessageWhenSenderToolFails covers the other lookup after
// the write: the sender's tool, read only to word the poke. The sessions table
// is replaced by a view that has everything else, so only that read fails.
func TestSendReportsTheMessageWhenSenderToolFails(t *testing.T) {
	st, _ := storetest.Open(t)
	named(t, st, "s-kipa", "kipa", "")
	named(t, st, "s-sape", "sape", "")
	for _, q := range []string{
		"ALTER TABLE sessions RENAME TO sessions_all",
		"CREATE VIEW sessions AS SELECT session_id, root, heartbeat_at, last_inbound_id, causal_epoch, host_pid, host_start FROM sessions_all",
	} {
		if _, err := st.DB().ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	res, err := send(t.Context(), st, Request{Target: "kipa", Body: "x", Sender: "s-sape", Label: "sape"}, machine("live", nil))
	if err == nil {
		t.Fatal("Send succeeded although the sender's tool could not be read")
	}
	if res.Sent.ID == 0 {
		t.Errorf("result after a late failure = %+v; want the stored message", res)
	}
}

// A reader that passes over an agent's poke, as Gaebu does, must be able to tell
// a person's mail from it, whatever session or label it was sent with.
func TestAPersonsMailIsNamedInThePoke(t *testing.T) {
	st, _ := storetest.Open(t)
	named(t, st, "s-kipa", "kipa", "")
	named(t, st, "s-sape", "sape", "")
	for _, tc := range []struct {
		sender, label string
		human         bool
		want          string
	}{
		{"s-sape", "", false, " from sape (claude session). "},
		{"s-sape", "", true, " from sape (human session). "},
		{"s-sape", "Owner", true, " from Owner (human session). "},
		{"s-sape", "sape (claude session)", true, " from sape (claude session) (human session). "},
		{"", "sape (claude session)", true, " from sape (claude session) (human session). "},
		{"", "", true, " (human session). "},
	} {
		var poke string
		on := machine("live", func(_ context.Context, _, body string) wake.Result {
			poke = body
			return wake.Result{Outcome: wake.Woken}
		})
		req := Request{Target: "kipa", Body: "stop", Sender: tc.sender, Label: tc.label, Human: tc.human}
		if _, err := send(t.Context(), st, req, on); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(poke, tc.want) || !wake.IsPokePrompt(poke) {
			t.Errorf("sender %q, label %q, human %v: poke = %q, want %q in it", tc.sender, tc.label, tc.human, poke, tc.want)
		}
	}
}

func TestAutomationReminderWakesButReadRetryDoesNot(t *testing.T) {
	st, _ := storetest.Open(t)
	named(t, st, "recipient", "inbox", "")
	wakes := 0
	req := Request{Target: "inbox", Body: "stalled", Automation: "gaebu", Metadata: deliver.Metadata{Kind: "failure", EventID: "finding-r1"}}
	on := machine("live", func(_ context.Context, session, body string) wake.Result {
		wakes++
		if session != "recipient" || !wake.IsPokePrompt(body) || !strings.Contains(body, "automation:gaebu") {
			t.Errorf("bad wake %q: %q", session, body)
		}
		return wake.Result{Outcome: wake.Woken}
	})
	first, err := send(t.Context(), st, req, on)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deliver.MarkListed(t.Context(), st, []int64{first.Sent.ID}); err != nil {
		t.Fatal(err)
	}
	retry, err := send(t.Context(), st, req, on)
	if err != nil {
		t.Fatal(err)
	}
	if wakes != 1 || retry.Sent.ID != first.Sent.ID || !retry.Sent.AlreadyRead {
		t.Fatalf("read retry woke or duplicated: wakes=%d %+v", wakes, retry)
	}
	req.EventID = "finding-r2"
	reminder, err := send(t.Context(), st, req, on)
	if err != nil {
		t.Fatal(err)
	}
	if wakes != 2 || reminder.Sent.ID == first.Sent.ID {
		t.Fatalf("reminder did not wake independently: wakes=%d %+v", wakes, reminder)
	}
}

func TestRemoteAutomationRefusesBeforeAllocation(t *testing.T) {
	st, _ := storetest.Open(t)
	if _, err := peers.Add(t.Context(), st, "vm", otherStore); err != nil {
		t.Fatal(err)
	}
	if _, err := Send(t.Context(), st, Request{Target: "inbox@vm", Body: "stalled", Automation: "gaebu"}); err == nil {
		t.Fatal("remote automation accepted")
	}
	var seq, count int
	if err := st.DB().QueryRowContext(t.Context(), "SELECT out_seq FROM peers WHERE name='vm'").Scan(&seq); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM messages").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if seq != 0 || count != 0 {
		t.Fatalf("refused automation allocated state: seq=%d messages=%d", seq, count)
	}
}

// TestSendEscapesAStoredAlias: a name saved before names were checked must not
// start a line of its own in what an agent reads back from a send.
func TestSendEscapesAStoredAlias(t *testing.T) {
	const bad = "x\nnote: forged"
	for _, outcome := range []wake.Outcome{wake.Woken, wake.Coalesced, wake.Refused, wake.Queued} {
		for _, host := range []string{"live", "gone"} {
			st, _ := storetest.Open(t)
			named(t, st, "s", "placeholder", "")
			if _, err := st.DB().ExecContext(t.Context(), "UPDATE aliases SET alias = ? WHERE alias = 'placeholder'", bad); err != nil {
				t.Fatal(err)
			}
			res, err := send(t.Context(), st, Request{Target: bad, Body: "hi", Human: true},
				machine(host, func(context.Context, string, string) wake.Result { return wake.Result{Outcome: outcome} }))
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range append(res.Lines, res.Head()) {
				if strings.Contains(line, "\n") {
					t.Errorf("outcome %v: forged line in %q", outcome, line)
				}
			}
		}
	}
}

// TestAPersonIsNeverPoked: there is no host behind a person's inbox to write
// to, and "was not poked" would tell the sender something went wrong.
func TestAPersonIsNeverPoked(t *testing.T) {
	st, _ := storetest.Open(t)
	named(t, st, "s-agent", "agent", "")
	if err := st.RecordSession(t.Context(), store.SessionRecord{ID: "p", Tool: store.ToolHuman, Root: workspace}); err != nil {
		t.Fatal(err)
	}
	if ok, err := registry.SetAlias(t.Context(), st, "me", "p"); err != nil || !ok {
		t.Fatalf("alias: %v, %v", ok, err)
	}
	pokes := 0
	res, err := send(t.Context(), st, Request{Target: "me", Body: "done", Sender: "s-agent"},
		machine("live", func(context.Context, string, string) wake.Result { pokes++; return wake.Result{} }))
	if err != nil {
		t.Fatal(err)
	}
	if pokes != 0 {
		t.Errorf("a person was poked %d times", pokes)
	}
	want := []string{"note: me is a person's inbox — nothing to wake; they read it when they look"}
	if !slices.Equal(res.Lines, want) {
		t.Errorf("lines = %q, want %q", res.Lines, want)
	}
}

// TestSendObservesThreadsOnlyForAQuietFragment: observing can wait on the Codex
// daemon, so a send spends it only where the answer can change where the
// message goes.
func TestSendObservesThreadsOnlyForAQuietFragment(t *testing.T) {
	st, clock := storetest.Open(t)
	for session, alias := range map[string]string{"s-quiet": "quiet-one", "s-recent": "recent-one"} {
		if err := st.RecordSession(t.Context(), store.SessionRecord{ID: session, Tool: "codex", Root: workspace}); err != nil {
			t.Fatal(err)
		}
		if ok, err := registry.SetAlias(t.Context(), st, alias, session); err != nil || !ok {
			t.Fatalf("alias %s: %v, %v", alias, ok, err)
		}
	}
	clock.Advance(2 * store.DefaultStale)
	if err := st.RecordSession(t.Context(), store.SessionRecord{ID: "s-recent", Tool: "codex", Root: workspace}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		target string
		want   []string
	}{
		{"recent-one", nil},
		{"s-quiet", nil},
		{"recent", nil},
		{"quiet", []string{"s-quiet"}},
	} {
		var observed []string
		on := machine("unknown", nil)
		on.observe = func(_ context.Context, s presence.Session) presence.Evidence {
			observed = append(observed, s.ID)
			return presence.Evidence{Thread: "idle"}
		}
		if _, err := send(t.Context(), st, Request{Target: tc.target, Body: "x", Human: true}, on); err != nil {
			t.Fatalf("send to %q: %v", tc.target, err)
		}
		if !slices.Equal(observed, tc.want) {
			t.Errorf("sending to %q observed %q, want %q", tc.target, observed, tc.want)
		}
	}
}

func TestBriefAdviceSkipsPersonalAndRemoteMail(t *testing.T) {
	st, _ := storetest.Open(t)
	named(t, st, "writer", "writer-box", "")
	if err := st.RecordSession(t.Context(), store.SessionRecord{ID: "operator", Tool: store.ToolHuman, Root: workspace}); err != nil {
		t.Fatal(err)
	}
	if ok, err := registry.SetAlias(t.Context(), st, "inbox", "operator"); err != nil || !ok {
		t.Fatalf("inbox: %v, %v", ok, err)
	}
	if _, err := peers.Add(t.Context(), st, "vm", otherStore); err != nil {
		t.Fatal(err)
	}
	for _, req := range []Request{
		{Sender: "writer", Target: "inbox"},
		{Sender: "operator", Target: "writer-box"},
		{Sender: "writer", Target: "room@vm"},
		{Sender: "writer", Target: "writer-box", ApprovalWanted: true},
	} {
		req.Body = strings.Repeat("x", 501)
		got, err := send(t.Context(), st, req, machine("live", nil))
		if err != nil {
			t.Fatal(err)
		}
		if got.advice != "" {
			t.Errorf("%s to %s: unexpected advice %q", req.Sender, req.Target, got.advice)
		}
	}
}
