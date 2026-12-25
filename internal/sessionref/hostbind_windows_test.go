package sessionref

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Only the program's own name says which client it is. Windows folders often hold
// spaces, and a shell under C:\Users\Claude Dupont is not a Claude session.
func TestAFolderNamedLikeAClientIsNotAHost(t *testing.T) {
	const asked = "PAGER_TEST_OWN_COMMAND"
	if os.Getenv(asked) != "" {
		_, _, cmd, ok := newProcSource().info(os.Getpid())
		t.Logf("%s|%v|%s", asked, ok, cmd)
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "Claude Dupont", "Codex tools")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	shell := filepath.Join(dir, "bash.exe")
	copyExecutable(t, self, shell)
	run := exec.Command(shell, "-test.v", "-test.run=^"+t.Name()+"$")
	run.Env = append(os.Environ(), asked+"=1")
	out, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	_, rest, found := strings.Cut(string(out), asked+"|true|")
	cmd, _, _ := strings.Cut(rest, "\n")
	if !found || !strings.HasPrefix(cmd, "bash.exe") {
		t.Fatalf("no command in:\n%s", out)
	}
	for _, client := range []string{Claude, Codex} {
		if commandMatchesClient(client, cmd) {
			t.Errorf("%q was taken for %s", cmd, client)
		}
	}
}
