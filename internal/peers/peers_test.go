package peers

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/store/storetest"
)

// otherStore is a well-formed id that is not the test store's own.
const otherStore = "0123456789abcdef0123456789abcdef"

func mustAdd(t *testing.T, st *store.Store, name string) Peer {
	t.Helper()
	p, err := Add(t.Context(), st, name, otherStore)
	if err != nil {
		t.Fatalf("Add(%s): %v", name, err)
	}
	return p
}

// TestPeerRemoveRefusedWithPendingMail keeps outbound rows from being
// stranded: a peer with mail that has no final result cannot be forgotten.
func TestPeerRemoveRefusedWithPendingMail(t *testing.T) {
	st, _ := storetest.Open(t)
	mustAdd(t, st, "vm")

	res, err := st.DB().ExecContext(t.Context(), `
		INSERT INTO messages(alias, body, hop, origin, created_at, dst_peer, dst_link, dst_seq)
		VALUES ('kipa@vm', 'waiting to leave', 0, 'human', ?, 'vm', 'link', 1)`, st.Now())
	if err != nil {
		t.Fatalf("seed outbound row: %v", err)
	}
	id, _ := res.LastInsertId()

	if err := Remove(t.Context(), st, "vm"); !errors.Is(err, ErrPendingMail) {
		t.Fatalf("Remove with pending mail: err = %v, want ErrPendingMail", err)
	}
	peers, err := List(t.Context(), st)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(peers) != 1 || peers[0].Pending != 1 {
		t.Fatalf("after a refused remove: peers = %+v, want vm with 1 pending", peers)
	}

	if _, err := st.DB().ExecContext(t.Context(),
		"UPDATE messages SET relayed_at = ?, relay_result = 'imported' WHERE id = ?", st.Now(), id); err != nil {
		t.Fatalf("finalise outbound row: %v", err)
	}
	if err := Remove(t.Context(), st, "vm"); err != nil {
		t.Fatalf("Remove once nothing is pending: %v", err)
	}
	if peers, err := List(t.Context(), st); err != nil || len(peers) != 0 {
		t.Errorf("peers after remove = %+v, %v; want none", peers, err)
	}
	if err := Remove(t.Context(), st, "vm"); !errors.Is(err, ErrUnknown) {
		t.Errorf("Remove of a removed peer: err = %v, want ErrUnknown", err)
	}
}

// TestAddPeerRefusals covers the registrations Add turns away: a name
// already taken, this store's own id, an id of the wrong shape, and names a
// transport could not safely put on a command line. A refused add writes
// nothing.
func TestAddPeerRefusals(t *testing.T) {
	st, _ := storetest.Open(t)
	own, err := store.ID(t.Context(), st)
	if err != nil {
		t.Fatalf("store id: %v", err)
	}
	mustAdd(t, st, "vm")

	for _, tc := range []struct{ name, store string }{
		{"vm", otherStore},   // taken
		{"lab", own},         // this store
		{"lab", "not-an-id"}, // malformed id
		{"lab", strings.ToUpper(otherStore[:31])}, // wrong length
		{"", otherStore},
		{strings.Repeat("a", MaxName+1), otherStore},
		{"-lab", otherStore},
		{"la b", otherStore},
		{"lab;rm", otherStore},
		{"läb", otherStore},
	} {
		if _, err := Add(t.Context(), st, tc.name, tc.store); err == nil {
			t.Errorf("Add(%q, %q) succeeded, want a refusal", tc.name, tc.store)
		}
	}
	if peers, err := List(t.Context(), st); err != nil || len(peers) != 1 {
		t.Errorf("peers after refusals = %+v, %v; want only vm", peers, err)
	}

	for _, ok := range []string{"lab", "LAB-2", "a", strings.Repeat("z", MaxName)} {
		if _, err := NormalizeName(ok); err != nil {
			t.Errorf("NormalizeName(%q): %v", ok, err)
		}
	}
}

// TestRosterPeerFooter: no footer at all without peers, so a store that never
// relays shows exactly what it did before; with peers, the last relay is what
// this store observed — an applied result or an import — and a cancellation,
// being a local act, never counts as one.
func TestRosterPeerFooter(t *testing.T) {
	st, fake := storetest.Open(t)
	if peers, err := Observed(t.Context(), st); err != nil || FormatFooter(peers, st.Now()) != "" {
		t.Fatalf("footer without peers = %q (%v), want none", FormatFooter(peers, st.Now()), err)
	}

	mustAdd(t, st, "vm")
	if _, err := Add(t.Context(), st, "lab", "fedcba9876543210fedcba9876543210"); err != nil {
		t.Fatalf("add lab: %v", err)
	}
	if _, err := Add(t.Context(), st, "mac", "00112233445566778899aabbccddeeff"); err != nil {
		t.Fatalf("add mac: %v", err)
	}
	now := st.Now()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.DB().ExecContext(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO messages(alias, body, hop, origin, created_at, dst_peer, dst_link, dst_seq, relayed_at, relay_result)
	      VALUES ('kipa@vm', 'x', 0, 'human', ?, 'vm', 'l', 1, ?, 'imported')`, now, now)
	exec(`INSERT INTO messages(alias, body, hop, origin, created_at, dst_peer, dst_link, dst_seq, relayed_at, relay_result)
	      VALUES ('kipa@lab', 'x', 0, 'human', ?, 'lab', 'l', 1, ?, 'cancelled: peer removed (may still arrive)')`, now, now)
	exec(`INSERT INTO messages(alias, body, hop, origin, created_at, src_peer, src_store, src_id)
	      VALUES ('kipa', 'x', 0, 'human', ?, 'mac', 'x', 1)`, now-int64(2*time.Hour/time.Millisecond))
	fake.Advance(3 * time.Minute)

	peers, err := Observed(t.Context(), st)
	if err != nil {
		t.Fatalf("Observed: %v", err)
	}
	got := FormatFooter(peers, st.Now())
	want := "\npeers: lab (no relay seen), mac (last relay 2h ago, observed locally), vm (last relay 3m ago, observed locally)" +
		" — address their sessions as name@peer; remote names are learned from mail they send you\n"
	if got != want {
		t.Errorf("footer\n got %q\nwant %q", got, want)
	}
}

// TestRebindRefusals: a rebind needs a registered peer and another store's
// well-formed id, and a refused rebind changes nothing.
func TestRebindRefusals(t *testing.T) {
	st, _ := storetest.Open(t)
	own, _ := store.ID(t.Context(), st)
	before := mustAdd(t, st, "vm")
	for _, tc := range []struct{ name, store string }{
		{"vm", own},
		{"vm", "not-an-id"},
		{"nope", otherStore},
	} {
		if _, err := Rebind(t.Context(), st, tc.name, tc.store); err == nil {
			t.Errorf("Rebind(%q, %q) succeeded", tc.name, tc.store)
		}
	}
	peers, err := List(t.Context(), st)
	if err != nil || len(peers) != 1 || peers[0].LinkID != before.LinkID || peers[0].StoreID != before.StoreID {
		t.Errorf("peers after refused rebinds = %+v, %v; want vm unchanged", peers, err)
	}
}

func TestNextSeqNeedsConfirmationForV3(t *testing.T) {
	st, _ := storetest.Open(t)
	peer := mustAdd(t, st, "vm")
	res, err := st.DB().Exec(`INSERT INTO messages(alias, body, hop, origin, created_at, dst_peer, dst_link, dst_seq)
		VALUES ('kipa@vm', 'hello', 0, 'human', ?, 'vm', ?, 1)`, st.Now(), peer.LinkID)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		maxV  int
		allow bool
	}{{0, false}, {2, false}, {3, true}, {4, true}} {
		if tc.maxV != 0 {
			if err := st.WriteTx(t.Context(), func(ctx context.Context, c *sql.Conn) error {
				return RememberVersion(ctx, c, "vm", peer.LinkID, 1, id, tc.maxV)
			}); err != nil {
				t.Fatal(err)
			}
		}
		err := st.WriteTx(t.Context(), func(ctx context.Context, c *sql.Conn) error {
			_, _, err := NextSeq(ctx, c, "vm", 3)
			return err
		})
		if (err == nil) != tc.allow || err != nil && !strings.Contains(err.Error(), "vm") {
			t.Fatalf("max_v=%d: %v", tc.maxV, err)
		}
	}
	if _, err := st.DB().Exec("UPDATE messages SET relayed_at=? WHERE id=?", st.Now(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := RotateStoreID(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	var maxV int
	if err := st.QueryRowContext(t.Context(), "SELECT max_v FROM peers WHERE name='vm'").Scan(&maxV); err != nil || maxV != 0 {
		t.Fatalf("after rotation: max_v=%d, err=%v", maxV, err)
	}
}

func TestLearnVersionRollsBackWithImport(t *testing.T) {
	st, _ := storetest.Open(t)
	mustAdd(t, st, "vm")
	cancel := errors.New("cancel import")
	err := st.WriteTx(t.Context(), func(ctx context.Context, c *sql.Conn) error {
		if err := LearnVersion(ctx, c, "vm", 3); err != nil {
			return err
		}
		return cancel
	})
	if !errors.Is(err, cancel) {
		t.Fatal(err)
	}
	var version int
	if err := st.DB().QueryRow("SELECT max_v FROM peers WHERE name='vm'").Scan(&version); err != nil || version != 0 {
		t.Fatalf("version = %d, err = %v", version, err)
	}
}
