package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/registry"
)

// These tests hold what other programs read from pager; docs/reference.md
// promises it under "Output for programs". Failing here means an app somewhere
// stops working: put the field, line or column back. A new JSON field is
// welcome, and is added both here and there.

// shape lists the fields of a JSON value with their types. Only the first
// element of an array is looked at.
func shape(v any) []string {
	switch v := v.(type) {
	case []any:
		if len(v) == 0 {
			return []string{"[] empty"}
		}
		return prefixed("[]", shape(v[0]))
	case map[string]any:
		var fields []string
		for name, value := range v {
			fields = append(fields, prefixed("."+name, shape(value))...)
		}
		slices.Sort(fields)
		return fields
	case nil:
		return []string{" null"}
	default:
		return []string{fmt.Sprintf(" %T", v)}
	}
}

func prefixed(prefix string, fields []string) []string {
	for i := range fields {
		fields[i] = prefix + fields[i]
	}
	return fields
}

func TestJSONFieldsThatAppsRead(t *testing.T) {
	personAndAgent(t)
	t.Setenv("PAGER_CLIENT", "none")
	mustRun(t, "peer", "add", "vm", "--store", strings.Repeat("ab", 16))
	mustRun(t, "send", "me", "ready?", "--session", "a")

	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"who", "--json"}, []string{
			".hidden_unknown float64",
			".sessions[].host string",
			".sessions[].last_seen string",
			".sessions[].name string",
			".sessions[].presence string",
			".sessions[].root string",
			".sessions[].session string",
			".sessions[].thread string",
			".sessions[].tool string",
		}},
		{[]string{"whoami", "--json", "--session", "a"}, []string{
			".client null",
			".name string",
			".session string",
			".via string",
		}},
		{[]string{"whoami", "--json"}, []string{
			".client null",
			".name null",
			".session null",
			".via null",
		}},
		{[]string{"peer", "ls", "--json"}, []string{
			"[].name string",
			"[].pending float64",
			"[].seq float64",
			"[].store string",
		}},
		{[]string{"ls", "--json", "--session", "p"}, []string{
			"[].alias string",
			"[].approval null",
			"[].approval_reason null",
			"[].approval_wanted bool",
			"[].body string",
			"[].created_at string",
			"[].event_kind string",
			"[].id float64",
			"[].in_reply_to null",
			"[].origin_id float64",
			"[].origin_store string",
			"[].question null",
			"[].reply_session string",
			"[].reply_to string",
			"[].sender_label string",
			"[].signed_at null",
			"[].src_peer null",
			"[].state string",
		}},
		{[]string{"send", "agent", "yes", "--json", "--human", "--session", "p"}, []string{
			".approval null",
			".approval_reason null",
			".existing bool",
			".id float64",
			".notes[] empty",
			".to string",
		}},
	} {
		got := shape(fromJSON[any](t, mustRun(t, tc.args...)))
		if !slices.Equal(got, tc.want) {
			t.Errorf("pager %s changed for the apps that read it\n got %q\nwant %q", strings.Join(tc.args, " "), got, tc.want)
		}
	}
}

func TestJSONListsAreNeverNull(t *testing.T) {
	t.Setenv("PAGER_DB", filepath.Join(t.TempDir(), "msg.db"))
	t.Setenv("PAGER_CLIENT", "none")
	for command, want := range map[string]string{
		"who --json":     `{"sessions":[],"hidden_unknown":0}`,
		"peer ls --json": `[]`,
	} {
		if got := strings.TrimSpace(mustRun(t, strings.Fields(command)...)); got != want {
			t.Errorf("pager %s = %s, want %s", command, got, want)
		}
	}
}

// TestJSONValuesMatchTheText keeps the two forms of one answer from drifting.
func TestJSONValuesMatchTheText(t *testing.T) {
	personAndAgent(t)
	t.Setenv("PAGER_CLIENT", "none")
	me := fromJSON[whoamiJSON](t, mustRun(t, "whoami", "--json", "--session", "a"))
	if *me.Session != "a" || *me.Via != "flag" || *me.Name != "agent" {
		t.Errorf("whoami = %s via %s as %s, want a via flag as agent", *me.Session, *me.Via, *me.Name)
	}
	listed := fromJSON[rosterJSON](t, mustRun(t, "who", "--json"))
	var names []string
	for _, s := range listed.Sessions {
		names = append(names, s.Name+"="+s.Session)
	}
	slices.Sort(names)
	if want := []string{"agent=a", "me=p"}; !slices.Equal(names, want) {
		t.Errorf("who lists %v, want %v", names, want)
	}
}

func TestPresenceIsPagersOwnConclusion(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state presence.State
		want  string
	}{
		{"running", presence.State{Available: true}, "available"},
		{"ended", presence.State{Gone: true}, "gone"},
		{"a shared Codex host that ended", presence.State{Evidence: presence.Evidence{Host: "gone"}, Recent: true}, "unknown"},
	} {
		view := registry.RosterView{Entries: []registry.RosterEntry{{State: tc.state}}}
		if got := newRosterJSON(view).Sessions[0].Presence; got != tc.want {
			t.Errorf("%s: presence = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestTextThatAppsRead covers what apps read as text because they were written
// before the JSON form existed. TestWhoPrintsTheColumnContract and
// TestE2EInboxReportsEveryWaitingInbox hold the other two tables.
func TestTextThatAppsRead(t *testing.T) {
	personAndAgent(t)
	t.Setenv("PAGER_CLIENT", "none")

	me := strings.Split(mustRun(t, "whoami", "--session", "a"), "\n")
	for _, want := range []string{"session: a (via flag)", "name:    agent"} {
		if !slices.Contains(me, want) {
			t.Errorf("whoami has no line %q:\n%s", want, strings.Join(me, "\n"))
		}
	}
	if out := mustRun(t, "peer", "ls"); !strings.HasPrefix(out, "no peers") || strings.Count(out, "\n") != 1 {
		t.Errorf("peer ls without peers = %q, want one line that starts with \"no peers\"", out)
	}
	id := strings.Repeat("ab", 16)
	mustRun(t, "peer", "add", "vm", "--store", id)
	lines := strings.Split(strings.TrimSpace(mustRun(t, "peer", "ls")), "\n")
	want := [][]string{{"NAME", "STORE", "PENDING", "SEQ"}, {"vm", id, "0", "0"}}
	if len(lines) != 2 || !slices.Equal(strings.Fields(lines[0]), want[0]) || !slices.Equal(strings.Fields(lines[1]), want[1]) {
		t.Errorf("peer ls = %q, want %v", lines, want)
	}
}

// The JSON encoder escapes what a terminal would act on, so a name or a folder
// chosen by another session arrives whole.
func TestJSONKeepsStrangeText(t *testing.T) {
	root := "/tmp/a\x1b[31m\nb"
	out, err := json.Marshal(newRosterJSON(registry.RosterView{Entries: []registry.RosterEntry{{Root: root}}}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(string(out), "\x1b\n") {
		t.Errorf("raw control characters in %q", out)
	}
	if got := fromJSON[rosterJSON](t, string(out)).Sessions[0].Root; got != root {
		t.Errorf("root = %q, want %q", got, root)
	}
}
