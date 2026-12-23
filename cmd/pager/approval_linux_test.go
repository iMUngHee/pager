package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/approval/approvaltest"
)

// inForgedRoot runs a command as root of a new user namespace, with $1 for its
// root folder and what a program needs to run mounted into it.
const inForgedRoot = `
root=$1; shift
for d in usr lib lib64 bin proc dev; do
  if [ -L /$d ]; then cp -P /$d "$root/$d"
  elif [ -d /$d ]; then mkdir -p "$root/$d" && mount --rbind /$d "$root/$d"
  fi
done
mkdir -p "$root$STORE" "$root$PROGRAM" &&
mount --bind "$STORE" "$root$STORE" && mount --bind "$PROGRAM" "$root$PROGRAM" &&
exec chroot "$root" "$@"
`

// TestForgedKeyFileInANamespace is what an ordinary user can do on Linux: run
// pager where /etc/pager/approval-keys is their own file and root's by every
// check. The answer is then stored as approved, and must not be shown as that.
func TestForgedKeyFileInANamespace(t *testing.T) {
	for _, tool := range []string{"unshare", "mount", "chroot"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	db := personAndAgent(t)
	forger := approvaltest.New(t)
	mustRun(t, "send", "me", "Deploy?", "--session", "a", "--ask-approval")
	q := fromJSON[[]answerRow](t, mustRun(t, "ls", "--json", "--session", "p"))[0]

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc", "pager"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc", "pager", "approval-keys"), []byte(forger.Line()), 0o644); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"-r", "-m", "sh", "-c", inForgedRoot, "sh", root, os.Args[0]},
		signedArgs(forger, q, approval.Approve, "yes", openDB(t, db).Now())...)
	cmd := exec.Command("unshare", args...)
	cmd.Env = append(os.Environ(), "PAGER_DB="+db, asPager+"=1", "STORE="+filepath.Dir(db), "PROGRAM="+filepath.Dir(os.Args[0]))
	var diag strings.Builder
	cmd.Stderr = &diag
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("this system does not let the attack run: %v: %s", err, diag.String())
	}
	if sent := fromJSON[sentAnswer](t, string(out)); sent.Approval == nil || *sent.Approval != "approved" {
		t.Fatalf("the forged key file did not count where it was forged: %s", out)
	}

	a := fromJSON[[]answerRow](t, mustRun(t, "ls", "--json", "--session", "a"))[0]
	if a.Approval == nil || (*a.Approval != "unchecked" && *a.Approval != "invalid") {
		t.Errorf("the session that asked sees %+v, want unchecked or invalid", a)
	}
	if hook := hookTurn(t, db, "a"); strings.Contains(hook, "verified") || !strings.Contains(hook, "approval: no") {
		t.Errorf("the hook says:\n%s", hook)
	}
}
