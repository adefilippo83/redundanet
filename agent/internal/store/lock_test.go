package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

const day = 24 * time.Hour

// lockStore is a store that can be closed and opened again on the same
// disk, as a node that restarts.
type lockStore struct {
	t      *testing.T
	root   string
	record string
	c      *clock
	day    time.Duration
	*Store
}

func newLockStore(t *testing.T, dayLength time.Duration) *lockStore {
	t.Helper()
	root := filepath.Join(t.TempDir(), "disk")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	ls := &lockStore{t: t, root: root, record: filepath.Join(t.TempDir(), "node", "storage-id"),
		c: &clock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}, day: dayLength}
	ls.open()
	t.Cleanup(func() {
		if ls.Store != nil {
			_ = ls.Store.Close()
		}
	})
	return ls
}

func (ls *lockStore) open() {
	ls.t.Helper()
	s, err := Open(Config{Root: ls.root, RecordPath: ls.record, Floor: 1, Now: ls.c.now, Day: ls.day})
	if err != nil {
		ls.t.Fatal(err)
	}
	ls.Store = s
}

func (ls *lockStore) restart() {
	ls.t.Helper()
	if err := ls.Store.Close(); err != nil {
		ls.t.Fatal(err)
	}
	ls.open()
}

// ask is what the manifest in force asks for, and what the store then
// enforces and waits for.
func (ls *lockStore) ask(days int) Lock {
	ls.t.Helper()
	l, err := ls.ApplyLock(days)
	if err != nil {
		ls.t.Fatal(err)
	}
	return l
}

// A lock that is set or raised is enforced at once. A weaker one, or none,
// is enforced only when the days of the one in force have run on the
// store's clock since the store first saw it asked, and the manifest still
// asks for it; the wait is kept across a restart.
func TestApplyLock(t *testing.T) {
	s := newLockStore(t, 0)
	start := s.c.t
	if l, err := s.Lock(); err != nil || l.Days != 0 || l.Waiting || !l.Since.IsZero() || l.Day != day {
		t.Fatalf("a new store: %+v %v", l, err)
	}
	if l := s.ask(0); l.Days != 0 || l.Waiting {
		t.Fatalf("no lock asked: %+v", l)
	}

	if l := s.ask(90); l.Days != 90 || l.Waiting || !l.Since.Equal(start) {
		t.Fatalf("set: %+v", l)
	}
	s.c.t = s.c.t.Add(10 * day)
	if l := s.ask(90); l.Days != 90 || !l.Since.Equal(start) {
		t.Fatalf("asked again: %+v", l)
	}
	raised := s.c.t
	if l := s.ask(120); l.Days != 120 || l.Waiting || !l.Since.Equal(raised) {
		t.Fatalf("raised: %+v", l)
	}

	// Weaker: it waits the 120 days in force, from now.
	s.c.t = s.c.t.Add(5 * day)
	asked := s.c.t
	l := s.ask(30)
	if l.Days != 120 || !l.Waiting || l.NextDays != 30 || !l.NextAt.Equal(asked.Add(120*day)) {
		t.Fatalf("a weaker lock asked: %+v", l)
	}
	s.c.t = s.c.t.Add(119 * day)
	s.restart()
	if l := s.ask(30); l.Days != 120 || !l.Waiting || !l.NextAt.Equal(asked.Add(120*day)) {
		t.Fatalf("a day short of the wait, after a restart: %+v", l)
	}

	// The manifest asks again for what is in force: the wait is over, and
	// asking for less later starts a whole new one.
	if l := s.ask(120); l.Days != 120 || l.Waiting {
		t.Fatalf("the lock in force asked again: %+v", l)
	}
	s.c.t = s.c.t.Add(2 * day)
	again := s.c.t
	if l := s.ask(30); !l.Waiting || !l.NextAt.Equal(again.Add(120*day)) {
		t.Fatalf("a weaker lock asked a second time: %+v", l)
	}

	// Another weaker value in the meantime starts the wait again: no
	// sequence of revisions shortens it.
	s.c.t = s.c.t.Add(100 * day)
	other := s.c.t
	if l := s.ask(60); l.Days != 120 || !l.Waiting || l.NextDays != 60 || !l.NextAt.Equal(other.Add(120*day)) {
		t.Fatalf("another weaker value: %+v", l)
	}
	s.c.t = s.c.t.Add(120*day - time.Second)
	if l := s.ask(60); l.Days != 120 || !l.Waiting {
		t.Fatalf("a second short of the wait: %+v", l)
	}
	s.c.t = s.c.t.Add(time.Second)
	lowered := s.c.t
	if l := s.ask(60); l.Days != 60 || l.Waiting || !l.Since.Equal(lowered) {
		t.Fatalf("after the wait: %+v", l)
	}

	// Taking the lock out waits its days too.
	if l := s.ask(0); l.Days != 60 || !l.Waiting || l.NextDays != 0 || !l.NextAt.Equal(lowered.Add(60*day)) {
		t.Fatalf("the lock taken out: %+v", l)
	}
	s.c.t = s.c.t.Add(60 * day)
	if l := s.ask(0); l.Days != 0 || l.Waiting {
		t.Fatalf("the lock taken out, after the wait: %+v", l)
	}
	// And a store is told nothing by a number below zero.
	if l := s.ask(-5); l.Days != 0 || l.Waiting {
		t.Fatalf("a negative lock: %+v", l)
	}
}

// Under a lock an object its owner deleted stays the lock's days, not
// thirty, and the owner can take the deletion back all that time. A lock
// set after the deletion keeps the object as well; a weaker one frees it
// only after the wait.
func TestTheLockKeepsADeletedObject(t *testing.T) {
	s := newLockStore(t, 0)
	o := newOwner(t, 1)
	first, second, third := encode(t, o, data(9000, 1)), encode(t, o, data(9000, 2)), encode(t, o, data(9000, 3))
	for _, ob := range []*obj{first, second, third} {
		putAll(t, s.Store, ob, 0)
	}
	held := func(ob *obj) bool {
		t.Helper()
		p, err := s.Has(o.member, ob.sd.Descriptor.StorageIndex)
		if err != nil {
			t.Fatal(err)
		}
		return p != nil && len(p.Complete) == 1
	}
	del := func(ob *obj) {
		t.Helper()
		dh, _ := ob.sd.Descriptor.Hash()
		if _, err := s.ApplyDelete(ob.sd.Descriptor.StorageIndex, o.member, dh, s.c.t); err != nil {
			t.Fatal(err)
		}
	}
	purge := func(what string, want int) {
		t.Helper()
		if n, err := s.PurgeTombstones(); err != nil || n != want {
			t.Fatalf("%s: purged %d (%v), want %d", what, n, err, want)
		}
	}
	s.c.t = s.c.t.Add(Immunity + time.Hour)

	// Deleted with no lock; the lock comes on the 29th day.
	del(first)
	deleted := s.c.t
	s.c.t = deleted.Add(29 * day)
	s.ask(90)
	s.c.t = deleted.Add(31 * day)
	purge("a lock set after the deletion", 0)
	if !held(first) {
		t.Fatal("the object deleted before the lock went after 30 days")
	}
	// The owner changes their mind on the 60th day, which no lock allows.
	s.c.t = deleted.Add(60 * day)
	if err := s.Undelete(first.sd.Descriptor.StorageIndex, o.member); err != nil {
		t.Fatalf("undelete on the 60th day: %v", err)
	}

	// Deleted under the lock: kept 90 days to the hour.
	del(second)
	deleted = s.c.t
	s.c.t = deleted.Add(90*day - time.Hour)
	purge("an hour before the lock's days", 0)
	s.c.t = deleted.Add(90 * day)
	purge("at the lock's days", 1)
	if held(second) || !held(first) || !held(third) {
		t.Fatal("the purge took the wrong object")
	}

	// A weaker lock is asked the day after a deletion: the object stays
	// the 90 days it was promised, and goes once the weaker one is in
	// force.
	del(third)
	deleted = s.c.t
	s.c.t = deleted.Add(day)
	asked := s.c.t
	s.ask(30)
	s.c.t = deleted.Add(45 * day)
	s.ask(30)
	purge("a weaker lock that still waits", 0)
	s.c.t = asked.Add(90 * day)
	if l := s.ask(30); l.Days != 30 {
		t.Fatalf("the weaker lock after its wait: %+v", l)
	}
	purge("the weaker lock in force", 1)
	if held(third) {
		t.Fatal("the object stayed after the weaker lock came into force")
	}
}

// A revision that removes a member and names a grace of one day costs the
// member nothing for the lock's days.
func TestTheLockKeepsARemovedMembersData(t *testing.T) {
	s := newLockStore(t, 0)
	alice, bob := newOwner(t, 1), newOwner(t, 2)
	a, b := encode(t, alice, data(500, 1)), encode(t, bob, data(500, 2))
	putAll(t, s.Store, a, 0)
	putAll(t, s.Store, b, 0)
	if err := s.PutRoot(RootRecord{Member: bob.member, Device: bob.dev.ID(), Version: 1, Envelope: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	s.ask(90)
	active := func(m identity.Key) bool { return m == alice.member }
	gone := func(what string, want int) {
		t.Helper()
		purged, err := s.ApplyMembership(active, day)
		if err != nil || len(purged) != want {
			t.Fatalf("%s: purged %v (%v), want %d", what, purged, err, want)
		}
	}
	noted := s.c.t
	gone("the day bob is removed", 0)
	s.c.t = noted.Add(2 * day)
	gone("after the grace the revision names", 0)
	s.c.t = noted.Add(90*day - time.Hour)
	gone("an hour before the lock's days", 0)
	if p, _ := s.Has(bob.member, b.sd.Descriptor.StorageIndex); p == nil {
		t.Fatal("bob's share went")
	}
	if roots, _ := s.Roots(bob.member); len(roots) != 1 {
		t.Fatal("bob's root went")
	}
	s.c.t = noted.Add(90 * day)
	gone("at the lock's days", 1)
	if p, _ := s.Has(alice.member, a.sd.Descriptor.StorageIndex); p == nil {
		t.Fatal("alice's share went")
	}

	// A grace longer than the lock stays what it is.
	carol := newOwner(t, 3)
	putAll(t, s.Store, encode(t, carol, data(500, 3)), 0)
	noted = s.c.t
	if purged, _ := s.ApplyMembership(active, 120*day); len(purged) != 0 {
		t.Fatal("purged at once")
	}
	s.c.t = noted.Add(100 * day)
	if purged, _ := s.ApplyMembership(active, 120*day); len(purged) != 0 {
		t.Fatal("the lock shortened a longer grace")
	}
}

// Under a lock a storage device's word counts for a release only once it
// has been on the list for the lock's days, where a store without one
// asks for the week.
func TestTheLockAndTheListOfStorage(t *testing.T) {
	s := newLockStore(t, 0)
	const week = 7 * day
	dev := identity.Key{7}
	if err := s.NoteStorage([]identity.Key{dev}); err != nil {
		t.Fatal(err)
	}
	noted := s.c.t
	is := func(what string, want bool) {
		t.Helper()
		got, err := s.ListedFor(dev, week)
		if err != nil || got != want {
			t.Fatalf("%s: %v (%v), want %v", what, got, err, want)
		}
	}
	s.c.t = noted.Add(8 * day)
	is("eight days on the list, no lock", true)
	s.ask(90)
	is("eight days on the list, a lock of 90", false)
	s.c.t = noted.Add(90*day - time.Second)
	is("a second short of the lock's days", false)
	s.c.t = noted.Add(90 * day)
	is("the lock's days on the list", true)
	// It leaves the list and comes back: from nothing again.
	if err := s.NoteStorage(nil); err != nil {
		t.Fatal(err)
	}
	if err := s.NoteStorage([]identity.Key{dev}); err != nil {
		t.Fatal(err)
	}
	s.c.t = s.c.t.Add(89 * day)
	is("back on the list for 89 days", false)
}

// Without a lock a device that writes eleven roots has pushed out every
// earlier one. Under a lock the newest root of each earlier day stays for
// the lock's days, and no longer.
func TestTheLockKeepsTheRootOfEachDay(t *testing.T) {
	s := newLockStore(t, 0)
	var member, dev identity.Key
	member[0], dev[0] = 1, 2
	s.c.t = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	first := s.c.t
	version := uint64(0)
	put := func() {
		t.Helper()
		version++
		if err := s.PutRoot(RootRecord{Member: member, Device: dev, Version: version, Envelope: []byte{byte(version)}}); err != nil {
			t.Fatal(err)
		}
	}
	kept := func() []uint64 {
		t.Helper()
		rows, err := s.db.Query(`SELECT version FROM roots WHERE member = ? AND device = ? ORDER BY version`, member[:], dev[:])
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []uint64
		for rows.Next() {
			var v uint64
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			out = append(out, v)
		}
		return out
	}
	want := func(what string, versions ...uint64) {
		t.Helper()
		got := kept()
		if len(got) != len(versions) {
			t.Fatalf("%s: kept %v, want %v", what, got, versions)
		}
		for i := range got {
			if got[i] != versions[i] {
				t.Fatalf("%s: kept %v, want %v", what, got, versions)
			}
		}
	}
	s.ask(30)

	// Two roots on the first day, then one on each of the four days after.
	put() // 1, the first day's morning
	s.c.t = first.Add(8 * time.Hour)
	put() // 2, the first day's evening
	for d := 1; d <= 4; d++ {
		s.c.t = first.Add(time.Duration(d) * day)
		put() // 3 to 6
	}
	// On the sixth day whoever holds the device writes fifteen in a row.
	s.c.t = first.Add(5 * day)
	for i := 0; i < 15; i++ {
		s.c.t = s.c.t.Add(time.Second)
		put() // 7 to 21
	}
	// The window keeps 11 to 21. Below it: the newest of the first day
	// (2, not 1) and the one root of each of the next four days. The
	// sixth day's newest is 21, in the window, so 7 to 10 are not kept.
	want("fifteen roots in a row under a lock", 2, 3, 4, 5, 6, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21)
	if roots, err := s.Roots(member); err != nil || len(roots) != 1 || roots[0].Version != 21 {
		t.Fatalf("the root a restore is given: %+v %v", roots, err)
	}

	// The days run out one by one: a root older than the lock's days goes
	// at the next root written. 3 was received on the second day.
	s.c.t = first.Add(day).Add(30 * day)
	put() // 22
	want("thirty days after the second day", 4, 5, 6, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22)

	// The lock is taken out: once that is in force, the count alone.
	s.ask(0)
	put() // 23: the lock still waits
	want("a lock that still waits to be taken out", 4, 5, 6, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23)
	s.c.t = s.c.t.Add(30 * day)
	if l := s.ask(0); l.Days != 0 {
		t.Fatalf("the lock after its wait: %+v", l)
	}
	put() // 24
	want("no lock", 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24)

	// And with no lock at all, as before.
	s2 := newLockStore(t, 0)
	s, version = s2, 0
	for i := 0; i < 15; i++ {
		put()
	}
	want("fifteen roots with no lock", 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15)
}

// A store started for a trial counts every one of its days by the day it
// was given: the immunity, the window, a grace, the week on the list and
// the lock.
func TestAShortDay(t *testing.T) {
	s := newLockStore(t, time.Minute)
	o := newOwner(t, 1)
	ob := encode(t, o, data(9000, 1))
	putAll(t, s.Store, ob, 0)
	si := ob.sd.Descriptor.StorageIndex
	dh, _ := ob.sd.Descriptor.Hash()
	start := s.c.t

	s.c.t = start.Add(6 * time.Minute)
	if _, err := s.ApplyDelete(si, o.member, dh, s.c.t); !errors.Is(err, ErrRecent) {
		t.Fatalf("six short days after the upload: %v", err)
	}
	s.c.t = start.Add(7 * time.Minute)
	if _, err := s.ApplyDelete(si, o.member, dh, s.c.t); err != nil {
		t.Fatalf("seven short days after the upload: %v", err)
	}
	deleted := s.c.t
	s.c.t = deleted.Add(29 * time.Minute)
	if n, _ := s.PurgeTombstones(); n != 0 {
		t.Fatal("purged before thirty short days")
	}
	l := s.ask(45)
	if l.Day != time.Minute || l.Span() != 45*time.Minute || l.DeletedKept() != 45*time.Minute {
		t.Fatalf("a lock of 45 short days: %+v", l)
	}
	s.c.t = deleted.Add(44 * time.Minute)
	if n, _ := s.PurgeTombstones(); n != 0 {
		t.Fatal("purged before the lock's short days")
	}
	s.c.t = deleted.Add(45 * time.Minute)
	if n, _ := s.PurgeTombstones(); n != 1 {
		t.Fatal("not purged at the lock's short days")
	}

	// The week on the list, the grace and the wait of a weaker lock.
	dev := identity.Key{9}
	if err := s.NoteStorage([]identity.Key{dev}); err != nil {
		t.Fatal(err)
	}
	asked := s.c.t
	if l := s.ask(30); !l.Waiting || !l.NextAt.Equal(asked.Add(45*time.Minute)) {
		t.Fatalf("a weaker lock on a short day: %+v", l)
	}
	s.c.t = asked.Add(44 * time.Minute)
	if ok, _ := s.ListedFor(dev, 7*day); ok {
		t.Fatal("believed before the lock's short days")
	}
	s.c.t = asked.Add(45 * time.Minute)
	if ok, _ := s.ListedFor(dev, 7*day); !ok {
		t.Fatal("not believed at the lock's short days")
	}
	// What the index says of the day, to whoever opens it beside the agent.
	s.day = 0
	s.restart()
	if l, err := s.Lock(); err != nil || l.Day != time.Minute || l.Days != 45 || !l.Waiting {
		t.Fatalf("the lock as the index holds it: %+v %v", l, err)
	}
}

// What waits to be dropped is counted for whoever runs the node.
func TestHeld(t *testing.T) {
	s := newLockStore(t, 0)
	alice, bob := newOwner(t, 1), newOwner(t, 2)
	a, b := encode(t, alice, data(9000, 1)), encode(t, bob, data(9000, 2))
	putAll(t, s.Store, a, 0)
	putAll(t, s.Store, b, 0)
	if err := s.PutRoot(RootRecord{Member: alice.member, Device: alice.dev.ID(), Version: 1, Envelope: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if h, err := s.Held(); err != nil || h.Deleted != 0 || h.Gone != 0 || h.Roots != 1 || !h.DeletedFirst.IsZero() || !h.GoneFirst.IsZero() {
		t.Fatalf("nothing waits: %+v %v", h, err)
	}
	s.c.t = s.c.t.Add(Immunity + time.Hour)
	deleted := s.c.t
	dh, _ := a.sd.Descriptor.Hash()
	if _, err := s.ApplyDelete(a.sd.Descriptor.StorageIndex, alice.member, dh, s.c.t); err != nil {
		t.Fatal(err)
	}
	s.c.t = s.c.t.Add(day)
	noted := s.c.t
	if _, err := s.ApplyMembership(func(m identity.Key) bool { return m == alice.member }, 30*day); err != nil {
		t.Fatal(err)
	}
	h, err := s.Held()
	if err != nil || h.Deleted != 1 || !h.DeletedFirst.Equal(deleted) || h.Gone != 1 || !h.GoneFirst.Equal(noted) || h.Roots != 1 {
		t.Fatalf("one deletion and one member wait: %+v %v", h, err)
	}
}

// A store keeps the day it counts by, and never opens with a shorter one:
// starting the agent of a store that serves someone with a trial's flag
// does not make its waits shorter. A longer day is taken, since it only
// makes every wait longer, and a command beside the agent, which gives no
// day, counts by the store's.
func TestAStoreKeepsItsDay(t *testing.T) {
	s := newLockStore(t, 0)
	reopen := func(day time.Duration) error {
		t.Helper()
		if s.Store != nil {
			if err := s.Store.Close(); err != nil {
				t.Fatal(err)
			}
			s.Store = nil
		}
		st, err := Open(Config{Root: s.root, RecordPath: s.record, Floor: 1, Now: s.c.now, Day: day})
		if err != nil {
			return err
		}
		s.Store = st
		return nil
	}
	counts := func(what string, want time.Duration) {
		t.Helper()
		l, err := s.Lock()
		if err != nil || l.Day != want || s.Store.day != want {
			t.Fatalf("%s: a day is %s in the index and %s in the store (%v), want %s", what, l.Day, s.Store.day, err, want)
		}
	}
	counts("opened by a command, before any agent", day)

	// A command that opened it first has settled nothing: the agent of a
	// trial may still give it a short day.
	if err := reopen(time.Minute); err != nil {
		t.Fatalf("a new store given a trial's day: %v", err)
	}
	counts("a trial's store", time.Minute)
	if err := reopen(0); err != nil {
		t.Fatal(err)
	}
	counts("a command beside the trial's agent", time.Minute)
	if err := reopen(time.Second); !errors.Is(err, ErrDay) {
		t.Fatalf("a shorter day than the store has counted by: %v", err)
	}
	// Longer is taken, and is then the least.
	if err := reopen(24 * time.Hour); err != nil {
		t.Fatalf("a longer day: %v", err)
	}
	counts("the agent started without the flag", day)
	if err := reopen(time.Minute); !errors.Is(err, ErrDay) {
		t.Fatalf("back to the trial's day: %v", err)
	}
	if err := reopen(12 * time.Hour); !errors.Is(err, ErrDay) {
		t.Fatalf("half a day: %v", err)
	}
	// The refusal changed nothing, and a lock in the index survives it.
	if err := reopen(24 * time.Hour); err != nil {
		t.Fatal(err)
	}
	if l := s.ask(90); l.Days != 90 || l.Day != day {
		t.Fatalf("a lock on a store of 24-hour days: %+v", l)
	}
	if err := reopen(time.Minute); !errors.Is(err, ErrDay) {
		t.Fatalf("a short day on a store with a lock: %v", err)
	}
	if err := reopen(0); err != nil {
		t.Fatal(err)
	}
	if l, err := s.Lock(); err != nil || l.Days != 90 || l.Day != day {
		t.Fatalf("the lock after the refusals: %+v %v", l, err)
	}
}
