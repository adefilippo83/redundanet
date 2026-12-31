package store

import (
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Whoever signs the manifest can name a shorter grace in the revision
// that removes a member. The store goes by the grace it has in force: the
// shorter one waits for the days of that one, and a member is kept for
// the grace that was in force when they were noted.
func TestAShorterGraceWaitsForTheOneInForce(t *testing.T) {
	s := newLockStore(t, 0)
	alice, bob, carol := newOwner(t, 1), newOwner(t, 2), newOwner(t, 3)
	a, b, c := encode(t, alice, data(500, 1)), encode(t, bob, data(500, 2)), encode(t, carol, data(500, 3))
	putAll(t, s.Store, a, 0)
	putAll(t, s.Store, b, 0)
	putAll(t, s.Store, c, 0)
	listed := map[identity.Key]bool{alice.member: true, bob.member: true, carol.member: true}
	active := func(m identity.Key) bool { return listed[m] }
	apply := func(what string, named time.Duration, want ...identity.Key) {
		t.Helper()
		purged, err := s.ApplyMembership(active, named)
		if err != nil || len(purged) != len(want) {
			t.Fatalf("%s: purged %v (%v), want %d", what, purged, err, len(want))
		}
		for i := range want {
			if purged[i] != want[i] {
				t.Fatalf("%s: purged another member", what)
			}
		}
	}
	held := func(o *owner, ob *obj) bool {
		t.Helper()
		p, err := s.Has(o.member, ob.sd.Descriptor.StorageIndex)
		if err != nil {
			t.Fatal(err)
		}
		return p != nil
	}
	start := s.c.t
	apply("every member listed, a grace of thirty days", 30*day)

	// One revision removes bob and names a grace of one day.
	delete(listed, bob.member)
	apply("the day bob is removed", day)
	if g, err := s.Grace(); err != nil || g.Span != 30*day || !g.Waiting || g.Next != day || !g.NextAt.Equal(start.Add(30*day)) {
		t.Fatalf("the grace after a shorter one was named: %+v %v", g, err)
	}
	s.c.t = start.Add(2 * day)
	apply("two days on, past the grace the revision names", day)
	if !held(bob, b) {
		t.Fatal("bob's share went after the shorter grace")
	}

	// The store is opened again: the grace in force and the wait are in
	// the index.
	s.restart()
	if g, err := s.Grace(); err != nil || g.Span != 30*day || !g.Waiting || g.Next != day {
		t.Fatalf("the grace after the store was opened again: %+v %v", g, err)
	}

	// Carol is removed on day 29, while thirty days are still in force.
	s.c.t = start.Add(29 * day)
	delete(listed, carol.member)
	apply("the day carol is removed", day)
	s.c.t = start.Add(30*day - time.Hour)
	apply("an hour before the thirty days", day)

	// The thirty days have run: the shorter grace is in force, and bob,
	// noted thirty days ago, goes. Carol was noted under thirty days and
	// is kept for them.
	s.c.t = start.Add(30*day + time.Hour)
	apply("thirty days after bob was removed", day, bob.member)
	if g, err := s.Grace(); err != nil || g.Span != day || g.Waiting {
		t.Fatalf("the grace once the shorter one has waited: %+v %v", g, err)
	}
	if held(bob, b) || !held(carol, c) || !held(alice, a) {
		t.Fatal("after thirty days: bob is still here, or another member went")
	}
	s.c.t = start.Add(59*day - time.Hour)
	apply("an hour before carol's thirty days", day)
	s.c.t = start.Add(59*day + time.Hour)
	apply("thirty days after carol was removed", day, carol.member)
	if !held(alice, a) {
		t.Fatal("a listed member's share went")
	}
}

// A longer grace is in force at once, also for a member already noted. A
// manifest that names again the grace in force ends a wait, and one that
// names yet another shorter value starts it again.
func TestAGraceIsLengthenedAtOnce(t *testing.T) {
	s := newLockStore(t, 0)
	alice, bob := newOwner(t, 1), newOwner(t, 2)
	a, b := encode(t, alice, data(500, 1)), encode(t, bob, data(500, 2))
	putAll(t, s.Store, a, 0)
	putAll(t, s.Store, b, 0)
	active := func(m identity.Key) bool { return m == alice.member }
	apply := func(what string, named time.Duration, want int) {
		t.Helper()
		purged, err := s.ApplyMembership(active, named)
		if err != nil || len(purged) != want {
			t.Fatalf("%s: purged %v (%v), want %d", what, purged, err, want)
		}
	}
	start := s.c.t
	apply("bob is removed under seven days", 7*day, 0)
	s.c.t = start.Add(6 * day)
	apply("a revision names sixty days", 60*day, 0)
	if g, err := s.Grace(); err != nil || g.Span != 60*day || g.Waiting {
		t.Fatalf("the grace after a longer one was named: %+v %v", g, err)
	}
	s.c.t = start.Add(59 * day)
	apply("a day before the sixty", 60*day, 0)
	if p, _ := s.Has(bob.member, b.sd.Descriptor.StorageIndex); p == nil {
		t.Fatal("bob's share went before the longer grace")
	}

	// Thirty days are named: they wait sixty. Sixty are named again: the
	// wait ends. Thirty again: it starts again, from then.
	apply("thirty days are named", 30*day, 0)
	if g, _ := s.Grace(); !g.Waiting || g.Next != 30*day || !g.NextAt.Equal(start.Add(119*day)) {
		t.Fatalf("a shorter grace does not wait: %+v", g)
	}
	apply("sixty days are named again", 60*day, 0)
	if g, _ := s.Grace(); g.Waiting || g.Span != 60*day {
		t.Fatalf("a wait went on after the grace in force was named again: %+v", g)
	}
	s.c.t = start.Add(59*day + 12*time.Hour)
	apply("thirty days are named once more", 30*day, 0)
	if g, _ := s.Grace(); !g.Waiting || !g.NextAt.Equal(start.Add(119*day+12*time.Hour)) {
		t.Fatalf("the wait did not start again: %+v", g)
	}
	// Ten days while thirty wait: the wait starts again for ten.
	s.c.t = start.Add(59*day + 18*time.Hour)
	apply("ten days are named", 10*day, 0)
	if g, _ := s.Grace(); !g.Waiting || g.Next != 10*day || !g.NextAt.Equal(start.Add(119*day+18*time.Hour)) {
		t.Fatalf("another shorter grace took the first one's wait: %+v", g)
	}
	// No manifest in hand names nothing, and changes nothing.
	before, _ := s.Grace()
	apply("no manifest in hand", 0, 0)
	if g, _ := s.Grace(); g != before {
		t.Fatalf("no manifest in hand changed the grace: %+v, was %+v", g, before)
	}
	s.c.t = start.Add(60*day + time.Hour)
	apply("sixty days after bob was removed", 10*day, 1)
}

// A store that was never told a grace goes by the manifest's default,
// and the first one it is told is in force, shorter or not.
func TestTheFirstGraceAStoreIsTold(t *testing.T) {
	s := newLockStore(t, 0)
	if g, err := s.Grace(); err != nil || g.Span != DefaultGrace || g.Waiting {
		t.Fatalf("a new store: %+v %v", g, err)
	}
	if g, err := s.ApplyGrace(7 * day); err != nil || g.Span != 7*day || g.Waiting {
		t.Fatalf("the first grace told: %+v %v", g, err)
	}
}

// A day of a device started for a trial is the day the wait is counted
// in, as every other wait of the store.
func TestTheWaitOfAGraceIsCountedInTheStoresDays(t *testing.T) {
	s := newLockStore(t, time.Minute)
	if _, err := s.ApplyGrace(30 * day); err != nil {
		t.Fatal(err)
	}
	start := s.c.t
	g, err := s.ApplyGrace(day)
	if err != nil || !g.Waiting || !g.NextAt.Equal(start.Add(30*time.Minute)) {
		t.Fatalf("the wait on a device whose day is a minute: %+v %v", g, err)
	}
}

// An index from before has no grace beside a member it noted. It is
// given the place for one at its first opening by this program, and the
// agent and a command beside it may open it in the same moment: each has
// the store, the member that was noted is still noted since when it was,
// and it is kept for the grace in force.
func TestOpeningsOfAnIndexFromBeforeAtOnce(t *testing.T) {
	for round := 0; round < 6; round++ {
		root, record := newPlace(t)
		s, err := Open(Config{Root: root, RecordPath: record, Floor: 1})
		if err != nil {
			t.Fatal(err)
		}
		member := identity.Key{7, 7, 7}
		const since = 1_800_000_000
		for _, q := range []string{
			`DROP TABLE grace`,
			`ALTER TABLE missing DROP COLUMN grace`,
		} {
			if _, err := s.db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.db.Exec(`INSERT INTO missing (member, since) VALUES (?, ?)`, member[:], since); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}

		const programs = 6
		stores := make([]*Store, programs)
		errs := make([]error, programs)
		var done sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < programs; i++ {
			done.Add(1)
			go func(i int) {
				defer done.Done()
				<-start
				stores[i], errs[i] = Open(Config{Root: root, RecordPath: record, Floor: 1})
			}(i)
		}
		close(start)
		done.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("round %d, opening %d: %v", round, i, err)
			}
		}
		if !t.Failed() {
			var got int64
			var grace sql.NullInt64
			if err := stores[0].db.QueryRow(`SELECT since, grace FROM missing WHERE member = ?`, member[:]).Scan(&got, &grace); err != nil {
				t.Error(err)
			} else if got != since || grace.Valid {
				t.Errorf("the member noted before: since %d, grace %v", got, grace)
			}
			if g, err := stores[0].Grace(); err != nil || g.Span != DefaultGrace || g.Waiting {
				t.Errorf("the grace of an index that was never told one: %+v %v", g, err)
			}
		}
		for _, st := range stores {
			if st != nil {
				if err := st.Close(); err != nil {
					t.Error(err)
				}
			}
		}
		if t.Failed() {
			return
		}
	}
}
