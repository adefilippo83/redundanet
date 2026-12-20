package collector

import (
	"context"
	"math/rand"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// within runs what a device or the hub asks of the collector, and fails
// the test if it is not done in ten seconds: it waited for the lock.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Errorf("%s waited for the collector's lock while the table was read", what)
		<-done
	}
}

// While the table is read for a computation, the collector takes what
// comes: a heartbeat, a census, a task's report, the health check. Up to
// 3.0.73 each of them waited for the reading to end, which on a large
// table is seconds. The computation is of the table as it was when the
// reading began, and whoever asks after something was written has the
// table read again.
func TestTheTableIsReadWithoutTheLock(t *testing.T) {
	w := newWorld(t, "")
	w.heartbeat(falcon)
	w.heartbeat(spare)
	w.report(falcon, 1, share(1, 0, alice), share(1, 1, alice))
	w.report(spare, 1, share(1, 2, alice), share(1, 3, alice))
	calls := 0
	w.c.reads = func() {
		calls++
		within(t, "a heartbeat", func() { w.heartbeat(bobPC) })
		within(t, "a census", func() {
			w.c.RecordShares(identity.Peer{Device: falcon, Member: alice}, &wire.ShareCensus{Since: 1, Generation: 2, Added: []wire.ShareEntry{share(2, 0, alice)}})
		})
		within(t, "a task's report", func() { w.c.RecordTaskReport(identity.Peer{Device: falcon, Member: alice}, &wire.TaskReport{ID: 1}) })
		within(t, "the health check", func() { _ = w.c.Health() })
		within(t, "saving the census", func() { _ = w.c.Save() })
	}
	objs, grid := objectsBySI(t, w)
	if calls != 1 {
		t.Fatalf("the table was read off the lock %d times", calls)
	}
	if len(objs) != 1 || grid.Objects != 1 || !objs[1].Placed {
		t.Fatalf("the computation holds what was written while it read: %d objects", len(objs))
	}
	// Something was written meanwhile: the table is read again. The
	// computation before is let go first: both at once are twice the
	// memory, which on a large table is what the hub has.
	w.c.reads = func() {
		calls++
		w.c.mu.Lock()
		defer w.c.mu.Unlock()
		if w.c.pl.last != nil {
			t.Error("the computation before is kept while the next is made")
		}
	}
	if objs, _ := objectsBySI(t, w); len(objs) != 2 || calls != 2 {
		t.Fatalf("after a census that came during the reading: %d objects, %d readings", len(objs), calls)
	}
	// Nothing was written since: it is kept, and the reading connection
	// itself did not make the table look written.
	for i := 0; i < 3; i++ {
		if objs, _ := objectsBySI(t, w); len(objs) != 2 || calls != 2 {
			t.Fatalf("a computation of a table as it was: %d objects, %d readings", len(objs), calls)
		}
		if st := w.c.Status(); st.Grid == nil || st.Grid.Objects != 2 {
			t.Fatalf("the status: %+v", st.Grid)
		}
	}
	if calls != 2 || w.c.pl.passes != 2 {
		t.Fatalf("the table was read %d times (%d off the lock) for a table that changed once", w.c.pl.passes, calls)
	}
}

// An object found placed for the first time is noted as such by the
// computation that read the table off the lock, and the computation
// stands after the note: the note is its own writing.
func TestWhatAReadingOffTheLockFindsPlacedIsNoted(t *testing.T) {
	w := newWorld(t, "")
	w.heartbeat(falcon)
	w.heartbeat(spare)
	w.report(falcon, 1, share(1, 0, alice), share(1, 1, alice))
	w.report(spare, 1, share(1, 2, alice), share(1, 3, alice))
	if got := reached(t, w.c.pl); len(got) != 1 || got[0][len(got[0])-1] != '0' {
		t.Fatalf("before a computation: %v", got)
	}
	if objs, _ := objectsBySI(t, w); !objs[1].Placed {
		t.Fatalf("the object: %+v", objs[1])
	}
	if got := reached(t, w.c.pl); len(got) != 1 || got[0][len(got[0])-1] != '1' {
		t.Fatalf("after a computation that found the object placed: %v", got)
	}
	objectsBySI(t, w)
	if w.c.pl.passes != 1 {
		t.Fatalf("the table was read %d times; the note of an object placed is the computation's own writing", w.c.pl.passes)
	}
	// Written to while it was read, the note is still made, and the
	// computation does not stand: it is of the table before. Object 2 is
	// placed by now and no computation has seen it; object 3 comes
	// while the table is read.
	w.report(falcon, 2, share(1, 0, alice), share(1, 1, alice), share(2, 0, alice), share(2, 1, alice))
	w.report(spare, 2, share(1, 2, alice), share(1, 3, alice), share(2, 2, alice), share(2, 3, alice))
	w.c.reads = func() {
		w.c.reads = nil
		w.c.RecordShares(identity.Peer{Device: falcon, Member: alice}, &wire.ShareCensus{Since: 2, Generation: 3, Added: []wire.ShareEntry{share(3, 0, alice)}})
	}
	if objs, _ := objectsBySI(t, w); len(objs) != 2 || !objs[2].Placed || w.c.pl.passes != 2 {
		t.Fatalf("a computation read while a census came: %d objects, the table read %d times", len(objs), w.c.pl.passes)
	}
	noted := 0
	for _, row := range reached(t, w.c.pl) {
		if row[len(row)-1] == '1' {
			noted++
		}
	}
	if noted != 2 {
		t.Fatalf("%d objects are noted as placed, of the two that are: %v", noted, reached(t, w.c.pl))
	}
	if objs, _ := objectsBySI(t, w); len(objs) != 3 || w.c.pl.passes != 3 {
		t.Fatalf("the computation after it: %d objects, the table read %d times", len(objs), w.c.pl.passes)
	}
}

// A computation that read the table off the lock says what one that read
// it under the lock says, of tables made at random: the same objects, the
// same summary, the same usage, the same objects noted as placed.
func TestAReadingOffTheLockSaysWhatOneUnderItSays(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	objects, written := 0, 0
	for seed := int64(1); seed <= 60; seed++ {
		under := openOrFail(t)
		off, err := openPlacement(filepath.Join(t.TempDir(), "placement.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		devices := randomTable(t, under, seed, now)
		randomTable(t, off, seed, now)
		rng := rand.New(rand.NewSource(seed * 104729))
		alive := map[identity.Key]bool{}
		for _, d := range devices {
			if rng.Intn(5) != 0 {
				alive[d] = true
			}
		}
		enc := manifest.Encoding{K: 2, N: 4}
		var conv *manifest.Transition
		var old *manifest.Encoding
		counting := false
		if rng.Intn(3) == 0 {
			deadline := now.AddDate(0, 0, []int{-3, -1, 0, 5}[rng.Intn(4)])
			conv = &manifest.Transition{From: manifest.Encoding{K: 1, N: 2}, To: enc, Deadline: deadline.Format("2006-01-02")}
			from := conv.From
			old = &from
			if d, err := conv.DeadlineTime(); err == nil && !now.Before(d) {
				counting = true
			}
		}
		wantObjects, wantGrid, err := under.compute(now, alive, len(alive), enc, conv)
		if err != nil {
			t.Fatal(err)
		}
		want, err := off.wanted(now, alive, len(alive), enc, conv)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := off.reading()
		if err != nil {
			t.Fatal(err)
		}
		// Written after the reading began: not in it.
		res, err := off.db.Exec(`DELETE FROM shares`)
		if err != nil {
			t.Fatal(err)
		}
		gone, _ := res.RowsAffected()
		placed, err := off.read(tx, want, now, alive, len(alive), enc, conv)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if err := off.keep(want, placed); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(want.objects, wantObjects) {
			t.Fatalf("seed %d: the objects differ.\nunder the lock: %+v\noff it:         %+v", seed, wantObjects, want.objects)
		}
		if !reflect.DeepEqual(want.grid.copyOf(), wantGrid) {
			t.Fatalf("seed %d: the summary differs.\nunder the lock: %+v\noff it:         %+v", seed, wantGrid, want.grid)
		}
		if got, was := reached(t, off), reached(t, under); !reflect.DeepEqual(got, was) {
			t.Fatalf("seed %d: what was noted as placed differs.\nunder the lock: %v\noff it:         %v", seed, was, got)
		}
		wb, wo, wn, won, err := under.usage(old, counting)
		if err != nil {
			t.Fatal(err)
		}
		b, o, n, on, _, err := off.usageWithData(want, old, counting)
		if err != nil || !reflect.DeepEqual(b, wb) || !reflect.DeepEqual(o, wo) || !reflect.DeepEqual(n, wn) || !reflect.DeepEqual(on, won) {
			t.Fatalf("seed %d: the usage differs (%v)", seed, err)
		}
		// Read while the table was written, it does not stand for the
		// table after; a table with no share lost none, and it does.
		if off.kept(want, now) == nil {
			t.Fatalf("seed %d: a computation kept does not stand for itself", seed)
		}
		again, err := off.wanted(now, alive, len(alive), enc, conv)
		if err != nil {
			t.Fatal(err)
		}
		if stands := off.kept(again, now) != nil; stands != (gone == 0) {
			t.Fatalf("seed %d: %d shares were deleted while the table was read, and that the computation stands for the table after is %v", seed, gone, stands)
		}
		if gone > 0 {
			written++
		}
		objects += len(wantObjects)
		_ = under.close()
		_ = off.close()
	}
	if objects < 250 || written < 50 {
		t.Fatalf("%d objects in all, %d tables written to while they were read: the tables were not worth the comparing", objects, written)
	}
}

// A task that is reported done while a tick reads the table has an
// object that looks short of shares in that reading, and no task running
// by the time the tick decides. The tick does not offer it again: the
// census that shows the shares is in the table for the next tick. With no
// such census by then, the object is offered again as before.
func TestATaskThatEndsWhileTheTableIsReadIsNotOfferedAgain(t *testing.T) {
	for _, census := range []bool{true, false} {
		sw := newSchedulerWorld(t, []manifest.Hub{{Name: "hub"}}, nil)
		sw.online(100<<30, falcon, spare, third)
		// 1 is placed over the three servers; 2 lacks number 3.
		sw.report(falcon, 1, share(1, 0, alice), share(1, 1, alice), share(2, 0, alice), share(2, 1, alice))
		sw.report(spare, 1, share(1, 2, alice), share(2, 2, alice))
		sw.report(third, 1, share(1, 3, alice))
		ctx := context.Background()
		sw.advance(25 * time.Hour)
		sw.online(100<<30, falcon, spare, third)
		sw.c.Schedule(ctx)
		got := sw.tasks()
		if len(got) != 1 {
			t.Fatalf("tasks after the window: %d", len(got))
		}
		tk := got[0]
		calls := 0
		sw.c.reads = func() {
			calls++
			sw.c.reads = nil
			if census {
				sw.c.RecordShares(identity.Peer{Device: third, Member: bob}, &wire.ShareCensus{Since: 1, Generation: 2, Added: []wire.ShareEntry{share(2, 3, alice)}})
			}
			sw.c.RecordTaskReport(identity.Peer{Device: tk.Worker, Member: alice}, &wire.TaskReport{ID: tk.ID, Done: []uint8{3}})
		}
		sw.advance(time.Minute)
		sw.c.Schedule(ctx)
		if calls != 1 {
			t.Fatalf("the tick read the table off the lock %d times", calls)
		}
		if n := len(sw.tasks()); n != 1 {
			t.Fatalf("census %v: %d tasks: an object whose task ended while the tick read the table was offered again in that tick", census, n)
		}
		sw.advance(time.Minute)
		sw.c.Schedule(ctx)
		st := sw.c.Status()
		if census {
			if len(sw.tasks()) != 1 || st.Grid.Placed != 2 || st.Grid.Repair != 0 || st.Grid.RepairDone != 1 {
				t.Fatalf("the tick after, with the census in: %d tasks, %+v", len(sw.tasks()), st.Grid)
			}
		} else if len(sw.tasks()) != 2 {
			t.Fatalf("the tick after, with no census of the share: %d tasks; the object is to be offered again", len(sw.tasks()))
		}
	}
}

// Everything that uses the collector does so at once, as on a hub: the
// devices' heartbeats and censuses, the page, the tick, the health check.
// In the end the collector says of the table what a reading under the
// lock says. Run under the race detector, which is what it is for.
func TestTheCollectorIsUsedFromAllSidesAtOnce(t *testing.T) {
	sw := newSchedulerWorld(t, []manifest.Hub{{Name: "hub"}}, nil)
	sw.online(100<<30, falcon, spare, third)
	ctx := context.Background()
	var wg sync.WaitGroup
	side := func(times int, f func(i int)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < times; i++ {
				f(i)
			}
		}()
	}
	for d, dev := range []identity.Key{falcon, spare, third} {
		member := alice
		if dev == third {
			member = bob
		}
		side(60, func(i int) {
			sw.c.RecordShares(identity.Peer{Device: dev, Member: member}, &wire.ShareCensus{Since: uint64(i), Generation: uint64(i + 1),
				Added: []wire.ShareEntry{share(byte(i), uint8(d), alice), share(byte(i), uint8(d+3)%4, alice)}})
			sw.c.Record(identity.Peer{Device: dev, Member: member}, "udp", wire.Census{Roles: []string{identity.RoleStorage}, Worker: true,
				Storage: &wire.CensusStorage{FreeBytes: 100 << 30, TotalBytes: 200 << 30, State: "ok", Floor: 10 << 30}})
		})
	}
	side(40, func(int) { _ = sw.c.Status() })
	side(40, func(int) { _, _, _ = sw.c.Objects() })
	side(40, func(i int) {
		sw.advance(time.Hour)
		sw.c.Schedule(ctx)
	})
	side(40, func(int) { _ = sw.c.Health() })
	side(40, func(int) {
		for _, tk := range sw.tasks() {
			sw.c.RecordTaskReport(identity.Peer{Device: tk.Worker, Member: alice}, &wire.TaskReport{ID: tk.ID, Failed: "tried"})
		}
	})
	wg.Wait()
	got, grid, err := sw.c.Objects()
	if err != nil || len(got) != 60 {
		t.Fatalf("the objects in the end: %d, %v", len(got), err)
	}
	now := sw.c.cfg.Now()
	sw.c.mu.Lock()
	defer sw.c.mu.Unlock()
	alive, servers := sw.c.aliveServers(now, sw.m)
	sw.c.pl.last = nil
	want, wantGrid, err := sw.c.pl.compute(now, alive, servers, sw.m.Network.Encoding, nil)
	if err != nil || !reflect.DeepEqual(got, want) || !reflect.DeepEqual(grid, wantGrid) {
		t.Fatalf("in the end the collector says something else than a reading under its lock (%v)", err)
	}
}

// Closing the collector waits for a computation that is reading the
// table: the table is not closed under it.
func TestClosingWaitsForAReading(t *testing.T) {
	w := newWorld(t, "")
	w.heartbeat(falcon)
	w.report(falcon, 1, share(1, 0, alice))
	began, go_on := make(chan struct{}), make(chan struct{})
	w.c.reads = func() {
		close(began)
		<-go_on
	}
	asked := make(chan error, 1)
	go func() {
		_, _, err := w.c.Objects()
		asked <- err
	}()
	<-began
	closed := make(chan struct{})
	go func() {
		_ = w.c.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("the collector was closed while a computation read its table")
	case <-time.After(300 * time.Millisecond):
	}
	close(go_on)
	if err := <-asked; err != nil {
		t.Fatalf("the computation that was reading: %v", err)
	}
	<-closed
}
