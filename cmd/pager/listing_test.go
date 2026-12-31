package main

import (
	"strings"
	"testing"

	"github.com/clipperhouse/displaywidth"
	"github.com/iMUngHee/pager/internal/deliver"
)

func TestTerminalPreviewsKeepTheMessageNumberAndState(t *testing.T) {
	label := strings.Repeat("서버", 24)
	messages := []deliver.Listed{
		{ID: 17, Alias: "team", Sender: label, Body: strings.Repeat("미리보기", 22) + "\nprivate detail"},
		{ID: 18, Alias: "inbox", Sender: "worker", Seen: true, Body: "ready", SrcPeer: "office", SrcFrom: "worker"},
	}
	for _, width := range []int{40, 60, 80, 120} {
		var out strings.Builder
		if err := writeListing(&out, messages, width); err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(out.String(), "\n") {
			if displaywidth.String(line) > width {
				t.Errorf("more than %d cells: %q", width, line)
			}
		}
		text := strings.Join(strings.Fields(out.String()), " ")
		for _, word := range []string{"#17", "#18", "waiting", "seen", "…", "ready", "relayed from peer office", "worker@office"} {
			if !strings.Contains(text, word) {
				t.Errorf("%d: missing %q in %s", width, word, text)
			}
		}
		if strings.Contains(text, "private detail") {
			t.Fatal("leaked a second line")
		}
	}
	var out strings.Builder
	if err := writeListing(&out, messages, 0); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), firstLine(messages[0].Body)) {
		t.Fatal("clipped a pipe")
	}
}
