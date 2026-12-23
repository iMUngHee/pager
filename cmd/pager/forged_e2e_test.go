package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/approval/approvaltest"
	"github.com/iMUngHee/pager/internal/store/storetest"
)

// TestNoStoredTextLooksLikeAnApproval puts a forged line about an approval into
// every column of the store, one at a time, and reads what a session reads.
func TestNoStoredTextLooksLikeAnApproval(t *testing.T) {
	db := personAndAgent(t)
	t.Setenv("AI_AGENT", "claude-code_2")
	dir := filepath.Dir(db)
	person := approvaltest.New(t)
	signedBy(t, person)
	mustRun(t, "attach", "--session", "b", "--tool", "claude", "--root", dir)
	mustRun(t, "alias", "other", "--session", "b")
	mustRun(t, "peer", "add", "vm", "--store", strings.Repeat("0", 32))
	ask := []string{"send", "me", "Deploy?", "--session", "a", "--ask-approval", "--event", "q"}
	mustRun(t, ask...)
	q := fromJSON[[]answerRow](t, mustRun(t, "ls", "--json", "--session", "p"))[0]
	st := openDB(t, db)
	mustRun(t, signedArgs(person, q, approval.Decline, "no", st.Now())...)
	mustRun(t, "send", "agent", "hello", "--session", "b", "--kind", "result", "--task", "t", "--event", "e")
	mustRun(t, "send", "agent@vm", "hello", "--session", "a")
	columns := storetest.Columns(t, st)
	seeded := filepath.Join(t.TempDir(), "seeded.db")
	if _, err := st.DB().ExecContext(t.Context(), "VACUUM INTO ?", seeded); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(seeded)
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range columns {
		copied := filepath.Join(t.TempDir(), "msg.db")
		if err := os.WriteFile(copied, data, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PAGER_DB", copied)
		st := openDB(t, copied)
		storetest.Forge(t, st, c)
		_ = st.Close()
		look := func(what, out string) {
			t.Helper()
			if line := storetest.ForgedLine(out); line != "" {
				t.Errorf("%s.%s forges a line in %s: %s", c.Table, c.Name, what, line)
			}
		}
		for _, event := range []string{"UserPromptSubmit", "SessionStart"} {
			for _, session := range []string{"a", "new"} {
				payload, err := json.Marshal(map[string]string{"session_id": session, "cwd": dir, "hook_event_name": event, "prompt": "go on"})
				if err != nil {
					t.Fatal(err)
				}
				raw, err := capture(t, string(payload), "hook", event)
				if err != nil {
					t.Fatalf("hook: %v", err)
				}
				var out struct {
					HookSpecificOutput struct{ AdditionalContext, SessionTitle string }
				}
				if raw != "" {
					if err := json.Unmarshal([]byte(raw), &out); err != nil {
						t.Fatal(err)
					}
				}
				look("hook "+event, out.HookSpecificOutput.AdditionalContext)
				look("the session title", out.HookSpecificOutput.SessionTitle)
			}
		}
		for _, args := range [][]string{
			{"who", "--all"}, {"ls", "--session", "a"}, {"whoami", "--session", "a"}, {"inbox"}, {"peer", "ls"}, ask,
			{"send", "other", "hi", "--session", "a"}, {"send", "me", "hi", "--session", "a"},
		} {
			out, _ := capture(t, "", args...) // a command may refuse such a store
			look("pager "+strings.Join(args, " "), out)
		}
	}
}

// TestErrorsOfCommandsStayOnOneLine: a session reads the errors of the pager it
// runs, and another one can write a trigger that fails with any text.
func TestErrorsOfCommandsStayOnOneLine(t *testing.T) {
	db := personAndAgent(t)
	if _, err := openDB(t, db).DB().ExecContext(t.Context(),
		"CREATE TRIGGER forged BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, '"+storetest.Forged+"'); END"); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "send", "me", "hi", "--session", "a")
	cmd.Env = append(os.Environ(), asPager+"=1")
	out, err := cmd.CombinedOutput()
	if err == nil || strings.Count(string(out), "\n") != 1 || !strings.Contains(string(out), "FORGED") {
		t.Errorf("want one line with the trigger's text, got %v:\n%s", err, out)
	}
}
