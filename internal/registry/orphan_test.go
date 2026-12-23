package registry

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/store/storetest"
)

func TestRenderOrphanHint(t *testing.T) {
	out := RenderOrphanHint([]Orphan{{Alias: "baz", Pending: 3}})
	for _, want := range []string{"baz", "3 messages", "pager claim baz"} {
		if !strings.Contains(out, want) {
			t.Errorf("hint is missing %q:\n%s", want, out)
		}
	}
	if RenderOrphanHint(nil) != "" {
		t.Error("an empty orphan list produced output")
	}
}

// TestHintClaimedOnce covers concurrent hooks inside one session: the
// once-per-session orphan hint must be reserved, not merely checked.
func TestHintClaimedOnce(t *testing.T) {
	st, _ := storetest.Open(t)
	storetest.AddSession(t, st, "s1", workspace, "")

	const hooks = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	got := make([]bool, hooks)
	errs := make([]error, hooks)
	for i := range hooks {
		wg.Go(func() {
			<-start
			got[i], errs[i] = TakeClaimHint(context.Background(), st, "s1")
		})
	}
	close(start)
	wg.Wait()

	holders := 0
	for i, err := range errs {
		if err != nil {
			t.Fatalf("hook %d: %v", i, err)
		}
		if got[i] {
			holders++
		}
	}
	if holders != 1 {
		t.Errorf("%d hooks showed the hint, want exactly 1", holders)
	}
}

// TestOrphanAliases pins the definition: gone holder *and* waiting mail. An
// alias whose session merely ended is not something to prompt about.
func TestOrphanAliases(t *testing.T) {
	st, fake := storetest.Open(t)
	ctx := t.Context()

	storetest.AddSession(t, st, "gone", workspace, "")
	storetest.AddSession(t, st, "gone-quiet", workspace, "")
	storetest.BindHost(t, st, "gone", 99999999, 1)
	mustSetAlias(t, st, "has-mail", "gone")
	mustSetAlias(t, st, "no-mail", "gone-quiet")
	addPending(t, st, "has-mail")

	fake.Advance(stale + time.Hour)

	// A live session in the same workspace, with mail, must not look orphaned.
	storetest.AddSession(t, st, "live", workspace, "")
	mustSetAlias(t, st, "live-inbox", "live")
	addPending(t, st, "live-inbox")

	orphans, err := OrphanAliases(ctx, st, workspace, tool, stale, presence.ObserveHost)
	if err != nil {
		t.Fatalf("OrphanAliases: %v", err)
	}
	if len(orphans) != 1 {
		t.Fatalf("orphans = %+v, want only has-mail", orphans)
	}
	if orphans[0].Alias != "has-mail" || orphans[0].Pending != 1 {
		t.Errorf("orphan = %+v, want {has-mail 1}", orphans[0])
	}
}

// TestOrphanAliasesIsolatedByWorkspace keeps a hint in one repository from
// advertising an inbox that belongs to another.
func TestOrphanAliasesIsolatedByWorkspace(t *testing.T) {
	st, fake := storetest.Open(t)
	storetest.AddSession(t, st, "elsewhere", "/tmp/other-workspace", "")
	mustSetAlias(t, st, "far-inbox", "elsewhere")
	addPending(t, st, "far-inbox")
	fake.Advance(stale + time.Hour)

	orphans, err := OrphanAliases(t.Context(), st, workspace, tool, stale, unseen)
	if err != nil {
		t.Fatalf("OrphanAliases: %v", err)
	}
	if len(orphans) != 0 {
		t.Errorf("orphans = %+v, want none from another workspace", orphans)
	}
}
