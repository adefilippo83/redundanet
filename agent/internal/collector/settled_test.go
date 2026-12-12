package collector

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/surplus"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// The hub's own count of how long each storage server has been on the
// list: nobody at first, everybody a week on, from nothing again for one
// that left and came back, and kept in the table across a restart.
func TestSettledStorage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "placement.sqlite")
	p, err := openPlacement(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.db.Close() }()
	t0 := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	a, b := key(21), key(22)
	settled := func(what string, at time.Time, listed []identity.Key, want ...identity.Key) {
		t.Helper()
		got, err := p.settledStorage(at, listed, surplus.Settled)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: %d settled, want %d", what, len(got), len(want))
		}
		for _, k := range want {
			if !got[k] {
				t.Fatalf("%s: %s is not settled", what, k.Short())
			}
		}
	}
	both := []identity.Key{a, b}
	settled("first seen", t0, both)
	settled("a second short of a week", t0.Add(surplus.Settled-time.Second), both)
	settled("a week on", t0.Add(surplus.Settled), both, a, b)

	// A restart of the hub keeps the days.
	if err := p.db.Close(); err != nil {
		t.Fatal(err)
	}
	if p, err = openPlacement(path); err != nil {
		t.Fatal(err)
	}
	settled("after a restart", t0.Add(surplus.Settled), both, a, b)

	// One leaves and comes back a day later.
	day := 24 * time.Hour
	settled("one off the list", t0.Add(surplus.Settled+day), []identity.Key{a}, a)
	settled("back on it", t0.Add(surplus.Settled+2*day), both, a)
	settled("a week after it came back", t0.Add(2*surplus.Settled+2*day), both, a, b)
}

// A storage server new to the list is believed for nothing for a week:
// a copy that only its word would let a holder give up is not hinted
// until then, and is after. Whoever signs the list can put servers on it;
// without the week, a list with new servers that say they hold everything
// would talk the holders out of their shares.
func TestNoSurplusHintOnTheWordOfAServerNewToTheList(t *testing.T) {
	sw := newSchedulerWorld(t, []manifest.Hub{{Name: "hub"}}, nil)
	d4 := key(15)
	sw.m.Storage = append(sw.m.Storage, manifest.StorageDevice{Member: "alice", Device: d4, Name: "d4"})
	all := []identity.Key{falcon, spare, third, d4}
	sw.online(100<<30, all...)
	// falcon [0 1], spare [2], third [3], d4 [0]: number 0 is held twice,
	// and falcon can give its copy up on the word of d4 alone.
	sw.report(falcon, 1, share(3, 0, alice), share(3, 1, alice))
	sw.report(spare, 1, share(3, 2, alice))
	sw.report(third, 1, share(3, 3, alice))
	sw.report(d4, 1, share(3, 0, alice))
	tick := func(after time.Duration) []sent {
		t.Helper()
		sw.advance(after)
		sw.online(100<<30, all...)
		sw.c.Schedule(context.Background())
		return sw.hints()
	}
	if hints := tick(25 * time.Hour); len(hints) != 0 {
		t.Fatalf("hinted on the word of a server the hub saw on the list this tick: %+v", hints)
	}
	if hints := tick(surplus.Settled - time.Hour); len(hints) != 0 {
		t.Fatalf("hinted an hour short of the week: %+v", hints)
	}
	hints := tick(2 * time.Hour)
	if len(hints) != 1 || hints[0].to != falcon {
		t.Fatalf("a week on: %+v", hints)
	}
	h := hints[0].v.(*wire.ReleaseHint)
	named := false
	for _, k := range h.Holders {
		named = named || k == d4
	}
	if h.StorageIndex[0] != 3 || h.Number != 0 || !named {
		t.Fatalf("the hint: %+v", h)
	}
}

// Under a retention lock the week is the lock's days: a holder gives a
// share up on the word of no server listed for less, so the hub hints
// none before. A hub started for a trial counts those days by the day it
// was given; the hub looks at an object again an hour after it found
// nothing to hint, so the trial's day here is two hours.
func TestNoSurplusHintBeforeTheLocksDays(t *testing.T) {
	for name, day := range map[string]time.Duration{"a day of 24 hours": 0, "a trial's day of two hours": 2 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			sw := newSchedulerWorld(t, []manifest.Hub{{Name: "hub"}}, nil)
			sw.c.cfg.Day = day
			if day == 0 {
				day = 24 * time.Hour
			}
			sw.m.Network.RetentionLock = &manifest.RetentionLock{Days: 30}
			d4 := key(15)
			sw.m.Storage = append(sw.m.Storage, manifest.StorageDevice{Member: "alice", Device: d4, Name: "d4"})
			all := []identity.Key{falcon, spare, third, d4}
			sw.online(100<<30, all...)
			sw.report(falcon, 1, share(3, 0, alice), share(3, 1, alice))
			sw.report(spare, 1, share(3, 2, alice))
			sw.report(third, 1, share(3, 3, alice))
			sw.report(d4, 1, share(3, 0, alice))
			tick := func(after time.Duration) []sent {
				t.Helper()
				sw.advance(after)
				sw.online(100<<30, all...)
				sw.c.Schedule(context.Background())
				return sw.hints()
			}
			if hints := tick(25 * time.Hour); len(hints) != 0 {
				t.Fatalf("hinted on the word of a server the hub saw on the list this tick: %+v", hints)
			}
			// Past the week, which is enough without a lock.
			if hints := tick(8 * day); len(hints) != 0 {
				t.Fatalf("hinted eight days on, under a lock of thirty: %+v", hints)
			}
			if hints := tick(22*day - 90*time.Minute); len(hints) != 0 {
				t.Fatalf("hinted short of the lock's days: %+v", hints)
			}
			if hints := tick(2 * time.Hour); len(hints) != 1 || hints[0].to != falcon {
				t.Fatalf("the lock's days on: %+v", hints)
			}
		})
	}
}
