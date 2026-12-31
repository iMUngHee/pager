package main

import (
	"bufio"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/clipperhouse/displaywidth"
	"github.com/iMUngHee/pager/internal/deliver"
	"github.com/iMUngHee/pager/internal/display"
)

// Pipes keep the original tabwriter alignment and complete first lines.
// Only a real terminal shortens previews. A relay address must stay complete.
func writeListing(out io.Writer, messages []deliver.Listed, width int) error {
	w := bufio.NewWriter(out)
	measure := displaywidth.String
	if width == 0 {
		measure = utf8.RuneCountInString
	}
	type columns [4]string
	labels := columns{"ID", "INBOX", "FROM", "STATE"}
	sizes := [4]int{2, 5, 4, 5}
	rows := make([]columns, len(messages))
	for i, m := range messages {
		rows[i] = columns{fmt.Sprintf("#%d", m.ID), display.Line(m.Alias), display.Label(m.Sender), m.State()}
		for k, s := range rows[i] {
			sizes[k] = max(sizes[k], measure(s))
		}
	}
	if width > 0 {
		// Split space between the two names, leaving at least a third for the summary.
		names := max(10, width-sizes[0]-sizes[3]-8-width/3)
		sizes[1] = min(sizes[1], names-min(names/2, sizes[2]))
		sizes[2] = min(sizes[2], names-sizes[1])
	}
	prefix := sizes[0] + sizes[1] + sizes[2] + sizes[3] + 8
	printRow := func(fields columns, body string) {
		for k, s := range fields {
			if width > 0 {
				s = displaywidth.TruncateString(s, sizes[k], "…")
			}
			fmt.Fprint(w, s, strings.Repeat(" ", sizes[k]-measure(s)+2))
		}
		if width > 0 {
			body = displaywidth.TruncateString(body, max(1, width-prefix), "…")
		}
		fmt.Fprintln(w, body)
	}
	note := func(line string) {
		if width == 0 {
			fmt.Fprintln(w, strings.Repeat(" ", prefix)+line)
			return
		}
		indent := min(prefix, width/3)
		fmt.Fprint(w, strings.Repeat(" ", indent))
		writeWords(w, line, indent, width)
	}
	printRow(labels, "BODY")
	for i, m := range messages {
		printRow(rows[i], firstLine(m.Body))
		if m.PauseReason != "" {
			note(deliver.PauseSummary(m.PauseReason))
		}
		if line := deliver.ProvenanceLine(m.SrcPeer, m.SrcFrom); line != "" {
			note(line)
		}
	}
	return w.Flush()
}
