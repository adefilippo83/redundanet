package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// counted is what the shares themselves say an owner holds: the sums this
// package made before it kept them.
func counted(t *testing.T, s *Store, owner identity.Key, k, n int) (usage, excluding, shares, bytes int64) {
	t.Helper()
	var u, e, b sql.NullInt64
	if err := s.db.QueryRow(`SELECT SUM(size) FROM shares WHERE owner = ?`, owner[:]).Scan(&u); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT SUM(size) FROM shares WHERE owner = ? AND NOT (k = ? AND nn = ?)`, owner[:], k, n).Scan(&e); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*), SUM(size) FROM shares WHERE state = 'complete'`).Scan(&shares, &b); err != nil {
		t.Fatal(err)
	}
	return u.Int64, e.Int64, shares, b.Int64
}

// agrees fails unless what the store answers is what the shares say.
func agrees(t *testing.T, s *Store, what string, owners ...*owner) {
	t.Helper()
	for _, o := range owners {
		for _, enc := range [][2]int{{2, 4}, {2, 3}} {
			usage, excluding, shares, bytes := counted(t, s, o.member, enc[0], enc[1])
			if got, err := s.Usage(o.member); err != nil || got != usage {
				t.Fatalf("%s: usage %d, the shares say %d (%v)", what, got, usage, err)
			}
			if got, err := s.UsageExcluding(o.member, enc[0], enc[1]); err != nil || got != excluding {
				t.Fatalf("%s: usage without %d-of-%d is %d, the shares say %d (%v)", what, enc[0], enc[1], got, excluding, err)
			}
			if n, b, err := s.Totals(); err != nil || n != shares || b != bytes {
				t.Fatalf("%s: totals %d shares and %d bytes, the shares say %d and %d (%v)", what, n, b, shares, bytes, err)
			}
		}
	}
	if differed, err := s.CheckHeld(); err != nil || differed {
		t.Fatalf("%s: what the index kept did not match the shares (%v)", what, err)
	}
}

// TestWhatAnOwnerHoldsIsKept: the usage a quota is measured by and the
// totals a heartbeat carries are what the shares say after everything a
// store does to a share.
func TestWhatAnOwnerHoldsIsKept(t *testing.T) {
	s, c := newStore(t)
	a, b := newOwner(t, 1), newOwner(t, 2)
	agrees(t, s, "an empty store", a, b)

	first := encode(t, a, data(10000, 1))
	p, err := s.BeginPut(first.sd, 0)
	if err != nil {
		t.Fatal(err)
	}
	if u, _ := s.Usage(a.member); u == 0 {
		t.Fatal("a share that has only begun counts for nothing: it would slip past a quota")
	}
	if n, _, _ := s.Totals(); n != 0 {
		t.Fatalf("a share that has only begun is among the %d the store says it holds", n)
	}
	agrees(t, s, "a share begun", a, b)
	for seg := 0; seg < p.Segments(); seg++ {
		if err := p.WriteBlock(seg, first.blocks[0][seg]); err != nil {
			t.Fatal(err)
		}
	}
	agrees(t, s, "its blocks written", a, b)
	if err := p.Complete(); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := s.Totals(); n != 1 {
		t.Fatalf("one complete share, the store says %d", n)
	}
	agrees(t, s, "a share complete", a, b)

	for n := uint8(1); n < 4; n++ {
		putAll(t, s, first, n)
	}
	second, third, others := encode(t, a, data(30000, 2)), encode(t, a, data(5000, 3)), encode(t, b, data(20000, 4))
	putAll(t, s, second, 0)
	putAll(t, s, second, 1)
	putAll(t, s, third, 2)
	putAll(t, s, others, 0)
	putAll(t, s, others, 3)
	agrees(t, s, "three objects of one member and one of another", a, b)

	// A share that does not match its signed root is removed again.
	bad := encode(t, a, data(9000, 5))
	p, err = s.BeginPut(bad.sd, 1)
	if err != nil {
		t.Fatal(err)
	}
	for seg := 0; seg < p.Segments(); seg++ {
		if err := p.WriteBlock(seg, bad.blocks[2][seg]); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Complete(); err == nil {
		t.Fatal("a share with another share's blocks was accepted")
	}
	agrees(t, s, "a share that did not match", a, b)

	if err := s.Remove(a.member, second.sd.Descriptor.StorageIndex, 1, "test"); err != nil {
		t.Fatal(err)
	}
	agrees(t, s, "a share removed", a, b)

	// A partial share left too long.
	stale := encode(t, b, data(7000, 6))
	if p, err = s.BeginPut(stale.sd, 0); err != nil {
		t.Fatal(err)
	}
	p.Abort()
	c.t = c.t.Add(48 * time.Hour)
	if n, err := s.ExpirePartials(24 * time.Hour); err != nil || n != 1 {
		t.Fatalf("partials expired: %d, %v", n, err)
	}
	agrees(t, s, "a partial share expired", a, b)

	// A file that is gone from the disk.
	if err := os.Remove(s.sharePath(a.member, third.sd.Descriptor.StorageIndex, 2, placeIndex)); err != nil {
		t.Fatal(err)
	}
	if _, dropped, err := s.DropMissing(context.Background()); err != nil || dropped != 1 {
		t.Fatalf("rows without a file dropped: %d, %v", dropped, err)
	}
	agrees(t, s, "a row without a file dropped", a, b)

	// Deletion: the tombstone, then the purge after the window.
	c.t = c.t.Add(Immunity + time.Hour)
	dhash, _ := first.sd.Descriptor.Hash()
	if _, err := s.ApplyDelete(first.sd.Descriptor.StorageIndex, a.member, dhash, c.t); err != nil {
		t.Fatal(err)
	}
	agrees(t, s, "an object tombstoned", a, b)
	c.t = c.t.Add(TombstoneWindow + time.Hour)
	if n, err := s.PurgeTombstones(); err != nil || n != 1 {
		t.Fatalf("tombstones purged: %d, %v", n, err)
	}
	if u, _ := s.Usage(a.member); u != roundUsage(object.ShareSize(second.sd.Descriptor.Geometry(), shareHeaderLen(t, second, 0))) {
		t.Fatalf("after the purge the member holds one share, usage %d", u)
	}
	agrees(t, s, "a tombstoned object purged", a, b)

	// A member who left: everything of theirs goes after the grace.
	gone := func(m identity.Key) bool { return m != b.member }
	if _, err := s.ApplyMembership(gone, 30*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(31 * 24 * time.Hour)
	if purged, err := s.ApplyMembership(gone, 30*24*time.Hour); err != nil || len(purged) != 1 {
		t.Fatalf("members purged: %v, %v", purged, err)
	}
	if u, _ := s.Usage(b.member); u != 0 {
		t.Fatalf("a member whose data is gone holds %d bytes", u)
	}
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM held WHERE owner = ?`, b.member[:]).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("%d rows are kept for a member who holds nothing (%v)", rows, err)
	}
	agrees(t, s, "a member purged", a, b)
}

// shareHeaderLen is the length of the header a share of o is stored with.
func shareHeaderLen(t *testing.T, o *obj, n uint8) int {
	t.Helper()
	var sink strings.Builder
	l, err := object.WriteShareHeader(&sink, o.sd, n)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestWhatAnOwnerHoldsFollowsAnyStatement: the sums are kept by the index
// and not by this version's code, so a statement no function here makes,
// which is what a version from before them is after a rollback, moves
// them too.
func TestWhatAnOwnerHoldsFollowsAnyStatement(t *testing.T) {
	s, _ := newStore(t)
	a, b := newOwner(t, 1), newOwner(t, 2)
	row := func(owner identity.Key, i int, size int64, state string) {
		t.Helper()
		var si object.StorageIndex
		si[0], si[1] = byte(i), byte(i>>8)
		if _, err := s.db.Exec(`INSERT INTO shares (si, n, owner, dhash, k, nn, size, state, segments, received, created, last_touched, verified, gen)
			VALUES (?, 0, ?, ?, 2, 4, ?, ?, 1, 0, 1000, 1000, NULL, 0)`, si[:], owner[:], make([]byte, 32), size, state); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 20; i++ {
		row(a.member, i, 4096, "partial")
	}
	for i := 20; i < 30; i++ {
		row(b.member, i, 8192, "complete")
	}
	agrees(t, s, "rows written by a statement", a, b)
	for _, st := range []struct{ what, query string }{
		{"completed", `UPDATE shares SET state = 'complete', received = 1, last_touched = 2000, gen = 7 WHERE owner = ? AND size = 4096`},
		{"touched", `UPDATE shares SET last_touched = 3000, received = received WHERE owner = ?`},
		{"under other numbers", `UPDATE shares SET k = 2, nn = 3 WHERE owner = ? AND si < x'0a'`},
		{"of another size", `UPDATE shares SET size = size + 4096 WHERE owner = ? AND si < x'05'`},
		{"deleted, some", `DELETE FROM shares WHERE owner = ? AND si < x'03'`},
		{"given to the other", `UPDATE shares SET owner = x'` + fmt.Sprintf("%x", b.member[:]) + `' WHERE owner = ? AND si < x'08'`},
		{"deleted, all of them", `DELETE FROM shares WHERE owner = ?`},
	} {
		res, err := s.db.Exec(st.query, a.member[:])
		if err != nil {
			t.Fatalf("%s: %v", st.what, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			t.Fatalf("%s: the statement changed no row, the test proves nothing", st.what)
		}
		agrees(t, s, "rows "+st.what, a, b)
	}
}

// TestWhatAnOwnerHoldsIsCountedOnce: an index from before the sums gets
// them when it is opened, counted from its shares; so does one that lost
// a trigger, whatever was written meanwhile. An index that has them is
// not counted again.
func TestWhatAnOwnerHoldsIsCountedOnce(t *testing.T) {
	root := filepath.Join(t.TempDir(), "disk")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Root: root, RecordPath: filepath.Join(t.TempDir(), "node", "storage-id"), Floor: 1}
	open := func() *Store {
		t.Helper()
		s, err := Open(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a := newOwner(t, 1)
	s := open()
	o := encode(t, a, data(20000, 1))
	putAll(t, s, o, 0)
	putAll(t, s, o, 1)
	want, _ := s.Usage(a.member)
	if want == 0 {
		t.Fatal("two shares count for nothing")
	}

	// As a version before the sums left it: no table, no trigger, no mark.
	for _, q := range []string{`DROP TRIGGER shares_held_insert`, `DROP TRIGGER shares_held_delete`, `DROP TRIGGER shares_held_update`, `DROP TABLE held`, `DELETE FROM meta WHERE key = 'held'`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	s = open()
	if got, _ := s.Usage(a.member); got != want {
		t.Fatalf("an index from before the sums: usage %d, the shares hold %d", got, want)
	}
	agrees(t, s, "an index from before the sums, opened", a)

	// A trigger is lost and a share goes unseen.
	if _, err := s.db.Exec(`DROP TRIGGER shares_held_delete`); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(a.member, o.sd.Descriptor.StorageIndex, 1, "test"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Usage(a.member); got != want {
		t.Fatalf("without its trigger the removal moved the sum to %d: the test proves nothing", got)
	}
	_ = s.Close()
	s = open()
	agrees(t, s, "an index that lost a trigger, opened", a)

	// Nothing is missing: the sums are trusted, wrong or not. That they
	// are right is what the daily count is for.
	if _, err := s.db.Exec(`UPDATE held SET bytes = bytes + 1`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s = open()
	defer s.Close()
	if got, _ := s.Usage(a.member); got != want/2+1 {
		t.Fatalf("an index with its sums was counted again when opened: usage %d", got)
	}
	if differed, err := s.CheckHeld(); err != nil || !differed {
		t.Fatalf("the count did not find a sum that is one byte off (%v)", err)
	}
	if differed, err := s.CheckHeld(); err != nil || differed {
		t.Fatalf("the count found a difference it had just put right (%v)", err)
	}
	agrees(t, s, "after the count", a)
}

// TestTheReadingsThatRunOftenTakeAnIndex: what a server reads at every
// put, heartbeat and census is found by an index, never by reading every
// share and never by sorting. This is asked of the planner, on an index
// with enough rows for it to have a choice.
func TestTheReadingsThatRunOftenTakeAnIndex(t *testing.T) {
	s, _ := newStore(t)
	fillRows(t, s, 5000, 3, 50)
	// Without the planner's statistics first, which is how every store is:
	// nothing in the agent runs ANALYZE. Then with them.
	for _, withStats := range []bool{false, true} {
		if withStats {
			if _, err := s.db.Exec(`ANALYZE`); err != nil {
				t.Fatal(err)
			}
		}
		for _, q := range []struct {
			what, query string
			args        []any
			index       string
		}{
			{"the shares added since a generation", censusAdded, []any{4000, 0, 400}, "shares_gen"},
			{"the shares removed since a generation", censusRemoved, []any{4000, 0, 400}, "removed_gen"},
			{"the oldest check", verifiedSince, nil, "shares_verified"},
			{"what an owner holds", `SELECT SUM(bytes) FROM held WHERE owner = ?`, []any{make([]byte, 32)}, "PRIMARY KEY"},
		} {
			rows, err := s.db.Query(`EXPLAIN QUERY PLAN `+q.query, q.args...)
			if err != nil {
				t.Fatalf("%s: %v", q.what, err)
			}
			var plan []string
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				plan = append(plan, detail)
			}
			rows.Close()
			all := strings.Join(plan, "; ")
			if len(plan) != 1 || !strings.HasPrefix(all, "SEARCH ") || !strings.Contains(all, q.index) {
				t.Errorf("%s (statistics: %v) is planned as: %s", q.what, withStats, all)
			}
		}
	}
}

// fillRows writes rows straight into the index, as many complete shares
// as asked for among owners members, with a removal for one share in
// every and a tombstone for one object in every, and moves the
// generation past them. No file is made.
func fillRows(tb testing.TB, s *Store, shares, owners, every int) (members []identity.Key) {
	tb.Helper()
	for i := 0; i < owners; i++ {
		var m identity.Key
		m[0], m[31] = byte(i+1), 0xaa
		members = append(members, m)
	}
	tx, err := s.db.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck
	ins, err := tx.Prepare(`INSERT INTO shares (si, n, owner, dhash, k, nn, size, state, segments, received, created, last_touched, verified, gen, place)
		VALUES (?, ?, ?, ?, 2, 4, ?, 'complete', 1, 1, 1000, 1000, ?, ?, 0)`)
	if err != nil {
		tb.Fatal(err)
	}
	gen := 0
	for i := 0; i < shares; i++ {
		var si object.StorageIndex
		obj := i / 4
		si[0], si[1], si[2], si[3] = byte(obj>>24), byte(obj>>16), byte(obj>>8), byte(obj)
		si[15] = byte(obj * 7)
		m := members[obj%owners]
		var dh object.Hash
		copy(dh[:], si[:])
		gen++
		var verified any
		if i%3 != 0 {
			verified = 5000 + i
		}
		if _, err := ins.Exec(si[:], i%4, m[:], dh[:], 4096*(1+i%5), verified, gen); err != nil {
			tb.Fatal(err)
		}
		if i%every == every-1 {
			gen++
			var was object.StorageIndex
			was[0], was[1], was[2], was[3], was[14] = si[0], si[1], si[2], si[3], 0xdd
			if _, err := tx.Exec(`INSERT INTO removed (si, n, gen, owner) VALUES (?, ?, ?, ?)`, was[:], i%4, gen, m[:]); err != nil {
				tb.Fatal(err)
			}
			was[14] = 0xee
			if _, err := tx.Exec(`INSERT INTO tombstones (si, owner, dhash, issued, created, purged) VALUES (?, ?, ?, 1000, 1000, NULL)`, was[:], m[:], dh[:]); err != nil {
				tb.Fatal(err)
			}
		}
	}
	if _, err := tx.Exec(`UPDATE meta SET value = ? WHERE key = 'gen'`, gen); err != nil {
		tb.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
	return members
}
