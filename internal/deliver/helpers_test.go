package deliver

import (
	"context"
	"testing"

	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/store/storetest"
)

const (
	workspace = storetest.Workspace
	tool      = "claude"
	stale     = store.DefaultStale
)

// unseen observes nothing about any session.
func unseen(context.Context, presence.Session) presence.Evidence { return presence.Evidence{} }

func mustSetAlias(t *testing.T, st *store.Store, alias, session string) {
	t.Helper()
	if ok, err := registry.SetAlias(t.Context(), st, alias, session); err != nil || !ok {
		t.Fatalf("SetAlias(%s, %s) = %v, %v", alias, session, ok, err)
	}
}
