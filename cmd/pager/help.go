package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/clipperhouse/displaywidth"
	"golang.org/x/term"
)

// A pipe has no right edge. In particular an engine reading a listing must
// never inherit the dimensions of the terminal it was started in.
func terminalWidth(f *os.File) int {
	columns, _, err := term.GetSize(int(f.Fd()))
	if err != nil {
		return 0
	}
	return columns
}

func helpWidth(f *os.File) int {
	if w := terminalWidth(f); w > 0 {
		return min(w, 80)
	}
	return 80
}

func usage(w *os.File) {
	width := helpWidth(w)
	fmt.Fprintln(w, "pager <command> [flags]")
	writeWords(w, "Use pager help <command> for arguments. Try pager help send.", 0, width)
	fmt.Fprintln(w, "\nCommands:")
	for _, c := range commands {
		fmt.Fprintf(w, "  %-10s", c.name)
		writeWords(w, c.summary, 12, width)
	}
	fmt.Fprintln(w)
	writeWords(w, "Without a session, send needs --human or --automation <name>.", 0, width)
	writeWords(w, "Session binding is described in docs/session-binding.md.", 0, width)
}

func commandHelp(w *os.File, name string) error {
	for _, c := range commands {
		if c.name == name {
			width := helpWidth(w)
			writeWords(w, c.summary, 0, width)
			fmt.Fprintln(w)
			fmt.Fprint(w, "  ")
			writeWords(w, "pager "+name+" "+c.args, 2, width)
			return nil
		}
	}
	return fmt.Errorf("unknown command %q", name)
}

// The first line starts after an already printed prefix. Keep the following
// lines aligned with the text, including for a wide reply address.
func writeWords(w io.Writer, text string, indent, width int) {
	pad := strings.Repeat(" ", indent)
	col := indent
	for word := range strings.FieldsSeq(text) {
		size := displaywidth.String(word)
		if col > indent && col+1+size > width {
			fmt.Fprint(w, "\n", pad)
			col = indent
		}
		if col > indent {
			fmt.Fprint(w, " ")
			col++
		}
		if size > width-indent {
			it := displaywidth.StringGraphemes(word)
			for it.Next() {
				if col > indent && col+it.Width() > width {
					fmt.Fprint(w, "\n", pad)
					col = indent
				}
				fmt.Fprint(w, it.Value())
				col += it.Width()
			}
		} else {
			fmt.Fprint(w, word)
			col += size
		}
	}
	fmt.Fprintln(w)
}
