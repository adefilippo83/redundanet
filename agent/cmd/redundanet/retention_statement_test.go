package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
	"github.com/adefilippo83/redundanet/agent/internal/store"
)

// What a storage device states of its retention lock is what its store
// enforces: the days and since when, a weaker lock that waits with the
// moment it comes into force, and the day the store counts by. It is
// signed only for a hub that asked.
func TestTheRetentionAStorageDeviceStates(t *testing.T) {
	now := time.Date(2026, 12, 25, 1, 46, 12, 0, time.UTC)
	open := func(day time.Duration) *store.Store {
		t.Helper()
		root := filepath.Join(t.TempDir(), "disk")
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(store.Config{Root: root, RecordPath: filepath.Join(t.TempDir(), "storage-id"), Day: day, Now: func() time.Time { return now },
			Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return st
	}
	seed, err := identity.NewSeed()
	if err != nil {
		t.Fatal(err)
	}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(seed, identity.Certificate{Network: "lab", Device: dev.ID(), Roles: []string{identity.RoleClient, identity.RoleStorage}, IssuedAt: now, Serial: 1})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := statement.Open(dir, dev.ID())
	state := func(st *store.Store) (*statement.Head, *statement.Retention) {
		t.Helper()
		l, err := st.Lock()
		if err != nil {
			t.Fatal(err)
		}
		signed, err := retentionStatement(out, dev, cert, l, now)
		if err != nil || signed == nil {
			t.Fatalf("the statement: %v, %d bytes", err, len(signed))
		}
		s, err := statement.Decode(signed)
		if err != nil {
			t.Fatal(err)
		}
		h, err := s.Verify("lab")
		if err != nil {
			t.Fatal(err)
		}
		r, err := s.Retention()
		if err != nil {
			t.Fatal(err)
		}
		return h, r
	}

	st := open(0)
	if _, err := st.ApplyLock(150); err != nil {
		t.Fatal(err)
	}
	// Nobody asked: nothing is signed, and no file is written.
	l, err := st.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if signed, err := retentionStatement(out, dev, cert, l, now); err != nil || signed != nil {
		t.Fatalf("a statement for a hub that did not ask: %v, %d bytes", err, len(signed))
	}
	if _, err := os.Stat(filepath.Join(dir, "statements.json")); err == nil {
		t.Fatal("a file was written on a device no hub asked")
	}
	// A hub that asks for the scrub and the inventory did not ask for
	// this.
	if err := out.Held(map[string]uint64{statement.KindScrub: 0, statement.KindInventory: 0}); err != nil {
		t.Fatal(err)
	}
	if signed, err := retentionStatement(out, dev, cert, l, now); err != nil || signed != nil {
		t.Fatalf("a statement for a hub that asked for other kinds: %v, %d bytes", err, len(signed))
	}
	if err := out.Held(map[string]uint64{statement.KindRetention: 4}); err != nil {
		t.Fatal(err)
	}

	// A lock in force, nothing waiting.
	set := now
	now = now.Add(22*time.Hour + 30*time.Minute)
	h, r := state(st)
	if h.Seq != 5 || !h.At.Equal(now) || r.Days != 150 || !r.Since.Equal(set) || r.Waiting() || r.NextDays != 0 || !r.FullDays() || r.DaySeconds != 86400 {
		t.Errorf("a lock of 150 days in force: number %d at %s, %+v", h.Seq, h.At, r)
	}
	// The manifest asks for a weaker one: the device says the one in
	// force, and what waits, from when.
	if _, err := st.ApplyLock(30); err != nil {
		t.Fatal(err)
	}
	asked := now
	now = now.Add(time.Hour)
	h, r = state(st)
	if h.Seq != 6 || r.Days != 150 || !r.Since.Equal(set) || !r.Waiting() || r.NextDays != 30 || !r.NextAt.Equal(asked.Add(150*24*time.Hour)) {
		t.Errorf("a weaker lock that waits: number %d, %+v", h.Seq, r)
	}
	// The manifest asks for none at all: that waits the same, from when
	// it was asked.
	if _, err := st.ApplyLock(0); err != nil {
		t.Fatal(err)
	}
	if _, r = state(st); r.Days != 150 || !r.Waiting() || r.NextDays != 0 || !r.NextAt.Equal(now.Add(150*24*time.Hour)) {
		t.Errorf("no lock that waits: %+v", r)
	}
	// Its time over, it is in force: no days, since that moment.
	now = now.Add(150*24*time.Hour + time.Minute)
	if _, err := st.ApplyLock(0); err != nil {
		t.Fatal(err)
	}
	if _, r = state(st); r.Days != 0 || !r.Since.Equal(now) || r.Waiting() {
		t.Errorf("no lock, after the wait: %+v", r)
	}

	// A store that never had a lock says no days and no moment.
	if _, r = state(open(0)); r.Days != 0 || !r.Since.IsZero() || r.Waiting() || !r.FullDays() {
		t.Errorf("a store that never had a lock: %+v", r)
	}
	// A device started for a trial says the day it counts by: its 150
	// days are fifty minutes, and its statement does not hide it.
	trial := open(20 * time.Second)
	if _, err := trial.ApplyLock(150); err != nil {
		t.Fatal(err)
	}
	if _, r = state(trial); r.Days != 150 || r.FullDays() || r.DaySeconds != 20 {
		t.Errorf("a store on a trial's day: %+v", r)
	}
	if _, err := trial.ApplyLock(30); err != nil {
		t.Fatal(err)
	}
	if _, r = state(trial); !r.Waiting() || r.NextDays != 30 || !r.NextAt.Equal(now.Add(50*time.Minute)) {
		t.Errorf("a weaker lock that waits on a trial's day: %+v", r)
	}
}

// A storage device says its retention lock at its first look of every
// day, UTC, at a look that finds another lock than it said last, and
// again at a look where it could not.
func TestTheRetentionIsStatedOnceADay(t *testing.T) {
	var once onceADay
	var said []time.Time
	var locks []store.Lock
	can := true
	state := func(now time.Time, l store.Lock) bool {
		if can {
			said, locks = append(said, now), append(locks, l)
		}
		return can
	}
	at := func(h, m int) time.Time { return time.Date(2026, 12, 25, h, m, 0, 0, time.UTC) }
	l := store.Lock{Days: 150, Since: at(1, 46), Day: 24 * time.Hour}
	// The first look after a start says it; the looks of the same day
	// say nothing more, the store answering the same lock, be it with
	// its times in another zone.
	rome := time.FixedZone("CET", 3600)
	once.look(at(16, 38), l, state)
	once.look(at(16, 48), l, state)
	again := l
	again.Since = l.Since.In(rome)
	once.look(at(23, 58), again, state)
	if len(said) != 1 || !said[0].Equal(at(16, 38)) || locks[0].Days != 150 {
		t.Fatalf("on the first day: %v", said)
	}
	// The next day begins: its first look says it, whatever the zone of
	// the machine's clock.
	once.look(at(24, 8).In(rome), l, state)
	once.look(at(24, 18), l, state)
	if len(said) != 2 || !said[1].Equal(at(24, 8)) {
		t.Fatalf("on the second day: %v", said)
	}
	// 00:30 in Rome on the 27th is still the 26th, UTC.
	once.look(time.Date(2026, 12, 27, 0, 30, 0, 0, rome), l, state)
	if len(said) != 2 {
		t.Fatalf("a look late on the same day, UTC, in another zone: %v", said)
	}
	// The lock changes in the day: each change is said at the look that
	// finds it, once. A weaker lock begins to wait, its moment moves,
	// the wait ends, and the day the store counts by is another.
	waits := l
	waits.Waiting, waits.NextDays, waits.NextAt = true, 30, at(24*150, 0)
	later := waits
	later.NextAt = waits.NextAt.Add(time.Hour)
	weaker := store.Lock{Days: 30, Since: later.NextAt, Day: 24 * time.Hour}
	trial := weaker
	trial.Day = 20 * time.Second
	for i, c := range []store.Lock{waits, later, weaker, trial} {
		once.look(at(24, 30+2*i), c, state)
		once.look(at(24, 31+2*i), c, state)
		if len(said) != 3+i || !said[2+i].Equal(at(24, 30+2*i)) || !sameLock(locks[2+i], c) {
			t.Fatalf("change %d of the lock in a day: said %d times, the last %+v", i+1, len(said), locks[len(locks)-1])
		}
	}
	n := len(said)
	// A look at which nothing could be said, no hub having asked or the
	// store not answering, is made again at the next.
	can = false
	once.look(at(48, 8), trial, state)
	once.look(at(48, 18), trial, state)
	can = true
	once.look(at(48, 28), trial, state)
	once.look(at(48, 38), trial, state)
	if len(said) != n+1 || !said[n].Equal(at(48, 28)) {
		t.Fatalf("after two looks that said nothing: %v", said)
	}
	// A change that could not be said is said at the next look too.
	can = false
	once.look(at(48, 40), weaker, state)
	can = true
	once.look(at(48, 41), weaker, state)
	once.look(at(48, 42), weaker, state)
	if len(said) != n+2 || !said[n+1].Equal(at(48, 41)) || !sameLock(locks[n+1], weaker) {
		t.Fatalf("a change that could not be said at once: %v", said)
	}
}
