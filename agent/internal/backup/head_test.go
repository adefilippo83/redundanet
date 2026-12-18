package backup_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// ownRoot is this device's root as the servers return it, and its version.
func (w *world) ownRoot(ctx context.Context) (*engine.Root, uint64) {
	w.t.Helper()
	roots, err := w.fake.GetRoots(ctx, w.member)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, v := range roots.Views {
		if v.Device == w.device {
			return v.Root, v.Version
		}
	}
	return nil, 0
}

// A run reads the index when it begins and publishes when it ends, which
// may be hours later. What another part of the agent published in between
// (a conversion rewrites snapshots) used to be dropped: the run published
// the list it had read. Its snapshot goes into the index as it is now.
func TestARunAddsItsSnapshotToTheIndexAsItIsNow(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	hd := head.New(head.Config{Engine: w.fake, Member: w.member, Device: w.device, Now: func() time.Time { return w.now }})
	run := func(progress func(backup.Progress)) *backup.Result {
		t.Helper()
		res, err := backup.Run(ctx, backup.Config{Engine: w.fake, DB: w.db, Member: w.member, Device: w.device, Head: hd,
			Set: backup.Set{Name: "home", Folders: []string{w.src}}, Now: func() time.Time { return w.now }, Progress: progress})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	first := run(nil)
	w.now = w.now.Add(time.Hour)
	// While the second run scans, a conversion puts a rewritten snapshot
	// in the place of the first, and another set's run adds its own.
	published := false
	second := run(func(p backup.Progress) {
		if p.Phase != "scanning" || published {
			return
		}
		published = true
		if _, err := hd.Publish(ctx, func(x *snapshot.Index) error {
			if len(x.Snapshots) != 1 || x.Snapshots[0].ID != first.Snapshot.ID {
				t.Errorf("the index during the second run: %+v", x.Snapshots)
				return nil
			}
			x.Snapshots[0].Top = "converted"
			x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: "other", Started: w.now, Finished: w.now, Set: "other", Top: "top-of-other"})
			return nil
		}); err != nil {
			t.Error(err)
		}
	})
	if !published {
		t.Fatal("nothing was published during the second run")
	}
	l, err := restore.List(ctx, w.fake, w.member)
	if err != nil || len(l.Devices) != 1 || l.Devices[0].Index == nil {
		t.Fatalf("listing: %+v %v", l, err)
	}
	s := l.Devices[0].Index.Snapshots
	if len(s) != 3 || s[0].ID != first.Snapshot.ID || s[0].Top != "converted" || s[1].ID != "other" || s[2].ID != second.Snapshot.ID || s[2].Top != second.Snapshot.Top {
		t.Fatalf("the index after the second run: %+v", s)
	}
}

func TestARunCarriesTheNoteOfTheRoot(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	const note = "what another build keeps here"
	if _, err := w.fake.PutRoot(ctx, engine.Root{WrittenAt: w.now, Note: note}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if _, err := w.run(ctx); err != nil {
			t.Fatal(err)
		}
		if r, _ := w.ownRoot(ctx); r == nil || r.Note != note || r.IndexCap == "" {
			t.Fatalf("after run %d the root carries %+v", i, r)
		}
		w.now = w.now.Add(time.Hour)
	}
	l, err := restore.List(ctx, w.fake, w.member)
	if err != nil || len(l.Devices) != 1 || l.Devices[0].Index == nil || len(l.Devices[0].Index.Snapshots) != 2 {
		t.Fatalf("listing: %+v %v", l, err)
	}
}

// A run that found its own device's root and could not open it used to go
// on as if the device had no backups yet, and publish a root that named
// its one snapshot and none of the earlier ones.
func TestARunPublishesNothingOverARootThatDoesNotOpen(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, err := w.run(ctx); err != nil {
		t.Fatal(err)
	}
	_, before := w.ownRoot(ctx)
	puts := w.fake.Puts
	w.fake.SetUnopenable(w.device)
	w.now = w.now.Add(time.Hour)
	res, err := w.run(ctx)
	if !errors.Is(err, head.ErrUnreadable) || res != nil {
		t.Fatalf("a run over a root that does not open: %+v %v", res, err)
	}
	if _, after := w.ownRoot(ctx); after != before || w.fake.Puts != puts {
		t.Fatalf("something was written: root %d then %d, %d uploads then %d", before, after, puts, w.fake.Puts)
	}
}
