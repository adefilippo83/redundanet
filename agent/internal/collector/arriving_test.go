package collector

import (
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/hub"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// tells has a storage device tell the hub of shares it has since its last
// word, as a device does every few seconds while a backup stores to it.
func (w *world) tells(gen map[identity.Key]uint64, dev identity.Key, entries ...wire.ShareEntry) {
	gen[dev]++
	w.c.RecordShares(identity.Peer{Device: dev, Member: alice}, &wire.ShareCensus{Since: gen[dev] - 1, Generation: gen[dev], Added: entries})
}

// While a backup runs the storage devices tell the hub of its shares a
// few seconds apart, each on its own beat: at any look the table holds an
// object of which one share is told, and another that lacks its last.
// Those are arriving. A hub that counted them short of a share marked a
// day for every backup, and one that counted the first unreadable said on
// its page that an object could not be read.
func TestABackupThatRunsMarksNoDay(t *testing.T) {
	w := newWorld(t, "")
	gen := map[identity.Key]uint64{}
	w.on(falcon, spare)
	w.tells(gen, falcon, share(1, 0, alice), share(1, 1, alice))
	w.tells(gen, spare, share(1, 2, alice), share(1, 3, alice))
	w.advance(sampleEvery)
	w.on(falcon, spare)
	w.c.Sample()
	for i := 0; i < 6; i++ {
		a, b := byte(10+2*i), byte(11+2*i)
		w.advance(sampleEvery - 10*time.Second)
		// Of object a one share is told, which is fewer than it is read
		// from; of object b three of four.
		w.tells(gen, falcon, share(a, 0, alice), share(b, 0, alice), share(b, 1, alice))
		w.tells(gen, spare, share(b, 2, alice))
		w.advance(10 * time.Second)
		w.on(falcon, spare)
		w.c.Sample()
		st := w.c.Status()
		g := st.Grid
		if g == nil || g.Arriving != 2 || g.Placed != 1+2*i || g.UnderPlaced != 0 || g.Unreadable != 0 || g.Quiescing != 0 || g.Repair != 0 || g.BeyondRepair != 0 ||
			len(g.Copies) != 1 || g.Spare["1"] != 1+2*i || len(g.Spare) != 1 {
			t.Fatalf("look %d, while two objects arrive: %+v", i, g)
		}
		for _, m := range st.Members {
			if m.UnderPlaced != 0 || m.Unreadable != 0 {
				t.Fatalf("look %d: %s is told of an object short of a share: %+v", i, m.Name, m)
			}
		}
		if p := pageData(st); p.Verdict != "ok" || p.Live != 1+2*i || !strings.HasSuffix(p.Summary, "Nothing waits for repair. 2 more are arriving.") {
			t.Fatalf("look %d: the page's verdict %q of %d objects, %q", i, p.Verdict, p.Live, p.Summary)
		}
		if i == 0 {
			page, err := w.c.render(st)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{"Everything stored is fully placed", "2 more are arriving.", `all 1 fully placed</span> <span class="muted">· 2 arriving</span>`} {
				if !strings.Contains(string(page), s) {
					t.Fatalf("the page lacks %q", s)
				}
			}
			if strings.Contains(string(page), "cannot be read") || strings.Contains(string(page), " style=") || strings.Contains(string(page), "<script") || strings.Contains(string(page), "%!") {
				t.Fatal("the page says that an object cannot be read, or has an inline style, a script or a formatting error")
			}
			text := string(metrics(st))
			for _, s := range []string{`redundanet_objects{state="arriving"} 2`, `redundanet_objects{state="placed"} 1`, `redundanet_objects{state="under_placed"} 0`, `redundanet_objects{state="unreadable"} 0`} {
				if !strings.Contains(text, s+"\n") {
					t.Fatalf("the metrics lack %s:\n%s", s, text)
				}
			}
		}
		// The rest of both is told a moment later.
		w.tells(gen, falcon, share(a, 1, alice))
		w.tells(gen, spare, share(a, 2, alice), share(a, 3, alice), share(b, 3, alice))
	}
	h := w.history(t)
	if len(h.Days) != 1 || h.Days[0].Samples != 7 || h.Days[0].Warn != 0 || h.Days[0].Bad != 0 {
		t.Fatalf("the day of a backup: %+v", h.Days)
	}
	if said := texts(h); strings.Contains(said, "cannot be read") || strings.Contains(said, "Repair is due") {
		t.Fatalf("a backup that ran is told as a loss:\n%s", said)
	}
	if g := w.c.Status().Grid; g.Arriving != 0 || g.Placed != 13 || g.UnderPlaced != 0 {
		t.Fatalf("after the backup: %+v", g)
	}

	// A device that was closed in the middle of one leaves an object with
	// one share and another with three. They arrive for a while, and are
	// then what they were before this: short, and the first unreadable.
	w.advance(sampleEvery - 10*time.Second)
	w.tells(gen, falcon, share(50, 0, alice), share(51, 0, alice), share(51, 1, alice))
	w.tells(gen, spare, share(51, 2, alice))
	w.advance(10 * time.Second)
	for i := 0; i < 3; i++ {
		w.on(falcon, spare)
		w.c.Sample()
		if g := w.c.Status().Grid; g.Arriving != 2 || g.UnderPlaced != 0 || g.Unreadable != 0 {
			t.Fatalf("%d min after their last share: %+v", 5*i, g)
		}
		w.advance(sampleEvery)
	}
	w.on(falcon, spare)
	w.c.Sample()
	st := w.c.Status()
	if g := st.Grid; g.Arriving != 0 || g.Placed != 13 || g.UnderPlaced != 2 || g.Unreadable != 1 || g.Quiescing != 2 || g.Copies["1"] != 1 || g.Copies["3"] != 1 {
		t.Fatalf("after %s: %+v", arriving, g)
	}
	if p := pageData(st); p.Verdict != "bad" || p.Live != 15 || !strings.HasSuffix(p.Summary, "1 object cannot be read.") {
		t.Fatalf("after %s the page's verdict is %q, %q", arriving, p.Verdict, p.Summary)
	}
	h = w.history(t)
	if d := h.Days[0]; d.Samples != 11 || d.Warn != 0 || d.Bad != 1 {
		t.Fatalf("the day of an object left half stored: %+v", d)
	}
	if said := texts(h); strings.Count(said, "unreadable 1 object cannot be read.") != 1 {
		t.Fatalf("an object left with one share is not told once:\n%s", said)
	}
}

// The clock alone ends an object's arriving, as it ends its quiescence:
// a computation that is kept stands until the first object does either,
// and the table is read again then, with nothing written to it.
func TestAKeptComputationEndsWhenAnObjectArrivesNoMore(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	p := openOrFail(t)
	defer p.close()
	a, b := keyOf('d', 1), keyOf('d', 2)
	owner := keyOf('o', 1)
	alive := map[identity.Key]bool{a: true, b: true}
	enc := manifest.Encoding{K: 2, N: 4}
	report := func(dev identity.Key, gen uint64, at time.Time, entries ...wire.ShareEntry) {
		t.Helper()
		if err := p.apply(dev, &wire.ShareCensus{Since: gen - 1, Generation: gen, Added: entries}, at); err != nil {
			t.Fatal(err)
		}
	}
	// Object 1 is fully placed. Object 2 has three of its four numbers,
	// the last of them told a minute after the others; object 3 has one,
	// told five minutes before.
	report(a, 1, now.Add(-5*time.Minute), share(1, 0, owner), share(1, 1, owner), share(3, 0, owner))
	report(b, 1, now.Add(-5*time.Minute), share(1, 2, owner), share(1, 3, owner))
	report(a, 2, now, share(2, 0, owner), share(2, 1, owner))
	report(b, 2, now.Add(time.Minute), share(2, 2, owner))
	ask := func(at time.Time) (map[byte]Object, *Grid) {
		t.Helper()
		objs, grid, err := p.compute(at, alive, 2, enc, nil)
		if err != nil {
			t.Fatal(err)
		}
		out := map[byte]Object{}
		for _, o := range objs {
			out[o.StorageIndex[0]] = o
		}
		return out, grid
	}
	read := func(what string, want int) {
		t.Helper()
		if p.passes != want {
			t.Fatalf("%s: the table was read %d times, and it should have been %d", what, p.passes, want)
		}
	}
	at := now.Add(time.Minute)
	objs, grid := ask(at)
	read("the first computation", 1)
	if !objs[2].Arriving || !objs[3].Arriving || objs[1].Arriving || objs[2].Need != "quiescing" || grid.Arriving != 2 || grid.Placed != 1 || grid.UnderPlaced != 0 || grid.Unreadable != 0 || grid.Quiescing != 0 {
		t.Fatalf("two objects arrive: %+v", grid)
	}
	// Object 3 arrives no more a quarter of an hour after its share.
	three := now.Add(-5 * time.Minute).Add(arriving)
	if _, grid = ask(three.Add(-time.Second)); grid.Arriving != 2 {
		t.Fatalf("a second before object 3 arrives no more: %+v", grid)
	}
	read("a second before", 1)
	objs, grid = ask(three)
	read("as object 3 arrives no more", 2)
	if objs[3].Arriving || !objs[2].Arriving || grid.Arriving != 1 || grid.UnderPlaced != 1 || grid.Unreadable != 1 || grid.Quiescing != 1 || grid.Copies["1"] != 1 {
		t.Fatalf("object 3 arrives no more: %+v", grid)
	}
	// And object 2 a quarter of an hour after its last share, not its
	// first.
	two := now.Add(time.Minute).Add(arriving)
	if _, grid = ask(two.Add(-time.Second)); grid.Arriving != 1 {
		t.Fatalf("a second before object 2 arrives no more: %+v", grid)
	}
	read("a second before", 2)
	objs, grid = ask(two)
	read("as object 2 arrives no more", 3)
	if objs[2].Arriving || objs[2].Need != "quiescing" || grid.Arriving != 0 || grid.UnderPlaced != 2 || grid.Unreadable != 1 || grid.Quiescing != 2 || grid.Copies["3"] != 1 {
		t.Fatalf("object 2 arrives no more: %+v", grid)
	}
	// From there the computation stands until the first of them is due.
	due := now.Add(-5 * time.Minute).Add(quiescence)
	if _, grid = ask(due.Add(-time.Second)); grid.Quiescing != 2 {
		t.Fatalf("a second before object 3 is due: %+v", grid)
	}
	read("a second before object 3 is due", 3)
	if _, grid = ask(due); grid.Quiescing != 1 || grid.BeyondRepair != 1 {
		t.Fatalf("object 3 is due: %+v", grid)
	}
	read("as object 3 is due", 4)
	// An object that had every share once is never arriving: a share it
	// lost a moment ago is a loss.
	report(a, 3, due, share(2, 3, owner))
	if objs, grid = ask(due); !objs[2].Placed || grid.Placed != 2 {
		t.Fatalf("object 2 with its last share: %+v", grid)
	}
	if err := p.apply(a, &wire.ShareCensus{Since: 3, Generation: 4, Removed: []wire.ShareKey{{Owner: owner, StorageIndex: objs[2].StorageIndex, Number: 3}}}, due.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if objs, grid = ask(due.Add(2 * time.Second)); objs[2].Arriving || objs[2].Need != "repair" || grid.Arriving != 0 || grid.Repair != 1 {
		t.Fatalf("object 2 after it lost a share: %+v %+v", objs[2], grid)
	}
}

// A hub that closes, for an update or for good, notes no sample of its
// closing. Its last sample before an update said that every storage
// device was away, of every update: the hub looks for one and takes a
// sample on timers that began together.
func TestAHubThatClosesNotesNoSample(t *testing.T) {
	w := newWorld(t, "")
	w.advance(sampleEvery)
	w.on(falcon, spare)
	w.c.Sample()
	check := func(what string) {
		t.Helper()
		h := w.history(t)
		if len(h.Days) != 1 || h.Days[0].Samples != 1 || h.Days[0].Warn != 0 || h.Days[0].Bad != 0 {
			t.Fatalf("%s: %+v", what, h.Days)
		}
		for _, d := range h.Devices {
			if len(d.Days) != 1 || d.Days[0].Seen != 1 || d.Days[0].Samples != 1 {
				t.Fatalf("%s: %s has %+v", what, d.Name, d.Days)
			}
		}
	}
	check("a hub that runs")

	// The hub says that it closes while a status is being made for a
	// sample: by the time the status reads the channels they are gone.
	w.advance(sampleEvery)
	w.on(falcon, spare)
	w.heartbeat(bobPC)
	w.report(falcon, 1, share(1, 0, alice)) // the table changed: the status reads it again
	said := 0
	w.c.reads = func() {
		said++
		w.c.reads = nil
		w.c.Stopping()
		w.setLive(hub.Status{})
	}
	w.c.Sample()
	if said != 1 {
		t.Fatalf("the table was read %d times for the sample", said)
	}
	check("a hub that closed while it looked")

	// And no sample after that.
	w.advance(sampleEvery)
	w.c.Sample()
	check("a hub that has closed")
}
