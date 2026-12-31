package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/clipperhouse/displaywidth"
)

func TestHelpFitsAnEightyColumnTerminal(t *testing.T) {
	overview := mustRun(t, "--help")
	check := func(out string) {
		t.Helper()
		for line := range strings.SplitSeq(out, "\n") {
			if width := displaywidth.String(strings.ReplaceAll(line, "    \t", "        ")); width > 80 {
				t.Fatalf("help line too wide (%d): %s", width, line)
			}
		}
	}
	check(overview)
	for _, name := range []string{"send", "attach"} {
		cmd := exec.Command(os.Args[0], name, "--help")
		cmd.Env = append(os.Environ(), asPager+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "-session") {
			t.Fatalf("%s --help: %v\n%s", name, err, out)
		}
		check(string(out))
	}
	for _, c := range commands {
		if !strings.Contains(overview, "  "+c.name+" ") || !strings.Contains(overview, c.summary) {
			t.Errorf("missing %s from overview", c.name)
		}
		detail := mustRun(t, "help", c.name)
		check(detail)
		words := strings.Join(strings.Fields(detail), " ")
		if !strings.Contains(words, strings.TrimSpace("pager "+c.name+" "+c.args)) {
			t.Errorf("lost arguments for %s: %s", c.name, detail)
		}
	}
}
