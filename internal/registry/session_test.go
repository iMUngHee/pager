package registry

import (
	"testing"

	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/store/storetest"
)

// TestSenderLabelNeverBorrowsHuman is a live-testing find. A session with no
// alias used to be labelled "human", which is the one label an agent's message
// must never wear: --human is a claim the recipient acts on differently.
func TestSenderLabelNeverBorrowsHuman(t *testing.T) {
	st, _ := storetest.Open(t)
	ctx := t.Context()
	storetest.AddSession(t, st, "no-alias-session", workspace, "")
	storetest.AddSession(t, st, "named-session", workspace, "")
	mustSetAlias(t, st, "named-box", "named-session")

	for _, tc := range []struct{ name, session, want string }{
		{"an alias is preferred", "named-session", "named-box"},
		{"without one, the session id", "no-alias-session", "no-alias-session"},
		{"human only when there is no session", "", "human"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SenderLabel(ctx, st, tc.session)
			if err != nil {
				t.Fatalf("SenderLabel: %v", err)
			}
			if got != tc.want {
				t.Errorf("SenderLabel(%q) = %q, want %q", tc.session, got, tc.want)
			}
		})
	}
}

// TestSenderToolReadsTheSessionRow pins what the poke names: the host the
// sending session runs under, "" when nothing is known. A human sender has no
// session and a session the store never saw has no row; neither is an error.
func TestSenderToolReadsTheSessionRow(t *testing.T) {
	st, _ := storetest.Open(t)
	ctx := t.Context()
	storetest.AddSession(t, st, "claude-session", workspace, "")
	if err := st.RecordSession(ctx, store.SessionRecord{ID: "codex-session", Tool: "codex", Root: workspace}); err != nil {
		t.Fatalf("record codex session: %v", err)
	}

	for _, tc := range []struct{ name, session, want string }{
		{"a codex session names codex", "codex-session", "codex"},
		{"a claude session names claude", "claude-session", tool},
		{"an unknown session is blank", "never-seen", ""},
		{"a human sender is blank", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ToolOf(ctx, st, tc.session)
			if err != nil {
				t.Fatalf("SenderTool: %v", err)
			}
			if got != tc.want {
				t.Errorf("ToolOf(%q) = %q, want %q", tc.session, got, tc.want)
			}
		})
	}
}

// TestPrimaryAliasPrefersManual fixes the rule that lets an automatic name be
// an ordinary alias row: a name a person sets is the one the session is known
// by, however soon after the automatic one it was written.
//
// The clock is deliberately left where it starts. Both writes then carry the
// same millisecond, which is exactly the case that used to fall through to
// alphabetical order — and "bavu" sorts before "frontend", so the automatic
// name would win. The generator is injected for the same reason: a random name
// would pass this test roughly half the time by accident.
func TestPrimaryAliasPrefersManual(t *testing.T) {
	st, _ := storetest.Open(t)
	ctx := t.Context()
	storetest.AddSession(t, st, "s1", workspace, "")

	auto, assigned, err := ensureAutoAlias(ctx, st, "s1", func(int) (string, error) { return "bavu", nil })
	if err != nil || !assigned {
		t.Fatalf("ensureAutoAlias: name %q, assigned %v, err %v", auto, assigned, err)
	}
	mustSetAlias(t, st, "frontend", "s1")

	primary, err := PrimaryAlias(ctx, st, "s1")
	if err != nil {
		t.Fatalf("PrimaryAlias: %v", err)
	}
	if primary != "frontend" {
		t.Errorf("PrimaryAlias = %q, want the manually set %q", primary, "frontend")
	}
	label, err := SenderLabel(ctx, st, "s1")
	if err != nil {
		t.Fatalf("SenderLabel: %v", err)
	}
	if label != "frontend" {
		t.Errorf("SenderLabel = %q, want the manually set %q", label, "frontend")
	}

	// Re-running the same alias for its own session stays a successful no-op.
	mustSetAlias(t, st, "frontend", "s1")
	if primary, err = PrimaryAlias(ctx, st, "s1"); err != nil || primary != "frontend" {
		t.Errorf("after a repeat SetAlias: primary = %q, err %v", primary, err)
	}
}
