package collector

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// A node lists all of its tombstones in every census; more than a frame
// holds come over several frames. The hub kept only the last frame's,
// so on the community's hub in December 2026 an object its owner had
// deleted still counted as live, and as unreadable once its servers
// purged it.
func TestATombstoneListOverManyFramesIsKeptWhole(t *testing.T) {
	w := newWorld(t, "")
	w.heartbeat(falcon)
	w.heartbeat(spare)
	w.report(falcon, 1, share(7, 0, alice), share(7, 1, alice))
	w.report(spare, 1, share(7, 2, alice), share(7, 3, alice))
	// Object 7's tombstone leads each list, so it is in the first frame.
	list := append([]wire.TombstoneEntry{tombstone(7, alice)}, manyTombstones(alice, 2*wire.ShareChunk)...)
	for _, dev := range []identity.Key{falcon, spare} {
		frames := inFrames(wire.ShareCensus{Since: 1, Generation: 2, Tombstones: list})
		if len(frames) < 3 {
			t.Fatalf("%d frames: the test needs the list over three", len(frames))
		}
		for _, f := range frames {
			w.c.RecordShares(identity.Peer{Device: dev, Member: alice}, f)
		}
	}
	objs, grid := objectsBySI(t, w)
	if o := objs[7]; !o.Tombstoned || o.Need != "" {
		t.Fatalf("object 7: %+v", o)
	}
	if grid.Tombstoned != 1 || grid.UnderPlaced != 0 || grid.Unreadable != 0 {
		t.Fatalf("grid: %+v", grid)
	}
	for _, dev := range []identity.Key{falcon, spare} {
		if n := tombstonesOf(t, w.c.pl, dev); n != len(list) {
			t.Fatalf("%s: %d tombstones in the table, the node sent %d", dev.Short(), n, len(list))
		}
	}
}

// tombstonesOf counts a device's tombstones in the table.
func tombstonesOf(t *testing.T, p *placement, dev identity.Key) int {
	t.Helper()
	var n int
	if err := p.db.QueryRow(`SELECT COUNT(*) FROM tombstones WHERE device = ?`, dev[:]).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTombstonesTakeEffectAtTheLastFrame(t *testing.T) {
	p, err := openPlacement(filepath.Join(t.TempDir(), "placement.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.close() })
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	send := func(frames []*wire.ShareCensus) {
		t.Helper()
		for _, f := range frames {
			if err := p.apply(falcon, f, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	changes := func() int64 {
		t.Helper()
		var n int64
		if err := p.db.QueryRow(`SELECT total_changes()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	purged := func() int {
		t.Helper()
		var n int
		if err := p.db.QueryRow(`SELECT COUNT(*) FROM tombstones WHERE device = ? AND purged = 1`, falcon[:]).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	first := manyTombstones(alice, 1000)
	send(inFrames(wire.ShareCensus{Since: 1, Generation: 2, Added: []wire.ShareEntry{share(1, 0, alice)}, Tombstones: first}))
	if n := tombstonesOf(t, p, falcon); n != 1000 {
		t.Fatalf("%d tombstones after the first census", n)
	}

	// The next list: ten gone, five new, one purged since.
	next := append(append([]wire.TombstoneEntry{}, first[10:]...), manyTombstones(bob, 5)...)
	next[0].Purged = true
	frames := inFrames(wire.ShareCensus{Since: 2, Generation: 3, Added: []wire.ShareEntry{share(2, 0, alice)}, Tombstones: next})
	send(frames[:len(frames)-1])
	if n, np := tombstonesOf(t, p, falcon), purged(); n != 1000 || np != 0 {
		t.Fatalf("before the last frame: %d tombstones, %d purged; the list before should stand whole", n, np)
	}
	send(frames[len(frames)-1:])
	if n, np := tombstonesOf(t, p, falcon), purged(); n != 995 || np != 1 {
		t.Fatalf("after the last frame: %d tombstones, %d purged", n, np)
	}

	// The same list again writes none of it.
	before := changes()
	send(inFrames(wire.ShareCensus{Since: 3, Generation: 4, Tombstones: next}))
	if d := changes() - before; d > 1 {
		t.Fatalf("an unchanged list of %d tombstones wrote %d rows", len(next), d)
	}

	// A census cut short is dropped when the next one begins.
	cut := inFrames(wire.ShareCensus{Since: 4, Generation: 5, Tombstones: manyTombstones(alice, 1200)})
	send(cut[:2])
	last := manyTombstones(bob, 3)
	send(inFrames(wire.ShareCensus{Since: 4, Generation: 6, Tombstones: last}))
	if n := tombstonesOf(t, p, falcon); n != len(last) {
		t.Fatalf("after a census cut short and the next: %d tombstones, want %d", n, len(last))
	}

	// A delta that carries none leaves them; a whole census that carries
	// none clears them.
	send(inFrames(wire.ShareCensus{Since: 6, Generation: 7, Added: []wire.ShareEntry{share(3, 0, alice)}}))
	if n := tombstonesOf(t, p, falcon); n != len(last) {
		t.Fatalf("a delta without tombstones left %d", n)
	}
	send(inFrames(wire.ShareCensus{Since: 0, Generation: 8, Added: []wire.ShareEntry{share(3, 0, alice)}}))
	if n := tombstonesOf(t, p, falcon); n != 0 {
		t.Fatalf("a whole census without tombstones left %d", n)
	}
}
