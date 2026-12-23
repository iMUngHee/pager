package presence

import (
	"context"
	"errors"
	"testing"
)

func TestProbeKeepsPartialPositivesAndOneSnapshot(t *testing.T) {
	calls := 0
	probe := newProbe(func(context.Context, Session) Evidence { return Evidence{Host: "unknown", Thread: "unknown"} }, func(context.Context) (map[string]string, error) {
		calls++
		return map[string]string{"loaded": "idle"}, errors.New("later page failed")
	})
	if got := probe(t.Context(), Session{ID: "claude", Tool: "claude"}); got.Thread != "unknown" || calls != 0 {
		t.Fatalf("Claude unexpectedly queried Codex: %+v calls=%d", got, calls)
	}
	for _, id := range []string{"loaded", "missing", "loaded"} {
		got := probe(t.Context(), Session{ID: id, Tool: "codex"})
		want := "unknown"
		if id == "loaded" {
			want = "idle"
		}
		if got.Thread != want {
			t.Fatalf("%s: %+v", id, got)
		}
	}
	if calls != 1 {
		t.Fatalf("snapshot calls=%d", calls)
	}
}

// TestHostStateSeparatesGoneFromUnknown fixes the mapping the HOST column
// publishes. The pair the probe cannot produce — not alive, not known — is here
// too: a caller reading "gone" hides mail, and nothing unknowable may reach that
// word by an accident of switch order.
func TestHostStateSeparatesGoneFromUnknown(t *testing.T) {
	for _, tc := range []struct {
		alive, known bool
		want         string
	}{
		{true, true, "live"},
		{false, true, "gone"},
		{false, false, "unknown"},
		{true, false, "unknown"},
	} {
		if got := hostState(tc.alive, tc.known); got != tc.want {
			t.Errorf("hostState(alive=%t, known=%t) = %q, want %q",
				tc.alive, tc.known, got, tc.want)
		}
	}
}
